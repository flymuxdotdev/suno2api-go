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
