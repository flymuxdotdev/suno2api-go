package data

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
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

	midiBytes := []byte("MThd\x00\x00\x00\x06\x00\x01\x00\x01\x01\xe0MTrk\x00\x00\x00\x04\x00\xff\x2f\x00")
	upload := func(key string) (*biz.SunoUpstreamResponse, error) {
		return drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:          http.MethodPost,
			Path:            "/v0/midi/uploads",
			UploadObjectKey: key,
			AccessToken:     "jwt-1",
			FreshToken: func(_ context.Context) (string, error) {
				return "jwt-refreshed", nil
			},
		})
	}

	// 1. No file, or a file deleted meanwhile, is the client's mistake.
	if resp, err := upload(""); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("no file: err=%v resp=%+v; want 400", err, resp)
	}
	if resp, err := upload("files/missing"); err != nil || resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(resp.Body), "file_not_found") {
		t.Fatalf("deleted file: err=%v resp=%+v; want 400 file_not_found", err, resp)
	}

	// 2. A stored file is uploaded to Suno as "mid", whatever it was called;
	// the file itself stays for the file service to manage.
	store.data["files/f1"] = midiBytes
	resp, err := upload("files/f1")
	if err != nil || resp.StatusCode != http.StatusOK || !s3Uploaded || !finishCalled || gotExt != "mid" {
		t.Fatalf("midi upload failed: err=%v s3=%v finish=%v ext=%q resp=%+v", err, s3Uploaded, finishCalled, gotExt, resp)
	}
	if !strings.Contains(string(resp.Body), `"midi_upload_id":"midi-up-1"`) {
		t.Fatalf("unexpected midi upload response: %s", resp.Body)
	}
	if _, kept := store.data["files/f1"]; !kept {
		t.Fatal("the driver deleted the file; files are the file service's to delete")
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

	// 7. Flattened Simple-mode MIDI Cover body (style from description, empty lyrics,
	//    explicit instrumental=false) must keep make_instrumental=false (vocals preserved).
	gotGenBody = nil
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/uploaded-wav-1/covers",
		Body:        []byte(`{"style":"warm acoustic folk","model":"v6.1","instrumental":false,"controls":{"audio_influence":0.7}}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("simple-mode flattened MIDI cover failed: err=%v resp=%+v", err, resp)
	}
	if gotGenBody["task"] != "cover" || gotGenBody["cover_clip_id"] != "uploaded-wav-1" {
		t.Fatalf("unexpected cover payload: %+v", gotGenBody)
	}
	if gotGenBody["make_instrumental"] != false {
		t.Fatalf("simple-mode MIDI cover must keep make_instrumental=false, got %v", gotGenBody["make_instrumental"])
	}
}

func TestSunoOAuthDriverMIDIUploadErrors(t *testing.T) {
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
	upload := func(body []byte) *biz.SunoUpstreamResponse {
		t.Helper()
		if _, err := store.Put(ctx, "files/x", bytes.NewReader(body), int64(len(body)), "application/octet-stream"); err != nil {
			t.Fatal(err)
		}
		resp, err := drv.Forward(ctx, biz.SunoUpstreamRequest{
			Method: http.MethodPost, Path: "/v0/midi/uploads", UploadObjectKey: "files/x", AccessToken: "jwt-1",
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	if resp := upload(make([]byte, sunoMIDIMaxBytes+1)); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize: %d; want 413", resp.StatusCode)
	}
	initStatus = http.StatusBadRequest
	if resp := upload([]byte("MThd-bad")); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("upstream 400: %d; want 400", resp.StatusCode)
	}
	initStatus, finishStatus = http.StatusOK, http.StatusUnprocessableEntity
	if resp := upload([]byte("MThd-corrupt")); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("upstream 422: %d; want 422", resp.StatusCode)
	}
	initStatus = http.StatusServiceUnavailable
	if resp := upload([]byte("MThd-good")); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("upstream 503: %d; want 503", resp.StatusCode)
	}
	// The driver never deletes the file: retrying on another account reads it.
	if _, kept := store.data["files/x"]; !kept {
		t.Error("the driver deleted the file")
	}
}
