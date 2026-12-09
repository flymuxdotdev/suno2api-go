package service

import (
	"context"
	"net/http"
	"strings"
	"testing"

	sunov0 "github.com/flymuxdotdev/suno2api-go/api/suno/v0"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	kerrors "github.com/go-kratos/kratos/v3/errors"
)

// recordingGateway stands in for the gateway usecase: it keeps the request
// it was handed and answers what the test tells it to.
type recordingGateway struct {
	got  biz.SunoGatewayRequest
	resp *biz.SunoGatewayResponse
}

func (g *recordingGateway) Handle(_ context.Context, req biz.SunoGatewayRequest) *biz.SunoGatewayResponse {
	g.got = req
	if g.resp == nil {
		return &biz.SunoGatewayResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: []byte(`{}`)}
	}
	return g.resp
}

func wantGatewayError(t *testing.T, err error, status int, reason string) {
	t.Helper()
	if se := kerrors.FromError(err); err == nil || int(se.Code) != status || se.Reason != reason {
		t.Fatalf("error = %v; want %d %s", err, status, reason)
	}
}

// The voice routes follow the enrolment flow. The service names the step on
// the route and passes the request on in Suno's shape; which account takes
// it, and what is recorded afterwards, is the gateway's.
func TestSunoGatewayServiceVoiceRoutes(t *testing.T) {
	ctx := context.Background()

	t.Run("get voice", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"v-1","name":"My voice","description":null,"source":"recording","status":"ready","language":"en","error":null}`)}}
		svc := &SunoGatewayService{uc: gw}
		out, err := svc.V0GetVoice(ctx, &sunov0.V0VoiceIDRequest{Id: " v-1 "})
		if err != nil {
			t.Fatal(err)
		}
		if got := gw.got; got.Method != http.MethodGet || got.Path != "/v0/voices/v-1" || len(got.Body) != 0 ||
			got.Route.Operation != biz.VoiceOperationEnroll || got.Route.VoiceStep != biz.VoiceStepGetVoice ||
			got.Route.Capability != biz.SunoCapVoiceRead || got.Route.AffinityID != "v-1" {
			t.Errorf("request = %+v", got)
		}
		if out.GetId() != "v-1" || out.GetStatus() != "ready" {
			t.Errorf("response = %+v", out)
		}
	})

	t.Run("create voice", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"task_id":"task-9","status":"submitted","created_at":"2026-11-27T00:00:00Z"}`)}}
		svc := &SunoGatewayService{uc: gw}
		start, end := 2.5, 12.0
		out, err := svc.V0CreateVoice(ctx, &sunov0.V0CreateVoiceRequest{
			FileId: " file-src ", VerificationFileId: " file-ver ", PhraseId: " p-1 ",
			Name: " My voice ", Description: "warm", VocalStartS: &start, VocalEndS: &end,
			UserInputStyles: "pop", SingerSkillLevel: "pro",
		})
		if err != nil {
			t.Fatal(err)
		}
		got := gw.got
		p := got.Route.VoiceCreate
		if got.Method != http.MethodPost || got.Path != "/v0/voices" || len(got.Body) != 0 ||
			got.Route.VoiceStep != biz.VoiceStepCreate || got.Route.Capability != biz.SunoCapVoiceEnroll ||
			got.Route.AffinityMode != biz.AffinityNone ||
			p.FileID != "file-src" || p.VerificationFileID != "file-ver" || p.PhraseID != "p-1" ||
			p.Name != "My voice" || p.Description != "warm" || p.VocalStartS != 2.5 || p.VocalEndS != 12.0 ||
			p.UserInputStyles != "pop" || p.SingerSkillLevel != "pro" {
			t.Errorf("request = %+v, params = %+v", got, p)
		}
		if out.GetTaskId() != "task-9" || out.GetStatus() != "submitted" || out.GetCreatedAt() != "2026-11-27T00:00:00Z" {
			t.Errorf("response = %+v", out)
		}
	})

	t.Run("create voice accepts file_url and mixed id/url", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"task_id":"task-10","status":"submitted","created_at":"2026-11-27T00:00:00Z"}`)}}
		svc := &SunoGatewayService{uc: gw}
		if _, err := svc.V0CreateVoice(ctx, &sunov0.V0CreateVoiceRequest{
			FileId:              " file-src ",
			VerificationFileUrl: " https://cdn.example.com/ver.wav ",
			PhraseId:            "p-1",
			Name:                "Mixed",
		}); err != nil {
			t.Fatal(err)
		}
		p := gw.got.Route.VoiceCreate
		if p.FileID != "file-src" || p.FileURL != "" || p.VerificationFileID != "" || p.VerificationFileURL != "https://cdn.example.com/ver.wav" {
			t.Fatalf("mixed params = %+v", p)
		}
	})

	t.Run("create voice validates required fields and vocal range", func(t *testing.T) {
		badStart, badEnd := 15.0, 5.0
		cases := []*sunov0.V0CreateVoiceRequest{
			{VerificationFileId: "v", PhraseId: "p", Name: "n"},
			{FileId: "f", PhraseId: "p", Name: "n"},
			{FileId: "f", FileUrl: "https://cdn.example.com/s.wav", VerificationFileId: "v", PhraseId: "p", Name: "n"},
			{FileId: "f", VerificationFileId: "v", VerificationFileUrl: "https://cdn.example.com/v.wav", PhraseId: "p", Name: "n"},
			{FileUrl: "ftp://cdn.example.com/s.wav", VerificationFileId: "v", PhraseId: "p", Name: "n"},
			{FileId: "f", VerificationFileUrl: "https://user:pass@cdn.example.com/v.wav", PhraseId: "p", Name: "n"},
			{FileId: "f", VerificationFileId: "v", Name: "n"},
			{FileId: "f", VerificationFileId: "v", PhraseId: "p"},
			{FileId: "f", VerificationFileId: "v", PhraseId: "p", Name: "n", VocalStartS: &badStart, VocalEndS: &badEnd},
		}
		for _, tc := range cases {
			gw := &recordingGateway{}
			svc := &SunoGatewayService{uc: gw}
			_, err := svc.V0CreateVoice(ctx, tc)
			wantGatewayError(t, err, http.StatusBadRequest, "INVALID_REQUEST")
			if gw.got.Route != nil {
				t.Errorf("invalid request %+v reached gateway: %+v", tc, gw.got)
			}
		}
	})

	t.Run("phrase", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"phrase_id":"p-1","phrase_text":"请朗读这句话"}`)}}
		svc := &SunoGatewayService{uc: gw}
		out, err := svc.V0GetVoicePhrase(ctx, &sunov0.V0VoicePhraseRequest{Language: " EN "})
		if err != nil {
			t.Fatal(err)
		}
		got := gw.got
		if got.Method != http.MethodGet || got.Path != "/v0/voices/phrase" || len(got.Body) != 0 ||
			got.Route.VoiceStep != biz.VoiceStepPhrase || got.Route.Capability != biz.SunoCapVoiceEnroll ||
			got.Route.VoiceLanguage != "EN" {
			t.Errorf("request = %+v", got)
		}
		if out.GetPhraseId() != "p-1" || out.GetPhraseText() != "请朗读这句话" {
			t.Errorf("response = %+v", out)
		}
	})
}

