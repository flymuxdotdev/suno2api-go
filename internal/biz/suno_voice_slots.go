package biz

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// --- Voice slots: idle voices make room, evicted copies come back ---
//
// Each Suno account holds a limited number of voice personas (1000 on a free
// account, 2026-12-02). A voice nobody uses keeps its copies only until an
// account runs short of room: then the copies of the voices used least
// recently, and only of voices idle for SunoTuning.VoiceIdleAfter, are moved
// to Suno's trash (which frees the slot at once) and recorded as evicted.
// A voice used again is restored from the trash on the account first, one
// call and no clone, and enrolled again only when that fails.

const (
	// voiceEvictBatch caps how many copies one pass moves to the trash.
	voiceEvictBatch = 20
	// voiceTrashCallTimeout bounds the call that moves a persona to the
	// trash, counted from before its copy is marked evicting.
	voiceTrashCallTimeout = 30 * time.Second
	// voiceEvictingStaleAfter is how long a copy may stay evicting before
	// a rebuild takes it over as evicted: well past voiceTrashCallTimeout,
	// so the eviction can no longer reach Suno.
	voiceEvictingStaleAfter = 5 * time.Minute
)

// bindSatisfied reports whether the group already has what the rebuild is
// for, so it has nothing to do.
func (uc *SunoVoiceUsecase) bindSatisfied(ctx context.Context, voice *SunoVoice, p SunoVoiceBindPayload) (bool, error) {
	copies, err := uc.voiceCopies(ctx, voice.ID)
	if err != nil {
		return false, err
	}
	switch p.Kind {
	case VoiceBindExtra:
		g := uc.groupCopies(ctx, copies, p.GroupID, p.RequiredModel, p.Model)
		return len(g.usable) > 0 || g.counted >= 2*uc.copiesWanted(ctx), nil
	case VoiceBindNeed:
		g := uc.groupCopies(ctx, copies, p.GroupID, p.RequiredModel, p.Model)
		return len(g.usable)+len(g.cooling) > 0, nil
	default:
		if !uc.voiceActive(ctx, voice) {
			return true, nil
		}
		return uc.groupCopies(ctx, copies, p.GroupID).counted >= uc.copiesWanted(ctx), nil
	}
}

// topUpAfter queues the next fill once a rebuild that still holds the
// voice's lease has made a copy.
func (uc *SunoVoiceUsecase) topUpAfter(ctx context.Context, voiceID uuid.UUID, groupID *uuid.UUID, step int) {
	voice, err := uc.voices.GetVoice(ctx, voiceID)
	if err != nil {
		return
	}
	// This run's own lease ends with it; the next task waits for that.
	voice.BindLeaseUntil = nil
	uc.topUp(ctx, voice, groupID, step)
}

// evictedFirst puts the accounts that still hold an evicted persona of the
// voice first: restoring one is a single call.
func (uc *SunoVoiceUsecase) evictedFirst(ctx context.Context, voiceID uuid.UUID, candidates []*SunoAccount) []*SunoAccount {
	all, err := uc.voices.VoiceInstances(ctx, voiceID)
	if err != nil || len(all) == 0 {
		return candidates
	}
	evicted := make(map[uuid.UUID]bool)
	seen := make(map[uuid.UUID]bool)
	for _, inst := range all { // newest first: the first per account counts
		if seen[inst.AccountID] {
			continue
		}
		seen[inst.AccountID] = true
		evicted[inst.AccountID] = inst.Status == VoiceInstanceUnavailable && inst.UnavailableReason == VoiceInstanceEvicted
	}
	out := make([]*SunoAccount, 0, len(candidates))
	for _, acc := range candidates {
		if evicted[acc.ID] {
			out = append(out, acc)
		}
	}
	for _, acc := range candidates {
		if !evicted[acc.ID] {
			out = append(out, acc)
		}
	}
	return out
}

// releaseSlots frees room on an account whose voice slots are fuller than
// SunoTuning.VoiceSlotReleaseThreshold by evicting the copies of its least
// recently used idle voices, and counts what it freed in list.
// When automatic cross-account rebuilding is disabled, proactive slot eviction
// is disabled completely so copies are never lost to concurrent or cross-group
// eviction races.
func (uc *SunoVoiceUsecase) releaseSlots(ctx context.Context, acc *SunoAccount, client SunoVoiceClient, call func(func(SunoUpstreamRequest) error) error, list *SunoPersonaList) {
	if list == nil || list.MaxVoicePersonas <= 0 {
		return
	}
	if !uc.Rebuildable(ctx) {
		return
	}
	t := uc.currentTuning(ctx)
	// Fuller than the threshold, or full whatever the threshold says.
	over := func() bool {
		return list.VoicePersonaCount*100 > list.MaxVoicePersonas*t.VoiceSlotReleaseThreshold ||
			list.VoicePersonaCount >= list.MaxVoicePersonas
	}
	if !over() {
		return
	}
	candidates, err := uc.voices.EvictionCandidatesOnAccount(ctx, acc.ID, uc.now().Add(-t.VoiceIdleAfter), voiceEvictBatch)
	if err != nil {
		log.Warn("suno voice eviction candidates could not be read", "account_id", acc.ID, "err", err)
		return
	}
	for _, inst := range candidates {
		if !over() {
			return
		}
		evicted, stop := uc.evictInstance(ctx, client, call, inst)
		if evicted {
			list.VoicePersonaCount--
		}
		if stop {
			// The account or its route is in trouble: the next copies would
			// only time out the same way, holding up this rebuild.
			return
		}
	}
}

