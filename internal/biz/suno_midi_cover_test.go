package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMIDICoverFlattening_NonWildModelVsWildModel(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")

	store := newMemObjectStore()
	fileRepo := newMemSunoFileRepo()
	fileUC := NewSunoFileUsecase(fileRepo, store, nil, nil, nil, nil)
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
	f.uc.UseFiles(fileUC)

	// Account 1 ONLY supports v6.1 (chirp-junco) — does NOT have v6-wild!
	accV61 := f.addAccount(t, "acc-v61", 1, "tok-v61")
	f.accRepo.accounts[accV61.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	// Store a valid MIDI source and resource ownership for midi_upload_id.
	midiID := "midi-up-nonwild-1"
	midiBytes := buildMinimalTestMIDI()
	if _, err := store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi"); err != nil {
		t.Fatalf("put source.mid: %v", err)
	}
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    accV61.ID,
		APIKeyID:     key.ID,
	}})

	var (
		uploadCalls int
		coverCalls  int
		coverBodies []map[string]any
		coverPaths  []string
		uploadedKey string
		uploadedWAV []byte
	)
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case req.Method == http.MethodPost && req.Path == "/v0/audio/uploads":
			uploadCalls++
			uploadedKey = req.UploadObjectKey
			rc, err := store.Open(ctx, uploadedKey)
			if err != nil {
				t.Fatalf("open temp rendered wav %q during upload: %v", uploadedKey, err)
			}
			uploadedWAV, _ = io.ReadAll(rc)
			_ = rc.Close()
			return &SunoUpstreamResponse{
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        []byte(`{"id":"uploaded-clip-1","status":"complete"}`),
			}, nil
		case req.Method == http.MethodPost && strings.HasPrefix(req.Path, "/v0/audio/") && strings.HasSuffix(req.Path, "/covers"):
			coverCalls++
			coverPaths = append(coverPaths, req.Path)
			var m map[string]any
			if err := json.Unmarshal(req.Body, &m); err != nil {
				t.Fatalf("unmarshal cover body: %v", err)
			}
			coverBodies = append(coverBodies, m)
			return &SunoUpstreamResponse{
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        []byte(`{"clips":[{"id":"gen-clip-1","status":"submitted"}]}`),
			}, nil
		default:
			t.Fatalf("unexpected upstream request: %s %s body=%s", req.Method, req.Path, req.Body)
			return nil, nil
		}
	}

	// 1. First v6.1 + midi_upload_id request (no explicit audio_influence):
	//    must render WAV, upload once, reclaim temp WAV from ObjectStore, and send Cover with audio_influence=0.7.
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		BearerToken: rawKey,
		Body: []byte(`{
			"midi_upload_id":"` + midiID + `",
			"model":"v6.1",
			"lyrics":"[Verse]\nSinging the exact MIDI melody",
			"style":"dreamy synthpop",
			"negative_style":"heavy metal",
			"title":"MIDI Song",
			"vocal_gender":"female",
			"max_mode":true
		}`),
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6.1",
			RequiredModel: StudioModelV61,
			AffinityMode:  AffinityNone,
			EmitsType:     SunoResourceClip,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("v6.1 midi request failed: status=%d body=%s", resp.StatusCode, resp.Body)
	}
	if uploadCalls != 1 || coverCalls != 1 {
		t.Fatalf("calls = upload:%d cover:%d; want 1/1", uploadCalls, coverCalls)
	}
	if coverPaths[0] != "/v0/audio/uploaded-clip-1/covers" {
		t.Fatalf("cover path = %q; want /v0/audio/uploaded-clip-1/covers", coverPaths[0])
	}
	// Rendered WAV must be valid non-silent WAV and cleaned up immediately after upload.
	assertValidNonSilentWAV(t, uploadedWAV)
	if _, err := store.Stat(ctx, uploadedKey); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected temp rendered WAV %q to be deleted after upload, stat err=%v", uploadedKey, err)
	}
	if len(fileRepo.files) != 0 {
		t.Fatalf("expected temp suno_files row to be cleaned up, got %d rows", len(fileRepo.files))
	}

	// Verify Cover body fields & default audio_influence=0.7.
	body := coverBodies[0]
	if _, hasMIDI := body["midi_upload_id"]; hasMIDI {
		t.Fatalf("cover body must not contain midi_upload_id: %+v", body)
	}
	if body["lyrics"] != "[Verse]\nSinging the exact MIDI melody" ||
		body["style"] != "dreamy synthpop" ||
		body["negative_style"] != "heavy metal" ||
		body["title"] != "MIDI Song" ||
		body["vocal_gender"] != "female" ||
		body["max_mode"] != true ||
		body["instrumental"] != false {
		t.Fatalf("cover body did not preserve original fields: %+v", body)
	}
	ctrls, _ := body["controls"].(map[string]any)
	if ctrls == nil || ctrls["audio_influence"] != 0.7 {
		t.Fatalf("cover controls = %+v; want audio_influence=0.7", ctrls)
	}

	// 2. Second v6.1 + same midi_upload_id in Simple mode (description, no lyrics, no instrumental):
	//    must reuse cached cover_clip_id (no second upload!), map description->style,
	//    explicitly set instrumental=false (keep vocals!), and honor explicit audio_influence=0.45.
	resp2 := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		BearerToken: rawKey,
		Body: []byte(`{
			"midi_upload_id":"` + midiID + `",
			"model":"v6.1",
			"description":"warm acoustic folk",
			"controls":{"audio_influence":0.45,"weirdness":0.2}
		}`),
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6.1",
			RequiredModel: StudioModelV61,
			AffinityMode:  AffinityNone,
			EmitsType:     SunoResourceClip,
		},
	})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("second v6.1 midi request failed: status=%d body=%s", resp2.StatusCode, resp2.Body)
	}
	if uploadCalls != 1 || coverCalls != 2 {
		t.Fatalf("second call should reuse cached upload: upload=%d cover=%d; want 1/2", uploadCalls, coverCalls)
	}
	body2 := coverBodies[1]
	if body2["style"] != "warm acoustic folk" {
		t.Fatalf("description was not mapped to style: %+v", body2)
	}
	if _, hasDesc := body2["description"]; hasDesc {
		t.Fatalf("cover body should strip description after mapping to style: %+v", body2)
	}
	if instr, ok := body2["instrumental"].(bool); !ok || instr {
		t.Fatalf("simple mode cover must explicitly set instrumental=false to keep vocals, got %v (ok=%v)", body2["instrumental"], ok)
	}
	ctrls2, _ := body2["controls"].(map[string]any)
	if ctrls2["audio_influence"] != 0.45 || ctrls2["weirdness"] != 0.2 {
		t.Fatalf("explicit controls not preserved: %+v", ctrls2)
	}

	// 3. Explicit instrumental=true in Simple mode must still be respected.
	resp3 := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		BearerToken: rawKey,
		Body: []byte(`{
			"midi_upload_id":"` + midiID + `",
			"model":"v6.1",
			"description":"solo piano",
			"instrumental":true
		}`),
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6.1",
			RequiredModel: StudioModelV61,
			AffinityMode:  AffinityNone,
			EmitsType:     SunoResourceClip,
		},
	})
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("third v6.1 midi request failed: status=%d body=%s", resp3.StatusCode, resp3.Body)
	}
	if body3 := coverBodies[2]; body3["instrumental"] != true {
		t.Fatalf("explicit instrumental=true was not preserved: %+v", body3)
	}
}

