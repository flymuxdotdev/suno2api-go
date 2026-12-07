package biz

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func makeMonoPCM16WAV(seconds int) []byte {
	data := make([]byte, 44100*2*seconds)
	for i := range data {
		data[i] = byte(i % 251)
	}
	out := make([]byte, 0, 44+len(data))
	out = append(out, 'R', 'I', 'F', 'F')
	out = binary.LittleEndian.AppendUint32(out, uint32(36+len(data)))
	out = append(out, 'W', 'A', 'V', 'E', 'f', 'm', 't', ' ')
	out = binary.LittleEndian.AppendUint32(out, 16)
	out = binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(out, 1), 1)
	out = binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(out, 44100), 88200)
	out = binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(out, 2), 16)
	out = append(out, 'd', 'a', 't', 'a')
	out = binary.LittleEndian.AppendUint32(out, uint32(len(data)))
	return append(out, data...)
}

func TestVoiceFromAudioLifecycleAndCrossAccountRebuild(t *testing.T) {
	ctx := context.Background()
	f := newVoiceFixture(t)

	// Simulate a short 6-second dry vocal from vox-stem (like Suno trimming
	// silence from a 20s song): ProcessVoiceFromAudio must pad it to >= 10.5s
	// so future cross-account rebuilds satisfy Suno's 10s voice_recording rule.
	f.audio.wav = makeMonoPCM16WAV(6)
	f.audio.duration = 6.0

	groupID := uuid.New()
	rawKey, key := f.addKey(t, "voice-from-audio-key")
	_, _ = f.keyRepo.Update(ctx, key.ID, SunoAPIKeyInput{Name: key.Name, GroupID: &groupID})
	accA := f.addAccount(t, "owner-acc", 1, "tok-a")
	f.accRepo.accounts[accA.ID].GroupID = &groupID
	accB := f.addAccount(t, "backup-acc", 2, "tok-b")
	f.accRepo.accounts[accB.ID].GroupID = &groupID

	// Register source clip on accA.
	if err := f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "song-clip-1",
		AccountID:    accA.ID,
		APIKeyID:     key.ID,
	}}); err != nil {
		t.Fatalf("UpsertMany: %v", err)
	}

	// 1. Enqueue via gateway Handle (POST /v0/voices/from-audio).
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		RequestID:   "req-vfa-1",
		Method:      http.MethodPost,
		Path:        "/v0/voices/from-audio",
		ContentType: "application/json",
		Body:        []byte(`{"audio_id":"song-clip-1","name":"Indie Singer","description":"Warm vocal","style":"indie pop","language":"en"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:  VoiceOperationEnroll,
			VoiceStep:  VoiceStepFromAudio,
			Capability: SunoCapVoiceEnroll,
			VoiceFromAudio: SunoVoiceFromAudioParams{
				AudioID:     "song-clip-1",
				Name:        "Indie Singer",
				Description: "Warm vocal",
				Style:       "indie pop",
				Language:    "en",
				VocalStartS: 0,
				VocalEndS:   25,
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("EnqueueVoiceFromAudio status=%d body=%s", resp.StatusCode, resp.Body)
	}
	var receipt struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(resp.Body, &receipt); err != nil || receipt.TaskID == "" {
		t.Fatalf("bad receipt: %s err=%v", resp.Body, err)
	}

	// 2. Worker executes TaskSunoVoiceFromAudio.
	payload, ok := f.queue.popFromAudio()
	if !ok {
		t.Fatal("expected TaskSunoVoiceFromAudio payload enqueued")
	}
	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, payload); err != nil {
		t.Fatalf("ProcessVoiceFromAudio: %v", err)
	}

	// Single-account happy path must record exactly 1 attempt (not 1 per sub-RPC),
	// so the usage log does not falsely report a retry/failover.
	if logEntry, lerr := f.logRepo.GetByRequestID(ctx, payload.RequestID); lerr != nil || logEntry == nil {
		t.Fatalf("usage log missing for %s: err=%v", payload.RequestID, lerr)
	} else if len(logEntry.Attempts) != 1 ||
		logEntry.Attempts[0].N != 1 ||
		logEntry.Attempts[0].AccountID != accA.ID.String() ||
		logEntry.Attempts[0].Outcome != UsageStatusSuccess {
		t.Fatalf("happy-path attempts = %+v; want 1 success attempt on accA", logEntry.Attempts)
	}

	// 3. Task completes with V0VoiceItem (source="generated_clip", root_clip_id="song-clip-1").
	taskResp := f.uc.Handle(ctx, SunoGatewayRequest{
		RequestID:   "req-task-1",
		Method:      http.MethodGet,
		Path:        "/v0/tasks/" + receipt.TaskID,
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			AffinityID:    receipt.TaskID,
			LocalTaskRead: true,
		},
	})
	if taskResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v0/tasks status=%d body=%s", taskResp.StatusCode, taskResp.Body)
	}
	var taskOut V0TaskResponse
	if err := json.Unmarshal(taskResp.Body, &taskOut); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	if taskOut.Status != ClipUpstreamComplete || taskOut.Voice == nil {
		t.Fatalf("taskOut = %+v; want complete with Voice", taskOut)
	}
	voiceID := taskOut.Voice.ID
	if taskOut.Voice.Source != VoiceSourceGeneratedClip ||
		taskOut.Voice.RootClipID != "song-clip-1" ||
		taskOut.Voice.Language != "en" ||
		taskOut.Voice.ImageURL == "" {
		t.Fatalf("unexpected taskOut.Voice = %+v", taskOut.Voice)
	}

	// 4. Verify S3 sample was archived and padded to >= 10s for rebuilds.
	vid := uuid.MustParse(voiceID)
	storedVoice, err := f.voices.GetVoice(ctx, vid)
	if err != nil {
		t.Fatalf("GetVoice repo: %v", err)
	}
	if !strings.HasPrefix(storedVoice.SampleObjectKey, "voices/"+vid.String()+"/") ||
		!strings.HasSuffix(storedVoice.SampleObjectKey, "/sample.wav") ||
		storedVoice.SampleDurationS < VoiceSampleMinSeconds {
		t.Fatalf("archived sample key=%q dur=%.2f; want voices/%s/<run>/sample.wav >= 10s", storedVoice.SampleObjectKey, storedVoice.SampleDurationS, vid)
	}
	if len(f.store.objects[storedVoice.SampleObjectKey]) < 44+44100*2*10 {
		t.Fatalf("archived WAV too small: %d bytes", len(f.store.objects[storedVoice.SampleObjectKey]))
	}

	// 5. GET /v0/voices/{id} returns generated_clip metadata.
	getResp := f.voiceUC.GetVoice(ctx, "req-get-voice", voiceID)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GetVoice status=%d body=%s", getResp.StatusCode, getResp.Body)
	}
	var gotVoice map[string]any
	_ = json.Unmarshal(getResp.Body, &gotVoice)
	if gotVoice["source"] != VoiceSourceGeneratedClip || gotVoice["root_clip_id"] != "song-clip-1" {
		t.Fatalf("GET /v0/voices/{id} = %#v", gotVoice)
	}

	// 6. CROSS-ACCOUNT REBUILD: original account accA fails -> its copy no
	// longer counts and ResolveVoice queues a rebuild -> Rebuild reads
	// voices/{id}/sample.wav from S3 and binds Generation 2 on accB via VoiceCloner!
	_, _ = f.accRepo.MarkError(ctx, accA.ID, "banned")
	res, err := f.voiceUC.ResolveVoice(ctx, &groupID, voiceID, StudioModelV6)
	if err != nil || !res.Waiting || len(res.Candidates) != 0 {
		t.Fatalf("ResolveVoice after accA error = %+v err=%v; want Waiting=true", res, err)
	}
	if len(f.queue.binds) != 1 || f.queue.binds[0].VoiceID != vid {
		t.Fatalf("expected 1 bind job queued, got %+v", f.queue.binds)
	}

	if err := f.voiceUC.Rebuild(ctx, f.queue.binds[0]); err != nil {
		t.Fatalf("Rebuild on accB failed: %v", err)
	}
	resAfter, err := f.voiceUC.ResolveVoice(ctx, &groupID, voiceID, StudioModelV6)
	if err != nil || len(resAfter.Candidates) != 1 || resAfter.Candidates[0].Account.ID != accB.ID || resAfter.Candidates[0].Instance.Generation != 2 {
		t.Fatalf("ResolveVoice after Rebuild = %+v err=%v; want accB generation=2", resAfter, err)
	}
	if len(f.cloner.calls) == 0 || f.cloner.calls[0].Language != "en" {
		t.Fatalf("expected cloner Speak called with language=en, got %+v", f.cloner.calls)
	}
}

func TestVoiceFromAudioOwnerAlreadyExistsFallsBackToCrossAccountBind(t *testing.T) {
	ctx := context.Background()
	f := newVoiceFixture(t)
	f.audio.wav = makeMonoPCM16WAV(12)
	f.audio.duration = 12.0

	groupID := uuid.New()
	rawKey, key := f.addKey(t, "fallback-key")
	_, _ = f.keyRepo.Update(ctx, key.ID, SunoAPIKeyInput{Name: key.Name, GroupID: &groupID})
	accA := f.addAccount(t, "owner-full", 1, "tok-a")
	f.accRepo.accounts[accA.ID].GroupID = &groupID
	accB := f.addAccount(t, "other-healthy", 2, "tok-b")
	f.accRepo.accounts[accB.ID].GroupID = &groupID

	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "song-dup-1",
		AccountID:    accA.ID,
		APIKeyID:     key.ID,
	}})

	// Owner returns already_exists_for_clip -> worker archives sample and binds on accB via VoiceCloner!
	f.driver.clipCreateFn = func(_ SunoUpstreamRequest, _ SunoCreateClipVoiceRequest) (*SunoPersona, error) {
		return nil, &SunoUpstreamError{
			StatusCode: http.StatusBadRequest,
			Code:       "already_exists_for_clip",
			Message:    "A voice already exists for this song. Pick a different song.",
		}
	}

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		RequestID:   "req-vfa-dup",
		Method:      http.MethodPost,
		Path:        "/v0/voices/from-audio",
		ContentType: "application/json",
		Body:        []byte(`{"audio_id":"song-dup-1","name":"Second Voice"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:  VoiceOperationEnroll,
			VoiceStep:  VoiceStepFromAudio,
			Capability: SunoCapVoiceEnroll,
			VoiceFromAudio: SunoVoiceFromAudioParams{
				AudioID:     "song-dup-1",
				Name:        "Second Voice",
				VocalStartS: 0,
				VocalEndS:   25,
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueue status=%d body=%s", resp.StatusCode, resp.Body)
	}
	payload, _ := f.queue.popFromAudio()
	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, payload); err != nil {
		t.Fatalf("ProcessVoiceFromAudio fallback: %v", err)
	}

	task, err := f.tasks.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamComplete || task.Result == nil || task.Result.Voice == nil {
		t.Fatalf("task = %+v err=%v; want complete via accB bind", task, err)
	}
	if task.AccountID == nil || *task.AccountID != accB.ID {
		t.Fatalf("task.AccountID = %v, want accB (%s)", task.AccountID, accB.ID)
	}
	inst, err := f.voices.newestReady(uuid.MustParse(task.Result.Voice.ID))
	if err != nil || inst == nil || inst.AccountID != accB.ID {
		t.Fatalf("ready instance = %+v err=%v, want accB", inst, err)
	}
	// Cross-account fallback must record #1 failed on accA and #2 success on accB
	// with sequential attempt numbers.
	if logEntry, lerr := f.logRepo.GetByRequestID(ctx, payload.RequestID); lerr != nil || logEntry == nil {
		t.Fatalf("usage log missing for %s: err=%v", payload.RequestID, lerr)
	} else if len(logEntry.Attempts) != 2 ||
		logEntry.Attempts[0].N != 1 ||
		logEntry.Attempts[0].AccountID != accA.ID.String() ||
		logEntry.Attempts[0].Outcome == UsageStatusSuccess ||
		logEntry.Attempts[1].N != 2 ||
		logEntry.Attempts[1].AccountID != accB.ID.String() ||
		logEntry.Attempts[1].Outcome != UsageStatusSuccess {
		t.Fatalf("cross-account fallback attempts = %+v; want #1 fail(accA) -> #2 success(accB)", logEntry.Attempts)
	}
}

