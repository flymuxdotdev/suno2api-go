package biz

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
)

type failingDynamicCloner struct {
	err error
}

func (c *failingDynamicCloner) Enabled(context.Context) (bool, error) { return false, c.err }
func (c *failingDynamicCloner) Speak(context.Context, VoiceSpeechInput) ([]byte, error) {
	return nil, c.err
}
func (c *failingDynamicCloner) Ping(context.Context) error { return c.err }

type disabledAACClonerFactory struct{}

func (disabledAACClonerFactory) Build(VoiceConfig) (VoiceCloner, error) {
	return nil, ErrVoiceClonerDisabled
}
func (disabledAACClonerFactory) AACSupported() bool { return false }
func (disabledAACClonerFactory) Providers() []VoiceProviderInfo {
	return []VoiceProviderInfo{{ID: VoiceProviderVolcengine, Languages: []string{"zh", "en"}}}
}

func makeMinimalPCM16WAV(seconds float64) []byte {
	const (
		sampleRate = 44100
		channels   = 1
		bits       = 16
	)
	numSamples := int(seconds * sampleRate)
	dataSize := numSamples * channels * (bits / 8)
	buf := bytes.NewBuffer(make([]byte, 0, 44+dataSize))
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate*channels*(bits/8)))
	_ = binary.Write(buf, binary.LittleEndian, uint16(channels*(bits/8)))
	_ = binary.Write(buf, binary.LittleEndian, uint16(bits))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataSize))
	buf.Write(make([]byte, dataSize))
	return buf.Bytes()
}

