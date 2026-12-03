package biz

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// --- helpers ---

// keepCopies makes every group keep n copies of an active voice.
func (f *voiceFixture) keepCopies(n int) {
	t := DefaultSunoTuning()
	t.VoiceInstancesPerGroup = n
	f.voiceUC.UseTuning(t)
	f.uc.UseTuning(t)
}

// runBinds runs the rebuilds queued until none is left, and returns how
// many it ran.
func (f *voiceFixture) runBinds(t *testing.T) int {
	t.Helper()
	ran := 0
	for round := 0; round < 10; round++ {
		binds := f.queue.popBinds()
		if len(binds) == 0 {
			return ran
		}
		for _, b := range binds {
			ran++
			if err := f.voiceUC.Rebuild(context.Background(), b); err != nil {
				t.Fatalf("Rebuild(%+v): %v", b, err)
			}
		}
	}
	t.Fatal("rebuilds keep queueing more")
	return ran
}

// inGroup moves the account into the group.
func (f *voiceFixture) inGroup(t *testing.T, acc *SunoAccount, group uuid.UUID) {
	t.Helper()
	if _, err := f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{Name: acc.Name, Priority: acc.Priority, Weight: acc.Weight, GroupID: &group}); err != nil {
		t.Fatal(err)
	}
}

// otherVoice stores a voice of its own with a copy on the account.
func (f *voiceFixture) otherVoice(t *testing.T, key *SunoAPIKey, acc *SunoAccount, persona string) *SunoVoice {
	t.Helper()
	voice := &SunoVoice{ID: uuid.New(), APIKeyID: key.ID, SourceRecordingID: "rec-" + persona, Name: persona, Language: "en"}
	if err := f.voices.EnrolVoice(context.Background(), voice, &SunoVoiceInstance{AccountID: acc.ID, NativePersonaID: persona, Generation: 1}, ""); err != nil {
		t.Fatal(err)
	}
	return voice
}

func candidateAccounts(r *VoiceResolution) []uuid.UUID {
	out := make([]uuid.UUID, len(r.Candidates))
	for i, c := range r.Candidates {
		out[i] = c.Account.ID
	}
	return out
}

// --- copies ---

// A voice in use is copied to as many accounts of the group as the tuning
// asks, one rebuild at a time, and then left alone.
func TestVoiceCopiesFillToTheConfiguredCount(t *testing.T) {
	f := newVoiceFixture(t)
	f.keepCopies(2)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	f.addAccount(t, "acc3", 3, "tok3")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")

	resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if err != nil || len(resolution.Candidates) != 1 || resolution.Candidates[0].Account.ID != a1.ID {
		t.Fatalf("resolution = %+v, %v; want the one copy at once", resolution, err)
	}
	if binds := f.queue.binds; len(binds) != 1 || binds[0].Kind != VoiceBindFill {
		t.Fatalf("queued = %+v; want a fill, without holding the generation", binds)
	}
	if ran := f.runBinds(t); ran != 1 {
		t.Fatalf("rebuilds run = %d; want one copy made", ran)
	}
	if ready := f.voices.readyAccounts(voice.ID); len(ready) != 2 {
		t.Fatalf("copies on %v; want 2", ready)
	}

	resolution, err = f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if err != nil || len(resolution.Candidates) != 2 {
		t.Fatalf("resolution = %+v, %v; want both copies", resolution, err)
	}
	if len(f.queue.binds) != 0 {
		t.Fatalf("queued = %+v; a full group needs nothing", f.queue.binds)
	}
}

// A fill keeps going, one copy a task, until the group has them all.
func TestVoiceFillChainsUntilTheGroupIsFull(t *testing.T) {
	f := newVoiceFixture(t)
	f.keepCopies(3)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	f.addAccount(t, "acc3", 3, "tok3")
	f.addAccount(t, "acc4", 4, "tok4")
	voice := f.seedVoice(t, key, a1, "en")

	if _, err := f.voiceUC.ResolveVoice(context.Background(), nil, voice.ID.String()); err != nil {
		t.Fatal(err)
	}
	if ran := f.runBinds(t); ran != 2 {
		t.Fatalf("rebuilds run = %d; want two, one copy each", ran)
	}
	if ready := f.voices.readyAccounts(voice.ID); len(ready) != 3 {
		t.Fatalf("copies on %v; want 3", ready)
	}
}