func TestVoiceFromAudioIdempotentWhenTaskUpdateFailsAndRetries(t *testing.T) {
	ctx := context.Background()
	f := newVoiceFixture(t)
	f.audio.wav = makeMonoPCM16WAV(12)
	f.audio.duration = 12.0

	rawKey, key := f.addKey(t, "idempotent-key")
	accA := f.addAccount(t, "owner-acc", 1, "tok-a")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "song-idem-1",
		AccountID:    accA.ID,
		APIKeyID:     key.ID,
	}})

	var createCalls int
	f.driver.clipCreateFn = func(_ SunoUpstreamRequest, req SunoCreateClipVoiceRequest) (*SunoPersona, error) {
		createCalls++
		return &SunoPersona{
			ID:          "studio-persona-idem",
			Name:        req.Name,
			PersonaType: "vox",
			Source:      VoiceSourceGeneratedClip,
			RootClipID:  req.RootClipID,
		}, nil
	}

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		RequestID:   "req-vfa-idem",
		Method:      http.MethodPost,
		Path:        "/v0/voices/from-audio",
		ContentType: "application/json",
		Body:        []byte(`{"audio_id":"song-idem-1","name":"Idem Singer"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:  VoiceOperationEnroll,
			VoiceStep:  VoiceStepFromAudio,
			Capability: SunoCapVoiceEnroll,
			VoiceFromAudio: SunoVoiceFromAudioParams{
				AudioID:     "song-idem-1",
				Name:        "Idem Singer",
				VocalStartS: 0,
				VocalEndS:   25,
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueue status=%d body=%s", resp.StatusCode, resp.Body)
	}
	payload, _ := f.queue.popFromAudio()

	// Inject a one-shot DB failure on tasks.UpdateStatus after EnrolClipVoice succeeds.
	f.tasks.failUpdateStatus = errors.New("transient postgres error")
	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, payload); err == nil {
		t.Fatal("expected first ProcessVoiceFromAudio to return UpdateStatus error for retry")
	}

	// Retry the exact same payload: must resume idempotently without duplicating voice, sample, or upstream calls.
	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, payload); err != nil {
		t.Fatalf("retry ProcessVoiceFromAudio: %v", err)
	}
	extractCalls := 0
	for _, c := range f.driver.calls {
		if c == "clip-vox-stem" || strings.HasPrefix(c, "clip-vox-stem") {
			extractCalls++
		}
	}
	if extractCalls != 1 || createCalls != 1 {
		t.Fatalf("upstream calls = (extract=%d, create=%d); want (1, 1)", extractCalls, createCalls)
	}
	if len(f.voices.voices) != 1 {
		t.Fatalf("voices persisted = %d; want 1", len(f.voices.voices))
	}
	if len(f.store.objects) != 1 {
		t.Fatalf("S3 sample objects = %d; want 1", len(f.store.objects))
	}
	task, err := f.tasks.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamComplete || task.Result == nil || task.Result.Voice == nil {
		t.Fatalf("task after retry = %+v err=%v; want complete with Voice", task, err)
	}
	if task.Result.Voice.ID != payload.VoiceID.String() {
		t.Fatalf("task voice id = %s; want payload voice id %s", task.Result.Voice.ID, payload.VoiceID)
	}
}

func TestVoiceFromAudioConcurrentRedeliveryPreservesSharedSample(t *testing.T) {
	ctx := context.Background()
	f := newVoiceFixture(t)
	f.audio.wav = makeMonoPCM16WAV(12)
	f.audio.duration = 12.0

	rawKey, key := f.addKey(t, "concurrent-key")
	accA := f.addAccount(t, "owner-acc", 1, "tok-a")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "song-race-1",
		AccountID:    accA.ID,
		APIKeyID:     key.ID,
	}})

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		RequestID:   "req-vfa-race",
		Method:      http.MethodPost,
		Path:        "/v0/voices/from-audio",
		ContentType: "application/json",
		Body:        []byte(`{"audio_id":"song-race-1","name":"Race Singer"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:  VoiceOperationEnroll,
			VoiceStep:  VoiceStepFromAudio,
			Capability: SunoCapVoiceEnroll,
			VoiceFromAudio: SunoVoiceFromAudioParams{
				AudioID:     "song-race-1",
				Name:        "Race Singer",
				VocalStartS: 0,
				VocalEndS:   25,
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueue status=%d body=%s", resp.StatusCode, resp.Body)
	}
	payload, _ := f.queue.popFromAudio()

	// Synchronize two concurrent workers right inside CreateClipVoicePersona:
	// worker 1 enrolls first; worker 2 hits duplicate voice PK in EnrolClipVoice
	// and must NOT delete the shared S3 sample.
	var (
		mu        sync.Mutex
		closeOnce sync.Once
		entered   int
		bothIn    = make(chan struct{})
		firstDone = make(chan struct{})
		worker1   = true
	)
	f.driver.clipCreateFn = func(_ SunoUpstreamRequest, req SunoCreateClipVoiceRequest) (*SunoPersona, error) {
		mu.Lock()
		isFirst := worker1
		worker1 = false
		entered++
		if entered == 2 {
			close(bothIn)
		}
		mu.Unlock()
		<-bothIn
		if !isFirst {
			<-firstDone
		}
		return &SunoPersona{
			ID:          "studio-persona-race",
			Name:        req.Name,
			PersonaType: "vox",
			Source:      VoiceSourceGeneratedClip,
			RootClipID:  req.RootClipID,
		}, nil
	}

	errCh := make(chan error, 2)
	for range 2 {
		go func() {
			err := f.voiceUC.ProcessVoiceFromAudio(ctx, payload)
			closeOnce.Do(func() { close(firstDone) })
			errCh <- err
		}()
	}

	for range 2 {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent ProcessVoiceFromAudio returned error: %v", err)
		}
	}

	storedVoice, err := f.voices.GetVoice(ctx, payload.VoiceID)
	if err != nil || storedVoice == nil {
		t.Fatalf("GetVoice after concurrent delivery: %v", err)
	}
	if len(f.store.objects[storedVoice.SampleObjectKey]) == 0 {
		t.Fatalf("winning worker's S3 sample %q was deleted by losing concurrent worker!", storedVoice.SampleObjectKey)
	}
	if len(f.store.objects) != 1 {
		t.Fatalf("expected exactly 1 S3 sample remaining (losing worker's distinct key cleaned up), got %d: %v", len(f.store.objects), f.store.objects)
	}
	if len(f.voices.voices) != 1 {
		t.Fatalf("voices persisted = %d; want 1", len(f.voices.voices))
	}
	task, err := f.tasks.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamComplete || task.Result == nil || task.Result.Voice == nil {
		t.Fatalf("task after concurrent delivery = %+v err=%v; want complete", task, err)
	}
}