func TestMIDICoverFlattening_WildModelStaysNative(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")

	accWild := f.addAccount(t, "acc-wild", 1, "tok-wild")
	f.accRepo.accounts[accWild.ID].Models = []SunoAccountModel{{Name: "v6-wild", MV: StudioModelV6Wild}}
	midiID := "midi-up-wild-1"
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    accWild.ID,
		APIKeyID:     key.ID,
	}})

	var gotPath string
	var gotBody map[string]any
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		gotPath = req.Path
		_ = json.Unmarshal(req.Body, &gotBody)
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"clips":[{"id":"wild-clip-1","status":"submitted"}]}`),
		}, nil
	}

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		BearerToken: rawKey,
		Body:        []byte(`{"midi_upload_id":"` + midiID + `","model":"v6-wild","lyrics":"hello"}`),
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6-wild",
			RequiredModel: StudioModelV6Wild,
			AffinityMode:  AffinityRequired,
			AffinityType:  SunoResourceMIDIUpload,
			AffinityID:    midiID,
			EmitsType:     SunoResourceClip,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("v6-wild midi request failed: status=%d body=%s", resp.StatusCode, resp.Body)
	}
	if gotPath != "/v0/audio" {
		t.Fatalf("v6-wild path = %q; want native /v0/audio", gotPath)
	}
	if gotBody["midi_upload_id"] != midiID {
		t.Fatalf("v6-wild body lost midi_upload_id: %+v", gotBody)
	}
}

func TestMIDICover_RejectsOversizedStoredSourceMIDI(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")

	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	acc := f.addAccount(t, "acc-v61", 1, "tok-1")
	f.accRepo.accounts[acc.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	midiID := "midi-oversized-1"
	oversized := make([]byte, SunoMIDIUploadMaxBytes+1)
	copy(oversized, buildMinimalTestMIDI())
	_, _ = store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(oversized), int64(len(oversized)), "audio/midi")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    acc.ID,
		APIKeyID:     key.ID,
	}})

	called := false
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		called = true
		return nil, nil
	}

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		BearerToken: rawKey,
		Body:        []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","description":"pop"}`),
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6.1",
			RequiredModel: StudioModelV61,
			EmitsType:     SunoResourceClip,
		},
	})
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized source.mid status = %d body=%s; want 413", resp.StatusCode, resp.Body)
	}
	if called {
		t.Fatal("oversized source.mid must not call upstream")
	}
}

func TestMIDICover_CrossGroupAccessDeniedAndUnknownNotFound(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()

	groupA := uuid.New()
	groupB := uuid.New()

	rawKeyA, keyA := f.addKey(t, "kA")
	f.keyRepo.keys[keyA.ID].GroupID = &groupA
	rawKeyB, keyB := f.addKey(t, "kB")
	f.keyRepo.keys[keyB.ID].GroupID = &groupB

	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	accA := f.addAccount(t, "acc-A", 1, "tok-A")
	f.accRepo.accounts[accA.ID].GroupID = &groupA
	f.accRepo.accounts[accA.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	accB := f.addAccount(t, "acc-B", 1, "tok-B")
	f.accRepo.accounts[accB.ID].GroupID = &groupB
	f.accRepo.accounts[accB.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	midiID := "midi-group-a"
	midiBytes := buildMinimalTestMIDI()
	_, _ = store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    accA.ID,
		APIKeyID:     keyA.ID,
	}})

	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Path == "/v0/audio/uploads" {
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-1"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-1","status":"submitted"}]}`)}, nil
	}

	// Group B key MUST be forbidden from referencing Group A's midi_upload_id on non-wild models.
	respB := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		BearerToken: rawKeyB,
		Body:        []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","description":"pop"}`),
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6.1",
			RequiredModel: StudioModelV61,
			EmitsType:     SunoResourceClip,
		},
	})
	if respB.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-group non-wild MIDI status = %d body=%s; want 403", respB.StatusCode, respB.Body)
	}

	// Unknown midi_upload_id MUST return 404.
	respMissing := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		BearerToken: rawKeyA,
		Body:        []byte(`{"midi_upload_id":"midi-unknown","model":"v6.1","description":"pop"}`),
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6.1",
			RequiredModel: StudioModelV61,
			EmitsType:     SunoResourceClip,
		},
	})
	if respMissing.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown midi_upload_id status = %d body=%s; want 404", respMissing.StatusCode, respMissing.Body)
	}

	// Same-group Group A key MUST succeed.
	respA := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		BearerToken: rawKeyA,
		Body:        []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","description":"pop"}`),
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6.1",
			RequiredModel: StudioModelV61,
			EmitsType:     SunoResourceClip,
		},
	})
	if respA.StatusCode != http.StatusOK {
		t.Fatalf("same-group non-wild MIDI status = %d body=%s; want 200", respA.StatusCode, respA.Body)
	}
}

