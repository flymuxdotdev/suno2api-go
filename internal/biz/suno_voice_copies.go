package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// --- Generation: a voice's copies ---
//
// A voice keeps a ready instance (a copy) on several accounts of each key
// group that uses it, SunoTuning.VoiceInstancesPerGroup of them, so that a
// generation fails over between them. Whether a copy can be used is read
// from its account each time and never written: one whose account cools
// down, runs out of credits or is disabled comes back with its account.
//
// Nothing here asks Suno for anything: copies are counted from Postgres, and
// only the rebuilds queued for a group short of copies reach Suno.

// Why a generation with a voice waits (VoiceResolution.Reason).
const (
	// voiceReasonCoolingDown: the group's copies are all cooling down.
	voiceReasonCoolingDown = "account_cooling_down"
	// voiceReasonModelUnsupported: no copy in the group is on an account
	// serving the model asked for; one is being made on such an account.
	voiceReasonModelUnsupported = "model_unsupported"
	// voiceReasonModelNotSupported: no account in the entire group supports the
	// requested model at all; rebuilding cannot help, fail fast with 400.
	voiceReasonModelNotSupported = "model_not_supported"
	// voiceReasonNoCopy: the group has no copy that counts; one is being
	// restored or rebuilt.
	voiceReasonNoCopy = "no_copy"
	// voiceReasonNotRebuildable: no copy can be used and the cloning
	// provider is not configured to make one.
	voiceReasonNotRebuildable = "cloning_unavailable"
	// voiceReasonSettingsError: voice rebuilding settings could not be read
	// right now; treated as transient rather than permanently unrebuildable.
	voiceReasonSettingsError = "voice_settings_unavailable"
)

const voiceNotRebuildableClientMsg = "No usable voice copy in this group. Restore the owning account or enable voice rebuilding."

// voiceTouchInterval is how often at most a voice's use is written.
const voiceTouchInterval = time.Hour

// VoiceCandidate is a copy a generation may sing with: the account and its
// persona.
type VoiceCandidate struct {
	Account  *SunoAccount
	Instance *SunoVoiceInstance
}

// VoiceResolution is the outcome of resolving a voice_id for a generation:
// the copies to try in order, or why the generation has to wait for one.
type VoiceResolution struct {
	Candidates []VoiceCandidate
	Waiting    bool
	Reason     string
}

// voiceCopyState is what a copy's account allows now.
type voiceCopyState int

const (
	// voiceCopyGone: the account cannot be used for a while (disabled,
	// in error, out of credits): the copy does not count.
	voiceCopyGone voiceCopyState = iota
	// voiceCopyCooling: a fault cooldown that passes soon: the copy counts
	// but cannot sing now.
	voiceCopyCooling
	// voiceCopyUsable: the account can sing now.
	voiceCopyUsable
)

// voiceCopy is a ready instance and its account (nil when deleted).
type voiceCopy struct {
	inst *SunoVoiceInstance
	acc  *SunoAccount
}

func (uc *SunoVoiceUsecase) copyState(acc *SunoAccount, now time.Time) voiceCopyState {
	if acc == nil || acc.Status != SunoAccountStatusActive {
		return voiceCopyGone
	}
	if acc.CooldownUntil != nil && acc.CooldownUntil.After(now) {
		if acc.CooldownReason == cooldownOutOfCredits || acc.CooldownReason == cooldownPastDue {
			return voiceCopyGone
		}
		return voiceCopyCooling
	}
	return voiceCopyUsable
}

// accountInGroup reports whether a key of the group may use the account; a
// key without a group may use any.
func accountInGroup(acc *SunoAccount, groupID *uuid.UUID) bool {
	return groupID == nil || (acc != nil && acc.GroupID != nil && *acc.GroupID == *groupID)
}

