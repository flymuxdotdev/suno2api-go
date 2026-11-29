package service

import (
	"context"
	"testing"

	sunov0 "github.com/aapeli/suno2api-go/api/suno/v0"
	sunov1 "github.com/aapeli/suno2api-go/api/suno/v1"
	"github.com/aapeli/suno2api-go/internal/biz"

	kerrors "github.com/go-kratos/kratos/v3/errors"
)

func TestSunoGatewayServiceUnauthorizedAndValidation(t *testing.T) {
	keyUC := biz.NewSunoAPIKeyUsecase(nil)
	gwUC := biz.NewSunoGatewayUsecase(keyUC, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc := NewSunoGatewayService(gwUC, nil)

	// Missing Authorization -> 401 unauthorized Kratos error.
	_, err := svc.V0CreateAudio(context.Background(), &sunov0.V0CreateAudioRequest{Description: "hello"})
	if err == nil {
		t.Fatal("expected error for missing API key")
	}
	se := kerrors.FromError(err)
	if se.Code != 401 || se.Reason != "UNAUTHORIZED" {
		t.Fatalf("got code=%d reason=%s want 401 UNAUTHORIZED", se.Code, se.Reason)
	}

	// Non-positive duration fails fast at the service boundary before touching auth/upstream.
	zero := int32(0)
	_, err = svc.V0CreateAudio(context.Background(), &sunov0.V0CreateAudioRequest{Duration: &zero})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for duration=0, got %v", err)
	}

	// Mixing Simple (description) and Custom (lyrics/style/negative_style) modes returns 400.
	for _, mixed := range []*sunov0.V0CreateAudioRequest{
		{Description: "happy song", Lyrics: "hello"},
		{Description: "happy song", Style: "pop"},
		{Description: "happy song", NegativeStyle: "metal"},
	} {
		_, err = svc.V0CreateAudio(context.Background(), mixed)
		if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
			t.Fatalf("expected 400 INVALID_REQUEST for mixed modes %+v, got %v", mixed, err)
		}
	}

	// Invalid stems mode fails fast.
	_, err = svc.V0CreateStems(context.Background(), &sunov0.V0CreateStemsRequest{Id: "c1", Mode: "four"})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for stems mode=four, got %v", err)
	}

	// Missing continue_at fails fast.
	_, err = svc.V0CreateExtension(context.Background(), &sunov0.V0ExtendAudioRequest{Id: "c1"})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for missing continue_at, got %v", err)
	}

	// Invalid download format fails fast.
	_, err = svc.V0DownloadAudio(context.Background(), &sunov0.V0DownloadAudioRequest{Id: "c1", Format: "flac"})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for format=flac, got %v", err)
	}

	// Empty style on V0UpsampleStyle fails fast at service boundary.
	_, err = svc.V0UpsampleStyle(context.Background(), &sunov0.V0UpsampleStyleRequest{Style: "   "})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for empty style, got %v", err)
	}

	// Invalid infill range returns v0 INVALID_REQUEST (not control-plane INVALID_ARGUMENT).
	_, err = svc.V0CreateInfill(context.Background(), &sunov0.V0InfillAudioRequest{Id: "c1", StartS: 10, EndS: 5})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for invalid infill range, got %v", err)
	}
}

type captureGateway struct {
	last biz.SunoGatewayRequest
}

func (g *captureGateway) Handle(_ context.Context, req biz.SunoGatewayRequest) *biz.SunoGatewayResponse {
	g.last = req
	return &biz.SunoGatewayResponse{
		StatusCode:  200,
		ContentType: "application/json",
		Body:        []byte(`{"task_id":"t-1","status":"submitted"}`),
	}
}