func TestMIDICover_FinalModelOwnerCheck_AccountMappingAndVoiceMIDI(t *testing.T) {
	ctx := context.Background()

	// Case 1: Account-level model_mapping maps v6 -> v6-wild on accMapped (NOT owner of midiID).
	// accMapped must NOT receive native -wild MIDI and must not be penalized; failover runs Cover on accPlain.
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")
	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	accOwner := f.addAccount(t, "acc-owner", 3, "tok-owner")
	f.accRepo.accounts[accOwner.ID].Models = []SunoAccountModel{{Name: "v6-wild", MV: StudioModelV6Wild}}
	accOwner = f.accRepo.accounts[accOwner.ID]

	accMapped := f.addAccount(t, "acc-mapped", 1, "tok-mapped")
	f.accRepo.accounts[accMapped.ID].Models = []SunoAccountModel{{Name: "v6-wild", MV: StudioModelV6Wild}}
	f.accRepo.accounts[accMapped.ID].ModelMapping = map[string]string{"v6": "v6-wild"}
	accMapped = f.accRepo.accounts[accMapped.ID]

	accPlain := f.addAccount(t, "acc-plain", 2, "tok-plain")
	f.accRepo.accounts[accPlain.ID].Models = []SunoAccountModel{{Name: "v6", MV: StudioModelV6}}
	accPlain = f.accRepo.accounts[accPlain.ID]

	midiID := "midi-mapped-1"
	midiBytes := buildMinimalTestMIDI()
	_, _ = store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    accOwner.ID,
		APIKeyID:     key.ID,
	}})

	var calledAccounts []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		calledAccounts = append(calledAccounts, req.Account.ID)
		if req.Account.ID == accMapped.ID {
			t.Fatalf("non-owning mapped account accMapped must NOT receive native -wild MIDI request")
		}
		if req.Path == "/v0/audio/uploads" {
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-plain-1"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-plain-1","status":"submitted"}]}`)}, nil
	}

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		BearerToken: rawKey,
		Body:        []byte(`{"midi_upload_id":"` + midiID + `","model":"v6","lyrics":"hi"}`),
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6",
			RequiredModel: StudioModelV6,
			EmitsType:     SunoResourceClip,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mapped account failover failed: status=%d body=%s", resp.StatusCode, resp.Body)
	}
	if len(calledAccounts) == 0 || calledAccounts[0] != accPlain.ID {
		t.Fatalf("calledAccounts = %v; want accPlain (%s)", calledAccounts, accPlain.ID)
	}
	if accMapped.FailureCount != 0 {
		t.Fatalf("accMapped should not be penalized for MIDI ownership mismatch, failure_count=%d", accMapped.FailureCount)
	}

	// Case 2: voice + MIDI targeting native -wild on [accNonOwner, accOwner]:
	// accNonOwner must be skipped cleanly and native MIDI sent only to accOwner.
	var nativeCalls []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		nativeCalls = append(nativeCalls, req.Account.ID)
		if req.Path != "/v0/audio" {
			t.Fatalf("expected native /v0/audio for -wild, got %s", req.Path)
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-wild-vox","status":"submitted"}]}`)}, nil
	}
	wildRoute := SunoGatewayRoute{
		Operation:     "generate",
		Capability:    SunoCapVoiceGenerate,
		Model:         "v6-wild",
		RequiredModel: StudioModelV6Wild,
		AffinityMode:  AffinityRequired,
		AffinityType:  SunoResourceVoice,
		AffinityID:    "voice-1",
	}
	run := runWithFailover(ctx, f.uc, []*SunoAccount{accMapped, accOwner}, wildRoute, nil, nil, func(actx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		return f.uc.executeAttempt(actx, f.driver, acc, SunoGatewayRequest{
			Method:        http.MethodPost,
			Path:          "/v0/audio",
			Body:          []byte(`{"midi_upload_id":"` + midiID + `","model":"v6-wild","voice_id":"voice-1","lyrics":"sing"}`),
			Route:         &wildRoute,
			VoicePersonas: map[uuid.UUID]string{accMapped.ID: "p-mapped", accOwner.ID: "p-owner"},
		})
	})
	if !run.Succeeded || run.Account.ID != accOwner.ID {
		t.Fatalf("voice+MIDI wild run = succeeded:%v acc:%v err:%v; want accOwner", run.Succeeded, run.Account, run.LastErr)
	}
	if len(nativeCalls) != 1 || nativeCalls[0] != accOwner.ID {
		t.Fatalf("nativeCalls = %v; want only accOwner (%s)", nativeCalls, accOwner.ID)
	}
}

func TestMIDICover_ConcurrentUploadDeduplication(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")

	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	acc := f.addAccount(t, "acc-v61", 1, "tok-1")
	f.accRepo.accounts[acc.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	midiID := "midi-concurrent-1"
	midiBytes := buildMinimalTestMIDI()
	_, _ = store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    acc.ID,
		APIKeyID:     key.ID,
	}})

	var (
		uploadCalls atomic.Int32
		coverCalls  atomic.Int32
		uploadStart = make(chan struct{}, 5)
		releaseUp   = make(chan struct{})
	)
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch req.Path {
		case "/v0/audio/uploads":
			uploadCalls.Add(1)
			uploadStart <- struct{}{}
			<-releaseUp
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"shared-up-1"}`)}, nil
		default:
			coverCalls.Add(1)
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-1","status":"submitted"}]}`)}, nil
		}
	}

	const workers = 5
	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp := f.uc.Handle(ctx, SunoGatewayRequest{
				Method:      http.MethodPost,
				Path:        "/v0/audio",
				ContentType: "application/json",
				BearerToken: rawKey,
				Body:        []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hello"}`),
				Route: &SunoGatewayRoute{
					Operation:     "generate",
					Capability:    SunoCapAudio,
					Model:         "v6.1",
					RequiredModel: StudioModelV61,
					EmitsType:     SunoResourceClip,
				},
			})
			if resp.StatusCode != http.StatusOK {
				errs <- string(resp.Body)
			}
		}()
	}

	// Wait until the single upload enters the driver, give siblings a moment to join singleflight, then release.
	<-uploadStart
	time.Sleep(40 * time.Millisecond)
	close(releaseUp)
	wg.Wait()
	close(errs)

	for e := range errs {
		t.Fatalf("concurrent request failed: %s", e)
	}
	if got := uploadCalls.Load(); got != 1 {
		t.Fatalf("uploadCalls = %d; want 1 (deduplicated)", got)
	}
	if got := coverCalls.Load(); got != workers {
		t.Fatalf("coverCalls = %d; want %d", got, workers)
	}
}

