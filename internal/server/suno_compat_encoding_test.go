package server

import (
	"context"
	"encoding/json"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sunoapi "github.com/flymuxdotdev/suno2api-go/api/suno/sunoapi"
	kerrors "github.com/go-kratos/kratos/v3/errors"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestSunoCompatEncodingAndErrors(t *testing.T) {
	t.Run("rejects unauthorized bearer before decoding", func(t *testing.T) {
		dec := requestDecoder(func(context.Context, string) (bool, error) { return false, nil })
		req := httptest.NewRequest(stdhttp.MethodPost, "/suno/submit/MUSIC", strings.NewReader(`{"mv":"chirp-v3-0"}`))
		var msg sunoapi.SunoAPISubmitRequest
		err := dec(req, &msg)
		if err == nil {
			t.Fatal("expected unauthorized error")
		}
		se := kerrors.FromError(err)
		if se.Code != stdhttp.StatusUnauthorized {
			t.Fatalf("status = %d; want 401", se.Code)
		}
	})

	t.Run("decodes snake_case body with unknown fields discarded", func(t *testing.T) {
		dec := requestDecoder(func(context.Context, string) (bool, error) { return true, nil })
		req := httptest.NewRequest(stdhttp.MethodPost, "/suno/submit/MUSIC", strings.NewReader(`{
			"gpt_description_prompt": "lofi rain",
			"make_instrumental": true,
			"mv": "chirp-v3-0",
			"unknown_legacy_field": 123
		}`))
		var msg sunoapi.SunoAPISubmitRequest
		if err := dec(req, &msg); err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		if msg.GetGptDescriptionPrompt() != "lofi rain" || !msg.GetMakeInstrumental() || msg.GetMv() != "chirp-v3-0" {
			t.Fatalf("unexpected decoded message: %+v", &msg)
		}
	})

	t.Run("encodes snake_case response with numeric timestamps", func(t *testing.T) {
		val, err := structpb.NewValue([]any{map[string]any{"id": "clip-1", "audio_url": "https://cdn.example/a.mp3"}})
		if err != nil {
			t.Fatal(err)
		}
		msg := &sunoapi.SunoAPIFetchBatchResponse{
			Code:    "success",
			Message: "",
			Data: []*sunoapi.SunoAPITaskData{
				{
					TaskId:     "task-1",
					Action:     "MUSIC",
					Status:     "SUCCESS",
					Progress:   "100%",
					SubmitTime: 1700000000,
					StartTime:  1700000000,
					FinishTime: 1700000030,
					Data:       val,
				},
			},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(stdhttp.MethodPost, "/suno/fetch", nil)
		if err := encodeResponse(w, r, msg); err != nil {
			t.Fatalf("encodeResponse: %v", err)
		}
		var raw struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Data    []struct {
				TaskID     string `json:"task_id"`
				Status     string `json:"status"`
				SubmitTime int64  `json:"submit_time"`
				FinishTime int64  `json:"finish_time"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
			t.Fatalf("unmarshal into Go int64 struct failed (body=%s): %v", w.Body.String(), err)
		}
		if raw.Code != "success" || len(raw.Data) != 1 || raw.Data[0].SubmitTime != 1700000000 || raw.Data[0].FinishTime != 1700000030 {
			t.Fatalf("unexpected encoded body: %+v", raw)
		}
	})

	t.Run("encodes suno compat error envelope", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(stdhttp.MethodPost, "/suno/submit/BAD", nil)
		encodeError(w, r, kerrors.BadRequest("INVALID_ACTION", "action must be MUSIC or LYRICS"))
		if w.Code != stdhttp.StatusBadRequest {
			t.Fatalf("status = %d; want 400", w.Code)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal error body: %v", err)
		}
		if body["code"] != "invalid_action" || body["message"] != "action must be MUSIC or LYRICS" || body["data"] != nil {
			t.Fatalf("unexpected error body: %v", body)
		}
	})
}
