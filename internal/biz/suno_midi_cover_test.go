package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMIDICoverFlattening_NonWildModelVsWildModel(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")

	store := newMemObjectStore()
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	// Account 1 ONLY supports v6.1 (chirp-junco) — does NOT have v6-wild!
	accV61 := f.addAccount(t, "acc-v61", 1, "tok-v61")
	accV61.Models = []SunoAccountModel{{Name: "v6.1", MV: StudioModelV61}}

	// Store a valid MIDI source under the canonical key for midi_upload_id.
	midiID := "midi-up-nonwild-1"
	midiBytes := buildMinimalTestMIDI()
	if _, err := store.Put(ctx, midiUploadSourceObjectKey(midiID), bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi"); err != nil {
		t.Fatalf("put source.mid: %v", err)
	}

	var (
		uploadCalls int
		coverCalls  int
		coverBodies []map[string]any
		coverPaths  []string
		uploadedKey string
	)
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case req.Method == http.MethodPost && req.Path == "/v0/audio/uploads":
			uploadCalls++
			uploadedKey = req.UploadObjectKey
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
	//    must render WAV, upload once, and send Cover with audio_influence=0.7.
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
	// Verify rendered WAV stored in ObjectStore is valid non-silent WAV.
	if uploadedKey != midiUploadRenderedWAVKey(midiID) {
		t.Fatalf("uploaded key = %q; want %q", uploadedKey, midiUploadRenderedWAVKey(midiID))
	}
	wavRC, err := store.Open(ctx, uploadedKey)
	if err != nil {
		t.Fatalf("open rendered wav: %v", err)
	}
	wavBytes, _ := io.ReadAll(wavRC)
	_ = wavRC.Close()
	assertValidNonSilentWAV(t, wavBytes)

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
		body["max_mode"] != true {
		t.Fatalf("cover body did not preserve original fields: %+v", body)
	}
	ctrls, _ := body["controls"].(map[string]any)
	if ctrls == nil || ctrls["audio_influence"] != 0.7 {
		t.Fatalf("cover controls = %+v; want audio_influence=0.7", ctrls)
	}

	// 2. Second v6.1 + same midi_upload_id with explicit audio_influence=0.45 and simple description:
	//    must reuse cached cover_clip_id (no second upload!) and honor 0.45.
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
	ctrls2, _ := body2["controls"].(map[string]any)
	if ctrls2["audio_influence"] != 0.45 || ctrls2["weirdness"] != 0.2 {
		t.Fatalf("explicit controls not preserved: %+v", ctrls2)
	}
}

func TestMIDICoverFlattening_WildModelStaysNative(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")

	accWild := f.addAccount(t, "acc-wild", 1, "tok-wild")
	accWild.Models = []SunoAccountModel{{Name: "v6-wild", MV: StudioModelV6Wild}}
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

func TestProcessMIDIUploadPersistsSourceForNonWildCover(t *testing.T) {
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
}