func TestVoiceFromAudioGroupIsolationAndSilentClipRejection(t *testing.T) {
	ctx := context.Background()
	f := newVoiceFixture(t)

	groupA := uuid.New()
	groupB := uuid.New()
	rawKeyB, keyB := f.addKey(t, "group-b-key")
	_, _ = f.keyRepo.Update(ctx, keyB.ID, SunoAPIKeyInput{Name: keyB.Name, GroupID: &groupB})
	accA := f.addAccount(t, "acc-group-a", 1, "tok-a")
	f.accRepo.accounts[accA.ID].GroupID = &groupA

	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "clip-in-group-a",
		AccountID:    accA.ID,
		APIKeyID:     uuid.New(),
	}})

	// 1. Cross-group API key is forbidden at enqueue time.
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		RequestID:   "req-xgroup",
		Method:      http.MethodPost,
		Path:        "/v0/voices/from-audio",
		ContentType: "application/json",
		BearerToken: rawKeyB,
		Route: &SunoGatewayRoute{
			Operation:  VoiceOperationEnroll,
			VoiceStep:  VoiceStepFromAudio,
			Capability: SunoCapVoiceEnroll,
			VoiceFromAudio: SunoVoiceFromAudioParams{
				AudioID: "clip-in-group-a",
				Name:    "Blocked",
			},
		},
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-group status=%d body=%s; want 403", resp.StatusCode, resp.Body)
	}

	// 2. Instrumental clip with < 1s extracted vocals fails the task cleanly.
	rawKeyA, keyA := f.addKey(t, "group-a-key")
	_, _ = f.keyRepo.Update(ctx, keyA.ID, SunoAPIKeyInput{Name: keyA.Name, GroupID: &groupA})
	f.audio.duration = 0.2
	resp2 := f.uc.Handle(ctx, SunoGatewayRequest{
		RequestID:   "req-silent",
		Method:      http.MethodPost,
		Path:        "/v0/voices/from-audio",
		ContentType: "application/json",
		BearerToken: rawKeyA,
		Route: &SunoGatewayRoute{
			Operation:  VoiceOperationEnroll,
			VoiceStep:  VoiceStepFromAudio,
			Capability: SunoCapVoiceEnroll,
			VoiceFromAudio: SunoVoiceFromAudioParams{
				AudioID:     "clip-in-group-a",
				Name:        "Instrumental",
				VocalStartS: 0,
				VocalEndS:   20,
			},
		},
	})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("enqueue status=%d body=%s", resp2.StatusCode, resp2.Body)
	}
	payload, _ := f.queue.popFromAudio()
	payload.DeadlineAt = time.Now().Add(time.Minute)
	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, payload); err != nil {
		t.Fatalf("ProcessVoiceFromAudio silent: %v", err)
	}
	task, err := f.tasks.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamError {
		t.Fatalf("silent clip task = %+v err=%v; want error", task, err)
	}
}