func TestMIDICover_Precise404CacheInvalidation(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	_, key := f.addKey(t, "k1")

	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	acc := f.addAccount(t, "acc-v61", 1, "tok-1")
	f.accRepo.accounts[acc.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	midiID := "midi-404-cache"
	midiBytes := buildMinimalTestMIDI()
	_, _ = store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    acc.ID,
		APIKeyID:     key.ID,
	}})
	f.uc.writeCachedMIDICoverClip(ctx, midiID, acc.ID, "cached-clip-1")

	route := SunoGatewayRoute{
		Operation:     "generate",
		Capability:    SunoCapAudio,
		Model:         "v6.1",
		RequiredModel: StudioModelV61,
	}

	// Subtest 1: Generic 404 where GET /v0/audio/cached-clip-1 still returns 200 -> MUST keep cache & NOT re-upload.
	uploadCalls := 0
	getCalls := 0
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case req.Method == http.MethodPost && req.Path == "/v0/audio/cached-clip-1/covers":
			return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"route not found"}`)}, nil
		case req.Method == http.MethodGet && req.Path == "/v0/audio/cached-clip-1":
			getCalls++
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"cached-clip-1","status":"complete"}`)}, nil
		case req.Method == http.MethodPost && req.Path == "/v0/audio/uploads":
			uploadCalls++
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"reup-1"}`)}, nil
		default:
			t.Fatalf("unexpected call: %s %s", req.Method, req.Path)
			return nil, nil
		}
	}

	_, status, fe := f.uc.executeAttempt(ctx, f.driver, acc, SunoGatewayRequest{
		Method: http.MethodPost,
		Path:   "/v0/audio",
		Body:   []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
		Route:  &route,
	})
	if fe == nil || status != http.StatusNotFound {
		t.Fatalf("expected 404 error, got status=%d fe=%v", status, fe)
	}
	if getCalls != 1 || uploadCalls != 0 {
		t.Fatalf("getCalls=%d uploadCalls=%d; want 1/0", getCalls, uploadCalls)
	}
	if cached := f.uc.readCachedMIDICoverClip(ctx, midiID, acc.ID); cached != "cached-clip-1" {
		t.Fatalf("valid cache was erroneously deleted: got %q", cached)
	}

	// Subtest 2: Persona 404 -> MUST keep cache & NOT call GET or re-upload.
	getCalls = 0
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Method == http.MethodPost && req.Path == "/v0/audio/cached-clip-1/covers" {
			return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"We couldn't find that persona. (Invalid request. vox_persona not found.)"}`)}, nil
		}
		t.Fatalf("unexpected extra call on persona 404: %s %s", req.Method, req.Path)
		return nil, nil
	}
	_, _, _ = f.uc.executeAttempt(ctx, f.driver, acc, SunoGatewayRequest{
		Method: http.MethodPost,
		Path:   "/v0/audio",
		Body:   []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
		Route:  &route,
	})
	if cached := f.uc.readCachedMIDICoverClip(ctx, midiID, acc.ID); cached != "cached-clip-1" {
		t.Fatalf("valid cache was deleted on persona 404: got %q", cached)
	}

	// Subtest 3: Arbitrary probe 404 (e.g. proxy/endpoint 404 without clip-not-found) -> MUST keep cache & NOT re-upload.
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case req.Method == http.MethodPost && req.Path == "/v0/audio/cached-clip-1/covers":
			return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"not found"}`)}, nil
		case req.Method == http.MethodGet && req.Path == "/v0/audio/cached-clip-1":
			return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"endpoint not found"}`)}, nil
		default:
			t.Fatalf("unexpected call on arbitrary probe 404: %s %s", req.Method, req.Path)
			return nil, nil
		}
	}
	_, status, fe = f.uc.executeAttempt(ctx, f.driver, acc, SunoGatewayRequest{
		Method: http.MethodPost,
		Path:   "/v0/audio",
		Body:   []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
		Route:  &route,
	})
	if fe == nil || status != http.StatusNotFound {
		t.Fatalf("expected 404 on arbitrary probe 404, got status=%d fe=%v", status, fe)
	}
	if cached := f.uc.readCachedMIDICoverClip(ctx, midiID, acc.ID); cached != "cached-clip-1" {
		t.Fatalf("valid cache was deleted on arbitrary probe 404: got %q", cached)
	}

	// Subtest 4: Confirmed gone clip (GET /v0/audio/cached-clip-1 returns "Audio clip not found") -> evicts cache, re-uploads once, retries Cover.
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case req.Method == http.MethodPost && req.Path == "/v0/audio/cached-clip-1/covers":
			return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"not found"}`)}, nil
		case req.Method == http.MethodGet && req.Path == "/v0/audio/cached-clip-1":
			return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"Audio clip not found","code":"not_found"}`)}, nil
		case req.Method == http.MethodPost && req.Path == "/v0/audio/uploads":
			uploadCalls++
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"reup-clip-2"}`)}, nil
		case req.Method == http.MethodPost && req.Path == "/v0/audio/reup-clip-2/covers":
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-retry-ok","status":"submitted"}]}`)}, nil
		default:
			t.Fatalf("unexpected call: %s %s", req.Method, req.Path)
			return nil, nil
		}
	}
	resp, status, fe := f.uc.executeAttempt(ctx, f.driver, acc, SunoGatewayRequest{
		Method: http.MethodPost,
		Path:   "/v0/audio",
		Body:   []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
		Route:  &route,
	})
	if fe != nil || status != http.StatusOK || resp == nil {
		t.Fatalf("expected recovery after confirmed 404, got status=%d fe=%v", status, fe)
	}
	if uploadCalls != 1 {
		t.Fatalf("uploadCalls = %d; want 1", uploadCalls)
	}
	if cached := f.uc.readCachedMIDICoverClip(ctx, midiID, acc.ID); cached != "reup-clip-2" {
		t.Fatalf("cache was not updated to reup-clip-2: got %q", cached)
	}

	// Subtest 5: Late stale 404 race — request read "stale-old" before another
	// worker already refreshed cache to "fresh-new". The late 404 must NOT delete
	// "fresh-new" or trigger a re-upload; it must retry Cover using "fresh-new".
	f.uc.writeCachedMIDICoverClip(ctx, midiID, acc.ID, "stale-old")
	uploadCalls = 0
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case req.Method == http.MethodPost && req.Path == "/v0/audio/stale-old/covers":
			// Simulate a sibling worker having refreshed the cache while this request was in flight.
			f.uc.writeCachedMIDICoverClip(ctx, midiID, acc.ID, "fresh-new")
			return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"Audio clip not found"}`)}, nil
		case req.Method == http.MethodPost && req.Path == "/v0/audio/fresh-new/covers":
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-fresh-ok","status":"submitted"}]}`)}, nil
		case req.Method == http.MethodPost && req.Path == "/v0/audio/uploads":
			uploadCalls++
			t.Fatal("late stale 404 must NOT re-upload when cache already holds fresh-new")
			return nil, nil
		default:
			t.Fatalf("unexpected call: %s %s", req.Method, req.Path)
			return nil, nil
		}
	}
	resp, status, fe = f.uc.executeAttempt(ctx, f.driver, acc, SunoGatewayRequest{
		Method: http.MethodPost,
		Path:   "/v0/audio",
		Body:   []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
		Route:  &route,
	})
	if fe != nil || status != http.StatusOK || resp == nil {
		t.Fatalf("late stale 404 failed to reuse fresh-new: status=%d fe=%v", status, fe)
	}
	if uploadCalls != 0 {
		t.Fatalf("uploadCalls = %d; want 0", uploadCalls)
	}
	if cached := f.uc.readCachedMIDICoverClip(ctx, midiID, acc.ID); cached != "fresh-new" {
		t.Fatalf("cache was overwritten from fresh-new: got %q", cached)
	}
}

