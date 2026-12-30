package biz

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

func decodeV0Error(t *testing.T, resp *SunoGatewayResponse) (code, msg string) {
	t.Helper()
	var body struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		t.Fatalf("unmarshal v0 error body %q: %v", string(resp.Body), err)
	}
	return body.Code, body.Error
}

func TestPoolUnavailableUnifiedFailoverBoundary(t *testing.T) {
	t.Run("empty pool returns 503 pool_unavailable", func(t *testing.T) {
		f := newGatewayFixture()
		rawKey, _ := f.addKey(t, "k-empty")

		resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable || code != SunoCodePoolUnavailable {
			t.Fatalf("got %d %q (%s); want 503 %s", resp.StatusCode, code, resp.Body, SunoCodePoolUnavailable)
		}
	})

	t.Run("all accounts cooled down returns 503 pool_unavailable", func(t *testing.T) {
		f := newGatewayFixture()
		rawKey, _ := f.addKey(t, "k-cooled")
		a1 := f.addAccount(t, "a1", 1, "tok1")
		a2 := f.addAccount(t, "a2", 2, "tok2")
		until := time.Now().Add(5 * time.Minute)
		_ = f.accRepo.SetCooldown(context.Background(), a1.ID, until, cooldownRateLimited)
		_ = f.accRepo.SetCooldown(context.Background(), a2.ID, until, cooldownOutOfCredits)

		resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable || code != SunoCodePoolUnavailable {
			t.Fatalf("got %d %q (%s); want 503 %s", resp.StatusCode, code, resp.Body, SunoCodePoolUnavailable)
		}
	})

	t.Run("sync retry exhausted on uncharged faults returns 503 pool_unavailable", func(t *testing.T) {
		cases := []struct {
			name   string
			driver func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error)
		}{
			{
				name:   "402 out of credits",
				driver: refuse(http.StatusPaymentRequired, `{"error":"Insufficient credits","code":"payment_required"}`),
			},
			{
				name:   "429 rate limited",
				driver: refuse(http.StatusTooManyRequests, `{"error":"Too many requests"}`),
			},
			{
				name:   "401 unauthorized",
				driver: refuse(http.StatusUnauthorized, `{"error":"expired"}`),
			},
			{
				name:   "uncharged upstream 500",
				driver: refuse(http.StatusInternalServerError, `{"error":"internal server error","code":"upstream_error"}`),
			},
			{
				name:   "uncharged upstream 503",
				driver: refuse(http.StatusServiceUnavailable, `{"error":"upstream overloaded","code":"upstream_error"}`),
			},
			{
				name:   "cloudflare waf challenge",
				driver: refuse(http.StatusServiceUnavailable, `{"error":"WAF challenge","code":"waf_challenge"}`),
			},
			{
				name:   "captcha solve failed",
				driver: refuse(http.StatusServiceUnavailable, `{"error":"Failed to solve CAPTCHA","code":"captcha_solve_failed"}`),
			},
			{
				name: "transport connection failure",
				driver: func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
					return nil, io.EOF
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newGatewayFixture()
				rawKey, _ := f.addKey(t, "k-"+tc.name)
				f.addAccount(t, "acc1", 1, "tok1")
				f.addAccount(t, "acc2", 2, "tok2")
				f.driver.fn = tc.driver

				resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
				code, _ := decodeV0Error(t, resp)
				if resp.StatusCode != http.StatusServiceUnavailable || code != SunoCodePoolUnavailable {
					t.Fatalf("got %d %q (%s); want 503 %s", resp.StatusCode, code, resp.Body, SunoCodePoolUnavailable)
				}
			})
		}
	})

	t.Run("compat submit lyrics with empty pool returns 503 pool_unavailable", func(t *testing.T) {
		f := newGatewayFixture()
		clips := newMemSunoClipRepo()
		tasks := newMemSunoTaskRepo()
		queue := &memSunoClipQueue{}
		f.uc.pipeline = NewSunoClipPipelineUsecase(clips, tasks, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
		rawKey, _ := f.addKey(t, "k-compat-empty")

		taskID, resp := f.uc.SubmitCompatLyrics(context.Background(), SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/lyrics",
			ClientPath:  "/suno/submit/LYRICS",
			Body:        []byte(`{"prompt":"rainy night"}`),
			BearerToken: rawKey,
		})
		if taskID != "" || resp == nil {
			t.Fatalf("taskID=%q resp=%+v; want error response", taskID, resp)
		}
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable || code != SunoCodePoolUnavailable {
			t.Fatalf("got %d %q (%s); want 503 %s", resp.StatusCode, code, resp.Body, SunoCodePoolUnavailable)
		}
	})
}

