package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	sunov0 "github.com/flymuxdotdev/suno2api-go/api/suno/v0"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func refBool(v bool) *bool          { return &v }
func refInt32(v int32) *int32       { return &v }
func refFloat64(v float64) *float64 { return &v }

// max_mode is named on the route and travels in Suno's shape; duration
// travels beside it on every route that has one.
func TestSunoGatewayServiceMaxModeAndDurationRoutes(t *testing.T) {
	ctx := context.Background()
	calls := []struct {
		name string
		path string
		call func(s *SunoGatewayService, maxMode bool) error
	}{
		{"create", "/v0/audio", func(s *SunoGatewayService, maxMode bool) error {
			_, err := s.V0CreateAudio(ctx, &sunov0.V0CreateAudioRequest{Lyrics: "la la", Style: "pop", MaxMode: maxMode, Duration: refInt32(45)})
			return err
		}},
		{"cover", "/v0/audio/src-1/covers", func(s *SunoGatewayService, maxMode bool) error {
			_, err := s.V0CreateCover(ctx, &sunov0.V0CoverAudioRequest{Id: "src-1", Style: "jazz", MaxMode: maxMode, Duration: 45})
			return err
		}},
		{"extension", "/v0/audio/src-1/extensions", func(s *SunoGatewayService, maxMode bool) error {
			_, err := s.V0CreateExtension(ctx, &sunov0.V0ExtendAudioRequest{Id: "src-1", ContinueAt: refFloat64(83.5), MaxMode: maxMode, Duration: 45})
			return err
		}},
		{"mashup", "/v0/audio/src-1/mashups", func(s *SunoGatewayService, maxMode bool) error {
			_, err := s.V0CreateMashup(ctx, &sunov0.V0MashupAudioRequest{Id: "src-1", AdditionalAudioId: "extra-1", MaxMode: maxMode, Duration: 45})
			return err
		}},
	}
	for _, tc := range calls {
		for _, maxMode := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s max_mode=%v", tc.name, maxMode), func(t *testing.T) {
				gw := &recordingGateway{}
				if err := tc.call(&SunoGatewayService{uc: gw}, maxMode); err != nil {
					t.Fatal(err)
				}
				if gw.got.Route == nil {
					t.Fatal("the request never reached the gateway")
				}
				if gw.got.Path != tc.path || gw.got.Route.MaxMode != maxMode {
					t.Errorf("request = path %q, route %+v; want path %q and MaxMode %v", gw.got.Path, gw.got.Route, tc.path, maxMode)
				}
				var body map[string]any
				if err := json.Unmarshal(gw.got.Body, &body); err != nil {
					t.Fatal(err)
				}
				// A bool that is false is left out of the body rather than sent.
				if max, has := body["max_mode"]; has != maxMode || (has && max != true) {
					t.Errorf("body max_mode = %v (present %v), want present %v: %s", max, has, maxMode, gw.got.Body)
				}
				if body["duration"] != float64(45) {
					t.Errorf("body duration = %v, want 45: %s", body["duration"], gw.got.Body)
				}
			})
		}
	}

	t.Run("infill carries max_mode without duration", func(t *testing.T) {
		for _, maxMode := range []bool{true, false} {
			gw := &recordingGateway{}
			svc := &SunoGatewayService{uc: gw}
			if _, err := svc.V0CreateInfill(ctx, &sunov0.V0InfillAudioRequest{
				Id:      "src-1",
				StartS:  10,
				EndS:    20,
				Model:   "v6.1",
				MaxMode: maxMode,
			}); err != nil {
				t.Fatalf("infill max_mode=%v: %v", maxMode, err)
			}
			if gw.got.Path != "/v0/audio/src-1/infill" || gw.got.Route.MaxMode != maxMode || gw.got.Route.RequiredModel != biz.StudioModelV61 {
				t.Errorf("request = path %q, route %+v; want MaxMode=%v RequiredModel=%q", gw.got.Path, gw.got.Route, maxMode, biz.StudioModelV61)
			}
			var body map[string]any
			if err := json.Unmarshal(gw.got.Body, &body); err != nil {
				t.Fatal(err)
			}
			if max, has := body["max_mode"]; has != maxMode || (has && max != true) {
				t.Errorf("body max_mode = %v (present %v), want present %v: %s", max, has, maxMode, gw.got.Body)
			}
		}
	})

	t.Run("speech carries a target length", func(t *testing.T) {
		gw := &recordingGateway{}
		svc := &SunoGatewayService{uc: gw}
		if _, err := svc.V0CreateSpeech(ctx, &sunov0.V0CreateSpeechRequest{Script: "hello", Duration: refInt32(45)}); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal(gw.got.Body, &body); err != nil {
			t.Fatal(err)
		}
		if gw.got.Path != "/v0/speech" || gw.got.Route.MaxMode || body["duration"] != float64(45) {
			t.Errorf("request = path %q, route %+v, body %s", gw.got.Path, gw.got.Route, gw.got.Body)
		}
	})
}