func TestMIDICover_FreeUploadFailuresIsolatedFromPaidSubmitAndGenerateBlock(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	_, key := f.addKey(t, "k1")

	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	acc1 := f.addAccount(t, "acc-1", 1, "tok-1")
	acc1.Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}
	acc2 := f.addAccount(t, "acc-2", 2, "tok-2")
	acc2.Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	midiID := "midi-isolate-1"
	midiBytes := buildMinimalTestMIDI()
	_, _ = store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    acc1.ID,
		APIKeyID:     key.ID,
	}})

	route := SunoGatewayRoute{
		Operation:     "generate",
		Capability:    SunoCapAudio,
		Model:         "v6.1",
		RequiredModel: StudioModelV61,
	}

	// Subtest 1: 0-credit upload hits transport error on acc1 under a leased delivery with beginSubmission.
	// Must NOT become submit_unknown, must release submission fence, and must fail over to acc2.
	leasedCtx := WithDeliveryLease(ctx, &BackgroundJob{ID: uuid.New(), Token: "lease-1"})
	fenceBegan := 0
	fenceReleased := 0
	deps := f.uc.failoverDeps()
	deps.beginSubmission = func(context.Context) (bool, error) {
		fenceBegan++
		return true, nil
	}
	deps.releaseSubmission = func(context.Context) error {
		fenceReleased++
		return nil
	}
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == acc1.ID && req.Path == "/v0/audio/uploads" {
			return nil, ErrSunoTransport
		}
		if req.Path == "/v0/audio/uploads" {
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-acc2"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-acc2","status":"submitted"}]}`)}, nil
	}

	run := executeFailover(leasedCtx, deps, []*SunoAccount{acc1, acc2}, route, nil, nil, func(actx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		return f.uc.executeAttempt(actx, f.driver, acc, SunoGatewayRequest{
			Method: http.MethodPost,
			Path:   "/v0/audio",
			Body:   []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
			Route:  &route,
		})
	})
	if !run.Succeeded || run.Account.ID != acc2.ID || run.SawSubmitUnknown || run.SawChargedFailure {
		t.Fatalf("upload transport failover failed: succeeded=%v acc=%v unknown=%v charged=%v err=%v",
			run.Succeeded, run.Account, run.SawSubmitUnknown, run.SawChargedFailure, run.LastErr)
	}
	if fenceBegan != 2 || fenceReleased != 1 {
		t.Fatalf("fence began=%d released=%d; want 2/1", fenceBegan, fenceReleased)
	}

	// Subtest 2: 0-credit upload hits 403 planLacksFeature on acc1.
	// Must block "upload" on acc1, MUST NOT block "generate" on acc1, and must fail over to acc2.
	f2 := newGatewayFixture()
	_, key2 := f2.addKey(t, "k2")
	store2 := newMemObjectStore()
	f2.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store2, f2.accRepo, f2.tokens, nil, []SunoDriver{f2.driver})
	bAcc1 := f2.addAccount(t, "b-acc-1", 1, "tok-1")
	bAcc1.Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}
	bAcc2 := f2.addAccount(t, "b-acc-2", 2, "tok-2")
	bAcc2.Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}
	_, _ = store2.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	_ = f2.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    bAcc1.ID,
		APIKeyID:     key2.ID,
	}})

	f2.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == bAcc1.ID && req.Path == "/v0/audio/uploads" {
			return &SunoUpstreamResponse{
				StatusCode: http.StatusForbidden,
				Body:       []byte(`{"error":"This feature isn't available on your current plan."}`),
			}, nil
		}
		if req.Path == "/v0/audio/uploads" {
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-b2"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-b2","status":"submitted"}]}`)}, nil
	}

	run2 := runWithFailover(ctx, f2.uc, []*SunoAccount{bAcc1, bAcc2}, route, nil, nil, func(actx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		return f2.uc.executeAttempt(actx, f2.driver, acc, SunoGatewayRequest{
			Method: http.MethodPost,
			Path:   "/v0/audio",
			Body:   []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
			Route:  &route,
		})
	})
	if !run2.Succeeded || run2.Account.ID != bAcc2.ID {
		t.Fatalf("upload 403 failover failed: succeeded=%v acc=%v err=%v", run2.Succeeded, run2.Account, run2.LastErr)
	}
	ops, _ := f2.stateRepo.UnsupportedOperations(ctx, bAcc1.ID)
	hasUpload := false
	hasGenerate := false
	for _, op := range ops {
		if op == SunoOperationUpload {
			hasUpload = true
		}
		if op == "generate" {
			hasGenerate = true
		}
	}
	if !hasUpload || hasGenerate {
		t.Fatalf("bAcc1 unsupported ops = %v; want upload blocked and generate NOT blocked", ops)
	}
}

