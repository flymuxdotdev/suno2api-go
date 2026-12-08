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

// previewClip and genClip are shaped like what a free account was answered
// with on 2026-11-27 when it asked for v6-mini.
func previewClip(id string) map[string]any {
	return map[string]any{
		"id": id, "status": "submitted", "model_name": "chirp-hawk", "major_model_version": "v6",
		"preview_seconds": 60, "metadata": map[string]any{"type": "preview"},
	}
}

func genClip(id string) map[string]any {
	return map[string]any{
		"id": id, "status": "submitted", "model_name": "chirp-goose", "major_model_version": "v6-mini",
		"metadata": map[string]any{"type": "gen"},
	}
}

func bareClip(id string) map[string]any {
	return map[string]any{"id": id, "status": "submitted"}
}

func toStudioClips(t *testing.T, in ...map[string]any) []studioClipInfo {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out []studioClipInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func clipIDs(clips []studioClipInfo) []string {
	ids := make([]string, 0, len(clips))
	for _, c := range clips {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestDropPreviewClips(t *testing.T) {
	model := biz.StudioModelV6Mini
	cases := []struct {
		name   string
		clips  []map[string]any
		batch  int
		want   []string
		wantOK bool
	}{
		{
			name:   "a pair is never touched, whatever it says",
			clips:  []map[string]any{previewClip("p1"), genClip("g1")},
			want:   []string{"p1", "g1"},
			wantOK: true,
		},
		{
			name:   "samples first, as measured",
			clips:  []map[string]any{previewClip("p1"), previewClip("p2"), genClip("g1"), genClip("g2")},
			batch:  2,
			want:   []string{"g1", "g2"},
			wantOK: true,
		},
		{
			name:   "samples last are found by their marks, not by place",
			clips:  []map[string]any{genClip("g1"), genClip("g2"), previewClip("p1"), previewClip("p2")},
			want:   []string{"g1", "g2"},
			wantOK: true,
		},
		{
			name: "only the model to go by",
			clips: []map[string]any{
				{"id": "p1", "model_name": "chirp-hawk"}, {"id": "p2", "model_name": "chirp-hawk"},
				{"id": "g1", "model_name": "chirp-goose"}, {"id": "g2", "model_name": "chirp-goose"},
			},
			want:   []string{"g1", "g2"},
			wantOK: true,
		},
		{
			name:  "nothing to go by",
			clips: []map[string]any{bareClip("a"), bareClip("b"), bareClip("c"), bareClip("d")},
		},
		{
			name: "marks that leave the wrong count",
			clips: []map[string]any{
				previewClip("p1"), genClip("g1"), genClip("g2"),
				{"id": "g3", "metadata": map[string]any{"type": "gen"}},
			},
		},
		{
			name:   "batch_size larger than the answer falls back to a pair",
			clips:  []map[string]any{previewClip("p1"), previewClip("p2"), genClip("g1"), genClip("g2")},
			batch:  4,
			want:   []string{"g1", "g2"},
			wantOK: true,
		},
		{
			name: "zero, false, or empty preview_seconds are not treated as previews",
			clips: []map[string]any{
				previewClip("p1"),
				previewClip("p2"),
				{"id": "g1", "preview_seconds": 0, "metadata": map[string]any{"type": "gen"}},
				{"id": "g2", "preview_seconds": false, "metadata": map[string]any{"type": "gen"}},
			},
			batch:  2,
			want:   []string{"g1", "g2"},
			wantOK: true,
		},
		{
			name: "all clips explicitly non-preview with matching batch_size keeps all",
			clips: []map[string]any{
				{"id": "g1", "preview_seconds": "", "metadata": map[string]any{"type": "gen"}},
				genClip("g2"),
				genClip("g3"),
				genClip("g4"),
			},
			batch:  4,
			want:   []string{"g1", "g2", "g3", "g4"},
			wantOK: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kept, _, ok := dropPreviewClips(toStudioClips(t, tc.clips...), tc.batch, model)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want %v", ok, tc.wantOK)
			}
			if ok && !reflect.DeepEqual(clipIDs(kept), tc.want) {
				t.Fatalf("kept %v want %v", clipIDs(kept), tc.want)
			}
		})
	}
}

// previewServer answers a generation with the given clips and the feed with
// feedClips, counting the feed reads and keeping the IDs asked for.
func previewServer(t *testing.T, genClips, feedClips []map[string]any, feedCalls *int, feedIDs *[]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
		case "/api/generate/v2/":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "batch-1", "batch_size": 2, "clips": genClips})
		case "/api/feed/v3":
			*feedCalls++
			var body struct {
				Filters struct {
					IDs struct {
						ClipIDs []any `json:"clipIds"`
					} `json:"ids"`
				} `json:"filters"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			*feedIDs = body.Filters.IDs.ClipIDs
			_ = json.NewEncoder(w).Encode(map[string]any{"clips": feedClips})
		default:
			http.NotFound(w, r)
		}
	}))
}

func forwardMiniGeneration(t *testing.T, baseURL string) *biz.SunoUpstreamResponse {
	t.Helper()
	resp, err := newTestOAuthDriver(baseURL, nil).Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		AccessToken: "jwt-1",
		Body:        []byte(`{"description":"calm lo-fi piano","model":"v6-mini"}`),
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	return resp
}

func TestSubmitGenerateLeavesOutSamplesItCanSee(t *testing.T) {
	var feedCalls int
	var feedIDs []any
	srv := previewServer(t,
		[]map[string]any{previewClip("p1"), previewClip("p2"), genClip("g1"), genClip("g2")},
		nil, &feedCalls, &feedIDs)
	defer srv.Close()

	resp := forwardMiniGeneration(t, srv.URL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, resp.Body)
	}
	var out struct {
		ID      string   `json:"id"`
		ClipIDs []string `json:"clip_ids"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out.ID != "g1" || !reflect.DeepEqual(out.ClipIDs, []string{"g1", "g2"}) {
		t.Fatalf("answer %+v, want only g1 and g2", out)
	}
	if feedCalls != 0 {
		t.Fatalf("feed read %d times; the answer said enough", feedCalls)
	}
}

