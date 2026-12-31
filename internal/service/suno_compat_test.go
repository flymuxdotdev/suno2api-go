package service

import (
	"context"
	"encoding/json"
	stdhttp "net/http"
	"testing"

	sunoapi "github.com/flymuxdotdev/suno2api-go/api/suno/sunoapi"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	kerrors "github.com/go-kratos/kratos/v3/errors"
)

type stubCompatGateway struct {
	lastReq biz.SunoGatewayRequest
	resp    *biz.SunoGatewayResponse
}

func (s *stubCompatGateway) Handle(_ context.Context, req biz.SunoGatewayRequest) *biz.SunoGatewayResponse {
	s.lastReq = req
	return s.resp
}

func TestSunoAPICompatServiceSubmitMusic(t *testing.T) {
	stub := &stubCompatGateway{
		resp: &biz.SunoGatewayResponse{
			StatusCode: stdhttp.StatusOK,
			Body:       []byte(`{"task_id":"task-abc"}`),
		},
	}
	v0Svc := &SunoGatewayService{uc: stub}
	compatSvc := NewSunoAPICompatService(v0Svc, nil, nil)

	t.Run("simple mode generate", func(t *testing.T) {
		resp, err := compatSvc.Submit(context.Background(), &sunoapi.SunoAPISubmitRequest{
			Action:               "music",
			GptDescriptionPrompt: "summer pop",
			Mv:                   "chirp-v3-0",
			Title:                "Sunset",
			MakeInstrumental:     true,
		})
		if err != nil {
			t.Fatalf("Submit failed: %v", err)
		}
		if resp.GetCode() != "success" || resp.GetData() != "task-abc" {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if stub.lastReq.Path != "/v0/audio" || stub.lastReq.ClientPath != "/suno/submit/MUSIC" || stub.lastReq.Route.Model != "chirp-v3-0" {
			t.Fatalf("unexpected forwarded request: path=%q clientPath=%q route=%+v", stub.lastReq.Path, stub.lastReq.ClientPath, stub.lastReq.Route)
		}
		var body map[string]any
		if err := json.Unmarshal(stub.lastReq.Body, &body); err != nil {
			t.Fatalf("unmarshal forwarded body: %v", err)
		}
		if body["description"] != "summer pop" || body["title"] != "Sunset" || body["instrumental"] != true {
			t.Fatalf("unexpected forwarded body: %v", body)
		}
	})

	t.Run("extend mode when continue_clip_id is set", func(t *testing.T) {
		contAt := 45.5
		resp, err := compatSvc.Submit(context.Background(), &sunoapi.SunoAPISubmitRequest{
			Action:         "MUSIC",
			ContinueClipId: "clip-99",
			ContinueAt:     &contAt,
			Prompt:         "[Verse 2]\nkeep going",
			Tags:           "rock",
			Mv:             "v6-mini",
		})
		if err != nil {
			t.Fatalf("Submit extend failed: %v", err)
		}
		if resp.GetCode() != "success" || resp.GetData() != "task-abc" {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if stub.lastReq.Path != "/v0/audio/clip-99/extensions" || stub.lastReq.ClientPath != "/suno/submit/MUSIC" || stub.lastReq.Route.Model != "v6-mini" {
			t.Fatalf("unexpected forwarded extend request: path=%q clientPath=%q route=%+v", stub.lastReq.Path, stub.lastReq.ClientPath, stub.lastReq.Route)
		}
	})

	t.Run("rejects invalid action and empty lyrics prompt", func(t *testing.T) {
		if _, err := compatSvc.Submit(context.Background(), &sunoapi.SunoAPISubmitRequest{Action: "VIDEO"}); err == nil || kerrors.FromError(err).Reason != "INVALID_ACTION" {
			t.Fatalf("expected INVALID_ACTION, got %v", err)
		}
		if _, err := compatSvc.Submit(context.Background(), &sunoapi.SunoAPISubmitRequest{Action: "LYRICS"}); err == nil || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
			t.Fatalf("expected INVALID_REQUEST for empty lyrics prompt, got %v", err)
		}
	})
}

func TestConvertCompatTaskShapes(t *testing.T) {
	audioURL := "https://s3.example/clip-1.mp3"
	coverURL := "https://s3.example/clip-1.jpg"
	style := "synthwave"
	lyrics := "[Verse]\nhello"
	model := "v6-mini"
	dur := 120.5

	musicTask := convertCompatTask(&biz.SunoCompatTask{
		TaskID:     "task-1",
		Action:     "MUSIC",
		Status:     "SUCCESS",
		Progress:   "100%",
		SubmitTime: 1700000000,
		StartTime:  1700000000,
		FinishTime: 1700000030,
		Clips: []*biz.V0AudioClipResponse{
			{
				ID:            "clip-1",
				Title:         "Neon",
				Status:        "complete",
				AudioURL:      &audioURL,
				CoverImageURL: &coverURL,
				Metadata: &biz.V0AudioMetadata{
					Style:    &style,
					Lyrics:   &lyrics,
					Model:    &model,
					Duration: &dur,
				},
			},
		},
	})
	items := musicTask.GetData().GetListValue().GetValues()
	if len(items) != 1 {
		t.Fatalf("expected 1 song in data array, got %d", len(items))
	}
	song := items[0].GetStructValue().AsMap()
	if song["id"] != "clip-1" || song["audio_url"] != audioURL || song["image_url"] != coverURL || song["text"] != lyrics {
		t.Fatalf("unexpected song map: %v", song)
	}

	lyricsTask := convertCompatTask(&biz.SunoCompatTask{
		TaskID: "task-2",
		Action: "LYRICS",
		Status: "SUCCESS",
		Lyrics: &biz.SunoTaskLyricsResult{
			ID:     "task-2",
			Status: "complete",
			Title:  "Ocean",
			Text:   "Waves crashing",
		},
	})
	lyricsObj := lyricsTask.GetData().GetStructValue().AsMap()
	if lyricsObj["id"] != "task-2" || lyricsObj["title"] != "Ocean" || lyricsObj["text"] != "Waves crashing" {
		t.Fatalf("unexpected lyrics map: %v", lyricsObj)
	}

	pendingLyricsTask := convertCompatTask(&biz.SunoCompatTask{
		TaskID:   "task-3",
		Action:   "LYRICS",
		Status:   "SUBMITTED",
		Progress: "0%",
	})
	if pendingLyricsTask.GetData() == nil || pendingLyricsTask.GetData().AsInterface() != nil {
		t.Fatalf("pending LYRICS task data should serialize as JSON null, got %v", pendingLyricsTask.GetData())
	}
}
