package data

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"
)

func TestSunoOAuthDriverCreateMIDI(t *testing.T) {
	state := "running"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/gen/clip-midi-1/midi" {
			http.NotFound(w, r)
			return
		}
		if state == "running" {
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "running"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": "complete",
			"instruments": []map[string]any{
				{
					"name":    "Fretless Bass",
					"program": 35,
					"is_drum": false,
					"notes": []map[string]any{
						{"pitch": 41, "start": 1.0, "end": 1.5, "velocity": 0.5},
					},
				},
				{
					// Second chunk of same instrument should merge.
					"name":    "Fretless Bass",
					"program": 35,
					"is_drum": false,
					"notes": []map[string]any{
						{"pitch": 38, "start": 2.0, "end": 2.5, "velocity": 0.8},
					},
				},
				{
					"name":    "drums",
					"program": 0,
					"is_drum": true,
					"notes": []map[string]any{
						{"pitch": 36, "start": 0.5, "end": 0.51, "velocity": 1.0},
					},
				},
			},
		})
	}))
	defer srv.Close()

	store := newTestMemObjectStore()
	drv := newTestOAuthDriver(srv.URL, nil)
	drv.store = store

	// 1. Running -> processing.
	res, err := drv.TranscribeMIDI(context.Background(), biz.SunoUpstreamRequest{
		AccessToken: "jwt-1",
	}, "clip-midi-1")
	if err != nil || res == nil || res.Status != "processing" {
		t.Fatalf("expected processing midi response, got err=%v res=%+v", err, res)
	}

	// 2. Complete -> merges instruments, writes valid SMF .mid to ObjectStore, returns object_key.
	state = "complete"
	res, err = drv.TranscribeMIDI(context.Background(), biz.SunoUpstreamRequest{
		AccessToken: "jwt-1",
	}, "clip-midi-1")
	if err != nil || res == nil {
		t.Fatalf("complete midi failed: err=%v res=%+v", err, res)
	}
	if res.Status != "ok" || res.ObjectKey != "clips/clip-midi-1/transcription.mid" || res.NotesObjectKey != "clips/clip-midi-1/notes.json" {
		t.Fatalf("unexpected midi response: %+v", res)
	}
	if len(res.Instruments) != 2 || res.Instruments[0].Name != "Fretless Bass" || res.Instruments[0].NoteCount != 2 || !res.Instruments[1].IsDrum || res.Instruments[1].NoteCount != 1 {
		t.Fatalf("unexpected merged instruments: %+v", res.Instruments)
	}

	// Verify stored bytes start with MThd and contain 3 MTrk chunks (tempo + 2 instruments).
	stored := store.data["clips/clip-midi-1/transcription.mid"]
	if !bytes.HasPrefix(stored, []byte("MThd")) {
		t.Fatalf("stored MIDI missing MThd header: %x", stored[:min(len(stored), 16)])
	}
	if cnt := bytes.Count(stored, []byte("MTrk")); cnt != 3 {
		t.Fatalf("expected 3 MTrk chunks (tempo + 2 tracks), got %d", cnt)
	}

	// Verify stored notes.json preserves merged per-track note events.
	notesRaw, ok := store.data["clips/clip-midi-1/notes.json"]
	if !ok {
		t.Fatal("expected clips/clip-midi-1/notes.json to be written to ObjectStore")
	}
	var notesByTrack [][]biz.SunoMIDINote
	if err := json.Unmarshal(notesRaw, &notesByTrack); err != nil {
		t.Fatalf("unmarshal notes.json: %v", err)
	}
	if len(notesByTrack) != 2 || len(notesByTrack[0]) != 2 || len(notesByTrack[1]) != 1 {
		t.Fatalf("unexpected notesByTrack shape: %+v", notesByTrack)
	}
	if notesByTrack[0][0].Pitch != 41 || notesByTrack[0][1].Pitch != 38 || notesByTrack[0][1].Velocity != 0.8 || notesByTrack[1][0].Pitch != 36 {
		t.Fatalf("unexpected note payloads: %+v", notesByTrack)
	}
}