type failPutObjectStore struct {
	ObjectStore
	failPrefix string
}

func (s *failPutObjectStore) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*ObjectInfo, error) {
	if strings.HasPrefix(key, s.failPrefix) {
		return nil, errors.New("simulated storage put failure")
	}
	return s.ObjectStore.Put(ctx, key, r, size, contentType)
}

func TestProcessMIDIUploadPersistsSourceAndHandlesPersistenceFailure(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	_, key := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc-wild", 1, "tok-wild")
	acc.Models = []SunoAccountModel{{Name: "v6-wild", MV: StudioModelV6Wild}}

	store := newMemObjectStore()
	fileRepo := newMemSunoFileRepo()
	fileUC := NewSunoFileUsecase(fileRepo, store, nil, nil, nil, nil)
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
	f.uc.UseFiles(fileUC)

	midiBytes := buildMinimalTestMIDI()
	fileID := uuid.New()
	fileObjKey := "files/" + fileID.String()
	_, _ = store.Put(ctx, fileObjKey, bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	fileRepo.files[fileID] = &SunoFile{
		ID:        fileID,
		Status:    SunoFileReady,
		ObjectKey: fileObjKey,
		Size:      int64(len(midiBytes)),
	}

	taskID := uuid.New()
	_ = taskRepo.Create(ctx, &SunoTask{
		ID:        taskID,
		RequestID: "req-midi-up",
		APIKeyID:  key.ID,
		Operation: SunoOperationMIDIUpload,
		Status:    ClipUpstreamSubmitted,
	})

	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"midi_upload_id":"mu-saved-1"}`),
		}, nil
	}

	if err := f.uc.ProcessMIDIUpload(ctx, SunoMIDIUploadPayload{
		RequestID: "req-midi-up",
		TaskID:    taskID,
		APIKeyID:  key.ID,
		FileID:    fileID,
		Route: SunoGatewayRoute{
			Operation:     SunoOperationMIDIUpload,
			Capability:    SunoCapUpload,
			RequiredModel: StudioModelV6Wild,
			FixedModel:    true,
			FreeCredits:   true,
		},
		StartedAt:  time.Now().UTC(),
		DeadlineAt: time.Now().UTC().Add(time.Minute),
	}); err != nil {
		t.Fatalf("ProcessMIDIUpload: %v", err)
	}

	rc, err := store.Open(ctx, midiUploadSourceObjectKey("mu-saved-1"))
	if err != nil {
		t.Fatalf("expected source.mid to be persisted for mu-saved-1: %v", err)
	}
	saved, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(saved, midiBytes) {
		t.Fatalf("persisted source.mid mismatch (len=%d want=%d)", len(saved), len(midiBytes))
	}

	// Failure case: if storing source.mid fails, ProcessMIDIUpload must NOT silently report complete.
	failingStore := &failPutObjectStore{ObjectStore: store, failPrefix: "midi_uploads/"}
	f.uc.pipeline.store = failingStore
	taskID2 := uuid.New()
	_ = taskRepo.Create(ctx, &SunoTask{
		ID:        taskID2,
		RequestID: "req-midi-up-fail",
		APIKeyID:  key.ID,
		Operation: SunoOperationMIDIUpload,
		Status:    ClipUpstreamSubmitted,
	})
	err = f.uc.ProcessMIDIUpload(ctx, SunoMIDIUploadPayload{
		RequestID: "req-midi-up-fail",
		TaskID:    taskID2,
		APIKeyID:  key.ID,
		FileID:    fileID,
		Route: SunoGatewayRoute{
			Operation:     SunoOperationMIDIUpload,
			Capability:    SunoCapUpload,
			RequiredModel: StudioModelV6Wild,
			FixedModel:    true,
			FreeCredits:   true,
		},
		StartedAt:  time.Now().UTC(),
		DeadlineAt: time.Now().UTC().Add(time.Minute),
	})
	if err == nil {
		t.Fatal("expected error when persistMIDIUploadSource fails, got nil")
	}
	task2, _ := taskRepo.Get(ctx, taskID2)
	if task2.Status == ClipUpstreamComplete {
		t.Fatalf("task2 must NOT be marked complete when source copy persistence fails")
	}
}

func TestSunoFileTempObjectReclaimedByPurgeExpired(t *testing.T) {
	ctx := context.Background()
	store := newMemObjectStore()
	repo := newMemSunoFileRepo()
	now := time.Now().UTC()
	uc := NewSunoFileUsecase(repo, store, nil, nil, nil, nil)
	uc.now = func() time.Time { return now }

	// Simulate a rendered temp WAV reserved before upload whose worker crashed before ReleaseTempObject.
	tmp, err := uc.ReserveTempObject(ctx, "midi-crashed.wav")
	if err != nil {
		t.Fatalf("ReserveTempObject: %v", err)
	}
	if _, err := store.Put(ctx, tmp.ObjectKey, bytes.NewReader([]byte("RIFF-wav")), 8, "audio/wav"); err != nil {
		t.Fatalf("put temp wav: %v", err)
	}

	// Before abandon window: PurgeExpired must leave active temp object intact.
	if n, err := uc.PurgeExpired(ctx); err != nil || n != 0 {
		t.Fatalf("early PurgeExpired = (%d, %v); want (0, nil)", n, err)
	}

	// After sunoFileUploadAbandonAfter: PurgeExpired must delete both ObjectStore WAV and DB row.
	now = now.Add(sunoFileUploadAbandonAfter + time.Minute)
	if n, err := uc.PurgeExpired(ctx); err != nil || n != 1 {
		t.Fatalf("expired PurgeExpired = (%d, %v); want (1, nil)", n, err)
	}
	if _, err := store.Stat(ctx, tmp.ObjectKey); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected temp WAV to be purged from ObjectStore, stat err=%v", err)
	}
	if len(repo.files) != 0 {
		t.Fatalf("expected temp file row to be deleted, got %d rows", len(repo.files))
	}
}

type spyRenderObjectStore struct {
	ObjectStore
	openCalls atomic.Int32
	putCalls  atomic.Int32
}

func (s *spyRenderObjectStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	s.openCalls.Add(1)
	return s.ObjectStore.Open(ctx, key)
}

func (s *spyRenderObjectStore) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*ObjectInfo, error) {
	s.putCalls.Add(1)
	return s.ObjectStore.Put(ctx, key, r, size, contentType)
}

func TestMIDICover_RenderSemaphoreGuardsBeforeStoreOpenAndPut(t *testing.T) {
	f := newGatewayFixture()
	baseStore := newMemObjectStore()
	midiID := "midi-sem-guard"
	midiBytes := buildMinimalTestMIDI()
	_, _ = baseStore.Put(context.Background(), midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	spy := &spyRenderObjectStore{ObjectStore: baseStore}
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, spy, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	// Occupy all render semaphore slots.
	for i := 0; i < midiRenderMaxConcurrency; i++ {
		midiRenderSem <- struct{}{}
	}
	defer func() {
		for i := 0; i < midiRenderMaxConcurrency; i++ {
			<-midiRenderSem
		}
	}()

	waitCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, _, fe := f.uc.renderTempMIDIWAV(waitCtx, midiID)
	if fe == nil || !errors.Is(fe.Cause, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded waiting for render slot, got fe=%+v", fe)
	}
	if spy.openCalls.Load() != 0 || spy.putCalls.Load() != 0 {
		t.Fatalf("semaphore must block before store.Open/Put: open=%d put=%d", spy.openCalls.Load(), spy.putCalls.Load())
	}
}

func TestMIDICover_SharedUploadFailureCountedOnce(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")

	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	acc1 := f.addAccount(t, "acc-1", 1, "tok-1")
	f.accRepo.accounts[acc1.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}
	f.tokens.refresh[acc1.ID] = "tok-1-refreshed"
	acc2 := f.addAccount(t, "acc-2", 2, "tok-2")
	f.accRepo.accounts[acc2.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	midiID := "midi-shared-401"
	midiBytes := buildMinimalTestMIDI()
	_, _ = store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    acc1.ID,
		APIKeyID:     key.ID,
	}})

	var (
		acc1UploadCalls atomic.Int32
		started         = make(chan struct{}, 5)
		release         = make(chan struct{})
	)
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == acc1.ID && req.Path == "/v0/audio/uploads" {
			n := acc1UploadCalls.Add(1)
			if n == 1 {
				started <- struct{}{}
				<-release
			}
			// Always 401 (even after forced token refresh) -> triggers EffectAuthStrike.
			return &SunoUpstreamResponse{StatusCode: http.StatusUnauthorized, Body: []byte(`{"error":"unauthorized"}`)}, nil
		}
		if req.Path == "/v0/audio/uploads" {
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-acc2"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-acc2","status":"submitted"}]}`)}, nil
	}

	// TokenRefusalThreshold defaults to 3: 5 concurrent waiters sharing ONE 401
	// on acc1 MUST record only 1 strike and 1 failure (NOT 5, which would falsely
	// mark acc1 as error).
	const workers = 5
	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp := f.uc.Handle(ctx, SunoGatewayRequest{
				Method:      http.MethodPost,
				Path:        "/v0/audio",
				ContentType: "application/json",
				BearerToken: rawKey,
				Body:        []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
				Route: &SunoGatewayRoute{
					Operation:     "generate",
					Capability:    SunoCapAudio,
					Model:         "v6.1",
					RequiredModel: StudioModelV61,
					EmitsType:     SunoResourceClip,
				},
			})
			if resp.StatusCode != http.StatusOK {
				errs <- string(resp.Body)
			}
		}()
	}

	<-started
	time.Sleep(40 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("failover request failed: %s", e)
	}

	storedAcc1, _ := f.accRepo.Get(ctx, acc1.ID)
	if storedAcc1.FailureCount != 1 {
		t.Fatalf("acc1 FailureCount = %d; want 1 (shared failure must not multiply across waiters)", storedAcc1.FailureCount)
	}
	if storedAcc1.Status != SunoAccountStatusActive {
		t.Fatalf("acc1 Status = %q; want active (1 auth strike must not trip threshold=3)", storedAcc1.Status)
	}
}

