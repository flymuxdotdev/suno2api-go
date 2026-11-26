package data

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"
)

// Max mode and a target length reach /api/generate/v2/ from every route that
// takes them, each where the live probe put it, and from none unless asked.
// The cover, extension and mashup bodies are pinned here in full.
func TestSunoOAuthDriverMaxModeAndDuration(t *testing.T) {
	tests := []struct {
		name string
		req  biz.SunoUpstreamRequest
		// want and wantMeta are the top-level and metadata members to find.
		// is_max_mode and duration are always checked for presence.
		want     map[string]any
		wantMeta map[string]any
	}{
		{
			name: "create, custom mode",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio",
				Body: []byte(`{"lyrics":"la la","style":"pop","max_mode":true,"duration":45}`)},
			want:     map[string]any{"duration": float64(45), "task": "", "prompt": "la la", "tags": "pop"},
			wantMeta: map[string]any{"is_max_mode": true, "create_mode": "custom"},
		},
		{
			name: "create, simple mode: Suno judges the combination",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio",
				Body: []byte(`{"description":"chill lo-fi","max_mode":true,"duration":45}`)},
			want:     map[string]any{"duration": float64(45), "task": "agentic_thinking", "gpt_description_prompt": "chill lo-fi"},
			wantMeta: map[string]any{"is_max_mode": true, "create_mode": "simple"},
		},
		{
			name: "create, not asked",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio",
				Body: []byte(`{"lyrics":"la la","style":"pop"}`)},
			want:     map[string]any{"task": "", "prompt": "la la"},
			wantMeta: map[string]any{"create_mode": "custom"},
		},
		{
			name: "cover",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio/src-1/covers",
				Body: []byte(`{"style":"jazz","lyrics":"cover words","max_mode":true,"duration":45}`)},
			want:     map[string]any{"duration": float64(45), "task": "cover", "is_remix": true, "cover_clip_id": "src-1", "prompt": "cover words", "make_instrumental": false},
			wantMeta: map[string]any{"is_max_mode": true, "create_mode": "custom"},
		},
		{
			name: "cover, not asked",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio/src-1/covers",
				Body: []byte(`{"style":"jazz"}`)},
			want:     map[string]any{"task": "cover", "is_remix": true, "cover_clip_id": "src-1", "make_instrumental": true},
			wantMeta: map[string]any{"create_mode": "custom"},
		},
		{
			name: "extension",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio/src-1/extensions",
				Body: []byte(`{"continue_at":83.5,"style":"rock","max_mode":true,"duration":45}`)},
			want:     map[string]any{"duration": float64(45), "task": "extend", "continue_clip_id": "src-1", "continue_at": 83.5, "tags": "rock"},
			wantMeta: map[string]any{"is_max_mode": true, "create_mode": "custom"},
		},
		{
			name: "extension, not asked",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio/src-1/extensions",
				Body: []byte(`{"continue_at":83.5}`)},
			want:     map[string]any{"task": "extend", "continue_clip_id": "src-1", "continue_at": 83.5},
			wantMeta: map[string]any{"create_mode": "custom"},
		},
		{
			// What the driver sends today. Studio refuses task "mashup"; the
			// answer it gives is pinned in TestSunoOAuthDriverMashupRefused.
			name: "mashup",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio/src-1/mashups",
				Body: []byte(`{"additional_audio_id":"extra-1","max_mode":true,"duration":45}`)},
			want:     map[string]any{"duration": float64(45), "task": "mashup", "is_remix": true, "mashup_clip_ids": []any{"src-1", "extra-1"}, "make_instrumental": true},
			wantMeta: map[string]any{"is_max_mode": true, "create_mode": "custom"},
		},
		{
			name: "mashup, not asked",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio/src-1/mashups",
				Body: []byte(`{"additional_audio_id":"extra-1","lyrics":"blend words"}`)},
			want:     map[string]any{"task": "mashup", "is_remix": true, "mashup_clip_ids": []any{"src-1", "extra-1"}, "prompt": "blend words", "make_instrumental": false},
			wantMeta: map[string]any{"create_mode": "custom"},
		},
		{
			name: "speech takes a target length but has no max mode",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/speech",
				Body: []byte(`{"script":"welcome aboard","duration":45,"max_mode":true}`)},
			want:     map[string]any{"duration": float64(45), "task": "", "prompt": "welcome aboard"},
			wantMeta: map[string]any{"create_mode": "custom", "is_speech": true},
		},
		{
			name: "speech, not asked",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/speech",
				Body: []byte(`{"script":"welcome aboard"}`)},
			want:     map[string]any{"task": "", "prompt": "welcome aboard"},
			wantMeta: map[string]any{"create_mode": "custom", "is_speech": true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/c/check":
					_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
				case "/api/generate/v2/":
					_ = json.NewDecoder(r.Body).Decode(&got)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id":    "batch-1",
						"clips": []map[string]any{{"id": "clip-out", "status": "submitted"}},
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			resp, err := newTestOAuthDriver(srv.URL, nil).Forward(context.Background(), tc.req)
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("status=%d err=%v body=%s", resp.StatusCode, err, resp.Body)
			}
			if _, ok := got["prompt"]; !ok {
				t.Fatalf("no generate body reached /api/generate/v2/: %v", err)
			}

			meta, _ := got["metadata"].(map[string]any)
			_, hasMax := meta["is_max_mode"]
			_, hasDuration := got["duration"]
			_, wantMax := tc.wantMeta["is_max_mode"]
			_, wantDuration := tc.want["duration"]
			if hasMax != wantMax || hasDuration != wantDuration {
				t.Fatalf("is_max_mode present=%v (want %v), duration present=%v (want %v): %v / %v", hasMax, wantMax, hasDuration, wantDuration, meta, got)
			}
			for key, want := range tc.want {
				if !reflect.DeepEqual(got[key], want) {
					t.Errorf("%s = %#v, want %#v", key, got[key], want)
				}
			}
			for key, want := range tc.wantMeta {
				if !reflect.DeepEqual(meta[key], want) {
					t.Errorf("metadata.%s = %#v, want %#v", key, meta[key], want)
				}
			}

			// One clip answered is one clip reported: an id, no clip_ids.
			var out map[string]any
			if err := json.Unmarshal(resp.Body, &out); err != nil {
				t.Fatal(err)
			}
			if out["id"] != "clip-out" {
				t.Errorf("response id = %v, want clip-out: %s", out["id"], resp.Body)
			}
			if ids, has := out["clip_ids"]; has {
				t.Errorf("one clip must not be reported as clip_ids: %v", ids)
			}
		})
	}
}