func TestSunoOAuthDriverTranscribeMIDIRejectsEmptyAndUnknownStates(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	store := newTestMemObjectStore()
	drv := newTestOAuthDriver(srv.URL, nil)
	drv.store = store

	// 1. Empty 2xx JSON -> 502 upstream_error, nothing written to ObjectStore.
	body = `{}`
	if res, err := drv.TranscribeMIDI(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt"}, "clip-empty"); err == nil || res != nil {
		t.Fatalf("empty 2xx midi = (%+v, %v); want upstream error", res, err)
	}
	if len(store.data) != 0 {
		t.Fatalf("expected no MIDI written on empty response, got keys: %v", store.data)
	}

	// 2. Empty state with 0-note instrument track -> 502 upstream_error, nothing written.
	body = `{"instruments":[{"name":"Piano","program":0,"notes":[]}]}`
	if res, err := drv.TranscribeMIDI(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt"}, "clip-empty-track"); err == nil || res != nil {
		t.Fatalf("empty state 0-note track midi = (%+v, %v); want upstream error", res, err)
	}
	if len(store.data) != 0 {
		t.Fatalf("expected no MIDI written on 0-note empty state, got keys: %v", store.data)
	}

	// 3. Unknown non-empty state (even with tracks present) -> processing, nothing written.
	body = `{"state":"postprocessing","instruments":[{"name":"Piano","program":0,"notes":[]}]}`
	res, err := drv.TranscribeMIDI(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt"}, "clip-unknown")
	if err != nil || res == nil || res.Status != "processing" {
		t.Fatalf("unknown state midi = (%+v, %v); want processing", res, err)
	}
	if len(store.data) != 0 {
		t.Fatalf("expected no MIDI written on unknown state, got keys: %v", store.data)
	}
}

func TestSunoOAuthDriverMIDIUploadAndGenerate(t *testing.T) {
	var gotExt string
	var s3Uploaded bool
	var finishCalled bool
	var gotGenBody map[string]any
	var srvURL string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/uploads/midi/":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotExt = body["extension"]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":  "midi-up-1",
				"url": srvURL + "/s3/upload",
				"fields": map[string]string{
					"key":            "midi/midi-up-1.midi",
					"AWSAccessKeyId": "AKIA_TEST",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/s3/upload":
			s3Uploaded = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/api/uploads/midi/midi-up-1/upload-finish/":
			finishCalled = true
			if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer jwt-refreshed" {
				t.Errorf("midi upload-finish Authorization = %q; want Bearer jwt-refreshed", gotAuth)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"upload_id": "midi-up-1",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
		case r.Method == http.MethodPost && r.URL.Path == "/api/generate/v2/":
			_ = json.NewDecoder(r.Body).Decode(&gotGenBody)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"clips": []map[string]any{
					{"id": "clip-from-midi-1", "status": "submitted"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	store := newTestMemObjectStore()
	drv := newTestOAuthDriver(srv.URL, nil)
	drv.store = store
	drv.allowAnyUploadHost = true

	// 1. Unsupported extension -> 400.
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads",
		Body:        []byte(`{"filename":"song.mp3"}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for .mp3, got err=%v resp=%+v", err, resp)
	}

	// 2. Initiate .midi upload -> returns gateway ObjectStore PUT URL (never Suno S3).
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads",
		Body:        []byte(`{"filename":"Melody.MIDI"}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("create midi upload failed: err=%v resp=%+v", err, resp)
	}
	if strings.Contains(string(resp.Body), "suno-uploads.s3.amazonaws.com") || strings.Contains(string(resp.Body), "upload_fields") {
		t.Fatalf("midi upload response leaked upstream S3 details: %s", resp.Body)
	}
	var initOut struct {
		MIDIUploadID string `json:"midi_upload_id"`
		MaxBytes     int    `json:"max_bytes"`
		UploadURL    string `json:"upload_url"`
		ExpiresAt    string `json:"expires_at"`
	}
	if err := json.Unmarshal(resp.Body, &initOut); err != nil {
		t.Fatal(err)
	}
	if initOut.MIDIUploadID == "" || initOut.MaxBytes != sunoMIDIMaxBytes || !strings.Contains(initOut.UploadURL, "uploads/midi/") || initOut.ExpiresAt == "" {
		t.Fatalf("unexpected create midi upload response: %+v", initOut)
	}

	// 3. Complete before uploading file -> 409 upload_not_ready.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads/" + initOut.MIDIUploadID + "/complete",
		AccessToken: "jwt-1",
		FreshToken: func(_ context.Context) (string, error) {
			return "jwt-refreshed", nil
		},
	})
	if err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 before PUT, got err=%v resp=%+v", err, resp)
	}

	// 4. Simulate client PUT into gateway ObjectStore, then complete -> relays to Suno and cleans up temp object.
	objKey := "uploads/midi/" + initOut.MIDIUploadID + ".midi"
	store.data[objKey] = []byte("MThd\x00\x00\x00\x06\x00\x01\x00\x01\x01\xe0MTrk\x00\x00\x00\x04\x00\xff\x2f\x00")
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads/" + initOut.MIDIUploadID + "/complete",
		AccessToken: "jwt-1",
		FreshToken: func(_ context.Context) (string, error) {
			return "jwt-refreshed", nil
		},
	})
	if err != nil || resp.StatusCode != http.StatusOK || !s3Uploaded || !finishCalled || gotExt != "midi" {
		t.Fatalf("complete midi upload failed: err=%v s3=%v finish=%v ext=%q resp=%+v", err, s3Uploaded, finishCalled, gotExt, resp)
	}
	if !strings.Contains(string(resp.Body), `"midi_upload_id":"midi-up-1"`) {
		t.Fatalf("unexpected complete response: %s", resp.Body)
	}
	if _, stillThere := store.data[objKey]; stillThere {
		t.Fatalf("temporary MIDI upload object %s was not deleted", objKey)
	}

	// 5. Complete missing session -> 404.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads/missing/complete",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing upload, got err=%v resp=%+v", err, resp)
	}

	// 6. Generate with midi_upload_id alone (no description, no model) -> simple mode + v6-wild + user_uploaded_midi_id.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"midi_upload_id":"midi-up-1"}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("generate with midi_upload_id failed: err=%v resp=%+v", err, resp)
	}
	if gotGenBody["user_uploaded_midi_id"] != "midi-up-1" {
		t.Fatalf("expected user_uploaded_midi_id=midi-up-1, got %v", gotGenBody["user_uploaded_midi_id"])
	}
	if gotGenBody["mv"] != biz.StudioModelV6Wild {
		t.Fatalf("expected mv=%s, got %v", biz.StudioModelV6Wild, gotGenBody["mv"])
	}
	if gotGenBody["task"] != "agentic_thinking" {
		t.Fatalf("expected task=agentic_thinking, got %v", gotGenBody["task"])
	}
	meta, _ := gotGenBody["metadata"].(map[string]any)
	if meta["create_mode"] != "simple" {
		t.Fatalf("expected metadata.create_mode=simple, got %v", meta["create_mode"])
	}
}