// voiceCopies returns the voice's ready instances with their accounts. An
// instance whose account was deleted is taken out of service.
func (uc *SunoVoiceUsecase) voiceCopies(ctx context.Context, voiceID uuid.UUID) ([]voiceCopy, error) {
	instances, err := uc.voices.ReadyVoiceInstances(ctx, voiceID)
	if err != nil || len(instances) == 0 {
		return nil, err
	}
	all, err := uc.accounts.List(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]*SunoAccount, len(all))
	for _, a := range all {
		byID[a.ID] = a
	}
	out := make([]voiceCopy, 0, len(instances))
	for _, inst := range instances {
		acc := byID[inst.AccountID]
		if acc == nil {
			_, _ = uc.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstanceAccountDeleted, uc.now())
			continue
		}
		out = append(out, voiceCopy{inst: inst, acc: acc})
	}
	return out, nil
}

// voiceGroupCopies is what a group has of a voice.
type voiceGroupCopies struct {
	counted   int // copies that count (usable or cooling)
	usable    []voiceCopy
	cooling   []voiceCopy
	modelMiss bool // a counted copy is on an account not serving the model
}

func (uc *SunoVoiceUsecase) groupCopies(ctx context.Context, copies []voiceCopy, groupID *uuid.UUID, modelHint ...string) voiceGroupCopies {
	now := uc.now()
	var g voiceGroupCopies
	for _, c := range copies {
		if !accountInGroup(c.acc, groupID) {
			continue
		}
		if !accountMatchesPlanAndGroup(c.acc, true) {
			continue
		}
		st := uc.copyState(c.acc, now)
		if st == voiceCopyGone {
			continue
		}
		g.counted++
		if !uc.accountServesModel(ctx, c.acc, modelHint...) {
			g.modelMiss = true
			continue
		}
		if st == voiceCopyCooling {
			g.cooling = append(g.cooling, c)
			continue
		}
		g.usable = append(g.usable, c)
	}
	return g
}

// voiceActive reports whether the voice was used recently enough for its
// copies to be kept up.
func (uc *SunoVoiceUsecase) voiceActive(ctx context.Context, voice *SunoVoice) bool {
	return uc.now().Sub(voice.lastActivity()) < uc.currentTuning(ctx).VoiceIdleAfter
}

// copiesWanted is how many copies each group keeps of an active voice.
func (uc *SunoVoiceUsecase) copiesWanted(ctx context.Context) int {
	n := uc.currentTuning(ctx).VoiceInstancesPerGroup
	if n < 1 {
		n = 1
	}
	return n
}

