package service

import (
	"context"
	"math"
	"testing"

	sunov0 "github.com/flymuxdotdev/suno2api-go/api/suno/v0"
	sunov1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	kerrors "github.com/go-kratos/kratos/v3/errors"
)

func TestSunoGatewayServiceUnauthorizedAndValidation(t *testing.T) {
	keyUC := biz.NewSunoAPIKeyUsecase(nil)
	gwUC := biz.NewSunoGatewayUsecase(keyUC, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc := NewSunoGatewayService(gwUC, nil, nil)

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

	// 3. V0CreateSounds leaves RequiredModel empty because Studio's task:"sound"
	// runs on chirp-sfx and ignores mv.
	if _, err := svc.V0CreateSounds(ctx, &sunov0.V0CreateSoundsRequest{Description: "rain on tin roof"}); err != nil {
		t.Fatalf("V0CreateSounds: %v", err)
	}
	if cap.last.Route.RequiredModel != "" {
		t.Fatalf("V0CreateSounds RequiredModel = %q, want empty", cap.last.Route.RequiredModel)
	}

	// 4. V0CreateSpeech sets RequiredModel = StudioModelV6Mini (chirp-goose).
	variety := int32(3)
	if _, err := svc.V0CreateSpeech(ctx, &sunov0.V0CreateSpeechRequest{
		Script:   "hello world",
		Controls: &sunov0.V0GenerationControls{Variety: &variety},
	}); err != nil {
		t.Fatalf("V0CreateSpeech: %v", err)
	}
	if cap.last.Route.RequiredModel != biz.StudioModelV6Mini {
		t.Fatalf("V0CreateSpeech RequiredModel = %q, want %q", cap.last.Route.RequiredModel, biz.StudioModelV6Mini)
	}

	// 5. V0CreateAudio with midi_upload_id and empty model sets RequiredModel = StudioModelV6Wild and AffinityRequired.
	if _, err := svc.V0CreateAudio(ctx, &sunov0.V0CreateAudioRequest{MidiUploadId: "midi-1"}); err != nil {
		t.Fatalf("V0CreateAudio midi: %v", err)
	}
	if cap.last.Route.RequiredModel != biz.StudioModelV6Wild || cap.last.Route.AffinityMode != biz.AffinityRequired || cap.last.Route.AffinityType != biz.SunoResourceMIDIUpload {
		t.Fatalf("V0CreateAudio midi route = %+v, want RequiredModel=%q AffinityRequired/midi_upload", cap.last.Route, biz.StudioModelV6Wild)
	}

	// 5b. V0CreateAudio with midi_upload_id and a non-wild model (v6.1) schedules normally (no v6-wild affinity).
	if _, err := svc.V0CreateAudio(ctx, &sunov0.V0CreateAudioRequest{MidiUploadId: "midi-1", Model: "v6.1"}); err != nil {
		t.Fatalf("V0CreateAudio midi v6.1: %v", err)
	}
	if cap.last.Route.RequiredModel != biz.StudioModelV61 || cap.last.Route.AffinityMode != biz.AffinityNone {
		t.Fatalf("V0CreateAudio midi v6.1 route = %+v, want RequiredModel=%q AffinityNone", cap.last.Route, biz.StudioModelV61)
	}

	// 6. V0CreateMIDIUpload also requires StudioModelV6Wild so MIDI uploads do not land on free accounts.
	if _, err := svc.V0CreateMIDIUpload(ctx, &sunov0.V0MIDIUploadRequest{FileId: "f-1"}); err != nil {
		t.Fatalf("V0CreateMIDIUpload: %v", err)
	}
	if cap.last.Route.RequiredModel != biz.StudioModelV6Wild {
		t.Fatalf("V0CreateMIDIUpload RequiredModel = %q, want %q", cap.last.Route.RequiredModel, biz.StudioModelV6Wild)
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
		wfGW.last.Route.AffinityMode != biz.AffinityPreferred ||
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

func TestSunoGatewayServiceValidationVocalGenderControlsAndDuration(t *testing.T) {
	ctx := context.Background()
	gw := &captureGateway{}
	svc := &SunoGatewayService{uc: gw}

	f64 := func(v float64) *float64 { return &v }
	i32 := func(v int32) *int32 { return &v }
	contAt := float64(15)

	assertInvalid := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected 400 invalid_request, got nil", name)
		}
		se := kerrors.FromError(err)
		if se.Code != 400 || se.Reason != "INVALID_REQUEST" {
			t.Fatalf("%s: got code=%d reason=%q msg=%q; want 400 INVALID_REQUEST", name, se.Code, se.Reason, se.Message)
		}
	}

	// vocal_gender invalid values rejected across all 6 endpoints
	_, err := svc.V0CreateAudio(ctx, &sunov0.V0CreateAudioRequest{Description: "pop", VocalGender: "woman"})
	assertInvalid("audio bad vocal_gender", err)
	_, err = svc.V0CreateCover(ctx, &sunov0.V0CoverAudioRequest{Id: "c1", VocalGender: "man"})
	assertInvalid("cover bad vocal_gender", err)
	_, err = svc.V0CreateExtension(ctx, &sunov0.V0ExtendAudioRequest{Id: "c1", ContinueAt: &contAt, VocalGender: "nonbinary"})
	assertInvalid("extend bad vocal_gender", err)
	_, err = svc.V0CreateInfill(ctx, &sunov0.V0InfillAudioRequest{Id: "c1", StartS: 1, EndS: 5, VocalGender: "girl"})
	assertInvalid("infill bad vocal_gender", err)
	_, err = svc.V0CreateMashup(ctx, &sunov0.V0MashupAudioRequest{Id: "c1", AdditionalAudioId: "c2", VocalGender: "boy"})
	assertInvalid("mashup bad vocal_gender", err)
	_, err = svc.V0CreateSpeech(ctx, &sunov0.V0CreateSpeechRequest{Script: "hi", VocalGender: "woman"})
	assertInvalid("speech bad vocal_gender", err)

	// Valid vocal_gender forms accepted (case-insensitive + trimmed)
	for _, g := range []string{"", "male", "female", "m", "f", " FEMALE ", "M"} {
		if _, err := svc.V0CreateAudio(ctx, &sunov0.V0CreateAudioRequest{Description: "pop", VocalGender: g}); err != nil {
			t.Fatalf("audio valid vocal_gender=%q failed: %v", g, err)
		}
	}

	// controls range validation across endpoints
	badControls := []*sunov0.V0GenerationControls{
		{AudioInfluence: f64(-0.01)},
		{AudioInfluence: f64(1.01)},
		{AudioInfluence: f64(math.NaN())},
		{StyleInfluence: f64(math.Inf(1))},
		{StyleInfluence: f64(-1)},
		{Weirdness: f64(1.5)},
		{Variety: i32(-1)},
		{Variety: i32(5)},
	}
	for i, c := range badControls {
		_, err = svc.V0CreateAudio(ctx, &sunov0.V0CreateAudioRequest{Description: "pop", Controls: c})
		assertInvalid("audio bad controls", err)
		_, err = svc.V0CreateCover(ctx, &sunov0.V0CoverAudioRequest{Id: "c1", Controls: c})
		assertInvalid("cover bad controls", err)
		_, err = svc.V0CreateExtension(ctx, &sunov0.V0ExtendAudioRequest{Id: "c1", ContinueAt: &contAt, Controls: c})
		assertInvalid("extend bad controls", err)
		_, err = svc.V0CreateInfill(ctx, &sunov0.V0InfillAudioRequest{Id: "c1", StartS: 1, EndS: 5, Controls: c})
		assertInvalid("infill bad controls", err)
		_, err = svc.V0CreateMashup(ctx, &sunov0.V0MashupAudioRequest{Id: "c1", AdditionalAudioId: "c2", Controls: c})
		assertInvalid("mashup bad controls", err)
		_, err = svc.V0CreateSpeech(ctx, &sunov0.V0CreateSpeechRequest{Script: "hi", Controls: c})
		assertInvalid("speech bad controls", err)
		_ = i
	}

	// Boundary controls (0, 1, variety 0 and 4) accepted
	if _, err := svc.V0CreateInfill(ctx, &sunov0.V0InfillAudioRequest{
		Id: "c1", StartS: 1, EndS: 5, VocalGender: "f",
		Controls: &sunov0.V0GenerationControls{
			AudioInfluence: f64(0),
			StyleInfluence: f64(1),
			Weirdness:      f64(0.5),
			Variety:        i32(4),
		},
	}); err != nil {
		t.Fatalf("infill boundary controls failed: %v", err)
	}

	// negative duration rejected consistently on cover, extend, mashup (int32 proto field; 0 = omitted)
	_, err = svc.V0CreateCover(ctx, &sunov0.V0CoverAudioRequest{Id: "c1", Duration: -1})
	assertInvalid("cover duration=-1", err)
	_, err = svc.V0CreateExtension(ctx, &sunov0.V0ExtendAudioRequest{Id: "c1", ContinueAt: &contAt, Duration: -1})
	assertInvalid("extend duration=-1", err)
	_, err = svc.V0CreateMashup(ctx, &sunov0.V0MashupAudioRequest{Id: "c1", AdditionalAudioId: "c2", Duration: -1})
	assertInvalid("mashup duration=-1", err)
}

func TestSunoGatewayServiceAddVocalsAndAddInstrumental(t *testing.T) {
	ctx := context.Background()
	cap := &captureGateway{}
	svc := &SunoGatewayService{uc: cap}

	f64 := func(v float64) *float64 { return &v }
	assertInvalid := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected 400 invalid_request, got nil", name)
		}
		se := kerrors.FromError(err)
		if se.Code != 400 || se.Reason != "INVALID_REQUEST" {
			t.Fatalf("%s: got code=%d reason=%q; want 400 INVALID_REQUEST", name, se.Code, se.Reason)
		}
	}

	// Boundary checks for V0AddVocals
	_, err := svc.V0AddVocals(ctx, &sunov0.V0AddVocalsRequest{Id: "   "})
	assertInvalid("add_vocals empty id", err)
	_, err = svc.V0AddVocals(ctx, &sunov0.V0AddVocalsRequest{Id: "c1", StartS: f64(-1)})
	assertInvalid("add_vocals start_s < 0", err)
	_, err = svc.V0AddVocals(ctx, &sunov0.V0AddVocalsRequest{Id: "c1", EndS: f64(0)})
	assertInvalid("add_vocals end_s <= 0", err)
	_, err = svc.V0AddVocals(ctx, &sunov0.V0AddVocalsRequest{Id: "c1", StartS: f64(20), EndS: f64(10)})
	assertInvalid("add_vocals end_s <= start_s", err)
	_, err = svc.V0AddVocals(ctx, &sunov0.V0AddVocalsRequest{Id: "c1", VocalGender: "invalid"})
	assertInvalid("add_vocals bad vocal_gender", err)
	_, err = svc.V0AddVocals(ctx, &sunov0.V0AddVocalsRequest{Id: "c1", Controls: &sunov0.V0GenerationControls{StyleInfluence: f64(2)}})
	assertInvalid("add_vocals bad controls", err)

	// Boundary checks for V0AddInstrumental
	_, err = svc.V0AddInstrumental(ctx, &sunov0.V0AddInstrumentalRequest{Id: ""})
	assertInvalid("add_instrumental empty id", err)
	_, err = svc.V0AddInstrumental(ctx, &sunov0.V0AddInstrumentalRequest{Id: "c1", StartS: f64(-0.5)})
	assertInvalid("add_instrumental start_s < 0", err)
	_, err = svc.V0AddInstrumental(ctx, &sunov0.V0AddInstrumentalRequest{Id: "c1", StartS: f64(15), EndS: f64(15)})
	assertInvalid("add_instrumental end_s == start_s", err)
	_, err = svc.V0AddInstrumental(ctx, &sunov0.V0AddInstrumentalRequest{Id: "c1", VocalGender: "bad"})
	assertInvalid("add_instrumental bad vocal_gender", err)

	// Valid V0AddVocals routing
	if _, err := svc.V0AddVocals(ctx, &sunov0.V0AddVocalsRequest{
		Id:          "inst-1",
		Lyrics:      "[Verse]\nSinging bright",
		Style:       "indie pop",
		Model:       "v6-mini",
		VocalGender: "f",
		StartS:      f64(5),
		EndS:        f64(25),
	}); err != nil {
		t.Fatalf("V0AddVocals valid: %v", err)
	}
	if cap.last.Path != "/v0/audio/inst-1/vocals" ||
		cap.last.Route.Operation != "add_vocals" ||
		cap.last.Route.Model != "v6-mini" ||
		cap.last.Route.RequiredModel != biz.StudioModelV6Mini ||
		cap.last.Route.AffinityMode != biz.AffinityPreferred ||
		cap.last.Route.AffinityType != biz.SunoResourceClip ||
		cap.last.Route.AffinityID != "inst-1" ||
		!cap.last.Route.TracksAsyncClip {
		t.Fatalf("V0AddVocals route = %+v path=%s", cap.last.Route, cap.last.Path)
	}

	// Valid V0AddInstrumental routing
	if _, err := svc.V0AddInstrumental(ctx, &sunov0.V0AddInstrumentalRequest{
		Id:     "voc-1",
		Style:  "synthpop",
		StartS: f64(0),
		EndS:   f64(30),
	}); err != nil {
		t.Fatalf("V0AddInstrumental valid: %v", err)
	}
	if cap.last.Path != "/v0/audio/voc-1/instrumental" ||
		cap.last.Route.Operation != "add_instrumental" ||
		cap.last.Route.RequiredModel != biz.StudioModelV6 ||
		cap.last.Route.AffinityMode != biz.AffinityPreferred ||
		cap.last.Route.AffinityType != biz.SunoResourceClip ||
		cap.last.Route.AffinityID != "voc-1" ||
		!cap.last.Route.TracksAsyncClip {
		t.Fatalf("V0AddInstrumental route = %+v path=%s", cap.last.Route, cap.last.Path)
	}
}