// evictInstance moves a copy's persona to Suno's trash. The copy is taken
// out of service first, as evicting, so no generation picks a persona that
// is going and no rebuild restores one whose trash call may still land; if
// Suno definitely did not take it, the copy is put back.
//
// evicted says the persona went to the trash. stop says the account should
// not be asked to evict anything more this round: every failure but one
// about this persona alone (gone, or a 400) is the account's or its route's.
func (uc *SunoVoiceUsecase) evictInstance(ctx context.Context, client SunoVoiceClient, call func(func(SunoUpstreamRequest) error) error, inst *SunoVoiceInstance) (evicted, stop bool) {
	// The trash call is bounded from before the mark, so a copy left
	// evicting for voiceEvictingStaleAfter has no call still on its way.
	deadline := time.Now().Add(voiceTrashCallTimeout)
	taken, err := uc.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstanceEvicting, uc.now())
	if err != nil {
		return false, true
	}
	if !taken {
		return false, false
	}
	tctx, tcancel := context.WithDeadline(ctx, deadline)
	terr := call(func(in SunoUpstreamRequest) error {
		_, err := client.TrashVoicePersona(tctx, in, inst.NativePersonaID, false)
		return err
	})
	tcancel()
	// Whatever happens to ctx, the outcome must be recorded.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	switch {
	case terr == nil:
		// False when a rebuild took over a copy left evicting too long: it
		// restores the persona after this call, so both agree.
		if _, err := uc.voices.RetagVoiceInstance(sctx, inst.ID, VoiceInstanceEvicting, VoiceInstanceEvicted, uc.now()); err != nil {
			log.Warn("suno voice eviction could not be recorded", "instance_id", inst.ID, "err", err)
		}
		return true, false
	case isPersonaNotFound(terr):
		// Already gone: it held no slot, and there is nothing to restore.
		_, _ = uc.voices.RetagVoiceInstance(sctx, inst.ID, VoiceInstanceEvicting, VoiceInstancePersonaMissing, uc.now())
		return false, false
	case isDefiniteTrashNotApplied(terr):
		// Suno definitely refused before moving the persona (or the call never
		// left the gateway): safe to put the copy back in service.
		if _, rerr := uc.voices.RestoreVoiceInstance(sctx, inst.ID, VoiceInstanceEvicting, uc.now()); rerr != nil {
			log.Warn("suno voice eviction could not be undone", "instance_id", inst.ID, "err", rerr)
		}
		log.Warn("suno voice persona could not be moved to the trash", "instance_id", inst.ID, "err", terr)
		return false, SunoUpstreamStatus(terr) != http.StatusBadRequest
	default:
		// Ambiguous outcome (timeout, cancel, network error, 5xx): Suno may
		// have trashed the persona, or still may, as the request can land
		// after we stopped waiting. The copy stays evicting: no generation
		// picks it, and no rebuild restores it before voiceEvictingStaleAfter,
		// when claimStaleEviction takes it over (undo=true is idempotent,
		// live-verified 2026-12-03, so the restore converges either way).
		log.Warn("suno voice persona trash outcome uncertain; left evicting", "instance_id", inst.ID, "err", terr)
		return false, true
	}
}

// isPersonaNotFound reports whether Suno answered that the persona does not
// exist. Studio returns 404 on get-persona/generate, and 500 with
// "Internal Server Error Persona not found" on trash-persona (2026-12-03).
func isPersonaNotFound(err error) bool {
	if err == nil {
		return false
	}
	if SunoUpstreamStatus(err) == http.StatusNotFound {
		return true
	}
	return isPersonaNotFoundMessage(err.Error())
}

// isDefiniteTrashNotApplied reports failures where Suno definitely did not
// move the persona to the trash (local token/proxy errors or pre-flight 4xx).
func isDefiniteTrashNotApplied(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrSunoTokenRevoked) ||
		errors.Is(err, ErrSunoTokenRefreshFailed) ||
		errors.Is(err, ErrSunoInvalidCredentials) ||
		errors.Is(err, ErrSunoCredentialUnsealFailed) ||
		errors.Is(err, ErrSunoProxyInvalid) ||
		errors.Is(err, ErrSunoRefreshLockTimeout) {
		return true
	}
	switch SunoUpstreamStatus(err) {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusPaymentRequired,
		http.StatusForbidden, http.StatusTooManyRequests:
		return true
	}
	return false
}