func TestSubmitGenerateReadsTheFeedOnceWhenTheAnswerIsSilent(t *testing.T) {
	var feedCalls int
	var feedIDs []any
	srv := previewServer(t,
		[]map[string]any{bareClip("p1"), bareClip("p2"), bareClip("g1"), bareClip("g2")},
		[]map[string]any{genClip("g2"), previewClip("p1"), genClip("g1"), previewClip("p2")},
		&feedCalls, &feedIDs)
	defer srv.Close()

	resp := forwardMiniGeneration(t, srv.URL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, resp.Body)
	}
	var out struct {
		ClipIDs []string `json:"clip_ids"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	if !reflect.DeepEqual(out.ClipIDs, []string{"g1", "g2"}) {
		t.Fatalf("clip_ids=%v want [g1 g2]", out.ClipIDs)
	}
	if feedCalls != 1 || len(feedIDs) != 4 {
		t.Fatalf("feed calls=%d ids=%v; want one read naming all four", feedCalls, feedIDs)
	}
}

func TestSubmitGenerateRefusesWhatItCannotSort(t *testing.T) {
	var feedCalls int
	var feedIDs []any
	bare := []map[string]any{bareClip("a"), bareClip("b"), bareClip("c"), bareClip("d")}
	srv := previewServer(t, bare, bare, &feedCalls, &feedIDs)
	defer srv.Close()

	resp := forwardMiniGeneration(t, srv.URL)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s, want 502", resp.StatusCode, resp.Body)
	}
	var out struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	if out.Code != biz.SunoCodePreviewUnresolved {
		t.Fatalf("code=%q want %q", out.Code, biz.SunoCodePreviewUnresolved)
	}
	if feedCalls != 1 {
		t.Fatalf("feed calls=%d want 1", feedCalls)
	}
}