// A generation with a voice fails over between its copies, each account
// singing with its own persona.
func TestVoiceGenerationFailsOverBetweenCopies(t *testing.T) {
	f := newVoiceFixture(t)
	f.keepCopies(2)
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	if _, err := f.voices.PublishVoiceInstance(ctx, voice.ID, a2.ID, "persona-two", "rec-two", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.driver.generateFor = map[string]*SunoUpstreamResponse{
		"tok1": {StatusCode: http.StatusTooManyRequests, ContentType: "application/json", Body: []byte(`{"error":"slow down","code":"rate_limited"}`)},
	}

	resp := f.call(t, rawKey, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if resp.StatusCode != http.StatusOK || len(f.clipQueue.submits) != 1 {
		t.Fatalf("generation: %d %s", resp.StatusCode, resp.Body)
	}
	if err := f.uc.SubmitClip(ctx, f.clipQueue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	var tried []string
	for _, fw := range f.driver.forwarded {
		tried = append(tried, fw.AccessToken+"/"+fw.PersonaID)
	}
	if !slices.Equal(tried, []string{"tok1/persona-seed", "tok2/persona-two"}) {
		t.Fatalf("tried %v; want the first copy, then the second with its own persona", tried)
	}
	task, err := f.tasks.Get(ctx, f.clipQueue.submits[0].TaskID)
	if err != nil || task.AccountID == nil || *task.AccountID != a2.ID {
		t.Fatalf("task = %+v, %v; want it submitted on the second account", task, err)
	}
}

// A short cooldown is waited out; one longer than a submission waits adds a
// copy elsewhere, up to twice the copies a group keeps.
func TestVoiceCooldownsAddACopyOnlyWhenLong(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	f.addAccount(t, "acc3", 3, "tok3")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")

	_ = f.accRepo.SetCooldown(ctx, a1.ID, time.Now().Add(2*time.Minute), cooldownRateLimited)
	resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if err != nil || !resolution.Waiting || resolution.Reason != voiceReasonCoolingDown || len(f.queue.binds) != 0 {
		t.Fatalf("short cooldown: %+v, %v, queued %+v; want a wait and nothing rebuilt", resolution, err, f.queue.binds)
	}

	_ = f.accRepo.SetCooldown(ctx, a1.ID, time.Now().Add(10*time.Minute), cooldownProxyInvalid)
	resolution, _ = f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if !resolution.Waiting || len(f.queue.binds) != 1 || f.queue.binds[0].Kind != VoiceBindExtra {
		t.Fatalf("long cooldown: %+v, queued %+v; want an extra copy", resolution, f.queue.binds)
	}
	f.runBinds(t)
	resolution, _ = f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if len(resolution.Candidates) != 1 || resolution.Candidates[0].Account.ID == a1.ID {
		t.Fatalf("resolution = %+v; want the extra copy", resolution)
	}

	// Both copies cooling long: the group already has twice what it keeps.
	_ = f.accRepo.SetCooldown(ctx, resolution.Candidates[0].Account.ID, time.Now().Add(10*time.Minute), cooldownProxyInvalid)
	if resolution.Candidates[0].Account.ID != a2.ID {
		t.Logf("extra copy on %s", resolution.Candidates[0].Account.Name)
	}
	resolution, _ = f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if !resolution.Waiting || len(f.queue.binds) != 0 {
		t.Fatalf("capped: %+v, queued %+v; want no third copy", resolution, f.queue.binds)
	}
}

// A copy whose account runs out of credits is not written off: it sings
// again once the account does.
func TestVoiceCopyComesBackWithItsAccount(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")

	_ = f.accRepo.SetCooldown(ctx, a1.ID, time.Now().Add(time.Hour), cooldownOutOfCredits)
	if resolution, _ := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String()); len(resolution.Candidates) != 0 {
		t.Fatalf("resolution = %+v; want none while out of credits", resolution)
	}
	_ = f.accRepo.ClearCooldown(ctx, a1.ID)
	resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if err != nil || len(resolution.Candidates) != 1 || resolution.Candidates[0].Account.ID != a1.ID {
		t.Fatalf("resolution = %+v, %v; want the copy back", resolution, err)
	}
	if inst := f.voices.instance(voice.ID, a1.ID); inst.Status != VoiceInstanceReady || inst.Generation != 1 {
		t.Fatalf("instance = %+v; want the same copy", inst)
	}
}

// Keys of two groups each get copies in their group, and neither takes
// the other's away.
func TestVoiceGroupsKeepTheirOwnCopies(t *testing.T) {
	f := newVoiceFixture(t)
	g1, g2 := uuid.New(), uuid.New()
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	f.inGroup(t, a1, g1)
	f.inGroup(t, a2, g2)
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")

	resolution, _ := f.voiceUC.ResolveVoice(ctx, &g2, voice.ID.String())
	if !resolution.Waiting || resolution.Reason != voiceReasonNoCopy {
		t.Fatalf("second group: %+v; want a wait for its own copy", resolution)
	}
	f.runBinds(t)
	for _, tc := range []struct {
		group *uuid.UUID
		want  uuid.UUID
	}{{&g1, a1.ID}, {&g2, a2.ID}, {&g1, a1.ID}} {
		resolution, err := f.voiceUC.ResolveVoice(ctx, tc.group, voice.ID.String())
		if err != nil || !slices.Equal(candidateAccounts(resolution), []uuid.UUID{tc.want}) {
			t.Fatalf("group %s: %+v, %v; want its own copy", tc.group, resolution, err)
		}
	}
	if len(f.queue.binds) != 0 {
		t.Fatalf("queued = %+v; both groups have their copy", f.queue.binds)
	}
}

// Asking for models served by different accounts makes a copy for each,
// once: the voice does not move back and forth.
func TestVoiceModelsDoNotMoveTheVoiceBackAndForth(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	mini := f.addAccount(t, "acc-mini", 1, "tok1")
	full := f.addAccount(t, "acc-v6", 2, "tok2")
	f.serveOnly(t, mini, StudioModelV6Mini)
	f.serveOnly(t, full, StudioModelV6)
	ctx := context.Background()
	voice := f.seedVoice(t, key, mini, "en")

	if resolution, _ := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), StudioModelV6, "v6"); resolution.Reason != voiceReasonModelUnsupported {
		t.Fatalf("v6: %+v; want a wait for a v6 copy", resolution)
	}
	f.runBinds(t)
	clones := f.cloner.callCount()
	for i := 0; i < 3; i++ {
		for _, tc := range []struct {
			studio, model string
			want          uuid.UUID
		}{{StudioModelV6Mini, "v6-mini", mini.ID}, {StudioModelV6, "v6", full.ID}} {
			resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), tc.studio, tc.model)
			if err != nil || !slices.Equal(candidateAccounts(resolution), []uuid.UUID{tc.want}) {
				t.Fatalf("%s: %+v, %v", tc.model, resolution, err)
			}
		}
	}
	if len(f.queue.binds) != 0 || f.cloner.callCount() != clones {
		t.Fatalf("queued %+v, clones %d → %d; want nothing more", f.queue.binds, clones, f.cloner.callCount())
	}
}