// ResolveVoice finds the copies a generation with voice_id may sing with,
// in the group's dispatch order. With none it says why the generation
// waits, and queues what gives the group a copy. It only fails for a voice
// that does not exist or can never be rebuilt.
func (uc *SunoVoiceUsecase) ResolveVoice(ctx context.Context, groupID *uuid.UUID, voiceID string, modelHint ...string) (*VoiceResolution, error) {
	id, err := uuid.Parse(strings.TrimSpace(voiceID))
	if err != nil {
		return nil, ErrSunoVoiceNotFound
	}
	voice, err := uc.voices.GetVoice(ctx, id)
	if err != nil {
		return nil, err
	}
	if voice.State == VoiceStateError {
		return nil, &VoiceFailedError{Message: voice.ErrorMessage}
	}
	// Mark the voice active as soon as a generation resolves it (including when
	// waiting for a restore/rebuild) so concurrent slot eviction cannot trash a
	// copy while the generation is in flight.
	now := uc.now()
	if err := uc.voices.TouchVoiceUsed(ctx, voice.ID, now, voiceTouchInterval); err != nil {
		log.Warn("suno voice use could not be recorded", "voice_id", voice.ID, "err", err)
	} else {
		voice.LastUsedAt = &now
	}
	copies, err := uc.voiceCopies(ctx, voice.ID)
	if err != nil {
		return nil, err
	}
	g := uc.groupCopies(ctx, copies, groupID, modelHint...)
	studio, model := voiceModelHint(modelHint)
	wanted := uc.copiesWanted(ctx)

	if len(g.usable) > 0 {
		if g.counted < wanted && uc.voiceActive(ctx, voice) {
			uc.enqueueBind(ctx, voice, groupID, VoiceBindFill, "", "", 0)
		}
		accounts := make([]*SunoAccount, 0, len(g.usable))
		byAccount := make(map[uuid.UUID]*SunoVoiceInstance, len(g.usable))
		for _, c := range g.usable {
			accounts = append(accounts, c.acc)
			byAccount[c.acc.ID] = c.inst
		}
		ordered := orderAccountsByGroup(ctx, uc.groups, groupID, accounts)
		res := &VoiceResolution{Candidates: make([]VoiceCandidate, 0, len(ordered))}
		for _, acc := range ordered {
			res.Candidates = append(res.Candidates, VoiceCandidate{Account: acc, Instance: byAccount[acc.ID]})
		}
		return res, nil
	}

	if (studio != "" || model != "") && uc.accounts != nil {
		if all, aerr := uc.accounts.List(ctx); aerr == nil && !anyAccountAllowsModel(all, groupID, SunoGatewayRoute{Model: model, RequiredModel: studio}) {
			return &VoiceResolution{Waiting: false, Reason: voiceReasonModelNotSupported}, nil
		}
	}

	rebuildable, settingsErr := uc.rebuildableState(ctx)
	if !rebuildable {
		reason := voiceReasonNotRebuildable
		if len(g.cooling) > 0 {
			reason = voiceReasonCoolingDown
		} else if settingsErr != nil {
			reason = voiceReasonSettingsError
		}
		return &VoiceResolution{Waiting: true, Reason: reason}, nil
	}
	switch {
	case len(g.cooling) > 0:
		// Each copy will be back once its cooldown passes. A copy is only
		// added when none is back before a submission stops waiting.
		t := uc.currentTuning(ctx)
		earliest := *g.cooling[0].acc.CooldownUntil
		for _, c := range g.cooling[1:] {
			if c.acc.CooldownUntil.Before(earliest) {
				earliest = *c.acc.CooldownUntil
			}
		}
		if earliest.Sub(uc.now()) > t.SubmitTimeout && g.counted < 2*wanted {
			uc.enqueueBind(ctx, voice, groupID, VoiceBindExtra, studio, model, 0)
		}
		return &VoiceResolution{Waiting: true, Reason: voiceReasonCoolingDown}, nil
	case g.modelMiss:
		uc.enqueueBind(ctx, voice, groupID, VoiceBindNeed, studio, model, 0)
		return &VoiceResolution{Waiting: true, Reason: voiceReasonModelUnsupported}, nil
	default:
		uc.enqueueBind(ctx, voice, groupID, VoiceBindNeed, studio, model, 0)
		return &VoiceResolution{Waiting: true, Reason: voiceReasonNoCopy}, nil
	}
}

// enqueueBind queues a rebuild of the voice unless one is running. A
// rebuild that cannot be queued is logged: the next resolution queues it.
func (uc *SunoVoiceUsecase) enqueueBind(ctx context.Context, voice *SunoVoice, groupID *uuid.UUID, kind, studio, model string, step int) {
	if uc.queue == nil || !uc.Rebuildable(ctx) {
		return
	}
	if voice.BindLeaseUntil != nil && voice.BindLeaseUntil.After(uc.now()) {
		return
	}
	// Deduplicate burst requests over a short window, so an archived or
	// completed task ID cannot black out the whole rebuild cycle.
	deadline := uc.now().Truncate(voiceBindDedupeWindow).Add(voiceBindCycle)
	p := SunoVoiceBindPayload{
		VoiceID:       voice.ID,
		GroupID:       groupID,
		Kind:          kind,
		Step:          step,
		DeadlineAt:    deadline,
		RequiredModel: studio,
		Model:         model,
	}
	if err := uc.queue.EnqueueVoiceBind(ctx, p, 0); err != nil {
		log.Warn("suno voice rebuild could not be queued", "voice_id", voice.ID, "kind", kind, "err", err)
	}
}

