package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
	"github.com/google/uuid"
)

type fakeV0Client struct {
	calls        atomic.Int32
	fetchCalls   atomic.Int32
	fn           func(ctx context.Context, proxyChain ProxyChain, baseURL, apiKey string) (*SunoV0ConnectivityResult, error)
	fetchFn      func(ctx context.Context, proxyChain ProxyChain, baseURL, apiKey string) ([]SunoAccountModel, error)
}

func (c *fakeV0Client) CheckConnectivity(ctx context.Context, proxyChain ProxyChain, baseURL, apiKey string) (*SunoV0ConnectivityResult, error) {
	c.calls.Add(1)
	if c.fn != nil {
		return c.fn(ctx, proxyChain, baseURL, apiKey)
	}
	return &SunoV0ConnectivityResult{OK: true, StatusCode: 404, LatencyMs: 12, Message: "Connected"}, nil
}

func (c *fakeV0Client) FetchModels(ctx context.Context, proxyChain ProxyChain, baseURL, apiKey string) ([]SunoAccountModel, error) {
	c.fetchCalls.Add(1)
	if c.fetchFn != nil {
		return c.fetchFn(ctx, proxyChain, baseURL, apiKey)
	}
	return []SunoAccountModel{
		{Name: "v6", MV: StudioModelV6, Label: "Suno v6", IsDefault: true},
		{Name: "custom-pro", MV: "", Label: "Custom Pro"},
	}, nil
}

type fakeOAuthGuardClient struct {
	refreshCalls atomic.Int32
	billingCalls atomic.Int32
}

func (c *fakeOAuthGuardClient) RefreshSession(_ context.Context, _ ProxyChain, _, _, _ string) (*SunoOAuthTokenSet, error) {
	c.refreshCalls.Add(1)
	return nil, errors.New("unexpected OAuth RefreshSession call")
}

func (c *fakeOAuthGuardClient) GetBilling(_ context.Context, _ ProxyChain, _ string, _ uuid.UUID) (*SunoOAuthBilling, error) {
	c.billingCalls.Add(1)
	return nil, errors.New("unexpected Studio GetBilling call")
}