func TestPoolUnavailableStrictIsolation(t *testing.T) {
	t.Run("502 submit_unknown never becomes pool_unavailable even after later 500", func(t *testing.T) {
		f := newGatewayFixture()
		rawKey, _ := f.addKey(t, "k-su")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		f.addAccount(t, "acc2", 2, "tok2")
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			if req.Account.ID == a1.ID {
				return &SunoUpstreamResponse{
					StatusCode: http.StatusBadGateway,
					Body:       []byte(`{"error":"answer unreadable","code":"submit_unknown"}`),
				}, nil
			}
			return &SunoUpstreamResponse{
				StatusCode: http.StatusInternalServerError,
				Body:       []byte(`{"error":"upstream 500","code":"upstream_error"}`),
			}, nil
		}

		resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusBadGateway || code != SunoCodeSubmitUnknown {
			t.Fatalf("got %d %q (%s); want 502 %s", resp.StatusCode, code, resp.Body, SunoCodeSubmitUnknown)
		}
	})

	t.Run("502 preview_unresolved never becomes pool_unavailable even after later 429", func(t *testing.T) {
		f := newGatewayFixture()
		rawKey, _ := f.addKey(t, "k-pu")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		f.addAccount(t, "acc2", 2, "tok2")
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			if req.Account.ID == a1.ID {
				return &SunoUpstreamResponse{
					StatusCode: http.StatusBadGateway,
					Body:       []byte(`{"error":"ambiguous previews","code":"preview_unresolved"}`),
				}, nil
			}
			return &SunoUpstreamResponse{
				StatusCode: http.StatusTooManyRequests,
				Body:       []byte(`{"error":"rate limited"}`),
			}, nil
		}

		resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusBadGateway || code != SunoCodePreviewUnresolved {
			t.Fatalf("got %d %q (%s); want 502 %s", resp.StatusCode, code, resp.Body, SunoCodePreviewUnresolved)
		}
	})

	t.Run("504 upstream_timeout never becomes pool_unavailable", func(t *testing.T) {
		f := newGatewayFixture()
		rawKey, _ := f.addKey(t, "k-timeout")
		f.addAccount(t, "acc1", 1, "tok1")
		f.driver.fn = refuse(http.StatusGatewayTimeout, `{"error":"timed out waiting for lyrics","code":"upstream_timeout"}`)

		resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusGatewayTimeout || code != "upstream_timeout" {
			t.Fatalf("got %d %q (%s); want 504 upstream_timeout", resp.StatusCode, code, resp.Body)
		}
	})

	t.Run("400 invalid_request never becomes pool_unavailable", func(t *testing.T) {
		f := newGatewayFixture()
		rawKey, _ := f.addKey(t, "k-400")
		f.addAccount(t, "acc1", 1, "tok1")
		f.driver.fn = refuse(http.StatusBadRequest, `{"error":"prompt too long","code":"invalid_request"}`)

		resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusBadRequest || code != "invalid_request" {
			t.Fatalf("got %d %q (%s); want 400 invalid_request", resp.StatusCode, code, resp.Body)
		}
	})

	t.Run("403 account_unavailable on cross-group required affinity never becomes pool_unavailable", func(t *testing.T) {
		f := newGatewayFixture()
		ctx := context.Background()
		grpA := uuid.New()
		grpB := uuid.New()
		rawKeyB, keyB := f.addKey(t, "k-grpB")
		f.keyRepo.mu.Lock()
		f.keyRepo.keys[keyB.ID].GroupID = &grpB
		f.keyRepo.mu.Unlock()

		accA := f.addAccount(t, "accA", 1, "tokA")
		f.accRepo.mu.Lock()
		f.accRepo.accounts[accA.ID].GroupID = &grpA
		f.accRepo.mu.Unlock()
		_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
			ResourceType: SunoResourceMIDIUpload,
			ResourceID:   "midi-grp-a",
			AccountID:    accA.ID,
			APIKeyID:     keyB.ID,
		}})

		resp := f.uc.Handle(ctx, SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			Body:        []byte(`{"description":"test","model":"v6-wild","midi_upload_id":"midi-grp-a"}`),
			BearerToken: rawKeyB,
			Route: &SunoGatewayRoute{
				Operation:     "generate",
				Capability:    SunoCapAudio,
				Model:         "v6-wild",
				RequiredModel: "chirp-crow-wild",
				AffinityMode:  AffinityRequired,
				AffinityType:  SunoResourceMIDIUpload,
				AffinityID:    "midi-grp-a",
			},
		})
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusForbidden || code != "account_unavailable" {
			t.Fatalf("got %d %q (%s); want 403 account_unavailable", resp.StatusCode, code, resp.Body)
		}
	})

	t.Run("409 voice_slots_full never becomes pool_unavailable", func(t *testing.T) {
		f := newGatewayFixture()
		rawKey, _ := f.addKey(t, "k-slots")
		f.addAccount(t, "acc1", 1, "tok1")
		f.driver.fn = refuse(http.StatusConflict, `{"error":"slots full","code":"voice_slots_full"}`)

		resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusConflict || code != voiceSlotsFullCode {
			t.Fatalf("got %d %q (%s); want 409 %s", resp.StatusCode, code, resp.Body, voiceSlotsFullCode)
		}
	})

	t.Run("503 voice_cloning_disabled never becomes pool_unavailable", func(t *testing.T) {
		f := newGatewayFixture()
		rawKey, _ := f.addKey(t, "k-vcd")
		resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
			Method:      http.MethodGet,
			Path:        "/v0/voices/phrase",
			BearerToken: rawKey,
			Route: &SunoGatewayRoute{
				Operation:  VoiceOperationEnroll,
				Capability: SunoCapVoiceEnroll,
				VoiceStep:  VoiceStepPhrase,
			},
		})
		code, _ := decodeV0Error(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable || code != "voice_cloning_disabled" {
			t.Fatalf("got %d %q (%s); want 503 voice_cloning_disabled", resp.StatusCode, code, resp.Body)
		}
	})
}

