package data

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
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
			// Studio names a mashup "mashup_condition"; answered with two
			// clips at 10 credits on 2026-11-26.
			name: "mashup",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio/src-1/mashups",
				Body: []byte(`{"additional_audio_id":"extra-1","max_mode":true,"duration":45}`)},
			want:     map[string]any{"duration": float64(45), "task": "mashup_condition", "is_remix": true, "mashup_clip_ids": []any{"src-1", "extra-1"}, "make_instrumental": true},
			wantMeta: map[string]any{"is_max_mode": true, "create_mode": "custom"},
		},
		{
			name: "mashup, not asked",
			req: biz.SunoUpstreamRequest{Method: http.MethodPost, Path: "/v0/audio/src-1/mashups",
				Body: []byte(`{"additional_audio_id":"extra-1","lyrics":"blend words"}`)},
			want:     map[string]any{"task": "mashup_condition", "is_remix": true, "mashup_clip_ids": []any{"src-1", "extra-1"}, "prompt": "blend words", "make_instrumental": false},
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

func TestSunoOAuthDriverFineGrainedParams(t *testing.T) {
	tests := []struct {
		name           string
		req            biz.SunoUpstreamRequest
		want           map[string]any
		wantMeta       map[string]any
		wantAbsentMeta []string
	}{
		{
			name: "cover explicit instrumental=false with empty lyrics and vocal_gender",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/audio/src-1/covers",
				Body:   []byte(`{"style":"indie pop","instrumental":false,"vocal_gender":"female"}`),
			},
			want: map[string]any{
				"task":              "cover",
				"make_instrumental": false,
				"cover_clip_id":     "src-1",
			},
			wantMeta: map[string]any{
				"create_mode":  "custom",
				"vocal_gender": "f",
			},
		},
		{
			name: "cover explicit instrumental=true suppresses vocal_gender",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/audio/src-1/covers",
				Body:   []byte(`{"style":"jazz","lyrics":"ignored","instrumental":true,"vocal_gender":"male"}`),
			},
			want: map[string]any{
				"task":              "cover",
				"make_instrumental": true,
			},
			wantMeta:       map[string]any{"create_mode": "custom"},
			wantAbsentMeta: []string{"vocal_gender"},
		},
		{
			name: "cover voice_id overrides instrumental=true and suppresses vocal_gender",
			req: biz.SunoUpstreamRequest{
				Method:    http.MethodPost,
				Path:      "/v0/audio/src-1/covers",
				PersonaID: "persona-vox-1",
				Body:      []byte(`{"style":"pop","instrumental":true,"vocal_gender":"female"}`),
			},
			want: map[string]any{
				"task":              "vox_cover",
				"persona_id":        "persona-vox-1",
				"make_instrumental": false,
			},
			wantMeta:       map[string]any{"create_mode": "custom"},
			wantAbsentMeta: []string{"vocal_gender"},
		},
		{
			name: "extend vocal_gender",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/audio/src-1/extensions",
				Body:   []byte(`{"continue_at":15.0,"style":"acoustic","vocal_gender":"f"}`),
			},
			want: map[string]any{
				"task":              "extend",
				"continue_clip_id":  "src-1",
				"make_instrumental": false,
			},
			wantMeta: map[string]any{
				"create_mode":  "custom",
				"vocal_gender": "f",
			},
		},
		{
			name: "infill vocal_gender and controls",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/audio/src-1/infill",
				Body:   []byte(`{"start_s":5,"end_s":18,"lyrics":"new line","style":"acoustic","vocal_gender":"female","controls":{"weirdness":0.55,"style_influence":0.75,"audio_influence":0.45,"variety":2}}`),
			},
			want: map[string]any{
				"task":             "infill",
				"continue_clip_id": "src-1",
				"infill_start_s":   float64(5),
				"infill_end_s":     float64(18),
				"is_remix":         true,
			},
			wantMeta: map[string]any{
				"create_mode":  "custom",
				"vocal_gender": "f",
				"control_sliders": map[string]any{
					"weirdness_constraint": 0.55,
					"style_weight":         0.75,
					"audio_weight":         0.45,
					"aug_creativity":       float64(2),
				},
			},
			wantAbsentMeta: []string{"is_max_mode"},
		},
		{
			name: "infill max_mode, negative_style and v6.1 model",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/audio/src-1/infill",
				Body:   []byte(`{"start_s":10,"end_s":20,"lyrics":"new line","style":"mandopop","negative_style":"heavy metal","model":"v6.1","max_mode":true,"vocal_gender":"female","controls":{"weirdness":0.45,"style_influence":0.72,"audio_influence":0.65,"variety":2}}`),
			},
			want: map[string]any{
				"mv":               biz.StudioModelV61,
				"task":             "infill",
				"negative_tags":    "heavy metal",
				"continue_clip_id": "src-1",
				"infill_start_s":   float64(10),
				"infill_end_s":     float64(20),
				"is_remix":         true,
			},
			wantMeta: map[string]any{
				"create_mode":  "custom",
				"is_max_mode":  true,
				"vocal_gender": "f",
				"control_sliders": map[string]any{
					"weirdness_constraint": 0.45,
					"style_weight":         0.72,
					"audio_weight":         0.65,
					"aug_creativity":       float64(2),
				},
			},
		},
		{
			name: "mashup explicit instrumental=false and vocal_gender",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/audio/src-1/mashups",
				Body:   []byte(`{"additional_audio_id":"src-2","style":"synthpop","instrumental":false,"vocal_gender":"male"}`),
			},
			want: map[string]any{
				"task":              "mashup_condition",
				"mashup_clip_ids":   []any{"src-1", "src-2"},
				"make_instrumental": false,
			},
			wantMeta: map[string]any{
				"create_mode":  "custom",
				"vocal_gender": "m",
			},
		},
		{
			name: "speech controls.variety maps to aug_creativity and defaults to v6-mini",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/speech",
				Body:   []byte(`{"script":"hello world","style":"calm narrator","vocal_gender":"m","controls":{"variety":3}}`),
			},
			want: map[string]any{
				"mv":     biz.StudioModelV6Mini,
				"task":   "",
				"prompt": "hello world",
			},
			wantMeta: map[string]any{
				"create_mode":  "custom",
				"is_speech":    true,
				"vocal_gender": "m",
				"control_sliders": map[string]any{
					"aug_creativity": float64(3),
				},
			},
		},
		{
			name: "sounds uses task=sound",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/sounds",
				Body:   []byte(`{"description":"rain on tin roof","loop":true,"tempo":120,"key":"C minor"}`),
			},
			want: map[string]any{
				"task":                   "sound",
				"make_instrumental":      true,
				"gpt_description_prompt": "rain on tin roof, seamless loop, 120 bpm, key of C minor",
			},
			wantMeta: map[string]any{
				"create_mode": "simple",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/c/check":
					_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
				case "/api/feed/v3":
					_ = json.NewEncoder(w).Encode(map[string]any{"clips": []any{}})
				case "/api/gen/src-1/aligned_lyrics/v3":
					_ = json.NewEncoder(w).Encode(map[string]any{"state": "complete", "alignment": []any{}})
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
			meta, _ := got["metadata"].(map[string]any)
			for k, want := range tc.want {
				if !reflect.DeepEqual(got[k], want) {
					t.Errorf("%s = %#v, want %#v", k, got[k], want)
				}
			}
			for k, want := range tc.wantMeta {
				if !reflect.DeepEqual(meta[k], want) {
					t.Errorf("metadata.%s = %#v, want %#v", k, meta[k], want)
				}
			}
			for _, k := range tc.wantAbsentMeta {
				if v, exists := meta[k]; exists {
					t.Errorf("metadata.%s should be absent, got %#v", k, v)
				}
			}
		})
	}
}