func TestMIDICover_SubmissionFenceDeferredUntilPaidCoverSubmit(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	_, key := f.addKey(t, "k1")

	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	acc1 := f.addAccount(t, "acc-1", 1, "tok-1")
	f.accRepo.accounts[acc1.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}
	acc2 := f.addAccount(t, "acc-2", 2, "tok-2")
	f.accRepo.accounts[acc2.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	midiID := "midi-fence-defer"
	midiBytes := buildMinimalTestMIDI()
	_, _ = store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    acc1.ID,
		APIKeyID:     key.ID,
	}})

	route := SunoGatewayRoute{
		Operation:     "generate",
		Capability:    SunoCapAudio,
		Model:         "v6.1",
		RequiredModel: StudioModelV61,
	}

	// Subtest 1: Upload fails on acc1, succeeds on acc2, then paid Cover runs on acc2.
	// Fence MUST stay unarmed during both uploads and only arm right before paid Cover!
	var (
		fenceArmed   bool
		fenceBegan   int
		fenceRelease int
	)
	deps := f.uc.failoverDeps()
	deps.deferBeginSubmission = true
	deps.beginSubmission = func(context.Context) (bool, error) {
		fenceArmed = true
		fenceBegan++
		return true, nil
	}
	deps.releaseSubmission = func(context.Context) error {
		fenceArmed = false
		fenceRelease++
		return nil
	}

	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case req.Path == "/v0/audio/uploads":
			if fenceArmed {
				t.Fatalf("submission fence MUST NOT be armed during free audio upload on %s", req.Account.Name)
			}
			if req.Account.ID == acc1.ID {
				return nil, ErrSunoTransport
			}
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-acc2"}`)}, nil
		case strings.HasSuffix(req.Path, "/covers"):
			if !fenceArmed {
				t.Fatal("submission fence MUST be armed before paid Cover POST")
			}
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-ok","status":"submitted"}]}`)}, nil
		default:
			t.Fatalf("unexpected call: %s %s", req.Method, req.Path)
			return nil, nil
		}
	}

	leasedCtx := WithDeliveryLease(ctx, &BackgroundJob{ID: uuid.New(), Token: "lease-defer"})
	run := executeFailover(leasedCtx, deps, []*SunoAccount{acc1, acc2}, route, nil, nil, func(actx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		return f.uc.executeAttempt(actx, f.driver, acc, SunoGatewayRequest{
			Method: http.MethodPost,
			Path:   "/v0/audio",
			Body:   []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
			Route:  &route,
		})
	})
	if !run.Succeeded || run.Account.ID != acc2.ID || run.SawSubmitUnknown {
		t.Fatalf("deferred fence run failed: succeeded=%v acc=%v unknown=%v err=%v", run.Succeeded, run.Account, run.SawSubmitUnknown, run.LastErr)
	}
	if fenceBegan != 1 || fenceRelease != 0 {
		t.Fatalf("fence began=%d released=%d; want 1/0 (only armed once right before paid Cover)", fenceBegan, fenceRelease)
	}

	// Subtest 2: Cached clip confirmed 404 on first Cover -> fence MUST be released
	// before free re-upload, and re-armed before second paid Cover!
	f.uc.writeCachedMIDICoverClip(ctx, midiID, acc2.ID, "stale-fence-clip")
	fenceArmed, fenceBegan, fenceRelease = false, 0, 0
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case req.Method == http.MethodPost && req.Path == "/v0/audio/stale-fence-clip/covers":
			if !fenceArmed {
				t.Fatal("fence must be armed before first paid Cover")
			}
			return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"Audio clip not found"}`)}, nil
		case req.Method == http.MethodPost && req.Path == "/v0/audio/uploads":
			if fenceArmed {
				t.Fatal("fence must be released before free re-upload")
			}
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"fresh-fence-clip"}`)}, nil
		case req.Method == http.MethodPost && req.Path == "/v0/audio/fresh-fence-clip/covers":
			if !fenceArmed {
				t.Fatal("fence must be re-armed before second paid Cover")
			}
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"clips":[{"id":"c-ok-2","status":"submitted"}]}`)}, nil
		default:
			t.Fatalf("unexpected call: %s %s", req.Method, req.Path)
			return nil, nil
		}
	}
	run2 := executeFailover(leasedCtx, deps, []*SunoAccount{acc2}, route, nil, nil, func(actx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		return f.uc.executeAttempt(actx, f.driver, acc, SunoGatewayRequest{
			Method: http.MethodPost,
			Path:   "/v0/audio",
			Body:   []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","lyrics":"hi"}`),
			Route:  &route,
		})
	})
	if !run2.Succeeded || fenceBegan != 2 || fenceRelease != 1 {
		t.Fatalf("404 retry fence = succeeded:%v began:%d released:%d; want true/2/1", run2.Succeeded, fenceBegan, fenceRelease)
	}
}