// --- an account out of service ---

// Only what takes an account out of service for a while queues a look at
// its voices; the changes themselves go through whatever happens to the queue.
func TestObservedAccountRepoQueuesVoiceChecks(t *testing.T) {
	ctx := context.Background()
	queue := &memVoiceQueue{}
	inner := newMemSunoAccountRepo()
	repo := ObserveSunoAccountRepo(inner, queue, StaticSunoTuning{Tuning: DefaultSunoTuning()})
	group := uuid.New()
	acc, err := repo.Create(ctx, &SunoAccount{Name: "acc", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive, Weight: 1, GroupID: &group})
	if err != nil {
		t.Fatal(err)
	}
	kinds := func() []string {
		queue.mu.Lock()
		defer queue.mu.Unlock()
		out := make([]string, len(queue.accountChecks))
		for i, c := range queue.accountChecks {
			out[i] = c.Kind
		}
		return out
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(repo.SetCooldown(ctx, acc.ID, time.Now().Add(2*time.Minute), cooldownRateLimited))
	if got := kinds(); len(got) != 0 {
		t.Fatalf("checks after a short cooldown = %v; want none", got)
	}
	must(repo.SetCooldown(ctx, acc.ID, time.Now().Add(10*time.Minute), cooldownProxyInvalid))
	must(repo.SetCooldown(ctx, acc.ID, time.Now().Add(time.Minute), cooldownOutOfCredits))
	if _, err := repo.MarkError(ctx, acc.ID, "revoked"); err != nil {
		t.Fatal(err)
	}
	must(repo.SetStatus(ctx, acc.ID, SunoAccountStatusActive, ""))
	must(repo.SetStatus(ctx, acc.ID, SunoAccountStatusDisabled, ""))
	must(repo.RecordRefreshFailure(ctx, acc.ID, false, "timeout"))
	if _, err := repo.Update(ctx, acc.ID, SunoAccountUpdateInput{Name: "acc", Weight: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpdateTokens(ctx, acc.ID, SunoAccountTokenUpdate{CredentialsEncrypted: "sealed"}); err != nil {
		t.Fatal(err)
	}
	must(repo.Delete(ctx, acc.ID))

	want := []string{VoiceAccountUnusable, VoiceAccountUnusable, VoiceAccountUnusable, VoiceAccountUnusable, VoiceAccountRegrouped, VoiceAccountReimported, VoiceAccountDeleted}
	if got := kinds(); !slices.Equal(got, want) {
		t.Fatalf("checks = %v; want %v", got, want)
	}
	regrouped := queue.accountChecks[4]
	if len(regrouped.Groups) != 2 || regrouped.Groups[0] == nil || *regrouped.Groups[0] != group || regrouped.Groups[1] != nil {
		t.Fatalf("regrouped groups = %v; want the group it left, and keys without a group", regrouped.Groups)
	}
}

// A deleted account's copies are written off and the active voices on it
// are copied elsewhere; an idle voice is left until it is used again.
func TestCheckAccountVoicesAfterDeletion(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	active := f.seedVoice(t, key, a1, "en")
	idle := f.otherVoice(t, key, a1, "persona-idle")
	f.voices.lastUsed(idle.ID, time.Now().Add(-8*24*time.Hour))
	if err := f.accRepo.Delete(ctx, a1.ID); err != nil {
		t.Fatal(err)
	}

	if err := f.voiceUC.CheckAccountVoices(ctx, SunoVoiceAccountCheckPayload{AccountID: a1.ID, Kind: VoiceAccountDeleted, Groups: []*uuid.UUID{nil}}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []*SunoVoice{active, idle} {
		if inst := f.voices.instance(v.ID, a1.ID); inst.Status != VoiceInstanceUnavailable || inst.UnavailableReason != VoiceInstanceAccountDeleted {
			t.Fatalf("%s instance = %+v; want account_deleted", v.Name, inst)
		}
	}
	if len(f.queue.binds) != 1 || f.queue.binds[0].VoiceID != active.ID || f.queue.binds[0].Kind != VoiceBindFill {
		t.Fatalf("queued = %+v; want a fill of the active voice only", f.queue.binds)
	}
	if f.driver.callCount() != 0 {
		t.Fatalf("driver calls = %v; a deletion asks Suno nothing", f.driver.calls)
	}
}

// After a session is reimported, the account's personas are checked with
// Suno: one it no longer has is written off.
func TestCheckAccountVoicesAfterReimport(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	kept := f.seedVoice(t, key, a1, "en")
	gone := f.otherVoice(t, key, a1, "persona-gone")
	f.driver.persona = &SunoPersona{ID: "persona-seed"}

	if err := f.voiceUC.CheckAccountVoices(ctx, SunoVoiceAccountCheckPayload{AccountID: a1.ID, Kind: VoiceAccountReimported, Groups: []*uuid.UUID{nil}}); err != nil {
		t.Fatal(err)
	}
	if inst := f.voices.instance(kept.ID, a1.ID); inst.Status != VoiceInstanceReady {
		t.Fatalf("kept instance = %+v", inst)
	}
	if inst := f.voices.instance(gone.ID, a1.ID); inst.Status != VoiceInstanceUnavailable || inst.UnavailableReason != VoiceInstancePersonaMissing {
		t.Fatalf("gone instance = %+v; want persona_missing", inst)
	}
}

// --- voice slots ---

// An account short of voice slots makes room by moving the personas of
// its least recently used idle voices to the trash, never an active one.
func TestVoiceSlotsAreFreedFromIdleVoices(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.lose(t, voice, a1.ID)
	older := f.otherVoice(t, key, a2, "persona-older")
	idle := f.otherVoice(t, key, a2, "persona-idle")
	busy := f.otherVoice(t, key, a2, "persona-busy")
	f.voices.lastUsed(older.ID, time.Now().Add(-40*24*time.Hour))
	f.voices.lastUsed(idle.ID, time.Now().Add(-10*24*time.Hour))
	// 91 of 100 slots used: one over the 90% threshold.
	f.driver.personas = &SunoPersonaList{VoicePersonaCount: 91, MaxVoicePersonas: 100}

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if inst := f.voices.instance(older.ID, a2.ID); inst.Status != VoiceInstanceUnavailable || inst.UnavailableReason != VoiceInstanceEvicted || !f.driver.trashed["persona-older"] {
		t.Fatalf("least recently used = %+v, trashed=%v; want it evicted", inst, f.driver.trashed["persona-older"])
	}
	for _, v := range []*SunoVoice{idle, busy} {
		if inst := f.voices.instance(v.ID, a2.ID); inst.Status != VoiceInstanceReady {
			t.Fatalf("%s = %+v; want it kept: room was made", v.Name, inst)
		}
	}
	if inst := f.voices.instance(voice.ID, a2.ID); inst == nil || inst.Status != VoiceInstanceReady {
		t.Fatalf("rebuilt = %+v; want a copy on the second account", inst)
	}
}

// Definite pre-flight rejections (e.g. 429/401) put the copy back in service,
// whereas ambiguous failures (timeout, 5xx) leave it evicting until no trash
// call can still land, when a rebuild takes it over and an idempotent
// undo=true restore converges even if the trash call reached Suno.
func TestVoiceEvictionThatFailsIsUndone(t *testing.T) {
	t.Run("definite rejection restores ready", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		idle := f.seedVoice(t, key, a1, "en")
		f.voices.lastUsed(idle.ID, time.Now().Add(-40*24*time.Hour))
		f.driver.trashErr = &SunoUpstreamError{StatusCode: http.StatusTooManyRequests, Message: "rate limited"}
		tuning := DefaultSunoTuning()
		tuning.VoiceInstancesPerGroup = 1
		tuning.VoiceDormantSweepInterval = time.Hour
		f.voiceUC.UseTuning(tuning)

		n, err := f.voiceUC.SweepDormantVoices(context.Background())
		if err != nil || n != 0 {
			t.Fatalf("sweep = %d, %v; want nothing evicted", n, err)
		}
		if inst := f.voices.instance(idle.ID, a1.ID); inst.Status != VoiceInstanceReady {
			t.Fatalf("instance = %+v; want it back in service after definite 429", inst)
		}

		f.driver.trashErr = nil
		if n, err := f.voiceUC.SweepDormantVoices(context.Background()); err != nil || n != 1 {
			t.Fatalf("sweep = %d, %v; want the dormant copy evicted", n, err)
		}
	})

	t.Run("ambiguous 5xx stays evicting and converges on restore", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		idle := f.seedVoice(t, key, a1, "en")
		f.voices.lastUsed(idle.ID, time.Now().Add(-40*24*time.Hour))
		f.driver.trashErr = &SunoUpstreamError{StatusCode: http.StatusBadGateway, Message: "bad gateway"}
		tuning := DefaultSunoTuning()
		tuning.VoiceInstancesPerGroup = 1
		tuning.VoiceDormantSweepInterval = time.Hour
		f.voiceUC.UseTuning(tuning)

		n, err := f.voiceUC.SweepDormantVoices(context.Background())
		if err != nil || n != 0 {
			t.Fatalf("sweep = %d, %v; want 0 counted as freed", n, err)
		}
		inst := f.voices.instance(idle.ID, a1.ID)
		if inst.Status != VoiceInstanceUnavailable || inst.UnavailableReason != VoiceInstanceEvicting {
			t.Fatalf("instance = %+v; want it left evicting on ambiguous 502", inst)
		}

		// Once the trash call can no longer land, a rebuild takes it over.
		f.driver.trashErr = nil
		f.voices.backdateChecked(inst.ID, time.Now().Add(-voiceEvictingStaleAfter-time.Minute))
		if err := f.voiceUC.Rebuild(context.Background(), SunoVoiceBindPayload{
			VoiceID: idle.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(time.Minute),
		}); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if back := f.voices.instance(idle.ID, a1.ID); back.ID != inst.ID || back.Status != VoiceInstanceReady {
			t.Fatalf("instance = %+v; want restored via idempotent undo", back)
		}
	})
}

// A failure that is the account's or its route's stops the eviction on that
// account for the round, instead of timing out on every copy in the batch.
func TestVoiceEvictionStopsOnAnAccountThatFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"ambiguous timeout", context.DeadlineExceeded, VoiceInstanceEvicting},
		{"bad gateway", &SunoUpstreamError{StatusCode: http.StatusBadGateway, Message: "bad gateway"}, VoiceInstanceEvicting},
		{"rate limited", &SunoUpstreamError{StatusCode: http.StatusTooManyRequests, Message: "slow down"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVoiceFixture(t)
			_, key := f.addKey(t, "keyA")
			a1 := f.addAccount(t, "acc1", 1, "tok1")
			first := f.seedVoice(t, key, a1, "en")
			f.voices.lastUsed(first.ID, time.Now().Add(-50*24*time.Hour))
			second := f.seedVoice(t, key, a1, "en")
			f.voices.lastUsed(second.ID, time.Now().Add(-40*24*time.Hour))
			f.driver.trashErr = tc.err
			tuning := DefaultSunoTuning()
			tuning.VoiceDormantSweepInterval = time.Hour
			f.voiceUC.UseTuning(tuning)

			if n, err := f.voiceUC.SweepDormantVoices(context.Background()); err != nil || n != 0 {
				t.Fatalf("sweep = %d, %v; want nothing evicted", n, err)
			}
			trashes := 0
			for _, c := range f.driver.calls {
				if c == "trash" {
					trashes++
				}
			}
			if trashes != 1 {
				t.Fatalf("trash calls = %d (%v); want the account left after the first failure", trashes, f.driver.calls)
			}
			if inst := f.voices.instance(first.ID, a1.ID); inst.UnavailableReason != tc.want {
				t.Fatalf("first copy = %+v; want reason %q", inst, tc.want)
			}
			if inst := f.voices.instance(second.ID, a1.ID); inst.Status != VoiceInstanceReady {
				t.Fatalf("second copy = %+v; want it untouched", inst)
			}
		})
	}
}