func TestNormalizeV0BaseURL(t *testing.T) {
	valid := map[string]string{
		"https://api.humdock.com/":          "https://api.humdock.com",
		"https://api.humdock.com///":        "https://api.humdock.com",
		"https://api.humdock.com/v0":        "https://api.humdock.com",
		"https://api.humdock.com/v0/":       "https://api.humdock.com",
		"https://api.humdock.com/proxy/V0/": "https://api.humdock.com/proxy",
		"http://127.0.0.1:8000/sub/":        "http://127.0.0.1:8000/sub",
		"  HTTPS://Example.COM/gateway ":    "https://Example.COM/gateway",
	}
	for in, want := range valid {
		got, err := NormalizeV0BaseURL(in)
		if err != nil || got != want {
			t.Fatalf("NormalizeV0BaseURL(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	for _, bad := range []string{
		"",
		"ftp://example.com",
		"api.humdock.com",
		"https://user:pass@example.com",
		"https://example.com?a=1",
	} {
		if _, err := NormalizeV0BaseURL(bad); err == nil {
			t.Fatalf("expected error for invalid base_url %q", bad)
		}
	}
}

func v0AdminCtx(perms ...string) context.Context {
	return WithPrincipal(context.Background(), &Principal{
		User:    &User{ID: uuid.New(), Email: "admin@example.com"},
		Session: &Session{},
		Access:  &Access{Permissions: perms},
	})
}

func TestSunoV0AccountImportUpdateAndOAuthIsolation(t *testing.T) {
	ctx := v0AdminCtx(PermAccountRead, PermAccountCreate, PermAccountUpdate)
	repo := newMemSunoAccountRepo()
	state := newMemSunoStateRepo()
	oauthGuard := &fakeOAuthGuardClient{}
	v0Client := &fakeV0Client{}
	box, err := secure.NewBox("0123456789abcdef0123456789abcdef", sunoCredBoxPurpose)
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	uc := NewSunoAccountUsecaseWithBox(repo, state, oauthGuard, nil, box)
	uc.UseV0Client(v0Client)

	prio := 0
	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{
			AuthType:  SunoAuthTypeV0,
			V0BaseURL: "https://api.humdock.com/",
			V0APIKey:  "sk-hum-secret-1",
		},
		Name:     "HUM Music Cloud",
		Priority: &prio,
		Weight:   1,
	})
	if err != nil {
		t.Fatalf("ImportAccount v0: %v", err)
	}
	if acc.AuthType != SunoAuthTypeV0 || acc.BaseURL != "https://api.humdock.com" || acc.Priority != 0 {
		t.Fatalf("unexpected imported account: %+v", acc)
	}

	// AccessToken unseals static API key directly; never calls Clerk.
	tok, _, err := uc.AccessToken(ctx, acc.ID)
	if err != nil || tok != "sk-hum-secret-1" {
		t.Fatalf("AccessToken: (%q, %v), want sk-hum-secret-1", tok, err)
	}
	// ForceRefreshAccessToken never calls Clerk for v0.
	if ftok, _, err := uc.ForceRefreshAccessToken(ctx, acc.ID); err != nil || ftok != "" {
		t.Fatalf("ForceRefreshAccessToken v0: (%q, %v), want empty nil", ftok, err)
	}

	// Changing base_url with empty api_key MUST be rejected so old key is never sent to a new host.
	if _, err := uc.UpdateAccount(ctx, acc.ID, SunoAccountUpdateInput{
		Name:     "HUM Music Cloud EU",
		Priority: 10,
		Weight:   2,
		BaseURL:  "https://eu.api.humdock.com/",
		APIKey:   "",
	}); err == nil {
		t.Fatalf("expected error when changing base_url without supplying a new api_key")
	}

	// Keeping normalized base_url unchanged with empty api_key preserves original key.
	updatedSame, err := uc.UpdateAccount(ctx, acc.ID, SunoAccountUpdateInput{
		Name:     "HUM Music Cloud Renamed",
		Priority: 10,
		Weight:   2,
		BaseURL:  "https://api.humdock.com///",
		APIKey:   "",
	})
	if err != nil || updatedSame.BaseURL != "https://api.humdock.com" {
		t.Fatalf("UpdateAccount unchanged base_url: %+v err=%v", updatedSame, err)
	}
	if tok, _, err := uc.AccessToken(ctx, acc.ID); err != nil || tok != "sk-hum-secret-1" {
		t.Fatalf("expected original key preserved, got (%q, %v)", tok, err)
	}

	// Changing base_url WITH a new api_key verifies connectivity and atomically updates both.
	updatedNew, err := uc.UpdateAccount(ctx, acc.ID, SunoAccountUpdateInput{
		Name:     "HUM Music Cloud EU",
		Priority: 20,
		Weight:   2,
		BaseURL:  "https://eu.api.humdock.com/",
		APIKey:   "sk-hum-secret-2",
	})
	if err != nil || updatedNew.BaseURL != "https://eu.api.humdock.com" {
		t.Fatalf("UpdateAccount change base_url + key: %+v err=%v", updatedNew, err)
	}
	if tok, _, err := uc.AccessToken(ctx, acc.ID); err != nil || tok != "sk-hum-secret-2" {
		t.Fatalf("expected rotated key, got (%q, %v)", tok, err)
	}

	// ProbeAccountModels / FetchAccountModels for v0 fetch real upstream models via FetchModels and do not misreport a live Studio tier.
	probed, err := uc.ProbeAccountModels(ctx, SunoCredentialsInput{
		AuthType:  SunoAuthTypeV0,
		V0BaseURL: "https://eu.api.humdock.com/v1",
		V0APIKey:  "sk-hum-secret-2",
	}, nil)
	if err != nil || probed.Tier != "" || len(probed.Models) != 2 || probed.Models[1].Name != "custom-pro" || probed.Models[1].MV != "" {
		t.Fatalf("ProbeAccountModels v0: %+v err=%v", probed, err)
	}
	fetched, err := uc.FetchAccountModels(ctx, acc.ID)
	if err != nil || fetched.Tier != "" || len(fetched.Models) != 2 || fetched.Models[1].Name != "custom-pro" {
		t.Fatalf("FetchAccountModels v0: %+v err=%v", fetched, err)
	}
	if v0Client.fetchCalls.Load() != 2 {
		t.Fatalf("expected 2 FetchModels calls, got %d", v0Client.fetchCalls.Load())
	}

	// ProbeAccountModels / FetchAccountModels surface real upstream errors (never silently fabricate presets).
	v0Client.fetchFn = func(_ context.Context, _ ProxyChain, _, _ string) ([]SunoAccountModel, error) {
		return nil, &SunoUpstreamError{StatusCode: http.StatusUnauthorized, Code: "unauthorized", Message: "Upstream rejected the API key (401 Unauthorized)"}
	}
	if _, err := uc.ProbeAccountModels(ctx, SunoCredentialsInput{
		AuthType:  SunoAuthTypeV0,
		V0BaseURL: "https://eu.api.humdock.com",
		V0APIKey:  "bad-key",
	}, nil); !errors.Is(err, ErrSunoInvalidCredentials) {
		t.Fatalf("expected ErrSunoInvalidCredentials on 401 FetchModels, got %v", err)
	}
	v0Client.fetchFn = func(_ context.Context, _ ProxyChain, _, _ string) ([]SunoAccountModel, error) {
		return nil, &SunoUpstreamError{StatusCode: http.StatusNotFound, Code: "models_endpoint_unsupported", Message: `upstream does not expose /v0/models or /v1/models`}
	}
	if _, err := uc.FetchAccountModels(ctx, acc.ID); err == nil || !strings.Contains(err.Error(), "/v0/models") {
		t.Fatalf("expected clear 404 unsupported error from FetchAccountModels, got %v", err)
	}
	v0Client.fetchFn = func(_ context.Context, _ ProxyChain, _, _ string) ([]SunoAccountModel, error) {
		return []SunoAccountModel{}, nil
	}
	if _, err := uc.FetchAccountModels(ctx, acc.ID); err == nil || !strings.Contains(err.Error(), "0 models") {
		t.Fatalf("expected error on 0 models from FetchAccountModels, got %v", err)
	}
	v0Client.fetchFn = nil

	// CheckConnectivity remains intact for account card health checks.
	if connRes, err := uc.CheckConnectivity(ctx, acc.ID); err != nil || !connRes.OK {
		t.Fatalf("CheckConnectivity v0: res=%+v err=%v", connRes, err)
	}

	// BatchGetBilling, RefreshBilling, and missing-account refreshBilling never touch OAuth/Studio.
	if _, err := uc.BatchGetBilling(ctx, []uuid.UUID{acc.ID}, true); err != nil {
		t.Fatalf("BatchGetBilling v0: %v", err)
	}
	if _, err := uc.RefreshBilling(ctx, acc.ID); err != nil {
		t.Fatalf("RefreshBilling v0: %v", err)
	}
	if _, err := uc.RefreshBilling(ctx, uuid.New()); !errors.Is(err, ErrSunoAccountNotFound) {
		t.Fatalf("expected ErrSunoAccountNotFound on missing account refreshBilling, got %v", err)
	}
	if oauthGuard.refreshCalls.Load() != 0 || oauthGuard.billingCalls.Load() != 0 {
		t.Fatalf("OAuth/Studio was unexpectedly called for v0 account: refresh=%d billing=%d",
			oauthGuard.refreshCalls.Load(), oauthGuard.billingCalls.Load())
	}

	// ListAccountsWithQueueFilter filters by auth_type.
	_, _ = repo.Create(ctx, &SunoAccount{
		Name: "oauth-1", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		Tier: SunoTierPro, CredentialsEncrypted: "sealed", Weight: 1,
	})
	v0List, err := uc.ListAccountsWithQueueFilter(ctx, SunoAuthTypeV0)
	if err != nil || len(v0List.Accounts) != 1 || v0List.Accounts[0].ID != acc.ID {
		t.Fatalf("ListAccountsWithQueueFilter(v0): %+v err=%v", v0List, err)
	}
	oauthList, err := uc.ListAccountsWithQueueFilter(ctx, SunoAuthTypeOAuth)
	if err != nil || len(oauthList.Accounts) != 1 || oauthList.Accounts[0].AuthType != SunoAuthTypeOAuth {
		t.Fatalf("ListAccountsWithQueueFilter(oauth): %+v err=%v", oauthList, err)
	}
}