func TestSunoGatewayServiceVoiceFromAudioValidationAndRouting(t *testing.T) {
	ctx := context.Background()
	f64 := func(v float64) *float64 { return &v }
	cap := &captureGateway{}
	svc := &SunoGatewayService{uc: cap}

	assertInvalid := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected 400 invalid_request, got nil", name)
		}
		se := kerrors.FromError(err)
		if se.Code != 400 || se.Reason != "INVALID_REQUEST" {
			t.Fatalf("%s: got code=%d reason=%q; want 400 INVALID_REQUEST", name, se.Code, se.Reason)
		}
	}

	_, err := svc.V0CreateVoiceFromAudio(ctx, &sunov0.V0CreateVoiceFromAudioRequest{Name: "No Audio"})
	assertInvalid("missing audio_id", err)
	_, err = svc.V0CreateVoiceFromAudio(ctx, &sunov0.V0CreateVoiceFromAudioRequest{AudioId: "clip-9"})
	assertInvalid("missing name", err)
	_, err = svc.V0CreateVoiceFromAudio(ctx, &sunov0.V0CreateVoiceFromAudioRequest{AudioId: "clip-9", Name: "Bad Range", VocalStartS: f64(20), VocalEndS: f64(15)})
	assertInvalid("end <= start", err)
	_, err = svc.V0CreateVoiceFromAudio(ctx, &sunov0.V0CreateVoiceFromAudioRequest{AudioId: "clip-9", Name: "Too Short", VocalStartS: f64(0), VocalEndS: f64(5)})
	assertInvalid("span < 10s", err)
	_, err = svc.V0CreateVoiceFromAudio(ctx, &sunov0.V0CreateVoiceFromAudioRequest{AudioId: "clip-9", Name: "Too Long", VocalStartS: f64(0), VocalEndS: f64(45)})
	assertInvalid("span > 30s", err)

	out, err := svc.V0CreateVoiceFromAudio(ctx, &sunov0.V0CreateVoiceFromAudioRequest{
		AudioId:     "clip-9",
		Name:        "Indie Singer",
		Description: "Warm vocal",
		Style:       "indie pop",
		Language:    "en",
		VocalStartS: f64(5),
		VocalEndS:   f64(25),
	})
	if err != nil {
		t.Fatalf("V0CreateVoiceFromAudio valid: %v", err)
	}
	if out.GetTaskId() != "t-1" {
		t.Fatalf("V0CreateVoiceFromAudio out = %+v", out)
	}
	if cap.last.Path != "/v0/voices/from-audio" ||
		cap.last.Route.Operation != biz.VoiceOperationEnroll ||
		cap.last.Route.VoiceStep != biz.VoiceStepFromAudio ||
		cap.last.Route.Capability != biz.SunoCapVoiceEnroll ||
		cap.last.Route.VoiceFromAudio.AudioID != "clip-9" ||
		cap.last.Route.VoiceFromAudio.Name != "Indie Singer" ||
		cap.last.Route.VoiceFromAudio.Language != "en" ||
		cap.last.Route.VoiceFromAudio.VocalStartS != 5 ||
		cap.last.Route.VoiceFromAudio.VocalEndS != 25 {
		t.Fatalf("V0CreateVoiceFromAudio route = %+v path=%s", cap.last.Route, cap.last.Path)
	}
}