func TestSunoGatewayServiceVoiceIDAndRequiredModelRouting(t *testing.T) {
	cap := &captureGateway{}
	svc := &SunoGatewayService{uc: cap}
	ctx := context.Background()

	// 1. V0CreateCover with voice_id routes via voice affinity & voice_generate capability.
	if _, err := svc.V0CreateCover(ctx, &sunov0.V0CoverAudioRequest{Id: "clip-1", VoiceId: "voice-42"}); err != nil {
		t.Fatalf("V0CreateCover: %v", err)
	}
	if cap.last.Route.Capability != biz.SunoCapVoiceGenerate ||
		cap.last.Route.AffinityMode != biz.AffinityRequired ||
		cap.last.Route.AffinityType != biz.SunoResourceVoice ||
		cap.last.Route.AffinityID != "voice-42" {
		t.Fatalf("V0CreateCover voice route = %+v", cap.last.Route)
	}

	// 2. V0CreateExtension with voice_id routes via voice affinity & voice_generate capability.
	contAt := float64(30)
	if _, err := svc.V0CreateExtension(ctx, &sunov0.V0ExtendAudioRequest{Id: "clip-1", ContinueAt: &contAt, VoiceId: "voice-99"}); err != nil {
		t.Fatalf("V0CreateExtension: %v", err)
	}
	if cap.last.Route.Capability != biz.SunoCapVoiceGenerate ||
		cap.last.Route.AffinityMode != biz.AffinityRequired ||
		cap.last.Route.AffinityType != biz.SunoResourceVoice ||
		cap.last.Route.AffinityID != "voice-99" {
		t.Fatalf("V0CreateExtension voice route = %+v", cap.last.Route)
	}

	// 3. V0CreateSounds sets RequiredModel = StudioModelV6.
	if _, err := svc.V0CreateSounds(ctx, &sunov0.V0CreateSoundsRequest{Description: "rain on tin roof"}); err != nil {
		t.Fatalf("V0CreateSounds: %v", err)
	}
	if cap.last.Route.RequiredModel != biz.StudioModelV6 {
		t.Fatalf("V0CreateSounds RequiredModel = %q, want %q", cap.last.Route.RequiredModel, biz.StudioModelV6)
	}

	// 4. V0CreateSpeech sets RequiredModel = StudioModelV6.
	if _, err := svc.V0CreateSpeech(ctx, &sunov0.V0CreateSpeechRequest{Script: "hello world"}); err != nil {
		t.Fatalf("V0CreateSpeech: %v", err)
	}
	if cap.last.Route.RequiredModel != biz.StudioModelV6 {
		t.Fatalf("V0CreateSpeech RequiredModel = %q, want %q", cap.last.Route.RequiredModel, biz.StudioModelV6)
	}

	// 5. V0CreateAudio with midi_upload_id and empty model sets RequiredModel = StudioModelV6Wild.
	if _, err := svc.V0CreateAudio(ctx, &sunov0.V0CreateAudioRequest{MidiUploadId: "midi-1"}); err != nil {
		t.Fatalf("V0CreateAudio midi: %v", err)
	}
	if cap.last.Route.RequiredModel != biz.StudioModelV6Wild {
		t.Fatalf("V0CreateAudio midi RequiredModel = %q, want %q", cap.last.Route.RequiredModel, biz.StudioModelV6Wild)
	}

	// 6. V0CompleteMIDIUpload also requires StudioModelV6Wild so MIDI uploads do not land on free accounts.
	if _, err := svc.V0CompleteMIDIUpload(ctx, &sunov0.V0ClipIDRequest{Id: "midi-1"}); err != nil {
		t.Fatalf("V0CompleteMIDIUpload: %v", err)
	}
	if cap.last.Route.RequiredModel != biz.StudioModelV6Wild {
		t.Fatalf("V0CompleteMIDIUpload RequiredModel = %q, want %q", cap.last.Route.RequiredModel, biz.StudioModelV6Wild)
	}
}

func TestSunoAPIKeyAndGroupServiceInvalidIDMessages(t *testing.T) {
	keySvc := NewSunoAPIKeyService(nil)
	if _, err := keySvc.RunSunoAPIKeyAction(context.Background(), &sunov1.RunSunoAPIKeyActionRequest{Action: "enable", Ids: []string{"bad-uuid"}}); err == nil || kerrors.FromError(err).Message != "invalid api key id" {
		t.Fatalf("RunSunoAPIKeyAction err = %v; want invalid api key id", err)
	}
	if _, err := keySvc.UpdateSunoAPIKey(context.Background(), &sunov1.UpdateSunoAPIKeyRequest{Id: "bad-uuid"}); err == nil || kerrors.FromError(err).Message != "invalid api key id" {
		t.Fatalf("UpdateSunoAPIKey err = %v; want invalid api key id", err)
	}
	if _, err := keySvc.RotateSunoAPIKey(context.Background(), &sunov1.RotateSunoAPIKeyRequest{Id: "bad-uuid"}); err == nil || kerrors.FromError(err).Message != "invalid api key id" {
		t.Fatalf("RotateSunoAPIKey err = %v; want invalid api key id", err)
	}

	groupSvc := NewSunoGroupService(nil)
	if _, err := groupSvc.DeleteSunoGroups(context.Background(), &sunov1.DeleteSunoGroupsRequest{Ids: []string{"bad-uuid"}}); err == nil || kerrors.FromError(err).Message != "invalid group id" {
		t.Fatalf("DeleteSunoGroups err = %v; want invalid group id", err)
	}
}

type stubGateway struct {
	last biz.SunoGatewayRequest
	body []byte
}

func (g *stubGateway) Handle(_ context.Context, req biz.SunoGatewayRequest) *biz.SunoGatewayResponse {
	g.last = req
	return &biz.SunoGatewayResponse{
		StatusCode:  200,
		ContentType: "application/json",
		Body:        g.body,
	}
}