// topUp queues the next fill of an active voice's copies in the group when
// it has fewer than it keeps.
func (uc *SunoVoiceUsecase) topUp(ctx context.Context, voice *SunoVoice, groupID *uuid.UUID, step int) {
	if !uc.voiceActive(ctx, voice) {
		return
	}
	copies, err := uc.voiceCopies(ctx, voice.ID)
	if err != nil {
		return
	}
	if uc.groupCopies(ctx, copies, groupID).counted < uc.copiesWanted(ctx) {
		uc.enqueueBind(ctx, voice, groupID, VoiceBindFill, "", "", step)
	}
}

// firstReadyInstance returns one ready instance of the voice, or nil.
func (uc *SunoVoiceUsecase) firstReadyInstance(ctx context.Context, voiceID uuid.UUID) (*SunoVoiceInstance, error) {
	instances, err := uc.voices.ReadyVoiceInstances(ctx, voiceID)
	if err != nil || len(instances) == 0 {
		return nil, err
	}
	return instances[0], nil
}

// TouchVoice records that a generation used the voice.
func (uc *SunoVoiceUsecase) TouchVoice(ctx context.Context, voiceID string) {
	id, err := uuid.Parse(strings.TrimSpace(voiceID))
	if err != nil {
		return
	}
	if err := uc.voices.TouchVoiceUsed(ctx, id, uc.now(), voiceTouchInterval); err != nil {
		log.Warn("suno voice use could not be recorded", "voice_id", id, "err", err)
	}
}

