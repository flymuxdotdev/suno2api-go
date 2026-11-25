package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	sunov0 "github.com/aapeli/suno2api-go/api/suno/v0"
	"github.com/aapeli/suno2api-go/internal/biz"
	"google.golang.org/protobuf/types/known/emptypb"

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

	t.Run("list voices", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"voices":[{"id":"v-1","name":"My voice","description":null,"source":"recording","is_public":false,"is_owned":true,"status":"ready","language":"en","error":null}]}`)}}
		svc := &SunoGatewayService{uc: gw}
		out, err := svc.V0ListVoices(ctx, &sunov0.V0ListVoicesRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if got := gw.got; got.Method != http.MethodGet || got.Path != "/v0/voices" || len(got.Body) != 0 ||
			got.Route.Operation != biz.VoiceOperationEnroll || got.Route.VoiceStep != biz.VoiceStepListVoices || got.Route.Capability != biz.SunoCapVoiceRead {
			t.Errorf("request = %+v", got)
		}
		if len(out.GetVoices()) != 1 || out.GetVoices()[0].GetId() != "v-1" || out.GetVoices()[0].GetStatus() != "ready" {
			t.Errorf("response = %+v", out)
		}
	})

	t.Run("create voice", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"v-2","name":"My voice","description":"","source":"recording","is_public":false,"is_owned":true,"status":"ready","language":"en","error":null}`)}}
		svc := &SunoGatewayService{uc: gw}
		out, err := svc.V0CreateVoice(ctx, &sunov0.V0CreateVoiceRequest{
			Name: " My voice ", VoiceRecordingId: "rec-1", VerificationId: "ver-1", Language: "en",
		})
		if err != nil {
			t.Fatal(err)
		}
		got := gw.got
		if got.Method != http.MethodPost || got.Path != "/v0/voices" || got.ContentType != "application/json" ||
			got.Route.VoiceStep != biz.VoiceStepCreate || got.Route.Capability != biz.SunoCapVoiceEnroll ||
			got.Route.AffinityMode != biz.AffinityNone {
			t.Errorf("request = %+v", got)
		}
		// Suno's field names, and the gateway's own ID.
		var body map[string]any
		if err := json.Unmarshal(got.Body, &body); err != nil {
			t.Fatalf("body %s: %v", got.Body, err)
		}
		if body["voice_recording_id"] != "rec-1" || body["verification_id"] != "ver-1" || body["name"] != " My voice " || body["language"] != "en" {
			t.Errorf("body = %s", got.Body)
		}
		if out.GetId() != "v-2" || out.GetStatus() != "ready" {
			t.Errorf("response = %+v", out)
		}
	})

	t.Run("upload recording", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"clip-1","status":"complete","source_clip_id":"","voice_recording_id":"rec-9","vocal_start_s":0,"vocal_end_s":12,"vocal_audio_url":""}`)}}
		svc := &SunoGatewayService{uc: gw}
		start, end := 2.5, 12.0
		out, err := svc.V0UploadVoiceRecording(ctx, &sunov0.V0UploadVoiceRecordingRequest{
			File: []byte("wav-bytes"), Filename: "My Voice.M4A", RecordingType: "verification",
			VoiceRecordingId: " rec-1 ", VocalStartS: &start, VocalEndS: &end,
		})
		if err != nil {
			t.Fatal(err)
		}
		got := gw.got
		p := got.Route.VoiceRecording
		if got.Method != http.MethodPost || got.Path != "/v0/voices/recordings" || string(got.Body) != "wav-bytes" ||
			got.Route.VoiceStep != biz.VoiceStepRecording || got.Route.Capability != biz.SunoCapVoiceEnroll ||
			!p.Verification || p.SourceRecordingID != "rec-1" || p.Ext != "m4a" || p.VocalStartS != 2.5 || p.VocalEndS != 12 {
			t.Errorf("request = %+v, recording options = %+v", got, p)
		}
		// The file reaches the gateway as it was sent, not wrapped in JSON.
		if got.ContentType == "application/json" {
			t.Error("the recording was sent as JSON")
		}
		if out.GetVoiceRecordingId() != "rec-9" || out.GetStatus() != "complete" {
			t.Errorf("response = %+v", out)
		}
	})

	t.Run("a recording of unknown kind", func(t *testing.T) {
		gw := &recordingGateway{}
		svc := &SunoGatewayService{uc: gw}
		_, err := svc.V0UploadVoiceRecording(ctx, &sunov0.V0UploadVoiceRecordingRequest{File: []byte("x"), RecordingType: "acapella"})
		wantGatewayError(t, err, http.StatusBadRequest, "INVALID_REQUEST")
		if gw.got.Route != nil {
			t.Errorf("the gateway was asked: %+v", gw.got)
		}
	})

	t.Run("phrase", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"phrase_id":"p-1","phrase_text":"请朗读这句话"}`)}}
		svc := &SunoGatewayService{uc: gw}
		out, err := svc.V0GetVoicePhrase(ctx, &sunov0.V0VoicePhraseRequest{Language: " EN ", VoiceRecordingId: " rec-1 "})
		if err != nil {
			t.Fatal(err)
		}
		got := gw.got
		if got.Method != http.MethodGet || got.Path != "/v0/voices/phrase" || len(got.Body) != 0 ||
			got.Route.VoiceStep != biz.VoiceStepPhrase || got.Route.Capability != biz.SunoCapVoiceEnroll ||
			got.Route.VoiceLanguage != "EN" || got.Route.VoiceSourceRecordingID != "rec-1" {
			t.Errorf("request = %+v", got)
		}
		if out.GetPhraseId() != "p-1" || out.GetPhraseText() != "请朗读这句话" {
			t.Errorf("response = %+v", out)
		}
	})

	t.Run("list verifications", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"verifications":[{"id":"ver-1","status":"approved","voice_recording_id":"rec-1","verification_recording_id":"rec-2","verification_prompt_text":"请朗读这句话"}]}`)}}
		svc := &SunoGatewayService{uc: gw}
		out, err := svc.V0ListVoiceVerifications(ctx, &emptypb.Empty{})
		if err != nil {
			t.Fatal(err)
		}
		got := gw.got
		if got.Method != http.MethodGet || got.Path != "/v0/voices/verifications" || got.Route.VoiceStep != biz.VoiceStepListVerifications {
			t.Errorf("request = %+v", got)
		}
		if len(out.GetVerifications()) != 1 || out.GetVerifications()[0].GetStatus() != "approved" {
			t.Errorf("response = %+v", out)
		}
	})

	t.Run("submit a match", func(t *testing.T) {
		gw := &recordingGateway{resp: &biz.SunoGatewayResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"ver-2","status":"rejected","rejection_reason":"voices_sound_different"}`)}}
		svc := &SunoGatewayService{uc: gw}
		out, err := svc.V0CreateVoiceVerification(ctx, &sunov0.V0CreateVoiceVerificationRequest{
			VoiceRecordingId: "rec-1", VerificationRecordingId: "rec-2", PhraseId: "p-1",
		})
		if err != nil {
			t.Fatal(err)
		}
		got := gw.got
		if got.Method != http.MethodPost || got.Path != "/v0/voices/verifications" || got.Route.VoiceStep != biz.VoiceStepVerify ||
			got.Route.Capability != biz.SunoCapVoiceEnroll {
			t.Errorf("request = %+v", got)
		}
		for _, field := range []string{`"voice_recording_id":"rec-1"`, `"verification_recording_id":"rec-2"`, `"phrase_id":"p-1"`} {
			if !strings.Contains(string(got.Body), field) {
				t.Errorf("body %s lacks %s", got.Body, field)
			}
		}
		if out.GetId() != "ver-2" || out.GetStatus() != "rejected" || out.GetRejectionReason() != "voices_sound_different" {
			t.Errorf("response = %+v", out)
		}
	})
}

// What the gateway refuses reaches the client with the gateway's status and
// code, so a client can tell a mismatched phrase from an unknown recording.
func TestSunoGatewayServiceVoiceErrors(t *testing.T) {
	ctx := context.Background()
	gw := &recordingGateway{resp: &biz.SunoGatewayResponse{
		StatusCode: http.StatusConflict, Body: []byte(`{"error":"The verification phrase was issued for another upstream account","code":"phrase_account_mismatch"}`),
	}}
	svc := &SunoGatewayService{uc: gw}
	_, err := svc.V0CreateVoiceVerification(ctx, &sunov0.V0CreateVoiceVerificationRequest{VoiceRecordingId: "rec-1", VerificationRecordingId: "rec-2", PhraseId: "p-1"})
	wantGatewayError(t, err, http.StatusConflict, "PHRASE_ACCOUNT_MISMATCH")
	if !strings.Contains(kerrors.FromError(err).Message, "phrase was issued for another upstream account") {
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