func TestSunoOAuthDriverMIDIUploadCleanupOnPermanentErrors(t *testing.T) {
	ctx := context.Background()

	var (
		initStatus   int
		finishStatus int
		srvURL       string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/uploads/midi/":
			if initStatus != http.StatusOK {
				w.WriteHeader(initStatus)
				_, _ = w.Write([]byte(`{"detail":"upstream error"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "midi-up-x",
				"url":    srvURL + "/s3-upload",
				"fields": map[string]string{"key": "uploads/midi-up-x.mid"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/s3-upload":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/api/uploads/midi/midi-up-x/upload-finish/":
			w.WriteHeader(finishStatus)
			_, _ = w.Write([]byte(`{"detail":"invalid midi"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	store := newTestMemObjectStore()
	drv := newTestOAuthDriver(srv.URL, nil)
	drv.store = store
	drv.allowAnyUploadHost = true

	stageSession := func(t *testing.T, body []byte) (sessionID, objKey string) {
		t.Helper()
		resp, err := drv.Forward(ctx, biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/midi/uploads",
			Body:        []byte(`{"filename":"song.mid"}`),
			AccessToken: "jwt-1",
		})
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("init midi upload failed: err=%v resp=%+v", err, resp)
		}
		var out struct {
			MIDIUploadID string `json:"midi_upload_id"`
		}
		if err := json.Unmarshal(resp.Body, &out); err != nil || out.MIDIUploadID == "" {
			t.Fatalf("unexpected init body: %s", resp.Body)
		}
		objKey = "uploads/midi/" + out.MIDIUploadID + ".mid"
		if _, err := store.Put(ctx, objKey, bytes.NewReader(body), int64(len(body)), "audio/midi"); err != nil {
			t.Fatalf("store.Put: %v", err)
		}
		return out.MIDIUploadID, objKey
	}

	// 1. 413 payload_too_large deletes object and Redis session.
	sid1, key1 := stageSession(t, make([]byte, sunoMIDIMaxBytes+1))
	resp, err := drv.Forward(ctx, biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads/" + sid1 + "/complete",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize complete: err=%v resp=%+v; want 413", err, resp)
	}
	if _, exists := store.data[key1]; exists {
		t.Errorf("oversize MIDI object %s was not deleted", key1)
	}
	if resp2, _ := drv.Forward(ctx, biz.SunoUpstreamRequest{
		Method: http.MethodPost, Path: "/v0/midi/uploads/" + sid1 + "/complete", AccessToken: "jwt-1",
	}); resp2.StatusCode != http.StatusNotFound {
		t.Errorf("expected Redis session deleted after 413, got status %d", resp2.StatusCode)
	}

	// 2. Permanent upstream 400 on /api/uploads/midi/ deletes object and Redis session.
	initStatus = http.StatusBadRequest
	sid2, key2 := stageSession(t, []byte("MThd-bad"))
	resp, err = drv.Forward(ctx, biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads/" + sid2 + "/complete",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("400 init complete: err=%v resp=%+v; want 400", err, resp)
	}
	if _, exists := store.data[key2]; exists {
		t.Errorf("MIDI object %s was not deleted after upstream 400", key2)
	}
	if resp2, _ := drv.Forward(ctx, biz.SunoUpstreamRequest{
		Method: http.MethodPost, Path: "/v0/midi/uploads/" + sid2 + "/complete", AccessToken: "jwt-1",
	}); resp2.StatusCode != http.StatusNotFound {
		t.Errorf("expected Redis session deleted after upstream 400, got status %d", resp2.StatusCode)
	}

	// 3. Permanent upstream 422 on upload-finish deletes object and Redis session.
	initStatus = http.StatusOK
	finishStatus = http.StatusUnprocessableEntity
	sid3, key3 := stageSession(t, []byte("MThd-corrupt"))
	resp, err = drv.Forward(ctx, biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads/" + sid3 + "/complete",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("422 finish complete: err=%v resp=%+v; want 422", err, resp)
	}
	if _, exists := store.data[key3]; exists {
		t.Errorf("MIDI object %s was not deleted after upstream 422", key3)
	}
	if resp2, _ := drv.Forward(ctx, biz.SunoUpstreamRequest{
		Method: http.MethodPost, Path: "/v0/midi/uploads/" + sid3 + "/complete", AccessToken: "jwt-1",
	}); resp2.StatusCode != http.StatusNotFound {
		t.Errorf("expected Redis session deleted after upstream 422, got status %d", resp2.StatusCode)
	}

	// 4. Transient upstream 503 preserves object and Redis session for failover/retry.
	initStatus = http.StatusServiceUnavailable
	sid4, key4 := stageSession(t, []byte("MThd-good"))
	resp, err = drv.Forward(ctx, biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads/" + sid4 + "/complete",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("503 complete: err=%v resp=%+v; want 503", err, resp)
	}
	if _, exists := store.data[key4]; !exists {
		t.Errorf("MIDI object %s should be preserved on transient 503", key4)
	}
}
