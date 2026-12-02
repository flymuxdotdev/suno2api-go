package biz

import (
	"context"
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

// voiceEvictBatch caps how many copies one pass moves to the trash.
const voiceEvictBatch = 20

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
func (uc *SunoVoiceUsecase) releaseSlots(ctx context.Context, acc *SunoAccount, client SunoVoiceClient, call func(func(SunoUpstreamRequest) error) error, list *SunoPersonaList) {
	if list == nil || list.MaxVoicePersonas <= 0 {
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
		if uc.evictInstance(ctx, client, call, inst) {
			list.VoicePersonaCount--
		}
	}
}

// evictInstance moves a copy's persona to Suno's trash. The copy is taken
// out of service first, so no generation picks a persona that is going; if
// Suno does not take it, the copy is put back.
func (uc *SunoVoiceUsecase) evictInstance(ctx context.Context, client SunoVoiceClient, call func(func(SunoUpstreamRequest) error) error, inst *SunoVoiceInstance) bool {
	taken, err := uc.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstanceEvicted, uc.now())
	if err != nil || !taken {
		return false
	}
	terr := call(func(in SunoUpstreamRequest) error {
		return client.TrashVoicePersona(ctx, in, inst.NativePersonaID, false)
	})
	switch {
	case terr == nil:
		return true
	case SunoUpstreamStatus(terr) == http.StatusNotFound:
		// Already gone: it held no slot, and there is nothing to restore.
		_ = uc.voices.ForgetEvictedVoiceInstance(context.WithoutCancel(ctx), inst.ID, uc.now())
		return false
	default:
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, rerr := uc.voices.RestoreEvictedVoiceInstance(rctx, inst.ID, uc.now()); rerr != nil {
			log.Warn("suno voice eviction could not be undone", "instance_id", inst.ID, "err", rerr)
		}
		log.Warn("suno voice persona could not be moved to the trash", "instance_id", inst.ID, "err", terr)
		return false
	}
}

// restoreEvicted brings an evicted persona back from Suno's trash and puts
// its copy back in service. Nil without an error when Suno no longer has
// the persona: the caller enrols the voice again.
func (uc *SunoVoiceUsecase) restoreEvicted(ctx context.Context, acc *SunoAccount, client SunoVoiceClient, call func(func(SunoUpstreamRequest) error) error, known *SunoVoiceInstance) (*SunoVoiceInstance, error) {
	err := call(func(in SunoUpstreamRequest) error {
		return client.TrashVoicePersona(ctx, in, known.NativePersonaID, true)
	})
	if SunoUpstreamStatus(err) == http.StatusNotFound {
		_ = uc.voices.ForgetEvictedVoiceInstance(context.WithoutCancel(ctx), known.ID, uc.now())
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Suno has the persona back: record it whatever happens to ctx.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	inst, rerr := uc.voices.RestoreEvictedVoiceInstance(pctx, known.ID, uc.now())
	if rerr != nil {
		return nil, wrapVoiceGatewayError(rerr)
	}
	if inst != nil {
		return inst, nil
	}
	inst, perr := uc.voices.PublishVoiceInstance(pctx, known.VoiceID, acc.ID, known.NativePersonaID, known.SourceRecordingID, uc.now())
	return inst, wrapVoiceGatewayError(perr)
}

// SweepDormantVoices is the suno:voice_dormant_sweep task, run when
// SunoTuning.VoiceDormantSweepInterval is set: it evicts a batch of the
// copies of voices unused for SunoTuning.VoiceDormantAfter, on accounts
// that can be called now. It returns how many it evicted.
func (uc *SunoVoiceUsecase) SweepDormantVoices(ctx context.Context) (int, error) {
	t := uc.currentTuning(ctx)
	if t.VoiceDormantSweepInterval <= 0 {
		return 0, nil
	}
	instances, err := uc.voices.DormantVoiceInstances(ctx, uc.now().Add(-t.VoiceDormantAfter), voiceEvictBatch)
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
		if uc.evictInstance(ctx, client, call, inst) {
			evicted++
		}
	}
	return evicted, nil
}