// claimStaleEviction lets a rebuild take over a copy left evicting for
// voiceEvictingStaleAfter, whose eviction can no longer reach Suno: it is
// then evicted, and restored as one. It returns the copy as it now stands,
// or ErrVoiceCopyEvicting while the eviction may still be under way.
func (uc *SunoVoiceUsecase) claimStaleEviction(ctx context.Context, known *SunoVoiceInstance) (*SunoVoiceInstance, error) {
	before := uc.now().Add(-voiceEvictingStaleAfter)
	if known.LastCheckedAt == nil || !known.LastCheckedAt.Before(before) {
		return nil, ErrVoiceCopyEvicting
	}
	claimed, err := uc.voices.ClaimStaleEviction(ctx, known.ID, before, uc.now())
	if err != nil {
		return nil, wrapVoiceGatewayError(err)
	}
	if !claimed {
		// The eviction ended meanwhile, one way or the other.
		return uc.voices.VoiceInstanceOnAccount(ctx, known.VoiceID, known.AccountID)
	}
	out := *known
	out.UnavailableReason = VoiceInstanceEvicted
	return &out, nil
}

// untrashRefused reports whether Suno's refusal to bring a persona back
// from the trash means it is no longer there to bring back: Persona not found
// (which Studio answers as HTTP 500 on trash-persona, live-verified
// 2026-12-03), or any 4xx except account/moment errors.
func untrashRefused(err error) bool {
	if isPersonaNotFound(err) {
		return true
	}
	switch status := SunoUpstreamStatus(err); status {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	default:
		return status >= 400 && status < 500
	}
}

// restoreEvicted brings an evicted persona back from Suno's trash and puts
// its copy back in service. Nil without an error when Suno no longer has
// the persona: the caller enrols the voice again.
func (uc *SunoVoiceUsecase) restoreEvicted(ctx context.Context, acc *SunoAccount, client SunoVoiceClient, call func(func(SunoUpstreamRequest) error) error, known *SunoVoiceInstance) (*SunoVoiceInstance, error) {
	var persona *SunoPersona
	err := call(func(in SunoUpstreamRequest) error {
		var terr error
		persona, terr = client.TrashVoicePersona(ctx, in, known.NativePersonaID, true)
		return terr
	})
	if untrashRefused(err) || (err == nil && persona != nil && persona.IsTrashed) {
		_, _ = uc.voices.RetagVoiceInstance(context.WithoutCancel(ctx), known.ID, VoiceInstanceEvicted, VoiceInstancePersonaMissing, uc.now())
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Suno has the persona back: record it whatever happens to ctx.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	inst, rerr := uc.voices.RestoreVoiceInstance(pctx, known.ID, VoiceInstanceEvicted, uc.now())
	if rerr != nil {
		return nil, wrapVoiceGatewayError(rerr)
	}
	if inst != nil {
		_ = uc.voices.TouchVoiceUsed(pctx, known.VoiceID, uc.now(), voiceTouchInterval)
		return inst, nil
	}
	inst, perr := uc.voices.PublishVoiceInstance(pctx, known.VoiceID, acc.ID, known.NativePersonaID, known.SourceRecordingID, uc.now())
	if perr == nil && inst != nil {
		_ = uc.voices.TouchVoiceUsed(pctx, known.VoiceID, uc.now(), voiceTouchInterval)
	}
	return inst, wrapVoiceGatewayError(perr)
}

// SweepDormantVoices is the suno:voice_dormant_sweep task, run when
// SunoTuning.VoiceDormantSweepInterval is set: it evicts a batch of the
// copies of voices unused for SunoTuning.VoiceDormantAfter, on accounts
// that can be called now. It returns how many it evicted.
func (uc *SunoVoiceUsecase) SweepDormantVoices(ctx context.Context) (int, error) {
	t := uc.currentTuning(ctx)
	if t.VoiceDormantSweepInterval <= 0 || !uc.Rebuildable(ctx) {
		return 0, nil
	}
	instances, err := uc.voices.DormantVoiceInstances(ctx, uc.now().Add(-t.VoiceDormantAfter), uc.now(), voiceEvictBatch)
	if err != nil {
		return 0, err
	}
	evicted := 0
	accounts := make(map[uuid.UUID]*SunoAccount)
	for _, inst := range instances {
		if ctx.Err() != nil {
			return evicted, ctx.Err()
		}
		acc, ok := accounts[inst.AccountID]
		if !ok {
			acc, _ = uc.accounts.Get(ctx, inst.AccountID)
			accounts[inst.AccountID] = acc
		}
		if acc == nil || uc.copyState(acc, uc.now()) != voiceCopyUsable {
			continue
		}
		client := uc.voiceClient(acc)
		if client == nil {
			continue
		}
		call := func(fn func(in SunoUpstreamRequest) error) error { return uc.voiceCall(ctx, acc, fn) }
		ok, stop := uc.evictInstance(ctx, client, call, inst)
		if ok {
			evicted++
		}
		if stop {
			// Leave the account's other copies for a later sweep.
			accounts[inst.AccountID] = nil
		}
	}
	return evicted, nil
}