// A voice used again after its copy was evicted is restored from Suno's
// trash: one call, no clone.
func TestEvictedVoiceIsRestoredFromTheTrash(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	inst := f.voices.instance(voice.ID, a1.ID)
	if taken, _ := f.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstanceEvicted, time.Now()); !taken {
		t.Fatal("not evicted")
	}

	resolution, _ := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if !resolution.Waiting || resolution.Reason != voiceReasonNoCopy {
		t.Fatalf("resolution = %+v; want a wait for the copy", resolution)
	}
	f.runBinds(t)
	if !slices.Equal(f.driver.calls, []string{"personas", "undo-trash"}) || f.cloner.callCount() != 0 {
		t.Fatalf("calls = %v, clones = %d; want the persona brought back and nothing cloned", f.driver.calls, f.cloner.callCount())
	}
	if back := f.voices.instance(voice.ID, a1.ID); back.ID != inst.ID || back.Status != VoiceInstanceReady {
		t.Fatalf("instance = %+v; want the same copy back", back)
	}
}

// A persona Suno no longer has in its trash is enrolled again, whatever
// client error Suno refuses to bring it back with, or when it says it is
// back but the persona is still trashed.
func TestEvictedVoiceGoneFromTheTrashIsRebuilt(t *testing.T) {
	cases := []struct {
		name         string
		undoErr      error
		stillTrashed bool
	}{
		{"not found", &SunoUpstreamError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "Persona not found"}, false},
		{"studio 500 persona not found", &SunoUpstreamError{StatusCode: http.StatusInternalServerError, Code: "upstream_error", Message: "Internal Server Error Persona not found"}, false},
		{"bad request", &SunoUpstreamError{StatusCode: http.StatusBadRequest, Message: "Persona is not in the trash"}, false},
		{"gone", &SunoUpstreamError{StatusCode: http.StatusGone, Message: "gone"}, false},
		{"still trashed", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newVoiceFixture(t)
			_, key := f.addKey(t, "keyA")
			a1 := f.addAccount(t, "acc1", 1, "tok1")
			ctx := context.Background()
			voice := f.seedVoice(t, key, a1, "en")
			inst := f.voices.instance(voice.ID, a1.ID)
			_, _ = f.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstanceEvicted, time.Now())
			f.driver.undoErr, f.driver.stillTrashed = tc.undoErr, tc.stillTrashed

			if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(time.Minute)}); err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			if f.cloner.callCount() == 0 {
				t.Fatal("the voice was not enrolled again")
			}
			all, _ := f.voices.VoiceInstances(ctx, voice.ID)
			var missing, ready int
			for _, i := range all {
				if i.UnavailableReason == VoiceInstancePersonaMissing {
					missing++
				}
				if i.Status == VoiceInstanceReady {
					ready++
				}
			}
			if missing != 1 || ready != 1 {
				t.Fatalf("instances = %+v; want the trashed one forgotten and a new one ready", all)
			}
		})
	}
}

