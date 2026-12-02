package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sunov0 "github.com/aapeli/suno2api-go/api/suno/v0"
	"github.com/aapeli/suno2api-go/internal/biz"
)

func TestSunoGatewayServiceImportAudio(t *testing.T) {
	ctx := context.Background()

	for _, bad := range []string{
		"",
		"   ",
		"ftp://example.com/a.mp3",
		"file:///etc/passwd",
		"https://user:pw@example.com/a.mp3",
		"https:///a.mp3",
		"https://example.com/" + strings.Repeat("a", maxImportURLLength),
	} {
		gw := &stubGateway{}
		svc := &SunoGatewayService{uc: gw}
		if _, err := svc.V0ImportAudio(ctx, &sunov0.V0ImportAudioRequest{Url: bad}); err == nil {
			t.Fatalf("V0ImportAudio(%q) passed the service boundary", bad)
		}
		if gw.last.Route != nil {
			t.Fatalf("V0ImportAudio(%q) reached the usecase", bad)
		}
	}

	gw := &stubGateway{body: []byte(`{"task_id":"t-1","status":"submitted","created_at":"2026-12-02T00:00:00Z"}`)}
	svc := &SunoGatewayService{uc: gw}
	out, err := svc.V0ImportAudio(ctx, &sunov0.V0ImportAudioRequest{Url: "  https://cdn.example.com/a.mp3?sig=1  ", Title: " Song "})
	if err != nil {
		t.Fatalf("V0ImportAudio: %v", err)
	}
	if out.GetTaskId() != "t-1" {
		t.Fatalf("out = %+v", out)
	}
	r := gw.last.Route
	if gw.last.Path != "/v0/audio/imports" || r.Operation != biz.SunoOperationImport || r.Capability != biz.SunoCapUpload ||
		r.AffinityMode != biz.AffinityNone || r.EmitsType != biz.SunoResourceClip || !r.FreeCredits || !r.TracksAsyncClip {
		t.Fatalf("route = %+v path=%s", r, gw.last.Path)
	}
	var body struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal(gw.last.Body, &body); err != nil || body.URL != "https://cdn.example.com/a.mp3?sig=1" || body.Title != "Song" {
		t.Fatalf("body = %s (%v); want the trimmed link and title", gw.last.Body, err)
	}
}