func TestProcessVoiceFromAudioRespectsFaultCooldownButAllowsCreditsCooldown(t *testing.T) {
	f := newVoiceFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	f.voiceUC.now = func() time.Time { return now }

	rawKey, key := f.addKey(t, "k-vfa-cooldown")
	acc := f.addAccount(t, "acc-owner", 1, "tok-owner")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "clip-cool-1",
		AccountID:    acc.ID,
		APIKeyID:     key.ID,
	}})

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		RequestID:   "req-vfa-cool",
		Method:      http.MethodPost,
		Path:        "/v0/voices/from-audio",
		ContentType: "application/json",
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:  VoiceOperationEnroll,
			VoiceStep:  VoiceStepFromAudio,
			Capability: SunoCapVoiceEnroll,
			VoiceFromAudio: SunoVoiceFromAudioParams{
				AudioID:     "clip-cool-1",
				Name:        "Cooldown Voice",
				VocalStartS: 0,
				VocalEndS:   20,
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueue = %d %s", resp.StatusCode, resp.Body)
	}
	payload, ok := f.queue.popFromAudio()
	if !ok {
		t.Fatal("expected queued voice_from_audio task")
	}
	payload.DeadlineAt = now.Add(10 * time.Minute)

	// 1. Non-credits fault cooldown must requeue without calling ExtractClipVocal.
	_ = f.accRepo.SetCooldown(ctx, acc.ID, now.Add(5*time.Minute), cooldownRateLimited)
	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, payload); err != nil {
		t.Fatalf("ProcessVoiceFromAudio(fault cooldown): %v", err)
	}
	if calls := f.driver.tokensFor("clip-vox-stem"); len(calls) != 0 {
		t.Fatalf("expected 0 ExtractClipVocal calls during fault cooldown, got %v", calls)
	}
	requeued, ok := f.queue.popFromAudio()
	if !ok || requeued.Attempt != 2 {
		t.Fatalf("expected requeued attempt 2, got (%+v, ok=%v)", requeued, ok)
	}

	// 2. Credits-only cooldown (out_of_credits) must allow 0-credit vox-stem extraction to proceed.
	_ = f.accRepo.ClearCooldown(ctx, acc.ID)
	_ = f.accRepo.SetCooldown(ctx, acc.ID, now.Add(5*time.Minute), cooldownOutOfCredits)
	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, requeued); err != nil {
		t.Fatalf("ProcessVoiceFromAudio(credits cooldown): %v", err)
	}
	if calls := f.driver.tokensFor("clip-vox-stem"); len(calls) != 1 {
		t.Fatalf("expected 1 ExtractClipVocal call during out_of_credits cooldown, got %v", calls)
	}
	task, err := f.tasks.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamComplete {
		t.Fatalf("task = %+v err=%v; want complete", task, err)
	}
}