// A rebuild that meets a copy whose persona is on its way to the trash
// neither brings it back nor enrols the voice again on that account: the
// trash call may land after its own. Once the eviction ends, the copy is
// restored.
func TestVoiceCopyBeingEvictedIsNotRestored(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.voices.lastUsed(voice.ID, time.Now().Add(-40*24*time.Hour))
	tuning := DefaultSunoTuning()
	tuning.VoiceDormantSweepInterval = time.Hour
	f.voiceUC.UseTuning(tuning)

	var during []string
	f.driver.trashHook = func() {
		f.driver.trashHook = nil
		// Another replica rebuilds the voice while the trash call is out.
		if inst := f.voices.instance(voice.ID, a1.ID); inst.UnavailableReason != VoiceInstanceEvicting {
			t.Errorf("instance during the trash call = %+v; want it evicting", inst)
		}
		before := len(f.driver.calls)
		_ = f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(time.Minute)})
		during = append(during, f.driver.calls[before:]...)
	}

	if n, err := f.voiceUC.SweepDormantVoices(ctx); err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v; want the copy evicted", n, err)
	}
	if !slices.Contains(during, "personas") || slices.Contains(during, "undo-trash") || f.cloner.callCount() != 0 {
		t.Fatalf("calls during the eviction = %v, clones = %d; want the account tried, nothing restored or enrolled", during, f.cloner.callCount())
	}
	inst := f.voices.instance(voice.ID, a1.ID)
	if inst.UnavailableReason != VoiceInstanceEvicted || !f.driver.trashed[inst.NativePersonaID] {
		t.Fatalf("instance = %+v; want it evicted, its persona in the trash", inst)
	}

	// The rebuild that ran during the eviction found nothing to restore and
	// backed off; once that runs out, the next one restores the copy.
	f.voices.endBackoff(voice.ID)
	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if back := f.voices.instance(voice.ID, a1.ID); back.ID != inst.ID || back.Status != VoiceInstanceReady || f.driver.trashed[inst.NativePersonaID] {
		t.Fatalf("instance = %+v; want the same copy restored", back)
	}
}