func TestSunoGatewayServiceDownloadAudioFormats(t *testing.T) {
	ctx := context.Background()
	confirmTrue := true
	cap := &captureGateway{}
	svc := &SunoGatewayService{uc: cap}

	for _, fmtName := range []string{"", "mp3", "m4a", "wav", "M4A"} {
		if _, err := svc.V0DownloadAudio(ctx, &sunov0.V0DownloadAudioRequest{
			Id:      "clip-42",
			Format:  fmtName,
			Confirm: &confirmTrue,
		}); err != nil {
			t.Fatalf("V0DownloadAudio(format=%q) unexpected error: %v", fmtName, err)
		}
		if cap.last.Path != "/v0/audio/clip-42/download" || !cap.last.Route.LocalDownload {
			t.Fatalf("V0DownloadAudio(format=%q) route=%+v path=%s", fmtName, cap.last.Route, cap.last.Path)
		}
	}

	_, err := svc.V0DownloadAudio(ctx, &sunov0.V0DownloadAudioRequest{
		Id:      "clip-42",
		Format:  "flac",
		Confirm: &confirmTrue,
	})
	if err == nil {
		t.Fatal("expected 400 INVALID_REQUEST for unsupported format")
	}
	se := kerrors.FromError(err)
	if se.Code != 400 || se.Reason != "INVALID_REQUEST" {
		t.Fatalf("got code=%d reason=%q; want 400 INVALID_REQUEST", se.Code, se.Reason)
	}
}