func TestSunoGatewayServiceLyricsAndWaveformRouting(t *testing.T) {
	ctx := context.Background()

	// 1. V0CreateLyrics routes synchronously with FreeCredits, no model restriction, no affinity.
	lyricsGW := &stubGateway{body: []byte(`{"title":"Ocean Wind","text":"[Verse]\nWaves roll in"}`)}
	svc := &SunoGatewayService{uc: lyricsGW}
	lyricsOut, err := svc.V0CreateLyrics(ctx, &sunov0.V0CreateLyricsRequest{
		Prompt: "ocean wind",
		Style:  "indie",
	})
	if err != nil {
		t.Fatalf("V0CreateLyrics: %v", err)
	}
	if lyricsOut.GetTitle() != "Ocean Wind" || lyricsOut.GetText() != "[Verse]\nWaves roll in" {
		t.Fatalf("V0CreateLyrics out = %+v", lyricsOut)
	}
	if lyricsGW.last.Path != "/v0/lyrics" ||
		lyricsGW.last.Route.Operation != "lyrics" ||
		!lyricsGW.last.Route.FreeCredits ||
		lyricsGW.last.Route.RequiredModel != "" ||
		lyricsGW.last.Route.AffinityMode != biz.AffinityNone {
		t.Fatalf("V0CreateLyrics route = %+v path=%s", lyricsGW.last.Route, lyricsGW.last.Path)
	}
	if _, err := svc.V0CreateLyrics(ctx, &sunov0.V0CreateLyricsRequest{Prompt: "   "}); err == nil {
		t.Fatal("V0CreateLyrics with blank prompt should fail at service boundary")
	}

	// 2. V0GetAudioWaveform routes with AffinityRequired on the clip's owning account and FreeCredits.
	wfGW := &stubGateway{body: []byte(`{"audio_id":"clip-77","status":"complete","waveform":[0.1,0.8]}`)}
	svc = &SunoGatewayService{uc: wfGW}
	wfOut, err := svc.V0GetAudioWaveform(ctx, &sunov0.V0ClipIDRequest{Id: "clip-77"})
	if err != nil {
		t.Fatalf("V0GetAudioWaveform: %v", err)
	}
	if wfOut.GetAudioId() != "clip-77" || wfOut.GetStatus() != "complete" || len(wfOut.GetWaveform()) != 2 {
		t.Fatalf("V0GetAudioWaveform out = %+v", wfOut)
	}
	if wfGW.last.Path != "/v0/audio/clip-77/waveform" ||
		wfGW.last.Route.AffinityMode != biz.AffinityRequired ||
		wfGW.last.Route.AffinityType != biz.SunoResourceClip ||
		wfGW.last.Route.AffinityID != "clip-77" ||
		!wfGW.last.Route.FreeCredits {
		t.Fatalf("V0GetAudioWaveform route = %+v path=%s", wfGW.last.Route, wfGW.last.Path)
	}

	// 3. V0UpsampleStyle routes synchronously with FreeCredits, no model restriction.
	upGW := &stubGateway{body: []byte(`{"style":"Dreamy 80s synthpop, warm analog pads"}`)}
	svc = &SunoGatewayService{uc: upGW}
	upOut, err := svc.V0UpsampleStyle(ctx, &sunov0.V0UpsampleStyleRequest{Style: "synthpop"})
	if err != nil {
		t.Fatalf("V0UpsampleStyle: %v", err)
	}
	if upOut.GetStyle() != "Dreamy 80s synthpop, warm analog pads" {
		t.Fatalf("V0UpsampleStyle out = %+v", upOut)
	}
	if upGW.last.Path != "/v0/styles/upsample" || !upGW.last.Route.FreeCredits || upGW.last.Route.RequiredModel != "" {
		t.Fatalf("V0UpsampleStyle route = %+v path=%s", upGW.last.Route, upGW.last.Path)
	}

	// 4. V0DownloadAudio accepts format="wav" and marks FreeCredits.
	dlGW := &stubGateway{body: []byte(`{"status":"requires_credit","format":"wav"}`)}
	svc = &SunoGatewayService{uc: dlGW}
	dlOut, err := svc.V0DownloadAudio(ctx, &sunov0.V0DownloadAudioRequest{Id: "clip-77", Format: "wav"})
	if err != nil {
		t.Fatalf("V0DownloadAudio wav: %v", err)
	}
	if dlOut.GetStatus() != "requires_credit" || dlOut.GetFormat() != "wav" || !dlGW.last.Route.FreeCredits {
		t.Fatalf("V0DownloadAudio wav out=%+v route=%+v", dlOut, dlGW.last.Route)
	}
}