// A copy left evicting long after its trash call could have ended (its
// replica stopped) is taken over by a rebuild and restored.
func TestStaleEvictionIsTakenOver(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	inst := f.voices.instance(voice.ID, a1.ID)
	_, _ = f.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstanceEvicting, time.Now().Add(-voiceEvictingStaleAfter-time.Minute))

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if !slices.Contains(f.driver.calls, "undo-trash") || f.cloner.callCount() != 0 {
		t.Fatalf("calls = %v, clones = %d; want the persona brought back and nothing cloned", f.driver.calls, f.cloner.callCount())
	}
	if back := f.voices.instance(voice.ID, a1.ID); back.ID != inst.ID || back.Status != VoiceInstanceReady {
		t.Fatalf("instance = %+v; want the same copy back", back)
	}
}

// A persona Suno no longer has when it is to be trashed held no slot: its
// copy is forgotten, not restored — including Studio's live 500 response.
func TestVoiceEvictionOfAMissingPersonaForgetsIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"404", &SunoUpstreamError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "Persona not found"}},
		{"500 persona not found", &SunoUpstreamError{StatusCode: http.StatusInternalServerError, Code: "upstream_error", Message: "Internal Server Error Persona not found"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVoiceFixture(t)
			_, key := f.addKey(t, "keyA")
			a1 := f.addAccount(t, "acc1", 1, "tok1")
			voice := f.seedVoice(t, key, a1, "en")
			f.voices.lastUsed(voice.ID, time.Now().Add(-40*24*time.Hour))
			f.driver.trashErr = tc.err
			tuning := DefaultSunoTuning()
			tuning.VoiceDormantSweepInterval = time.Hour
			f.voiceUC.UseTuning(tuning)

			if n, err := f.voiceUC.SweepDormantVoices(context.Background()); err != nil || n != 0 {
				t.Fatalf("sweep = %d, %v; want nothing counted as evicted", n, err)
			}
			if inst := f.voices.instance(voice.ID, a1.ID); inst.Status != VoiceInstanceUnavailable || inst.UnavailableReason != VoiceInstancePersonaMissing {
				t.Fatalf("instance = %+v; want persona_missing", inst)
			}
		})
	}
}