func TestSunoOAuthDriverSoundsIgnoresV6ModelMapping(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
		case "/api/generate/v2/":
			_ = json.NewDecoder(r.Body).Decode(&got)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "batch-sfx",
				"clips": []map[string]any{{"id": "sfx-1", "status": "submitted"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	acc := &biz.SunoAccount{
		ModelMapping: map[string]string{
			"v6":         "chirp-crow",
			"chirp-hawk": "chirp-crow",
		},
	}
	resp, err := newTestOAuthDriver(srv.URL, nil).Forward(context.Background(), biz.SunoUpstreamRequest{
		Account: acc,
		Method:  http.MethodPost,
		Path:    "/v0/sounds",
		Body:    []byte(`{"description":"vinyl crackle"}`),
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d err=%v body=%s", resp.StatusCode, err, resp.Body)
	}
	if got["task"] != "sound" {
		t.Fatalf("task = %#v, want \"sound\"", got["task"])
	}
	if got["mv"] != biz.StudioModelV6 {
		t.Fatalf("mv = %#v, want %q (must ignore v6 -> chirp-crow model_mapping)", got["mv"], biz.StudioModelV6)
	}
}

func TestSunoOAuthDriverAddVocalsAndAddInstrumental(t *testing.T) {
	tests := []struct {
		name           string
		req            biz.SunoUpstreamRequest
		want           map[string]any
		wantMeta       map[string]any
		wantAbsentKeys []string
	}{
		{
			name: "add_vocals with window, vocal_gender, and controls",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/audio/inst-clip-1/vocals",
				Body: []byte(`{
					"lyrics":"[Verse]\nSinging bright",
					"style":"indie pop",
					"negative_style":"metal",
					"title":"Vocal Take",
					"vocal_gender":"female",
					"start_s":5,
					"end_s":25,
					"controls":{"audio_influence":0.6,"style_influence":0.7,"variety":2}
				}`),
			},
			want: map[string]any{
				"task":                 "overpainting",
				"overpainting_clip_id": "inst-clip-1",
				"overpainting_start_s": float64(5),
				"overpainting_end_s":   float64(25),
				"is_remix":             true,
				"make_instrumental":    false,
				"prompt":               "[Verse]\nSinging bright",
				"tags":                 "indie pop",
				"negative_tags":        "metal",
				"title":                "Vocal Take",
			},
			wantMeta: map[string]any{
				"create_mode":  "custom",
				"vocal_gender": "f",
				"control_sliders": map[string]any{
					"audio_weight":   0.6,
					"style_weight":   0.7,
					"aug_creativity": float64(2),
				},
			},
			wantAbsentKeys: []string{"cover_clip_id", "underpainting_clip_id"},
		},
		{
			name: "add_instrumental with window and controls",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/audio/vocal-clip-1/instrumental",
				Body: []byte(`{
					"style":"synthpop, lush pads",
					"negative_style":"acoustic",
					"title":"Backing Track",
					"start_s":0,
					"end_s":20,
					"controls":{"audio_influence":0.5,"style_influence":0.8}
				}`),
			},
			want: map[string]any{
				"task":                  "underpainting",
				"underpainting_clip_id": "vocal-clip-1",
				"underpainting_start_s": float64(0),
				"underpainting_end_s":   float64(20),
				"is_remix":              true,
				"make_instrumental":     false,
				"prompt":                "",
				"tags":                  "synthpop, lush pads",
				"negative_tags":         "acoustic",
				"title":                 "Backing Track",
			},
			wantMeta: map[string]any{
				"create_mode": "custom",
				"control_sliders": map[string]any{
					"audio_weight": 0.5,
					"style_weight": 0.8,
				},
			},
			wantAbsentKeys: []string{"cover_clip_id", "overpainting_clip_id"},
		},
		{
			name: "add_vocals without optional window omits start/end keys",
			req: biz.SunoUpstreamRequest{
				Method: http.MethodPost,
				Path:   "/v0/audio/inst-clip-2/vocals",
				Body:   []byte(`{"lyrics":"la la","style":"pop"}`),
			},
			want: map[string]any{
				"task":                 "overpainting",
				"overpainting_clip_id": "inst-clip-2",
				"is_remix":             true,
				"make_instrumental":    false,
			},
			wantMeta:       map[string]any{"create_mode": "custom"},
			wantAbsentKeys: []string{"overpainting_start_s", "overpainting_end_s"},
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
						"id":    "batch-paint",
						"clips": []map[string]any{{"id": "clip-paint-1", "status": "submitted"}},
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
			meta, _ := got["metadata"].(map[string]any)
			for k, want := range tc.want {
				if !reflect.DeepEqual(got[k], want) {
					t.Errorf("%s = %#v, want %#v", k, got[k], want)
				}
			}
			for k, want := range tc.wantMeta {
				if !reflect.DeepEqual(meta[k], want) {
					t.Errorf("metadata.%s = %#v, want %#v", k, meta[k], want)
				}
			}
			for _, k := range tc.wantAbsentKeys {
				if v, exists := got[k]; exists {
					t.Errorf("%s should be absent, got %#v", k, v)
				}
			}
		})
	}
}