func TestProcessVoiceFromAudioRespectsBindLease(t *testing.T) {
	f := newVoiceFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	f.voiceUC.now = func() time.Time { return now }

	rawKey, key := f.addKey(t, "k-vfa-lease")
	owner := f.addAccount(t, "owner-acc", 1, "tok-owner")
	other := f.addAccount(t, "other-acc", 2, "tok-other")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "clip-lease-1",
		AccountID:    owner.ID,
		APIKeyID:     key.ID,
	}})

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		RequestID:   "req-vfa-lease",
		Method:      http.MethodPost,
		Path:        "/v0/voices/from-audio",
		ContentType: "application/json",
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:  VoiceOperationEnroll,
			VoiceStep:  VoiceStepFromAudio,
			Capability: SunoCapVoiceEnroll,
			VoiceFromAudio: SunoVoiceFromAudioParams{
				AudioID:     "clip-lease-1",
				Name:        "Lease Voice",
				VocalStartS: 0,
				VocalEndS:   20,
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueue = %d %s", resp.StatusCode, resp.Body)
	}
	payload, ok := f.queue.popFromAudio()
	if !ok {
		t.Fatal("expected queued voice_from_audio task")
	}
	payload.DeadlineAt = now.Add(10 * time.Minute)

	// Pre-persist the voice with an active bind lease held by another worker.
	sampleWAV := makeMonoPCM16WAV(12)
	sampleKey := VoiceClipSampleKey(payload.VoiceID, uuid.New())
	_, _ = f.store.Put(ctx, sampleKey, bytes.NewReader(sampleWAV), int64(len(sampleWAV)), "audio/wav")
	if err := f.voices.EnrolClipVoice(ctx, &SunoVoice{
		ID:              payload.VoiceID,
		APIKeyID:        key.ID,
		Source:          VoiceSourceGeneratedClip,
		RootClipID:      "clip-lease-1",
		SampleObjectKey: sampleKey,
		SampleDurationS: 12,
		Name:            "Lease Voice",
		Language:        "en",
		State:           VoiceStateReady,
	}, nil); err != nil {
		t.Fatal(err)
	}
	leaseUntil := now.Add(5 * time.Minute)
	acquired, err := f.voices.AcquireBindLease(ctx, payload.VoiceID, now, leaseUntil)
	if err != nil || !acquired {
		t.Fatalf("AcquireBindLease = %v, %v", acquired, err)
	}

	// While lease is held, ProcessVoiceFromAudio must NOT call cloner or Suno bind; it must requeue.
	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, payload); err != nil {
		t.Fatalf("ProcessVoiceFromAudio while lease held: %v", err)
	}
	if len(f.cloner.calls) != 0 {
		t.Fatalf("cloner calls = %d while bind lease held; want 0", len(f.cloner.calls))
	}
	requeued, ok := f.queue.popFromAudio()
	if !ok || requeued.Attempt != 2 {
		t.Fatalf("expected requeued attempt 2 while lease held, got (%+v, ok=%v)", requeued, ok)
	}

	// Once the lease is released, the retry acquires it and completes cross-account bind on other.
	_ = f.voices.ReleaseBindLease(ctx, payload.VoiceID, leaseUntil)
	if err := f.voiceUC.ProcessVoiceFromAudio(ctx, requeued); err != nil {
		t.Fatalf("ProcessVoiceFromAudio after lease release: %v", err)
	}
	task, err := f.tasks.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamComplete {
		t.Fatalf("task = %+v err=%v; want complete after lease release", task, err)
	}
	if task.AccountID == nil || *task.AccountID != other.ID {
		t.Fatalf("bound account = %v; want %s", task.AccountID, other.ID)
	}
}