// When generation meets a missing persona on one account (paid 404 or free 403
// confirmed missing via GetVoicePersona), that copy is marked persona_missing
// and the generation fails over to another copy without penalizing the account.
func TestVoiceGenerationFailsOverOnMissingPersona(t *testing.T) {
	t.Run("paid 404 marks copy persona_missing and fails over", func(t *testing.T) {
		f := newVoiceFixture(t)
		f.keepCopies(2)
		rawKey, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		a2 := f.addAccount(t, "acc2", 2, "tok2")
		ctx := context.Background()
		voice := f.seedVoice(t, key, a1, "en")
		if _, err := f.voices.PublishVoiceInstance(ctx, voice.ID, a2.ID, "persona-two", "rec-two", time.Now()); err != nil {
			t.Fatal(err)
		}
		f.driver.generateFor = map[string]*SunoUpstreamResponse{
			"tok1": {
				StatusCode:  http.StatusNotFound,
				ContentType: "application/json",
				Body:        []byte(`{"error":"We couldn't find that persona. (Invalid request. vox_persona not found.)","code":"not_found"}`),
			},
			"tok2": {
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        []byte(`{"clips":[{"id":"clip-ok"}]}`),
			},
		}

		resp := f.call(t, rawKey, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("enqueue: %d %s", resp.StatusCode, resp.Body)
		}
		if err := f.uc.SubmitClip(ctx, f.clipQueue.submits[0]); err != nil {
			t.Fatalf("SubmitClip: %v", err)
		}
		if inst1 := f.voices.instance(voice.ID, a1.ID); inst1.Status != VoiceInstanceUnavailable || inst1.UnavailableReason != VoiceInstancePersonaMissing {
			t.Fatalf("acc1 instance = %+v; want persona_missing", inst1)
		}
		if len(f.driver.forwarded) != 2 || f.driver.forwarded[1].AccessToken != "tok2" || f.driver.forwarded[1].PersonaID != "persona-two" {
			t.Fatalf("forwarded = %+v; want failover to acc2", f.driver.forwarded)
		}
		acc1After, _ := f.accRepo.Get(ctx, a1.ID)
		if acc1After.FailureCount != 0 || acc1After.CooldownUntil != nil {
			t.Fatalf("acc1 penalized on persona_missing: failures=%d cooldown=%v", acc1After.FailureCount, acc1After.CooldownUntil)
		}
	})

	t.Run("free 403 with missing persona fails over without blocking generate", func(t *testing.T) {
		f := newVoiceFixture(t)
		f.keepCopies(2)
		rawKey, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		a2 := f.addAccount(t, "acc2", 2, "tok2")
		ctx := context.Background()
		voice := f.seedVoice(t, key, a1, "en")
		if _, err := f.voices.PublishVoiceInstance(ctx, voice.ID, a2.ID, "persona-two", "rec-two", time.Now()); err != nil {
			t.Fatal(err)
		}
		// f.driver.persona is nil, so GetVoicePersona returns 404 Persona not found.
		f.driver.generateFor = map[string]*SunoUpstreamResponse{
			"tok1": {
				StatusCode:  http.StatusForbidden,
				ContentType: "application/json",
				Body:        []byte(`{"error":"This feature isn't available on your current plan. (User does not have access to this feature.)","code":"forbidden"}`),
			},
			"tok2": {
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        []byte(`{"clips":[{"id":"clip-ok-free"}]}`),
			},
		}

		resp := f.call(t, rawKey, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("enqueue: %d %s", resp.StatusCode, resp.Body)
		}
		if err := f.uc.SubmitClip(ctx, f.clipQueue.submits[0]); err != nil {
			t.Fatalf("SubmitClip: %v", err)
		}
		if inst1 := f.voices.instance(voice.ID, a1.ID); inst1.Status != VoiceInstanceUnavailable || inst1.UnavailableReason != VoiceInstancePersonaMissing {
			t.Fatalf("acc1 instance = %+v; want persona_missing", inst1)
		}
		if ops, _ := f.stateRepo.UnsupportedOperations(ctx, a1.ID); slices.Contains(ops, "generate") {
			t.Fatal("acc1 generate operation must NOT be blocked when 403 was caused by a missing persona")
		}
		if len(f.driver.forwarded) != 2 || f.driver.forwarded[1].AccessToken != "tok2" {
			t.Fatalf("forwarded = %+v; want failover to acc2", f.driver.forwarded)
		}
	})
}

// --- waiting for a voice ---

// A generation with a voice may wait for it up to the voice wait timeout,
// written on its task for the stale sweep; one without waits as before.
func TestVoiceGenerationWaitsUpToTheVoiceWaitTimeout(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")

	before := time.Now()
	resp := f.call(t, rawKey, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("generation: %d %s", resp.StatusCode, resp.Body)
	}
	payload := f.clipQueue.submits[0]
	wait := DefaultSunoTuning().VoiceWaitTimeout
	if d := payload.DeadlineAt.Sub(before); d < wait-time.Second || d > wait+time.Minute {
		t.Fatalf("deadline in %s; want the voice wait timeout %s", d, wait)
	}
	task, _ := f.tasks.Get(ctx, payload.TaskID)
	if task.SubmitDeadlineAt == nil || !task.SubmitDeadlineAt.Equal(payload.DeadlineAt) {
		t.Fatalf("task deadline = %v; want %v", task.SubmitDeadlineAt, payload.DeadlineAt)
	}
}