func TestSingleAccountVoiceWorksWithoutVoiceCloner(t *testing.T) {
	ctx := context.Background()
	f := newVoiceFixture(t)
	box, err := secure.NewBox(strings.Repeat("k", 32), "voice-local-test")
	if err != nil {
		t.Fatal(err)
	}
	// Wire a real DynamicVoiceCloner with disabled settings (and even AAC=false):
	// single-account voice enrolment, retrieval, and generation must still work.
	f.voiceUC.cloner = NewDynamicVoiceCloner(newMemSettingRepo(), box, disabledAACClonerFactory{})

	if !f.voiceUC.Enabled(ctx) {
		t.Fatal("Enabled() = false; want true when audio converter is present even without a configured cloner")
	}
	if f.voiceUC.Rebuildable(ctx) {
		t.Fatal("Rebuildable() = true; want false when dynamic voice cloner is disabled")
	}

	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")

	// 1. GET /v0/voices/phrase succeeds on the account.
	phraseResp := f.call(t, rawKey, voicePhraseRoute("en"), http.MethodGet, "/v0/voices/phrase", nil)
	if phraseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v0/voices/phrase = %d %s; want 200", phraseResp.StatusCode, phraseResp.Body)
	}
	phraseBody := decodeVoiceBody(t, phraseResp)
	phraseID, _ := phraseBody["phrase_id"].(string)
	if phraseID == "" {
		t.Fatalf("phrase_id empty in %+v", phraseBody)
	}

	// 2. POST /v0/voices succeeds on the issuing account using WAV input.
	wav := makeMinimalPCM16WAV(11)
	createResp := f.submitVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: phraseID, Name: "LocalVoice"}, wav, wav)
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v0/voices = %d %s; want 200", createResp.StatusCode, createResp.Body)
	}
	if len(f.queue.creates) != 1 {
		t.Fatalf("queued voice creates = %d; want 1", len(f.queue.creates))
	}
	if err := f.voiceUC.ProcessVoiceCreate(ctx, f.queue.creates[0]); err != nil {
		t.Fatalf("ProcessVoiceCreate: %v", err)
	}
	task, err := f.tasks.Get(ctx, f.queue.creates[0].TaskID)
	if err != nil || task.Status != ClipUpstreamComplete || task.Result == nil || task.Result.Voice == nil {
		t.Fatalf("voice create task = %+v, %v; want complete with voice", task, err)
	}
	voiceID := task.Result.Voice.ID

	// 3. GET /v0/voices/{id} works even if audio converter is removed.
	savedAudio := f.voiceUC.audio
	f.voiceUC.audio = nil
	getResp := f.call(t, rawKey, &SunoGatewayRoute{
		Operation:  VoiceOperationEnroll,
		VoiceStep:  VoiceStepGetVoice,
		Capability: SunoCapVoiceRead,
		AffinityID: voiceID,
	}, http.MethodGet, "/v0/voices/"+voiceID, nil)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v0/voices/{id} without audio converter = %d %s; want 200", getResp.StatusCode, getResp.Body)
	}

	// 4. Generation with voice_id succeeds on owning account even without audio converter or cloner.
	genResp := f.call(t, rawKey, generateWithVoiceRoute(voiceID), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if genResp.StatusCode != http.StatusOK || len(f.clipQueue.submits) != 1 {
		t.Fatalf("POST /v0/audio with usable voice = %d %s (submits=%d); want 200 queued", genResp.StatusCode, genResp.Body, len(f.clipQueue.submits))
	}
	f.voiceUC.audio = savedAudio

	// 5. Temporary cooldown on owning account still waits (not 409).
	_ = f.accRepo.SetCooldown(ctx, a1.ID, time.Now().Add(2*time.Minute), "rate_limited")
	coolResp := f.call(t, rawKey, generateWithVoiceRoute(voiceID), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if coolResp.StatusCode != http.StatusOK || len(f.clipQueue.submits) != 2 {
		t.Fatalf("POST /v0/audio during temporary cooldown = %d %s; want 200 queued", coolResp.StatusCode, coolResp.Body)
	}
	_, _, _, coolRetry := f.voiceUC.SubmitCandidates(ctx, key.GroupID, voiceID, &SunoGatewayRequest{})
	if !coolRetry {
		t.Fatal("SubmitCandidates during temporary cooldown returned retryable=false; want true")
	}

	// 6. When owning account is disabled (gone) and not rebuildable:
	//    gateway returns 409 voice_unavailable; SubmitCandidates returns UsageErrNoAccount, retryable=false.
	_ = f.accRepo.SetStatus(ctx, a1.ID, SunoAccountStatusDisabled, "")
	unavailResp := f.call(t, rawKey, generateWithVoiceRoute(voiceID), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	unavailBody := decodeVoiceBody(t, unavailResp)
	if unavailResp.StatusCode != http.StatusConflict || unavailBody["code"] != "voice_unavailable" || unavailBody["error"] != voiceNotRebuildableClientMsg {
		t.Fatalf("POST /v0/audio when not rebuildable = %d %s; want 409 voice_unavailable with %q", unavailResp.StatusCode, unavailResp.Body, voiceNotRebuildableClientMsg)
	}
	_, errType, errMsg, retryable := f.voiceUC.SubmitCandidates(ctx, key.GroupID, voiceID, &SunoGatewayRequest{})
	if errType != UsageErrNoAccount || retryable || errMsg != voiceNotRebuildableClientMsg {
		t.Fatalf("SubmitCandidates = (%q, %q, retryable=%v); want (UsageErrNoAccount, %q, false)", errType, errMsg, retryable, voiceNotRebuildableClientMsg)
	}
}

func TestVoiceSettingsLookupErrorIsTransientNotPermanent(t *testing.T) {
	ctx := context.Background()
	f := newVoiceFixture(t)
	f.voiceUC.cloner = &failingDynamicCloner{err: errors.New("temporary db hiccup")}
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	voice := f.seedVoice(t, key, a1, "en")
	_ = f.accRepo.SetStatus(ctx, a1.ID, SunoAccountStatusDisabled, "")

	if f.voiceUC.Rebuildable(ctx) {
		t.Fatal("Rebuildable() = true during settings error; want false")
	}
	res, err := f.voiceUC.ResolveVoice(ctx, key.GroupID, voice.ID.String())
	if err != nil || !res.Waiting || res.Reason != voiceReasonSettingsError {
		t.Fatalf("ResolveVoice = %+v, %v; want waiting with voiceReasonSettingsError", res, err)
	}
	// Gateway must not reject with permanent 409 voice_unavailable on a transient settings lookup error.
	resp := f.call(t, rawKey, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if resp.StatusCode != http.StatusOK || len(f.clipQueue.submits) != 1 {
		t.Fatalf("POST /v0/audio on transient settings error = %d %s; want 200 queued", resp.StatusCode, resp.Body)
	}
	_, errType, _, retryable := f.voiceUC.SubmitCandidates(ctx, key.GroupID, voice.ID.String(), &SunoGatewayRequest{})
	if errType != UsageErrNoAccount || !retryable {
		t.Fatalf("SubmitCandidates = (%q, retryable=%v); want retryable=true", errType, retryable)
	}
}

func TestVoiceFromAudioWithoutClonerFailsClearlyWhenCrossBindNeeded(t *testing.T) {
	ctx := context.Background()
	f := newVoiceFixture(t)
	f.voiceUC.cloner = nil
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")

	// Seed a clip owned by a1, and simulate owner returning already_exists_for_clip so cross-account bind is needed.
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "clip-full",
		AccountID:    a1.ID,
		APIKeyID:     key.ID,
	}})
	f.audio.wav = makeMonoPCM16WAV(12)
	f.audio.duration = 12.0
	f.driver.clipCreateFn = func(_ SunoUpstreamRequest, _ SunoCreateClipVoiceRequest) (*SunoPersona, error) {
		return nil, &SunoUpstreamError{
			StatusCode: http.StatusBadRequest,
			Code:       "already_exists_for_clip",
			Message:    "A voice already exists for this song. Pick a different song.",
		}
	}

	route := &SunoGatewayRoute{
		Operation:  VoiceOperationFromAudio,
		VoiceStep:  VoiceStepFromAudio,
		Capability: SunoCapVoiceEnroll,
		VoiceFromAudio: SunoVoiceFromAudioParams{
			AudioID: "clip-full",
			Name:    "ClipVoice",
		},
	}
	resp := f.call(t, rawKey, route, http.MethodPost, "/v0/voices/from-audio", []byte(`{"audio_id":"clip-full","name":"ClipVoice"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v0/voices/from-audio = %d %s; want 200", resp.StatusCode, resp.Body)
	}
	payload, ok := f.queue.popFromAudio()
	if !ok {
		t.Fatal("expected TaskSunoVoiceFromAudio payload enqueued")
	}

	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, payload); err != nil {
		t.Fatalf("ProcessVoiceFromAudio: %v", err)
	}
	if _, requeued := f.queue.popFromAudio(); requeued {
		t.Fatal("must not requeue infinitely when cross-account rebuilding is disabled")
	}
	task, err := f.tasks.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamError || !strings.Contains(task.ErrorMessage, "rebuilding is not enabled") {
		t.Fatalf("task = %+v, %v; want error mentioning rebuilding is not enabled", task, err)
	}
}

func TestSlotEvictionDisabledWhenNotRebuildable(t *testing.T) {
	ctx := context.Background()
	f := newVoiceFixture(t)
	f.voiceUC.cloner = nil
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	a3 := f.addAccount(t, "acc3", 3, "tok3")

	// Place a3 in a distinct group to cover cross-group copies too.
	otherGroup := a3.ID
	f.inGroup(t, a3, otherGroup)

	// Voice 1 has a sole copy on a1; Voice 2 has copies on both a1 and a2 (same group) and a3 (other group).
	sole := f.otherVoice(t, key, a1, "p-sole")
	shared := f.otherVoice(t, key, a1, "p-shared-1")
	if _, err := f.voices.PublishVoiceInstance(ctx, shared.ID, a2.ID, "p-shared-2", "rec-2", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.voices.PublishVoiceInstance(ctx, shared.ID, a3.ID, "p-shared-3", "rec-3", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	// Age both voices well past dormant threshold.
	old := time.Now().UTC().Add(-60 * 24 * time.Hour)
	f.voices.lastUsed(sole.ID, old)
	f.voices.lastUsed(shared.ID, old)

	tuning := DefaultSunoTuning()
	tuning.VoiceDormantSweepInterval = time.Hour
	tuning.VoiceDormantAfter = 14 * 24 * time.Hour
	f.voiceUC.UseTuning(tuning)

	// 1. Concurrent releaseSlots across a1 and a2 must not proactively evict any copy (sole, same-group, or cross-group).
	done := make(chan struct{}, 2)
	for _, acc := range []*SunoAccount{a1, a2} {
		go func(target *SunoAccount) {
			defer func() { done <- struct{}{} }()
			list := &SunoPersonaList{VoicePersonaCount: 1000, MaxVoicePersonas: 1000}
			call := func(fn func(in SunoUpstreamRequest) error) error { return f.voiceUC.voiceCall(ctx, target, fn) }
			f.voiceUC.releaseSlots(ctx, target, f.driver, call, list)
		}(acc)
	}
	<-done
	<-done

	for _, pair := range []struct {
		vid   string
		inst  *SunoVoiceInstance
		label string
	}{
		{sole.ID.String(), f.voices.instance(sole.ID, a1.ID), "sole on a1"},
		{shared.ID.String(), f.voices.instance(shared.ID, a1.ID), "shared on a1"},
		{shared.ID.String(), f.voices.instance(shared.ID, a2.ID), "shared on a2"},
		{shared.ID.String(), f.voices.instance(shared.ID, a3.ID), "shared on a3 (other group)"},
	} {
		if pair.inst == nil || pair.inst.Status != VoiceInstanceReady {
			t.Fatalf("%s = %+v; want preserved ready when not rebuildable", pair.label, pair.inst)
		}
	}

	// 2. SweepDormantVoices must skip proactive eviction completely when not rebuildable.
	evicted, err := f.voiceUC.SweepDormantVoices(ctx)
	if err != nil {
		t.Fatalf("SweepDormantVoices: %v", err)
	}
	if evicted != 0 {
		t.Fatalf("SweepDormantVoices evicted = %d; want 0 when not rebuildable", evicted)
	}
	if inst := f.voices.instance(shared.ID, a1.ID); inst == nil || inst.Status != VoiceInstanceReady {
		t.Fatalf("shared copy on a1 after sweep = %+v; want ready", inst)
	}
	if inst := f.voices.instance(shared.ID, a2.ID); inst == nil || inst.Status != VoiceInstanceReady {
		t.Fatalf("shared copy on a2 after sweep = %+v; want ready", inst)
	}
	if inst := f.voices.instance(shared.ID, a3.ID); inst == nil || inst.Status != VoiceInstanceReady {
		t.Fatalf("shared copy on a3 after sweep = %+v; want ready", inst)
	}

	// 3. Account deletion check still marks objective invalidation even when not rebuildable.
	if err := f.voiceUC.CheckAccountVoices(ctx, SunoVoiceAccountCheckPayload{
		AccountID: a1.ID,
		Kind:      VoiceAccountDeleted,
	}); err != nil {
		t.Fatalf("CheckAccountVoices: %v", err)
	}
	if inst := f.voices.instance(sole.ID, a1.ID); inst == nil || inst.Status != VoiceInstanceUnavailable {
		t.Fatalf("sole copy after account deleted = %+v; want unavailable", inst)
	}
}