func TestAsyncGetTaskErrorCode(t *testing.T) {
	getTaskView := func(t *testing.T, f *gatewayFixture, rawKey string, taskID uuid.UUID) (V0TaskResponse, map[string]any) {
		t.Helper()
		resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
			Method:      http.MethodGet,
			Path:        "/v0/tasks/" + taskID.String(),
			BearerToken: rawKey,
			Route: &SunoGatewayRoute{
				Operation:     "generate",
				Capability:    SunoCapAudio,
				AffinityID:    taskID.String(),
				LocalTaskRead: true,
			},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /v0/tasks/%s = %d %s", taskID, resp.StatusCode, resp.Body)
		}
		var out V0TaskResponse
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("unmarshal V0TaskResponse: %v", err)
		}
		var raw map[string]any
		if err := json.Unmarshal(resp.Body, &raw); err != nil {
			t.Fatalf("unmarshal raw task json: %v", err)
		}
		return out, raw
	}

	t.Run("submitted task omits error_code", func(t *testing.T) {
		f, rawKey, _, _, _, queue := asyncFixture(t)
		if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("enqueue = %d %s", resp.StatusCode, resp.Body)
		}
		out, raw := getTaskView(t, f, rawKey, queue.submits[0].TaskID)
		if out.Status != ClipUpstreamSubmitted || out.ErrorCode != nil {
			t.Fatalf("task = %+v; want submitted with nil error_code", out)
		}
		if _, exists := raw["error_code"]; exists {
			t.Fatalf("error_code key must be omitted when task is not in error: %v", raw)
		}
	})

	t.Run("uncharged retry exhaustion sets error_code=pool_unavailable", func(t *testing.T) {
		f, rawKey, _, _, _, queue := asyncFixture(t)
		tuning := DefaultSunoTuning()
		tuning.FailoverAttempts = 1
		f.uc.UseTuning(tuning)
		f.driver.fn = refuse(http.StatusInternalServerError, `{"error":"upstream 500","code":"upstream_error"}`)

		if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("enqueue = %d %s", resp.StatusCode, resp.Body)
		}
		payload := queue.submits[0]
		payload.DeadlineAt = time.Time{}
		if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
			t.Fatalf("SubmitClip: %v", err)
		}
		out, _ := getTaskView(t, f, rawKey, payload.TaskID)
		if out.Status != ClipUpstreamError || out.Error == nil || *out.Error == "" {
			t.Fatalf("task = %+v; want error with non-empty error message", out)
		}
		if out.ErrorCode == nil || *out.ErrorCode != SunoCodePoolUnavailable {
			t.Fatalf("error_code = %v; want %q", out.ErrorCode, SunoCodePoolUnavailable)
		}
	})

	t.Run("submit timeout before upstream acceptance sets error_code=pool_unavailable", func(t *testing.T) {
		f, rawKey, _, _, _, queue := asyncFixture(t)
		if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("enqueue = %d %s", resp.StatusCode, resp.Body)
		}
		payload := queue.submits[0]
		payload.DeadlineAt = time.Now().Add(-time.Second)
		if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
			t.Fatalf("SubmitClip: %v", err)
		}
		out, _ := getTaskView(t, f, rawKey, payload.TaskID)
		if out.Status != ClipUpstreamError || out.ErrorCode == nil || *out.ErrorCode != SunoCodePoolUnavailable {
			t.Fatalf("task = %+v; want error with error_code=%q", out, SunoCodePoolUnavailable)
		}
	})

	t.Run("submit_unknown sets error_code=submit_unknown", func(t *testing.T) {
		f, rawKey, _, _, _, queue := asyncFixture(t)
		tuning := DefaultSunoTuning()
		tuning.FailoverAttempts = 1
		f.uc.UseTuning(tuning)
		f.driver.fn = refuse(http.StatusBadGateway, `{"error":"answer unreadable","code":"submit_unknown"}`)

		if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("enqueue = %d %s", resp.StatusCode, resp.Body)
		}
		payload := queue.submits[0]
		payload.DeadlineAt = time.Time{}
		if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
			t.Fatalf("SubmitClip: %v", err)
		}
		out, _ := getTaskView(t, f, rawKey, payload.TaskID)
		if out.Status != ClipUpstreamError || out.ErrorCode == nil || *out.ErrorCode != SunoCodeSubmitUnknown {
			t.Fatalf("task = %+v; want error with error_code=%q", out, SunoCodeSubmitUnknown)
		}
	})

	t.Run("client 400 invalid_request sets error_code=invalid_request", func(t *testing.T) {
		f, rawKey, _, _, _, queue := asyncFixture(t)
		f.driver.fn = refuse(http.StatusBadRequest, `{"error":"bad prompt","code":"invalid_request"}`)

		if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("enqueue = %d %s", resp.StatusCode, resp.Body)
		}
		payload := queue.submits[0]
		if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
			t.Fatalf("SubmitClip: %v", err)
		}
		out, _ := getTaskView(t, f, rawKey, payload.TaskID)
		if out.Status != ClipUpstreamError || out.ErrorCode == nil || *out.ErrorCode != "invalid_request" {
			t.Fatalf("task = %+v; want error with error_code=invalid_request", out)
		}
	})

	t.Run("submitted clip failing during generation never returns pool_unavailable", func(t *testing.T) {
		f, rawKey, acc, clipRepo, taskRepo, _ := asyncFixture(t)
		ctx := context.Background()
		taskID := uuid.New()
		accID := acc.ID
		_ = taskRepo.Create(ctx, &SunoTask{
			ID:        taskID,
			RequestID: "req-clip-fail",
			APIKeyID:  uuid.New(),
			AccountID: &accID,
			Operation: "generate",
			Status:    ClipUpstreamQueued,
		})
		_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
			ClipID:         "c-fail-1",
			TaskID:         &taskID,
			AccountID:      acc.ID,
			Operation:      "generate",
			UpstreamStatus: ClipUpstreamError,
			MediaStatus:    ClipMediaFailed,
			ErrorStage:     ClipErrStageUpstream,
			ErrorMessage:   "generation failed upstream",
		})
		out, _ := getTaskView(t, f, rawKey, taskID)
		if out.Status != ClipUpstreamError || out.ErrorCode == nil || *out.ErrorCode != ClipErrStageUpstream {
			t.Fatalf("task = %+v; want error with error_code=%q (never pool_unavailable)", out, ClipErrStageUpstream)
		}
	})

	t.Run("transport error in uncharged failover sets error_code=pool_unavailable", func(t *testing.T) {
		f, rawKey, _, _, _, queue := asyncFixture(t)
		tuning := DefaultSunoTuning()
		tuning.FailoverAttempts = 1
		f.uc.UseTuning(tuning)
		f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			return nil, errors.New("dial tcp: connection refused")
		}

		if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("enqueue = %d %s", resp.StatusCode, resp.Body)
		}
		payload := queue.submits[0]
		payload.DeadlineAt = time.Time{}
		if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
			t.Fatalf("SubmitClip: %v", err)
		}
		out, _ := getTaskView(t, f, rawKey, payload.TaskID)
		if out.Status != ClipUpstreamError || out.ErrorCode == nil || *out.ErrorCode != SunoCodePoolUnavailable {
			t.Fatalf("task = %+v; want error with error_code=%q", out, SunoCodePoolUnavailable)
		}
	})
}