// Every account holding the voice is gone: the generation is taken and
// waits; with an account back in time it is submitted, and past its
// deadline it ends saying what it waited for.
func TestVoiceGenerationOutlivesItsAccounts(t *testing.T) {
	f := newVoiceFixture(t)
	f.keepCopies(2)
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	if _, err := f.voices.PublishVoiceInstance(ctx, voice.ID, a2.ID, "persona-two", "rec-two", time.Now()); err != nil {
		t.Fatal(err)
	}
	// The administrator disables both accounts that hold it.
	for _, a := range []*SunoAccount{a1, a2} {
		_ = f.accRepo.SetStatus(ctx, a.ID, SunoAccountStatusDisabled, "")
	}

	resp := f.call(t, rawKey, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if resp.StatusCode != http.StatusOK || len(f.clipQueue.submits) != 1 {
		t.Fatalf("generation: %d %s; want it taken", resp.StatusCode, resp.Body)
	}
	if err := f.uc.SubmitClip(ctx, f.clipQueue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(f.clipQueue.submits) != 2 {
		t.Fatalf("submits = %d; want the waiting one queued again", len(f.clipQueue.submits))
	}
	// With no account to take it, the rebuild asks Suno nothing.
	for _, b := range f.queue.popBinds() {
		_ = f.voiceUC.Rebuild(ctx, b)
	}
	if f.driver.callCount() != 0 {
		t.Fatalf("driver calls = %v", f.driver.calls)
	}

	// Past the deadline it ends, saying what it waited for.
	late := f.clipQueue.submits[1]
	late.DeadlineAt = time.Now().Add(-time.Second)
	if err := f.uc.SubmitClip(ctx, late); err != nil {
		t.Fatal(err)
	}
	task, _ := f.tasks.Get(ctx, late.TaskID)
	if task.Status != ClipUpstreamError && task.Status != ClipUpstreamUnknown || !strings.Contains(task.ErrorMessage, "waiting for the voice") {
		t.Fatalf("task = %+v; want it ended waiting for the voice", task)
	}

	// Another generation, and an account comes back in time.
	resp = f.call(t, rawKey, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("generation: %d %s", resp.StatusCode, resp.Body)
	}
	next := f.clipQueue.submits[len(f.clipQueue.submits)-1]
	_ = f.accRepo.SetStatus(ctx, a2.ID, SunoAccountStatusActive, "")
	if err := f.uc.SubmitClip(ctx, next); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if fw := f.driver.forwarded[len(f.driver.forwarded)-1]; fw.AccessToken != "tok2" || fw.PersonaID != "persona-two" {
		t.Fatalf("forwarded = %s/%s; want the account that came back", fw.AccessToken, fw.PersonaID)
	}
}

// A submitted generation records that its voice was used, at most hourly.
func TestVoiceUseIsRecorded(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	long := time.Now().Add(-3 * time.Hour)
	f.voices.lastUsed(voice.ID, long)

	f.call(t, rawKey, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if err := f.uc.SubmitClip(ctx, f.clipQueue.submits[0]); err != nil {
		t.Fatal(err)
	}
	stored, _ := f.voices.GetVoice(ctx, voice.ID)
	if stored.LastUsedAt == nil || !stored.LastUsedAt.After(long) {
		t.Fatalf("last used = %v; want it recorded", stored.LastUsedAt)
	}
	first := *stored.LastUsedAt
	f.voiceUC.TouchVoice(ctx, voice.ID.String())
	stored, _ = f.voices.GetVoice(ctx, voice.ID)
	if !stored.LastUsedAt.Equal(first) {
		t.Fatalf("last used = %v; want it left within the hour", stored.LastUsedAt)
	}
}

// Resolving an idle voice for generation, restoring an evicted copy, or
// rebuilding a copy all touch last_used_at so concurrent eviction cannot
// immediately trash a copy in use or waiting to be used.
func TestVoiceResolveRestoreAndRebuildProtectFromEviction(t *testing.T) {
	ctx := context.Background()

	t.Run("ResolveVoice touches idle voice before submission completes", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		f.voices.lastUsed(voice.ID, time.Now().Add(-30*24*time.Hour))

		if _, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String()); err != nil {
			t.Fatalf("ResolveVoice: %v", err)
		}
		candidates, err := f.voices.EvictionCandidatesOnAccount(ctx, a1.ID, time.Now().Add(-7*24*time.Hour), 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) != 0 {
			t.Fatalf("eviction candidates after ResolveVoice = %+v; want none", candidates)
		}
	})

	t.Run("Rebuild restore touches idle voice so restored copy is not evicted again", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		f.voices.lastUsed(voice.ID, time.Now().Add(-40*24*time.Hour))
		inst := f.voices.instance(voice.ID, a1.ID)
		_, _ = f.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstanceEvicted, time.Now())

		if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
			VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(time.Minute),
		}); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		candidates, err := f.voices.EvictionCandidatesOnAccount(ctx, a1.ID, time.Now().Add(-7*24*time.Hour), 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) != 0 {
			t.Fatalf("eviction candidates after restore = %+v; want none", candidates)
		}
	})
}

// A group that cannot hold another copy is not retried in a loop: the fill
// ends, and comes back when the next generation or account check asks.
func TestVoiceFillWithoutRoomIsNotRetried(t *testing.T) {
	f := newVoiceFixture(t)
	f.keepCopies(2)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")

	if _, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String()); err != nil {
		t.Fatal(err)
	}
	binds := f.queue.popBinds()
	if len(binds) != 1 || binds[0].Kind != VoiceBindFill {
		t.Fatalf("queued = %+v; want a fill", binds)
	}
	if err := f.voiceUC.Rebuild(ctx, binds[0]); err != nil {
		t.Fatalf("Rebuild = %v; want the fill to end, not be retried", err)
	}
	if f.driver.callCount() != 0 {
		t.Fatalf("driver calls = %v", f.driver.calls)
	}
}