// MarkCopyPersonaMissing takes a voice copy on accountID out of service once
// Suno reports that its persona no longer exists.
func (uc *SunoVoiceUsecase) MarkCopyPersonaMissing(ctx context.Context, voiceID string, accountID uuid.UUID, nativePersonaID string) {
	vid, err := uuid.Parse(strings.TrimSpace(voiceID))
	if err != nil || accountID == uuid.Nil {
		return
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	inst, err := uc.voices.VoiceInstanceOnAccount(sctx, vid, accountID)
	if err != nil || inst == nil || inst.Status != VoiceInstanceReady {
		return
	}
	if nativePersonaID != "" && inst.NativePersonaID != nativePersonaID {
		return
	}
	if _, err := uc.voices.MarkVoiceInstanceUnavailable(sctx, inst.ID, VoiceInstancePersonaMissing, uc.now()); err != nil {
		log.Warn("suno voice copy could not be marked persona_missing", "voice_id", vid, "account_id", accountID, "instance_id", inst.ID, "err", err)
	}
}

// VerifyPersonaPresent checks (0 credits) whether acc still holds an active
// persona with nativePersonaID. definite is false on transient transport,
// auth, or upstream errors so callers do not jump to conclusions.
func (uc *SunoVoiceUsecase) VerifyPersonaPresent(ctx context.Context, acc *SunoAccount, nativePersonaID string) (present bool, definite bool) {
	if acc == nil || strings.TrimSpace(nativePersonaID) == "" {
		return false, false
	}
	client := uc.voiceClient(acc)
	if client == nil {
		return false, false
	}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var persona *SunoPersona
	err := uc.voiceCall(pctx, acc, func(in SunoUpstreamRequest) error {
		var cerr error
		persona, cerr = client.GetVoicePersona(pctx, in, nativePersonaID)
		return cerr
	})
	switch {
	case err == nil && persona != nil && !persona.IsTrashed:
		return true, true
	case err == nil || isPersonaNotFound(err):
		return false, true
	default:
		return false, false
	}
}

// voiceWaitMessage says what a generation waiting for the voice waits for.
func voiceWaitMessage(reason, model string) string {
	switch reason {
	case voiceReasonCoolingDown:
		return "the voice's accounts are cooling down"
	case voiceReasonModelUnsupported:
		return "the voice is being moved to an account that supports model " + model
	case voiceReasonNotRebuildable:
		return voiceNotRebuildableClientMsg
	case voiceReasonSettingsError:
		return "voice rebuilding settings could not be read; retrying"
	default:
		return "the voice is being restored on an account of the key's group"
	}
}

// SubmitCandidates resolves a voice for a queued generation: the accounts
// holding a copy, in order, and through req the persona each sings with.
// With none it reports why the submission waits, in the shape the submit
// task's candidate resolution uses; only a voice that does not exist or can
// never be rebuilt fails for good.
func (uc *SunoVoiceUsecase) SubmitCandidates(ctx context.Context, groupID *uuid.UUID, voiceID string, req *SunoGatewayRequest) (candidates []*SunoAccount, errType, errMsg string, retryable bool) {
	requiredModel, requestedModel := voiceRequestModel(req)
	resolution, err := uc.ResolveVoice(ctx, groupID, voiceID, requiredModel, requestedModel)
	switch {
	case err != nil:
		var failed *VoiceFailedError
		switch {
		case errors.As(err, &failed):
			return nil, UsageErrGenerationFailed, failed.Error(), false
		case errors.Is(err, ErrSunoVoiceNotFound):
			return nil, UsageErrBadRequest, "voice_id does not name a voice on this gateway", false
		default:
			return nil, UsageErrUpstreamError, trimErr(err.Error()), true
		}
	case len(resolution.Candidates) == 0:
		if resolution.Reason == voiceReasonModelNotSupported {
			modelName := firstNonEmpty(requestedModel, requiredModel)
			return nil, UsageErrBadRequest, fmt.Sprintf("Model %q is not supported by any available account", modelName), false
		}
		retryable := resolution.Reason != voiceReasonNotRebuildable
		return nil, UsageErrNoAccount, voiceWaitMessage(resolution.Reason, firstNonEmpty(requestedModel, requiredModel)), retryable
	}
	req.VoicePersonas = resolution.Personas()
	out := make([]*SunoAccount, len(resolution.Candidates))
	for i, c := range resolution.Candidates {
		out[i] = c.Account
	}
	return out, "", "", false
}

// Personas maps each candidate account to the persona it sings with.
func (r *VoiceResolution) Personas() map[uuid.UUID]string {
	out := make(map[uuid.UUID]string, len(r.Candidates))
	for _, c := range r.Candidates {
		out[c.Account.ID] = c.Instance.NativePersonaID
	}
	return out
}

// voiceRequestModel reads the model a generation asks for: the route's, or
// the body's for a route that names none.
func voiceRequestModel(req *SunoGatewayRequest) (requiredModel, requestedModel string) {
	if req == nil {
		return "", ""
	}
	if req.Route != nil {
		requiredModel = req.Route.RequiredModel
		requestedModel = req.Route.Model
	}
	if requiredModel == "" && len(req.Body) > 0 {
		var body struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(req.Body, &body) == nil && strings.TrimSpace(body.Model) != "" {
			requestedModel = strings.TrimSpace(body.Model)
			requiredModel = StudioModelFor(requestedModel)
		}
	}
	return requiredModel, requestedModel
}

// accountUsable reports whether a voice can be built on the account for the
// key group (and the model named by modelHint, Studio MV then /v0/ alias)
// now.
func (uc *SunoVoiceUsecase) accountUsable(ctx context.Context, acc *SunoAccount, groupID *uuid.UUID, modelHint ...string) (bool, string) {
	if acc == nil || acc.Status != SunoAccountStatusActive {
		return false, "account_unavailable"
	}
	if !accountInGroup(acc, groupID) {
		return false, "group_mismatch"
	}
	if !accountMatchesPlanAndGroup(acc, true) {
		return false, "account_unavailable"
	}
	switch uc.copyState(acc, uc.now()) {
	case voiceCopyGone:
		return false, "account_exhausted"
	case voiceCopyCooling:
		return false, voiceReasonCoolingDown
	}
	if !uc.accountServesModel(ctx, acc, modelHint...) {
		return false, voiceReasonModelUnsupported
	}
	return true, "active"
}

// accountServesModel reports whether acc serves the model named by modelHint
// (Studio MV, then the /v0/ alias); no hint is served by every account. A
// model Suno lately refused on the account (a lapsed plan whose configured
// models still list it) is as unserved as an unlisted one.
func (uc *SunoVoiceUsecase) accountServesModel(ctx context.Context, acc *SunoAccount, modelHint ...string) bool {
	reqStudio, reqModel := voiceModelHint(modelHint)
	if reqStudio == "" && reqModel == "" {
		return true
	}
	actualMV, allowed := ResolveAccountModel(acc, reqModel, reqStudio)
	return allowed && !modelBlockedAtRuntime(ctx, uc.state, acc.ID, actualMV)
}

// voiceModelHint splits a model hint into the Studio MV and the /v0/ alias.
func voiceModelHint(modelHint []string) (studio, model string) {
	if len(modelHint) > 0 {
		studio = strings.TrimSpace(modelHint[0])
	}
	if len(modelHint) > 1 {
		model = strings.TrimSpace(modelHint[1])
	}
	return studio, model
}

// --- An account that can no longer be used ---

// CheckAccountVoices is the suno:voice_account_check task. It looks at the
// copies on an account that was deleted, went out of service, left a group
// or had its session replaced, and tops the active voices up elsewhere.
// Only a replaced session makes it ask Suno anything: whether the account
// still has each persona.
func (uc *SunoVoiceUsecase) CheckAccountVoices(ctx context.Context, p SunoVoiceAccountCheckPayload) error {
	instances, err := uc.voices.ReadyVoiceInstancesOnAccount(ctx, p.AccountID)
	if err != nil {
		return err
	}
	if len(instances) == 0 {
		return nil
	}
	switch p.Kind {
	case VoiceAccountDeleted:
		for _, inst := range instances {
			if _, err := uc.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstanceAccountDeleted, uc.now()); err != nil {
				return err
			}
		}
	case VoiceAccountReimported:
		if err := uc.checkPersonas(ctx, p.AccountID, instances); err != nil {
			return err
		}
	}
	seen := make(map[uuid.UUID]bool, len(instances))
	for _, inst := range instances {
		if seen[inst.VoiceID] {
			continue
		}
		seen[inst.VoiceID] = true
		voice, err := uc.voices.GetVoice(ctx, inst.VoiceID)
		if errors.Is(err, ErrSunoVoiceNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if voice.State == VoiceStateError {
			continue
		}
		for _, g := range p.Groups {
			uc.topUp(ctx, voice, g, 0)
		}
	}
	return nil
}

// checkPersonas takes out of service the copies whose persona the account
// no longer has (it may now be another Suno user's session).
func (uc *SunoVoiceUsecase) checkPersonas(ctx context.Context, accountID uuid.UUID, instances []*SunoVoiceInstance) error {
	acc, err := uc.accounts.Get(ctx, accountID)
	if errors.Is(err, ErrSunoAccountNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	client := uc.voiceClient(acc)
	if client == nil {
		return nil
	}
	for _, inst := range instances {
		var persona *SunoPersona
		perr := uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
			var cerr error
			persona, cerr = client.GetVoicePersona(ctx, in, inst.NativePersonaID)
			return cerr
		})
		switch {
		case perr == nil && persona != nil && !persona.IsTrashed:
			continue
		case perr == nil || SunoUpstreamStatus(perr) == http.StatusNotFound:
			if _, err := uc.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstancePersonaMissing, uc.now()); err != nil {
				return err
			}
		default:
			// The account cannot answer now; the copy is left alone, and a
			// generation that meets a missing persona fails over.
			return nil
		}
	}
	return nil
}