type v0TestDriver struct {
	authType  string
	forwardFn func(ctx context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error)
	midiFn    func(ctx context.Context, req SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error)
	audioData []byte
}

func (d *v0TestDriver) AuthType() string { return d.authType }
func (d *v0TestDriver) Supports(cap SunoCapability) bool {
	switch cap {
	case SunoCapAudio, SunoCapUpload, SunoCapSounds, SunoCapSpeech:
		return true
	default:
		return false
	}
}
func (d *v0TestDriver) Forward(ctx context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
	return d.forwardFn(ctx, req)
}
func (d *v0TestDriver) FetchClipAudio(_ context.Context, _ SunoUpstreamRequest, _, _ string) ([]byte, string, error) {
	return d.audioData, "audio/mpeg", nil
}
func (d *v0TestDriver) FetchMedia(_ context.Context, _ SunoUpstreamRequest, _ string) ([]byte, string, error) {
	return []byte("jpeg-bytes"), "image/jpeg", nil
}
func (d *v0TestDriver) TranscribeMIDI(ctx context.Context, req SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error) {
	if d.midiFn != nil {
		return d.midiFn(ctx, req, clipID)
	}
	return nil, errors.New("unexpected TranscribeMIDI call")
}

func TestSunoV0PriorityFailoverPartialClipsSweepAndAffinity(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()

	// Priority group: high-priority OAuth (priority=0) + lower-priority v0 (priority=10, tier=free).
	groupID := uuid.New()
	oauthAcc, err := f.accRepo.Create(ctx, &SunoAccount{
		Name: "oauth-primary", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		Tier: SunoTierPro, Priority: 0, Weight: 1, MaxConcurrency: 5, GroupID: &groupID,
	})
	if err != nil {
		t.Fatalf("create oauthAcc: %v", err)
	}
	v0Acc, err := f.accRepo.Create(ctx, &SunoAccount{
		Name: "v0-fallback", AuthType: SunoAuthTypeV0, BaseURL: "https://api.humdock.com",
		Status: SunoAccountStatusActive, Tier: SunoTierFree, Priority: 10, Weight: 1, MaxConcurrency: 5, GroupID: &groupID,
	})
	if err != nil {
		t.Fatalf("create v0Acc: %v", err)
	}
	f.tokens.tokens[oauthAcc.ID] = "oauth-jwt"
	f.tokens.tokens[v0Acc.ID] = "v0-api-key"

	var oauthCalls, v0TaskPolls, v0StemCalls atomic.Int32
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		oauthCalls.Add(1)
		return &SunoUpstreamResponse{
			StatusCode: http.StatusTooManyRequests,
			Body:       []byte(`{"code":"rate_limited","error":"too many requests"}`),
		}, nil
	}

	v0Drv := &v0TestDriver{
		authType:  SunoAuthTypeV0,
		audioData: []byte("ID3-fake-mp3-audio"),
		forwardFn: func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			switch {
			case req.Method == http.MethodPost && req.Path == "/v0/audio":
				if req.IdempotencyKey == "" {
					t.Fatalf("expected IdempotencyKey on async v0 POST")
				}
				return &SunoUpstreamResponse{
					StatusCode: http.StatusOK,
					Body:       []byte(`{"task_id":"remote-task-77","status":"submitted"}`),
				}, nil
			case req.Method == http.MethodGet && req.Path == "/v0/tasks/remote-task-77":
				if req.Account.ID != v0Acc.ID {
					t.Fatalf("remote task polled on wrong account %s, want %s", req.Account.ID, v0Acc.ID)
				}
				switch v0TaskPolls.Add(1) {
				case 1:
					// Poll 1: still queued, 0 clips.
					return &SunoUpstreamResponse{
						StatusCode: http.StatusOK,
						Body:       []byte(`{"id":"remote-task-77","status":"queued","clips":[]}`),
					}, nil
				case 2:
					// Poll 2: streaming with ONLY 1 partial clip — must NOT stop polling yet!
					return &SunoUpstreamResponse{
						StatusCode: http.StatusOK,
						Body:       []byte(`{"id":"remote-task-77","status":"streaming","clips":[{"id":"v0-clip-1","title":"Cloud Song 1","status":"streaming"}]}`),
					}, nil
				default:
					// Poll 3: complete with BOTH clips!
					return &SunoUpstreamResponse{
						StatusCode: http.StatusOK,
						Body:       []byte(`{"id":"remote-task-77","status":"complete","clips":[{"id":"v0-clip-1","title":"Cloud Song 1","status":"complete","audio_url":"https://cdn.humdock.com/v0-clip-1.mp3"},{"id":"v0-clip-2","title":"Cloud Song 2","status":"complete","audio_url":"https://cdn.humdock.com/v0-clip-2.mp3"}]}`),
					}, nil
				}
			case req.Method == http.MethodPost && req.Path == "/v0/audio/v0-clip-1/stems":
				if req.Account.ID != v0Acc.ID {
					t.Fatalf("stems routed to wrong account %s, want owning v0 account %s", req.Account.ID, v0Acc.ID)
				}
				v0StemCalls.Add(1)
				return &SunoUpstreamResponse{
					StatusCode: http.StatusOK,
					Body:       []byte(`{"task_id":"remote-stem-task-88","status":"submitted"}`),
				}, nil
			default:
				return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"not found"}`)}, nil
			}
		},
	}

	store := newMemObjectStore()
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	taskRepo.clips = clipRepo
	taskRepo.keyRepo = f.keyRepo
	queue := &memSunoClipQueue{}
	pipeline := NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver, v0Drv})
	pipeline.UseState(f.stateRepo)
	pipeline.UseRemoteTaskDeps(f.resRepo, f.logRepo, f.keyRepo)
	f.uc.pipeline = pipeline
	f.uc.drivers[SunoAuthTypeV0] = v0Drv

	taskID := uuid.New()
	reqID := "req-v0-e2e-1"
	_, apiKey := f.addKey(t, "v0-client-key")
	if err := taskRepo.Create(ctx, &SunoTask{
		ID:        taskID,
		RequestID: reqID,
		APIKeyID:  apiKey.ID,
		Operation: "generate",
		Model:     "v6",
		Status:    ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	payload := SunoSubmitClipPayload{
		RequestID:  reqID,
		TaskID:     taskID,
		APIKeyID:   apiKey.ID,
		GroupID:    &groupID,
		Method:     http.MethodPost,
		Path:       "/v0/audio",
		Body:       []byte(`{"description":"sunrise synthwave","model":"v6","max_mode":true}`),
		StartedAt:  time.Now().UTC(),
		Attempt:    1,
		DeadlineAt: time.Now().UTC().Add(time.Minute),
		Route: SunoGatewayRoute{
			Operation:        "generate",
			Capability:       SunoCapAudio,
			Model:            "v6",
			RequiredModel:    StudioModelV6,
			EmitsType:        SunoResourceClip,
			TracksAsyncClip:  true,
			MaxMode:          true,
			RequiresPaidPlan: true,
		},
	}

	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if oauthCalls.Load() != 1 {
		t.Fatalf("expected 1 OAuth primary attempt before failover, got %d", oauthCalls.Load())
	}
	task, err := taskRepo.Get(ctx, taskID)
	if err != nil || task.AccountID == nil || *task.AccountID != v0Acc.ID || task.UpstreamTaskID != "remote-task-77" {
		t.Fatalf("task after v0 submit: %+v err=%v", task, err)
	}
	if task.Result == nil || task.Result.RemotePoll == nil || !task.Result.RemotePoll.MaxMode {
		t.Fatalf("expected RemotePoll.MaxMode persisted on task, got %+v", task.Result)
	}

	// Poll 1: queued -> reschedules.
	if err := pipeline.PollRemoteTask(ctx, queue.remotePolls[0]); err != nil {
		t.Fatalf("PollRemoteTask #1: %v", err)
	}
	// Poll 2: streaming with 1 partial clip -> persists clip 1 AND reschedules poll (does NOT drop clip 2!).
	if err := pipeline.PollRemoteTask(ctx, queue.remotePolls[1]); err != nil {
		t.Fatalf("PollRemoteTask #2: %v", err)
	}
	if len(queue.remotePolls) != 3 {
		t.Fatalf("expected PollRemoteTask to continue polling after partial clip batch, got %d polls", len(queue.remotePolls))
	}

	// Simulate SweepStale recovery after crash: verify MaxMode is restored from DB and duplicate sweep is suppressed!
	staleTime := time.Now().UTC().Add(10 * time.Minute)
	pipeline.now = func() time.Time { return staleTime }
	taskRepo.now = func() time.Time { return staleTime }
	sweep1, err := pipeline.SweepStale(ctx)
	if err != nil || sweep1.Repolled < 1 {
		t.Fatalf("SweepStale #1: res=%+v err=%v", sweep1, err)
	}
	recoveredPayload := queue.remotePolls[len(queue.remotePolls)-1]
	if !recoveredPayload.MaxMode {
		t.Fatalf("SweepStale lost MaxMode metadata on recovered remote poll: %+v", recoveredPayload)
	}
	// Immediate second sweep must NOT re-enqueue because SweepStale touched UpdatedAt.
	beforeCount := len(queue.remotePolls)
	if _, err := pipeline.SweepStale(ctx); err != nil {
		t.Fatalf("SweepStale #2: %v", err)
	}
	if len(queue.remotePolls) != beforeCount {
		t.Fatalf("SweepStale spammed duplicate remote poll: before=%d after=%d", beforeCount, len(queue.remotePolls))
	}

	// Poll 3: complete with BOTH clips -> persists clip 1 & 2, binds resources, records usage once!
	if err := pipeline.PollRemoteTask(ctx, recoveredPayload); err != nil {
		t.Fatalf("PollRemoteTask #3: %v", err)
	}
	// Calling PollRemoteTask again after ClipsSynced=true must be a complete no-op (idempotent usage stats!).
	if err := pipeline.PollRemoteTask(ctx, recoveredPayload); err != nil {
		t.Fatalf("PollRemoteTask #4 (idempotent): %v", err)
	}
	if gotKey, _ := f.keyRepo.Get(ctx, apiKey.ID); gotKey.Songs != 2 || gotKey.SuccessfulCalls != 1 {
		t.Fatalf("expected idempotent key usage (1 success call, 2 songs), got %+v", gotKey)
	}

	for _, cid := range []string{"v0-clip-1", "v0-clip-2"} {
		clip, err := clipRepo.GetByClipID(ctx, cid)
		if err != nil || clip.AccountID != v0Acc.ID || clip.UpstreamStatus != ClipUpstreamComplete {
			t.Fatalf("unexpected persisted clip %s: %+v err=%v", cid, clip, err)
		}
		res, err := f.resRepo.Get(ctx, SunoResourceClip, cid)
		if err != nil || res == nil || res.AccountID != v0Acc.ID {
			t.Fatalf("expected clip resource affinity %s bound to v0Acc=%s, got %+v err=%v", cid, v0Acc.ID, res, err)
		}
	}
	if len(queue.ingests) != 2 {
		t.Fatalf("expected 2 media ingests enqueued, got %+v", queue.ingests)
	}

	for _, ing := range queue.ingests {
		if err := pipeline.IngestMedia(ctx, ing); err != nil {
			t.Fatalf("IngestMedia %s: %v", ing.ClipID, err)
		}
	}
	finalTask, _ := taskRepo.Get(ctx, taskID)
	if finalTask.Status != ClipUpstreamComplete {
		t.Fatalf("expected local task complete, got %s", finalTask.Status)
	}

	// Subsequent stems request on v0-clip-1 must stick strictly to owning v0Acc even after OAuth cooldown is cleared!
	_ = f.accRepo.ClearCooldown(ctx, oauthAcc.ID)
	stemsTaskID := uuid.New()
	_ = taskRepo.Create(ctx, &SunoTask{
		ID: stemsTaskID, RequestID: "req-v0-stems", APIKeyID: apiKey.ID, Operation: "stems", Status: ClipUpstreamSubmitted,
	})
	stemsPayload := SunoSubmitClipPayload{
		RequestID:  "req-v0-stems",
		TaskID:     stemsTaskID,
		APIKeyID:   apiKey.ID,
		GroupID:    &groupID,
		Method:     http.MethodPost,
		Path:       "/v0/audio/v0-clip-1/stems",
		Body:       []byte(`{"mode":"two"}`),
		StartedAt:  time.Now().UTC(),
		Attempt:    1,
		DeadlineAt: time.Now().UTC().Add(time.Minute),
		Route: SunoGatewayRoute{
			Operation:        "stems",
			Capability:       SunoCapAudio,
			AffinityMode:     AffinityRequired,
			AffinityType:     SunoResourceClip,
			AffinityID:       "v0-clip-1",
			EmitsType:        SunoResourceStemGroup,
			TracksAsyncClip:  true,
			StemMode:         "two",
			RequiresPaidPlan: true,
		},
	}
	if err := f.uc.SubmitClip(ctx, stemsPayload); err != nil {
		t.Fatalf("SubmitClip stems: %v", err)
	}
	if v0StemCalls.Load() != 1 {
		t.Fatalf("expected stems strictly routed to owning v0 account, got %d calls", v0StemCalls.Load())
	}
}

func TestSunoV0SubmitUnknownPreventsDoubleSubmitAcrossLeasedUnleasedAnd502(t *testing.T) {
	cases := []struct {
		name         string
		leased       bool
		firstResp    *SunoUpstreamResponse
		firstErr     error
		wantCalls    int32
		wantStatus   string
		wantErrStage string
	}{
		{
			name:       "DBQueue leased transport loss fails over to second healthy account",
			leased:     true,
			firstErr:   ErrSunoTransport,
			wantCalls:  2,
			wantStatus: ClipUpstreamQueued,
		},
		{
			name:       "Asynq unleased transport loss fails over to second healthy account",
			leased:     false,
			firstErr:   ErrSunoTransport,
			wantCalls:  2,
			wantStatus: ClipUpstreamQueued,
		},
		{
			name:       "v0 504 Gateway Timeout fails over to second healthy account",
			leased:     false,
			firstResp:  &SunoUpstreamResponse{StatusCode: http.StatusGatewayTimeout, Body: []byte(`{"error":"gateway timeout"}`)},
			wantCalls:  2,
			wantStatus: ClipUpstreamQueued,
		},
		{
			name:       "v0 proxy jitter 502 Bad Gateway cleanly fails over to second account",
			leased:     false,
			firstResp:  &SunoUpstreamResponse{StatusCode: http.StatusBadGateway, Body: []byte(`{"error":"bad gateway"}`)},
			wantCalls:  2,
			wantStatus: ClipUpstreamQueued,
		},
		{
			name:       "v0 429 rate limited cleanly fails over to second account",
			leased:     false,
			firstResp:  &SunoUpstreamResponse{StatusCode: http.StatusTooManyRequests, Body: []byte(`{"code":"rate_limited","error":"slow down"}`)},
			wantCalls:  2,
			wantStatus: ClipUpstreamQueued,
		},
		{
			name:       "v0 503 pool_unavailable cleanly fails over to second account",
			leased:     false,
			firstResp:  &SunoUpstreamResponse{StatusCode: http.StatusServiceUnavailable, Body: []byte(`{"code":"pool_unavailable","error":"no upstream"}`)},
			wantCalls:  2,
			wantStatus: ClipUpstreamQueued,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.leased {
				ctx = WithDeliveryLease(ctx, &BackgroundJob{ID: uuid.New(), Token: "lease-1"})
			}
			f := newGatewayFixture()

			v0First, _ := f.accRepo.Create(ctx, &SunoAccount{
				Name: "v0-1", AuthType: SunoAuthTypeV0, BaseURL: "https://a.example.com",
				Status: SunoAccountStatusActive, Priority: 0, Weight: 1, MaxConcurrency: 5,
			})
			v0Second, _ := f.accRepo.Create(ctx, &SunoAccount{
				Name: "v0-2", AuthType: SunoAuthTypeV0, BaseURL: "https://b.example.com",
				Status: SunoAccountStatusActive, Priority: 1, Weight: 1, MaxConcurrency: 5,
			})
			f.tokens.tokens[v0First.ID] = "k1"
			f.tokens.tokens[v0Second.ID] = "k2"

			var calls atomic.Int32
			v0Drv := &v0TestDriver{
				authType: SunoAuthTypeV0,
				forwardFn: func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
					n := calls.Add(1)
					if n == 1 {
						return tc.firstResp, tc.firstErr
					}
					return &SunoUpstreamResponse{
						StatusCode: http.StatusOK,
						Body:       []byte(`{"task_id":"remote-ok-2","status":"submitted"}`),
					}, nil
				},
			}

			taskRepo := newMemSunoTaskRepo()
			clipRepo := newMemSunoClipRepo()
			queue := &memSunoClipQueue{}
			pipeline := NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{v0Drv})
			pipeline.UseState(f.stateRepo)
			f.uc.pipeline = pipeline
			f.uc.drivers[SunoAuthTypeV0] = v0Drv

			taskID := uuid.New()
			_ = taskRepo.Create(ctx, &SunoTask{
				ID: taskID, RequestID: "req-" + taskID.String(), APIKeyID: uuid.New(), Operation: "generate", Status: ClipUpstreamSubmitted,
			})
			payload := SunoSubmitClipPayload{
				RequestID:  "req-" + taskID.String(),
				TaskID:     taskID,
				APIKeyID:   uuid.New(),
				Method:     http.MethodPost,
				Path:       "/v0/audio",
				Body:       []byte(`{"description":"test"}`),
				StartedAt:  time.Now().UTC(),
				Attempt:    1,
				DeadlineAt: time.Now().UTC().Add(time.Minute),
				Route: SunoGatewayRoute{
					Operation:       "generate",
					Capability:      SunoCapAudio,
					Model:           "v6",
					RequiredModel:   StudioModelV6,
					TracksAsyncClip: true,
				},
			}

			if err := f.uc.SubmitClip(ctx, payload); err != nil {
				t.Fatalf("SubmitClip: %v", err)
			}
			if calls.Load() != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls.Load(), tc.wantCalls)
			}
			got, _ := taskRepo.Get(ctx, taskID)
			if got.Status != tc.wantStatus {
				t.Fatalf("task status = %s, want %s (task=%+v)", got.Status, tc.wantStatus, got)
			}
			if tc.wantErrStage != "" && got.ErrorStage != tc.wantErrStage {
				t.Fatalf("error_stage = %q, want %q", got.ErrorStage, tc.wantErrStage)
			}
		})
	}
}

func TestSunoV0MIDIAcceptedNeverMigratesAndGuardsFence(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()

	// Owning v0 account (currently cooled down) + healthy OAuth account that could be a migration target.
	v0Acc, _ := f.accRepo.Create(ctx, &SunoAccount{
		Name: "v0-midi-owner", AuthType: SunoAuthTypeV0, BaseURL: "https://api.humdock.com",
		Status: SunoAccountStatusActive, Priority: 0, Weight: 1, MaxConcurrency: 5,
	})
	oauthAcc, _ := f.accRepo.Create(ctx, &SunoAccount{
		Name: "oauth-paid", AuthType: SunoAuthTypeOAuth,
		Status: SunoAccountStatusActive, Tier: SunoTierPro, Priority: 1, Weight: 1, MaxConcurrency: 5,
	})
	f.tokens.tokens[v0Acc.ID] = "v0-key"
	f.tokens.tokens[oauthAcc.ID] = "oauth-jwt"

	var v0Calls, oauthCalls atomic.Int32
	v0Drv := &v0TestDriver{
		authType: SunoAuthTypeV0,
		midiFn: func(_ context.Context, req SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error) {
			v0Calls.Add(1)
			if req.UpstreamTaskID != "remote-midi-99" {
				t.Fatalf("expected GET poll with upstream_task_id=remote-midi-99, got %q", req.UpstreamTaskID)
			}
			return &SunoMIDITranscriptionResult{Status: "processing", UpstreamTaskID: "remote-midi-99"}, nil
		},
	}
	oauthDrv := &stubMIDIDriver{
		fakeSunoDriver: f.driver,
		fn: func(_ context.Context, _ string) (*SunoMIDITranscriptionResult, error) {
			oauthCalls.Add(1)
			return &SunoMIDITranscriptionResult{Status: "ok"}, nil
		},
	}
	f.uc.drivers[SunoAuthTypeV0] = v0Drv
	f.uc.drivers[SunoAuthTypeOAuth] = oauthDrv

	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{v0Drv, oauthDrv})

	// Put v0Acc in cooldown so a naive check would try to migrate; because
	// upstream_task_id is already persisted, ProcessMIDI MUST poll v0Acc only!
	_ = f.accRepo.SetCooldown(ctx, v0Acc.ID, time.Now().UTC().Add(time.Hour), cooldownRateLimited)

	taskID := uuid.New()
	accID := v0Acc.ID
	_ = taskRepo.Create(ctx, &SunoTask{
		ID: taskID, RequestID: "req-v0-midi-poll", APIKeyID: uuid.New(), AccountID: &accID,
		UpstreamTaskID: "remote-midi-99", Operation: "midi", Status: ClipUpstreamQueued,
	})

	if err := f.uc.ProcessMIDI(ctx, SunoMIDIPayload{
		RequestID: "req-v0-midi-poll", TaskID: taskID, ClipID: "clip-1",
		AccountID: v0Acc.ID, APIKeyID: uuid.New(), StartedAt: time.Now().UTC(), Attempt: 1, DeadlineAt: time.Now().UTC().Add(time.Minute),
	}); err != nil {
		t.Fatalf("ProcessMIDI accepted v0: %v", err)
	}
	if v0Calls.Load() != 1 || oauthCalls.Load() != 0 {
		t.Fatalf("accepted v0 MIDI must only poll owning v0 account: v0Calls=%d oauthCalls=%d", v0Calls.Load(), oauthCalls.Load())
	}

	// Verify SweepStale recovers an accepted v0 MIDI task (upstream_task_id != "")
	// by re-enqueuing EnqueueMIDI with its persisted UpstreamTaskID and SourceAudioID.
	if err := taskRepo.Create(ctx, &SunoTask{
		ID:             uuid.New(),
		RequestID:      "req-v0-midi-sweep",
		APIKeyID:       uuid.New(),
		AccountID:      &accID,
		UpstreamTaskID: "remote-midi-sweep-1",
		Operation:      "midi",
		Status:         ClipUpstreamQueued,
		Result:         &SunoTaskResult{RemotePoll: &SunoTaskRemotePollMeta{SourceAudioID: "clip-sweep-1"}},
	}); err != nil {
		t.Fatalf("create sweep midi task: %v", err)
	}
	f.uc.pipeline.now = func() time.Time { return time.Now().UTC().Add(30 * time.Minute) }
	sweep, err := f.uc.pipeline.SweepStale(ctx)
	if err != nil {
		t.Fatalf("SweepStale: %v", err)
	}
	if sweep.Repolled == 0 || len(queue.midis) == 0 {
		t.Fatalf("expected SweepStale to recover stale accepted v0 MIDI task: sweep=%+v midis=%+v", sweep, queue.midis)
	}
	lastMIDI := queue.midis[len(queue.midis)-1]
	if lastMIDI.UpstreamTaskID != "remote-midi-sweep-1" || lastMIDI.ClipID != "clip-sweep-1" || lastMIDI.AccountID != v0Acc.ID {
		t.Fatalf("recovered MIDI payload mismatch: %+v", lastMIDI)
	}
}

func TestSunoV0ExcludedFromCrossAccountClipMigrationAndCrossAccountMIDIReupload(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()

	v0Acc, _ := f.accRepo.Create(ctx, &SunoAccount{
		Name: "v0-only", AuthType: SunoAuthTypeV0, BaseURL: "https://api.humdock.com",
		Status: SunoAccountStatusActive, Tier: SunoTierPro, Priority: 0, Weight: 1, MaxConcurrency: 5,
	})
	otherAcc, _ := f.accRepo.Create(ctx, &SunoAccount{
		Name: "oauth-owner", AuthType: SunoAuthTypeOAuth,
		Status: SunoAccountStatusActive, Tier: SunoTierFree, Priority: 1, Weight: 1, MaxConcurrency: 5,
	})
	f.tokens.tokens[v0Acc.ID] = "v0-key"

	var reuploadedMIDI atomic.Int32
	var gotAudioMIDIID string
	v0Drv := &v0TestDriver{
		authType: SunoAuthTypeV0,
		forwardFn: func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			switch req.Path {
			case "/v0/midi/uploads":
				reuploadedMIDI.Add(1)
				return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"midi_upload_id":"v0-reup-midi-2"}`)}, nil
			case "/v0/audio":
				var m map[string]any
				_ = json.Unmarshal(req.Body, &m)
				gotAudioMIDIID, _ = m["midi_upload_id"].(string)
				return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"task_id":"remote-midi-gen-1","status":"submitted"}`)}, nil
			default:
				return &SunoUpstreamResponse{StatusCode: http.StatusNotFound}, nil
			}
		},
	}
	f.uc.drivers[SunoAuthTypeV0] = v0Drv

	// P1-03: v0 accounts MUST NOT be returned as paid Studio-sync clip migration candidates.
	stemsRoute := SunoGatewayRoute{Operation: "stems", Capability: SunoCapAudio, AffinityType: SunoResourceClip, AffinityID: "clip-1", RequiresPaidPlan: true}
	if f.uc.HasPaidMigrationCandidate(ctx, nil, stemsRoute, otherAcc.ID) {
		t.Fatalf("expected v0 account excluded from Studio-sync paid migration candidates")
	}

	// P1-04: Cross-account MIDI targeting a v0 account re-uploads the local .mid copy to v0Acc and rewrites midi_upload_id.
	store := newMemObjectStore()
	_, _ = store.Put(ctx, midiUploadSourceObjectKey("orig-midi-1"), bytes.NewReader([]byte("MThd-bytes")), 10, "audio/midi")
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), &memSunoClipQueue{}, store, f.accRepo, f.tokens, nil, []SunoDriver{v0Drv})
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   "orig-midi-1",
		AccountID:    otherAcc.ID,
		APIKeyID:     uuid.New(),
	}})

	genRoute := SunoGatewayRoute{Operation: "generate", Capability: SunoCapAudio, Model: "v6"}
	resp, status, fe := f.uc.executeAttempt(ctx, v0Drv, v0Acc, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		Body:        []byte(`{"description":"piano","model":"v6","midi_upload_id":"orig-midi-1"}`),
		Route:       &genRoute,
	})
	if fe != nil || status != http.StatusOK || resp == nil {
		t.Fatalf("cross-account v0 MIDI executeAttempt failed: resp=%+v status=%d fe=%+v", resp, status, fe)
	}
	if reuploadedMIDI.Load() != 1 || !strings.EqualFold(gotAudioMIDIID, "v0-reup-midi-2") {
		t.Fatalf("expected cross-account MIDI re-upload to v0Acc: reuploads=%d gotAudioMIDIID=%q", reuploadedMIDI.Load(), gotAudioMIDIID)
	}
}

func TestV0MIDIUnacceptedMigratesWhenOwningAccountDeleted(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()

	// Create a v0 owner and a paid OAuth migration candidate.
	v0Acc, _ := f.accRepo.Create(ctx, &SunoAccount{
		Name: "v0-deleted-owner", AuthType: SunoAuthTypeV0, BaseURL: "https://api.humdock.com",
		Status: SunoAccountStatusActive, Tier: SunoTierPro, Priority: 0, Weight: 1, MaxConcurrency: 5,
	})
	oauthCand, _ := f.accRepo.Create(ctx, &SunoAccount{
		Name: "oauth-paid-cand", AuthType: SunoAuthTypeOAuth,
		Status: SunoAccountStatusActive, Tier: SunoTierPro, Priority: 1, Weight: 1, MaxConcurrency: 5,
	})
	f.tokens.tokens[oauthCand.ID] = "oauth-tok"

	var oauthMIDICalls atomic.Int32
	oauthDrv := &stubMIDIDriver{
		fakeSunoDriver: f.driver,
		fn: func(_ context.Context, _ string) (*SunoMIDITranscriptionResult, error) {
			oauthMIDICalls.Add(1)
			return &SunoMIDITranscriptionResult{Status: "ok", ObjectKey: "midi/ok.mid"}, nil
		},
	}
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case strings.Contains(req.Path, "/uploads"):
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-clip-1"}`)}, nil
		default:
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-clip-1","status":"complete"}`)}, nil
		}
	}
	f.uc.drivers[SunoAuthTypeOAuth] = oauthDrv

	store := newMemObjectStore()
	_, _ = store.Put(ctx, "clips/clip-midi-deleted-owner.mp3", bytes.NewReader([]byte("audio-bytes")), 11, "audio/mpeg")
	taskRepo := newMemSunoTaskRepo()
	clipRepo := newMemSunoClipRepo()
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID:         "clip-midi-deleted-owner",
		AccountID:      v0Acc.ID,
		AudioObjectKey: "clips/clip-midi-deleted-owner.mp3",
		UpstreamStatus: ClipUpstreamComplete,
		MediaStatus:    ClipMediaReady,
	})
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, &memSunoClipQueue{}, store, f.accRepo, f.tokens, nil, []SunoDriver{oauthDrv})

	// Unaccepted MIDI task (upstream_task_id == "") whose original v0 account was
	// deleted MUST recover via cross-account migration instead of dying as submit_unknown.
	taskID := uuid.New()
	ownerID := v0Acc.ID
	if err := taskRepo.Create(ctx, &SunoTask{
		ID:        taskID,
		RequestID: "req-v0-midi-deleted-owner",
		APIKeyID:  uuid.New(),
		AccountID: &ownerID,
		Operation: "midi",
		Status:    ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	if err := f.accRepo.Delete(ctx, v0Acc.ID); err != nil {
		t.Fatalf("delete v0 owner: %v", err)
	}

	err := f.uc.ProcessMIDI(ctx, SunoMIDIPayload{
		RequestID:  "req-v0-midi-deleted-owner",
		TaskID:     taskID,
		APIKeyID:   uuid.New(),
		AccountID:  v0Acc.ID,
		ClipID:     "clip-midi-deleted-owner",
		StartedAt:  time.Now().UTC(),
		DeadlineAt: time.Now().UTC().Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("ProcessMIDI returned unexpected error: %v", err)
	}
	if oauthMIDICalls.Load() != 1 {
		t.Fatalf("expected migration to healthy paid OAuth account when upstream_task_id is empty, got oauthMIDICalls=%d", oauthMIDICalls.Load())
	}
	got, err := taskRepo.Get(ctx, taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if got.Status != ClipUpstreamComplete {
		t.Fatalf("expected complete after cross-account MIDI migration, got %+v", got)
	}
}

func TestBuildClientTaskResponseUnsyncedRemoteTaskNotTerminal(t *testing.T) {
	ctx := context.Background()
	store := newMemObjectStore()
	pipeline := NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), &memSunoClipQueue{}, store, nil, nil, nil, nil)

	taskID := uuid.New()
	now := time.Now().UTC()
	task := &SunoTask{
		ID:             taskID,
		Operation:      "stems",
		Status:         ClipUpstreamStreaming,
		UpstreamTaskID: "remote-partial-1",
		CreatedAt:      now,
		Result: &SunoTaskResult{
			Stems: &SunoTaskStemsResult{
				SourceAudioID: "src-1",
				Mode:          "two",
				Entries:       []SunoTaskStemEntry{{AudioID: "clip-1", Name: "vocals", Take: 1}},
			},
			RemotePoll: &SunoTaskRemotePollMeta{ClipsSynced: false},
		},
	}
	clips := []*SunoClip{{
		ClipID:         "clip-1",
		TaskID:         &taskID,
		Operation:      "stems",
		UpstreamStatus: ClipUpstreamComplete,
		MediaStatus:    ClipMediaReady,
		CreatedAt:      now,
	}}

	resp, err := pipeline.BuildClientTaskResponse(ctx, task, clips)
	if err != nil {
		t.Fatalf("BuildClientTaskResponse: %v", err)
	}
	if resp.Status != ClipUpstreamStreaming {
		t.Fatalf("expected non-terminal streaming while ClipsSynced=false, got %q", resp.Status)
	}
	if resp.Stems == nil || resp.Stems.Status != "pending" {
		t.Fatalf("expected stems group status=pending while ClipsSynced=false, got %+v", resp.Stems)
	}

	// Once ClipsSynced=true, the same clips resolve to terminal complete.
	task.Result.RemotePoll.ClipsSynced = true
	resp2, err := pipeline.BuildClientTaskResponse(ctx, task, clips)
	if err != nil {
		t.Fatalf("BuildClientTaskResponse synced: %v", err)
	}
	if resp2.Status != ClipUpstreamComplete {
		t.Fatalf("expected complete once ClipsSynced=true, got %q", resp2.Status)
	}
	if resp2.Stems == nil || resp2.Stems.Status != "complete" {
		t.Fatalf("expected stems group status=complete once ClipsSynced=true, got %+v", resp2.Stems)
	}
}

func TestV0RemoteTaskUsageRecordedMonotonicAndAtomic(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	_, apiKey := f.addKey(t, "k-atomic-usage")

	taskRepo := newMemSunoTaskRepo()
	taskRepo.keyRepo = f.keyRepo
	taskID := uuid.New()
	if err := taskRepo.Create(ctx, &SunoTask{
		ID:             taskID,
		RequestID:      "req-atomic-usage",
		APIKeyID:       apiKey.ID,
		UpstreamTaskID: "remote-atomic-1",
		Operation:      "generate",
		Status:         ClipUpstreamStreaming,
		Result:         &SunoTaskResult{RemotePoll: &SunoTaskRemotePollMeta{}},
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	// First finalization atomically sets UsageRecorded=true, ClipsSynced=true, and increments keyRepo once.
	now := time.Now().UTC()
	if _, applied, err := taskRepo.UpdateStatus(ctx, taskID, SunoTaskUpdate{
		Result: &SunoTaskResult{
			RemotePoll: &SunoTaskRemotePollMeta{ClipsSynced: true},
		},
		RecordRemoteKeyUsage: &SunoTaskKeyUsage{
			APIKeyID: apiKey.ID,
			Success:  true,
			Songs:    2,
			At:       now,
		},
	}); err != nil || !applied {
		t.Fatalf("first finalize failed: applied=%v err=%v", applied, err)
	}

	// A concurrent/stale worker attempting to write UsageRecorded=false, ClipsSynced=false
	// AND/OR re-record key usage MUST NOT clobber flags or double-count key usage.
	updated, applied, err := taskRepo.UpdateStatus(ctx, taskID, SunoTaskUpdate{
		Result: &SunoTaskResult{
			RemotePoll: &SunoTaskRemotePollMeta{ClipsSynced: false, UsageRecorded: false},
		},
		RecordRemoteKeyUsage: &SunoTaskKeyUsage{
			APIKeyID: apiKey.ID,
			Success:  true,
			Songs:    2,
			At:       now,
		},
	})
	if err != nil || !applied {
		t.Fatalf("second update failed: applied=%v err=%v", applied, err)
	}
	if updated.Result == nil || updated.Result.RemotePoll == nil || !updated.Result.RemotePoll.UsageRecorded || !updated.Result.RemotePoll.ClipsSynced {
		t.Fatalf("expected monotonic UsageRecorded=true & ClipsSynced=true preserved, got %+v", updated.Result)
	}
	gotKey, err := f.keyRepo.Get(ctx, apiKey.ID)
	if err != nil {
		t.Fatalf("get key: %v", err)
	}
	if gotKey.TotalCalls != 1 || gotKey.SuccessfulCalls != 1 || gotKey.Songs != 2 {
		t.Fatalf("expected exactly one usage increment (calls=1, ok=1, songs=2), got %+v", gotKey)
	}
}