type stubGatewayResponse struct {
	resp *biz.SunoGatewayResponse
}

func (s *stubGatewayResponse) Handle(_ context.Context, _ biz.SunoGatewayRequest) *biz.SunoGatewayResponse {
	return s.resp
}

func TestSunoGatewayServiceGetTaskErrorCode(t *testing.T) {
	ctx := context.Background()

	t.Run("error_code populated on failed task", func(t *testing.T) {
		svc := &SunoGatewayService{uc: &stubGatewayResponse{resp: &biz.SunoGatewayResponse{
			StatusCode:  200,
			ContentType: "application/json",
			Body:        []byte(`{"id":"task-1","status":"error","operation":"generate","created_at":"2026-12-22T00:00:00Z","error":"No eligible upstream Suno account available","error_code":"pool_unavailable","clips":[]}`),
		}}}
		out, err := svc.V0GetTask(ctx, &sunov0.V0TaskIDRequest{Id: "task-1"})
		if err != nil {
			t.Fatalf("V0GetTask: %v", err)
		}
		if out.GetStatus() != "error" || out.GetError().GetValue() == "" {
			t.Fatalf("out = %+v; want status=error and error message", out)
		}
		if out.ErrorCode == nil || out.GetErrorCode() != biz.SunoCodePoolUnavailable {
			t.Fatalf("error_code = %v; want %q", out.ErrorCode, biz.SunoCodePoolUnavailable)
		}
	})

	t.Run("error_code nil when omitted on active task", func(t *testing.T) {
		svc := &SunoGatewayService{uc: &stubGatewayResponse{resp: &biz.SunoGatewayResponse{
			StatusCode:  200,
			ContentType: "application/json",
			Body:        []byte(`{"id":"task-2","status":"submitted","operation":"generate","created_at":"2026-12-22T00:00:00Z","error":null,"clips":[]}`),
		}}}
		out, err := svc.V0GetTask(ctx, &sunov0.V0TaskIDRequest{Id: "task-2"})
		if err != nil {
			t.Fatalf("V0GetTask: %v", err)
		}
		if out.ErrorCode != nil {
			t.Fatalf("error_code = %q; want nil when omitted", out.GetErrorCode())
		}
	})
}