func TestMIDICover_DeletedAccountDeniesGroupedKeyEvenAfterKeyMoved(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()

	groupA := uuid.New()
	groupB := uuid.New()

	// Key K was originally in Group A and uploaded midiID on accA (Group A).
	rawKeyMoved, keyMoved := f.addKey(t, "k-moved")
	f.keyRepo.keys[keyMoved.ID].GroupID = &groupA

	rawKeyB, keyB := f.addKey(t, "k-B")
	f.keyRepo.keys[keyB.ID].GroupID = &groupB

	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	accA := f.addAccount(t, "acc-A", 1, "tok-A")
	f.accRepo.accounts[accA.ID].GroupID = &groupA
	accB := f.addAccount(t, "acc-B", 1, "tok-B")
	f.accRepo.accounts[accB.ID].GroupID = &groupB
	f.accRepo.accounts[accB.ID].Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	midiID := "midi-deleted-owner"
	midiBytes := buildMinimalTestMIDI()
	_, _ = store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi")
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   midiID,
		AccountID:    accA.ID,
		APIKeyID:     keyMoved.ID,
	}})

	// Delete accA and move keyMoved to Group B: neither keyMoved nor any Group B key
	// may access the old Group A MIDI upload.
	_ = f.accRepo.Delete(ctx, accA.ID)
	f.keyRepo.keys[keyMoved.ID].GroupID = &groupB

	for _, tc := range []struct {
		name string
		key  string
	}{
		{"moved uploader key in group B", rawKeyMoved},
		{"other key in group B", rawKeyB},
	} {
		resp := f.uc.Handle(ctx, SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			ContentType: "application/json",
			BearerToken: tc.key,
			Body:        []byte(`{"midi_upload_id":"` + midiID + `","model":"v6.1","description":"pop"}`),
			Route: &SunoGatewayRoute{
				Operation:     "generate",
				Capability:    SunoCapAudio,
				Model:         "v6.1",
				RequiredModel: StudioModelV61,
				EmitsType:     SunoResourceClip,
			},
		})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: status = %d body=%s; want 403", tc.name, resp.StatusCode, resp.Body)
		}
	}
}