// What the gateway refuses reaches the client with the gateway's status and
// code, so a client can tell an unknown phrase from a bad request.
func TestSunoGatewayServiceVoiceErrors(t *testing.T) {
	ctx := context.Background()
	gw := &recordingGateway{resp: &biz.SunoGatewayResponse{
		StatusCode: http.StatusNotFound, Body: []byte(`{"error":"The verification phrase was not found or has expired","code":"phrase_not_found"}`),
	}}
	svc := &SunoGatewayService{uc: gw}
	_, err := svc.V0CreateVoice(ctx, &sunov0.V0CreateVoiceRequest{FileId: "f-1", VerificationFileId: "f-2", PhraseId: "p-1", Name: "My voice"})
	wantGatewayError(t, err, http.StatusNotFound, "PHRASE_NOT_FOUND")
	if !strings.Contains(kerrors.FromError(err).Message, "phrase was not found") {
		t.Errorf("the client is not told why: %v", err)
	}

	// A generation names its voice by the gateway's ID, and only that way.
	gw = &recordingGateway{}
	svc = &SunoGatewayService{uc: gw}
	_, _ = svc.V0CreateAudio(ctx, &sunov0.V0CreateAudioRequest{Style: "pop", Lyrics: "la la", VoiceId: " v-1 "})
	if route := gw.got.Route; route.Capability != biz.SunoCapVoiceGenerate || route.AffinityMode != biz.AffinityRequired ||
		route.AffinityType != biz.SunoResourceVoice || route.AffinityID != "v-1" {
		t.Errorf("route = %+v; want it pinned to the voice", route)
	}
}
