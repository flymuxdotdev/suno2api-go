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
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/clip-midi-1/midi",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(resp.Body), `"status":"processing"`) {
		t.Fatalf("expected processing midi response, got err=%v resp=%+v", err, resp)
	}

	// 2. Complete -> merges instruments, writes valid SMF .mid to ObjectStore, returns presigned URL.
	state = "complete"
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/clip-midi-1/midi",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("complete midi failed: err=%v resp=%+v", err, resp)
	}
	var out struct {
		Status      string `json:"status"`
		URL         string `json:"url"`
		ExpiresAt   string `json:"expires_at"`
		Instruments []struct {
			Name      string `json:"name"`
			Program   int    `json:"program"`
			IsDrum    bool   `json:"is_drum"`
			NoteCount int    `json:"note_count"`
		} `json:"instruments"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Status != "ok" || !strings.Contains(out.URL, "clips/clip-midi-1/transcription.mid") || out.ExpiresAt == "" {
		t.Fatalf("unexpected midi response: %+v", out)
	}
	if len(out.Instruments) != 2 || out.Instruments[0].Name != "Fretless Bass" || out.Instruments[0].NoteCount != 2 || !out.Instruments[1].IsDrum || out.Instruments[1].NoteCount != 1 {
		t.Fatalf("unexpected merged instruments: %+v", out.Instruments)
	}

	// Verify stored bytes start with MThd and contain 3 MTrk chunks (tempo + 2 instruments).
	stored := store.data["clips/clip-midi-1/transcription.mid"]
	if !bytes.HasPrefix(stored, []byte("MThd")) {
		t.Fatalf("stored MIDI missing MThd header: %x", stored[:min(len(stored), 16)])
	}
	if cnt := bytes.Count(stored, []byte("MTrk")); cnt != 3 {
		t.Fatalf("expected 3 MTrk chunks (tempo + 2 tracks), got %d", cnt)
	}
}

func TestSunoOAuthDriverMIDIUploadAndGenerate(t *testing.T) {
	var gotExt string
	var finishCalled bool
	var gotGenBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/uploads/midi/":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotExt = body["extension"]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":  "midi-up-1",
				"url": "https://suno-uploads.s3.amazonaws.com/",
				"fields": map[string]string{
					"key":            "midi/midi-up-1.midi",
					"AWSAccessKeyId": "AKIA_TEST",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/uploads/midi/midi-up-1/upload-finish/":
			finishCalled = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"upload_id": "midi-up-1",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/uploads/midi/missing/upload-finish/":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"detail":"not found"}`))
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

	drv := newTestOAuthDriver(srv.URL, nil)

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

	// 2. Initiate .midi upload.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads",
		Body:        []byte(`{"filename":"Melody.MIDI"}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("create midi upload failed: err=%v resp=%+v", err, resp)
	}
	if gotExt != "midi" {
		t.Fatalf("expected extension=midi, got %q", gotExt)
	}
	var initOut struct {
		MIDIUploadID string            `json:"midi_upload_id"`
		MaxBytes     int               `json:"max_bytes"`
		UploadURL    string            `json:"upload_url"`
		UploadFields map[string]string `json:"upload_fields"`
	}
	if err := json.Unmarshal(resp.Body, &initOut); err != nil {
		t.Fatal(err)
	}
	if initOut.MIDIUploadID != "midi-up-1" || initOut.MaxBytes != sunoMIDIMaxBytes || initOut.UploadURL == "" || initOut.UploadFields["key"] != "midi/midi-up-1.midi" {
		t.Fatalf("unexpected create midi upload response: %+v", initOut)
	}

	// 3. Complete upload.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads/midi-up-1/complete",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK || !finishCalled {
		t.Fatalf("complete midi upload failed: err=%v finish=%v resp=%+v", err, finishCalled, resp)
	}
	if !strings.Contains(string(resp.Body), `"midi_upload_id":"midi-up-1"`) {
		t.Fatalf("unexpected complete response: %s", resp.Body)
	}

	// 4. Complete missing upload -> 404 passthrough.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads/missing/complete",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing upload, got err=%v resp=%+v", err, resp)
	}

	// 5. Generate with midi_upload_id alone (no description, no model) -> simple mode + v6-wild + user_uploaded_midi_id.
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
	if gotGenBody["mv"] != sunoWildMV {
		t.Fatalf("expected mv=%s, got %v", sunoWildMV, gotGenBody["mv"])
	}
	if gotGenBody["task"] != "agentic_thinking" {
		t.Fatalf("expected task=agentic_thinking, got %v", gotGenBody["task"])
	}
	meta, _ := gotGenBody["metadata"].(map[string]any)
	if meta["create_mode"] != "simple" {
		t.Fatalf("expected metadata.create_mode=simple, got %v", meta["create_mode"])
	}
}