// Lyric guidance and the hard length cap have no counterpart upstream. A
// request that sends either, whichever value, is refused and never reaches
// the gateway.
func TestSunoGatewayServiceRefusesDurationModifiers(t *testing.T) {
	ctx := context.Background()
	yes, no := refBool(true), refBool(false)
	cases := []struct {
		name     string
		speech   bool
		guidance *bool
		strict   *bool
	}{
		{"create, guidance true", false, yes, nil},
		{"create, guidance false", false, no, nil},
		{"create, strict true", false, nil, yes},
		{"create, strict false", false, nil, no},
		{"create, both", false, no, no},
		{"speech, guidance true", true, yes, nil},
		{"speech, strict false", true, nil, no},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := &recordingGateway{}
			svc := &SunoGatewayService{uc: gw}
			var err error
			if tc.speech {
				_, err = svc.V0CreateSpeech(ctx, &sunov0.V0CreateSpeechRequest{Script: "hello", Duration: refInt32(30), DurationGuidance: tc.guidance, DurationStrict: tc.strict})
			} else {
				_, err = svc.V0CreateAudio(ctx, &sunov0.V0CreateAudioRequest{Lyrics: "la la", Style: "pop", Duration: refInt32(30), DurationGuidance: tc.guidance, DurationStrict: tc.strict})
			}
			wantGatewayError(t, err, http.StatusBadRequest, "INVALID_REQUEST")
			if gw.got.Route != nil {
				t.Fatalf("a refused request reached the gateway: %+v", gw.got)
			}
		})
	}
}

func TestSunoGatewayServiceRefusesNegativeDuration(t *testing.T) {
	ctx := context.Background()
	calls := []struct {
		name string
		call func() error
	}{
		{"cover", func() error {
			_, err := (&SunoGatewayService{uc: &recordingGateway{}}).V0CreateCover(ctx, &sunov0.V0CoverAudioRequest{Id: "src-1", Duration: -5})
			return err
		}},
		{"extension", func() error {
			_, err := (&SunoGatewayService{uc: &recordingGateway{}}).V0CreateExtension(ctx, &sunov0.V0ExtendAudioRequest{Id: "src-1", ContinueAt: refFloat64(10), Duration: -5})
			return err
		}},
		{"mashup", func() error {
			_, err := (&SunoGatewayService{uc: &recordingGateway{}}).V0CreateMashup(ctx, &sunov0.V0MashupAudioRequest{Id: "src-1", AdditionalAudioId: "extra-1", Duration: -5})
			return err
		}},
	}
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			wantGatewayError(t, tc.call(), http.StatusBadRequest, "INVALID_REQUEST")
		})
	}
}

// A mashup names two clips, and the second travels in the body: the route
// says so, that the gateway may tell Suno its upstream ID. A rework is
// shown a clip too; Suno takes any clip there, so its owner is preferred
// and not required.
func TestSunoGatewayServiceNamesTheClipsARouteWorksOn(t *testing.T) {
	ctx := context.Background()
	gw := &recordingGateway{}
	if _, err := (&SunoGatewayService{uc: gw}).V0CreateMashup(ctx, &sunov0.V0MashupAudioRequest{Id: "src-1", AdditionalAudioId: "extra-1"}); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(gw.got.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body["additional_audio_id"] != "extra-1" {
		t.Fatalf("body = %v; the second clip should travel as the client named it", body)
	}

	gw = &recordingGateway{resp: &biz.SunoGatewayResponse{
		StatusCode: http.StatusOK,
		Body:       []byte(`{"id":"task-1","status":"submitted","operation":"generate","created_at":"2026-11-27T00:00:00Z","error":null,"clips":[]}`),
	}}
	out, err := (&SunoGatewayService{uc: gw}).V0GetTask(ctx, &sunov0.V0TaskIDRequest{Id: " task-1 "})
	if err != nil {
		t.Fatal(err)
	}
	if !gw.got.Route.LocalTaskRead || gw.got.Route.AffinityID != "task-1" || gw.got.Path != "/v0/tasks/task-1" || out.GetId() != "task-1" {
		t.Fatalf("V0GetTask = req:%+v out:%+v", gw.got, out)
	}

	gw = &recordingGateway{}
	if _, err := (&SunoGatewayService{uc: gw}).V0CreateInfill(ctx, &sunov0.V0InfillAudioRequest{Id: "src-1", StartS: 10, EndS: 20}); err != nil {
		t.Fatal(err)
	}
	if r := gw.got.Route; r.AffinityMode != biz.AffinityPreferred || r.AffinityType != biz.SunoResourceClip || r.AffinityID != "src-1" {
		t.Fatalf("route = %+v; want the clip's owner preferred", r)
	}
}
