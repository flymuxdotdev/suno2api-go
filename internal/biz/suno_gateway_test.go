package biz

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

type memSunoResourceRepo struct {
	mu    sync.Mutex
	items map[string]SunoResource
}

func newMemSunoResourceRepo() *memSunoResourceRepo {
	return &memSunoResourceRepo{items: map[string]SunoResource{}}
}

func (r *memSunoResourceRepo) UpsertMany(_ context.Context, items []SunoResource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, it := range items {
		k := it.ResourceType + ":" + it.ResourceID
		if _, exists := r.items[k]; !exists {
			it.ID = uuid.New()
			it.CreatedAt = time.Now().UTC()
			r.items[k] = it
		}
	}
	return nil
}

func (r *memSunoResourceRepo) Get(_ context.Context, resourceType, resourceID string) (*SunoResource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	it, ok := r.items[resourceType+":"+resourceID]
	if !ok {
		return nil, nil
	}
	cp := it
	return &cp, nil
}

type memSunoUsageLogRepo struct {
	mu   sync.Mutex
	logs []*SunoUsageLog
}

func newMemSunoUsageLogRepo() *memSunoUsageLogRepo {
	return &memSunoUsageLogRepo{}
}

func (r *memSunoUsageLogRepo) Create(_ context.Context, entry *SunoUsageLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *entry
	r.logs = append(r.logs, &cp)
	return nil
}

func (r *memSunoUsageLogRepo) GetByRequestID(_ context.Context, requestID string) (*SunoUsageLog, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.logs {
		if l.ID == requestID {
			cp := *l
			cp.Attempts = append([]SunoUsageAttempt(nil), l.Attempts...)
			cp.Clips = append([]SunoUsageClip(nil), l.Clips...)
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *memSunoUsageLogRepo) UpdateByRequestID(_ context.Context, requestID string, upd SunoUsageLogUpdate) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.logs {
		if l.ID != requestID {
			continue
		}
		if upd.TaskID != nil {
			l.TaskID = *upd.TaskID
		}
		if upd.Model != nil {
			l.Model = *upd.Model
		}
		if upd.Status != nil {
			l.Status = *upd.Status
		}
		if upd.ErrorType != nil {
			l.ErrorType = *upd.ErrorType
		}
		if upd.ErrorMessage != nil {
			l.ErrorMessage = *upd.ErrorMessage
		}
		if upd.AccountID != nil {
			id := *upd.AccountID
			l.AccountID = &id
		}
		if upd.AccountName != nil {
			l.AccountName = *upd.AccountName
		}
		if upd.HasAttempts {
			l.Attempts = append([]SunoUsageAttempt(nil), upd.Attempts...)
		}
		if upd.HasClips {
			l.Clips = append([]SunoUsageClip(nil), upd.Clips...)
		}
		if upd.Credits != nil {
			l.Credits = *upd.Credits
		}
		if upd.DurationMs != nil {
			l.DurationMs = *upd.DurationMs
		}
		return nil
	}
	return nil
}

func (r *memSunoUsageLogRepo) SyncClipByRequestID(_ context.Context, requestID string, clip SunoUsageClip, model string, creditDelta int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.logs {
		if l.ID != requestID {
			continue
		}
		matched := false
		for i := range l.Clips {
			if l.Clips[i].ID != clip.ID {
				continue
			}
			if clip.Title != "" {
				l.Clips[i].Title = clip.Title
			}
			if clip.DurationSec != nil {
				v := *clip.DurationSec
				l.Clips[i].DurationSec = &v
			}
			if clip.Status != "" {
				l.Clips[i].Status = clip.Status
			}
			if clip.ErrorStage != "" {
				l.Clips[i].ErrorStage = clip.ErrorStage
			}
			if clip.ErrorMessage != "" {
				l.Clips[i].ErrorMessage = clip.ErrorMessage
			}
			matched = true
			break
		}
		if !matched {
			l.Clips = append(l.Clips, clip)
		}
		statuses := make([]string, len(l.Clips))
		for i := range l.Clips {
			statuses[i] = l.Clips[i].Status
		}
		if status, over := UsageStatusOnceEveryClipEnded(l.Status, statuses); over {
			l.Status = status
		}
		if l.Model == "" && model != "" {
			l.Model = model
		}
		if creditDelta != 0 {
			l.Credits += creditDelta
			if l.Credits < 0 {
				l.Credits = 0
			}
		}
		return nil
	}
	return nil
}

func (r *memSunoUsageLogRepo) List(_ context.Context, filter SunoUsageFilter) ([]*SunoUsageLog, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*SunoUsageLog, 0, len(r.logs))
	for _, l := range r.logs {
		if !filter.Since.IsZero() && l.At.Before(filter.Since) {
			continue
		}
		if filter.Status != "" && filter.Status != "all" && l.Status != filter.Status {
			continue
		}
		if filter.FailoverOnly && len(l.Attempts) <= 1 {
			continue
		}
		cp := *l
		out = append(out, &cp)
	}
	return out, int64(len(out)), nil
}

func (r *memSunoUsageLogRepo) ListSince(_ context.Context, since time.Time) ([]*SunoUsageLog, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*SunoUsageLog, 0, len(r.logs))
	for _, l := range r.logs {
		if !l.At.Before(since) {
			cp := *l
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *memSunoUsageLogRepo) DistinctModels(_ context.Context) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]struct{}{}
	var out []string
	for _, l := range r.logs {
		if l.Model != "" {
			if _, ok := seen[l.Model]; !ok {
				seen[l.Model] = struct{}{}
				out = append(out, l.Model)
			}
		}
	}
	return out, nil
}

type fakeSunoDriver struct {
	authType string
	caps     map[SunoCapability]bool
	fn       func(ctx context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error)
}

func (d *fakeSunoDriver) AuthType() string               { return d.authType }
func (d *fakeSunoDriver) Supports(c SunoCapability) bool { return d.caps[c] }
func (d *fakeSunoDriver) Forward(ctx context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
	return d.fn(ctx, req)
}

type fakeTokenProvider struct {
	mu      sync.Mutex
	tokens  map[uuid.UUID]string
	refresh map[uuid.UUID]string
	forced  int
}

func (p *fakeTokenProvider) AccessToken(_ context.Context, id uuid.UUID) (string, *SunoAccount, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tokens[id], nil, nil
}

func (p *fakeTokenProvider) ForceRefreshAccessToken(_ context.Context, id uuid.UUID) (string, *SunoAccount, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.forced++
	if tok, ok := p.refresh[id]; ok {
		p.tokens[id] = tok
		return tok, nil, nil
	}
	return "", nil, ErrSunoTokenRefreshFailed
}

type gatewayFixture struct {
	keyRepo   *memSunoAPIKeyRepo
	keyUC     *SunoAPIKeyUsecase
	accRepo   *memSunoAccountRepo
	stateRepo *memSunoStateRepo
	resRepo   *memSunoResourceRepo
	logRepo   *memSunoUsageLogRepo
	tokens    *fakeTokenProvider
	driver    *fakeSunoDriver
	uc        *SunoGatewayUsecase
}

func newGatewayFixture() *gatewayFixture {
	keyRepo := newMemSunoAPIKeyRepo()
	keyUC := NewSunoAPIKeyUsecase(keyRepo)
	accRepo := newMemSunoAccountRepo()
	stateRepo := newMemSunoStateRepo()
	resRepo := newMemSunoResourceRepo()
	logRepo := newMemSunoUsageLogRepo()
	tokens := &fakeTokenProvider{tokens: map[uuid.UUID]string{}, refresh: map[uuid.UUID]string{}}
	drv := &fakeSunoDriver{
		authType: SunoAuthTypeOAuth,
		caps: map[SunoCapability]bool{
			SunoCapAudio:     true,
			SunoCapUpload:    true,
			SunoCapSounds:    true,
			SunoCapSpeech:    true,
			SunoCapVoiceRead: true,
		},
	}
	uc := NewSunoGatewayUsecase(keyUC, keyRepo, accRepo, stateRepo, resRepo, logRepo, tokens, nil, nil, []SunoDriver{drv})
	return &gatewayFixture{
		keyRepo:   keyRepo,
		keyUC:     keyUC,
		accRepo:   accRepo,
		stateRepo: stateRepo,
		resRepo:   resRepo,
		logRepo:   logRepo,
		tokens:    tokens,
		driver:    drv,
		uc:        uc,
	}
}

func (f *gatewayFixture) addKey(t *testing.T, name string, mode string, limit *int64) (string, *SunoAPIKey) {
	t.Helper()
	raw := "sk-suno-" + secure.NewToken()
	in := SunoAPIKeyInput{Name: name, BillingMode: mode}
	if mode == SunoKeyBillingCalls {
		in.CallLimit = limit
	} else {
		in.CreditLimit = limit
	}
	k, err := f.keyRepo.Create(context.Background(), in, secure.HashToken(raw), "sk-suno-…test")
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	return raw, k
}

func (f *gatewayFixture) addAccount(t *testing.T, name string, priority int, token string) *SunoAccount {
	t.Helper()
	a, err := f.accRepo.Create(context.Background(), &SunoAccount{
		Name:     name,
		AuthType: SunoAuthTypeOAuth,
		Status:   SunoAccountStatusActive,
		Priority: priority,
		Weight:   1,
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	f.tokens.tokens[a.ID] = token
	return a
}

func TestSunoGatewayAuthAndRouteWhitelist(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)

	// Missing / invalid key -> 401.
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost,
		Path:   "/v0/audio",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status=%d want 401", resp.StatusCode)
	}

	// Blocked internal & personal routes -> 404. What only concerns a
	// suno.com account's own library is not the gateway's to serve.
	for _, blocked := range []struct{ method, path string }{
		{http.MethodGet, "/v0/me"},
		{http.MethodGet, "/v0/account/usage"},
		{http.MethodGet, "/v0/library"},
		{http.MethodGet, "/v0/library/search"},
		{http.MethodGet, "/v0/library/liked"},
		{http.MethodGet, "/v0/playlists"},
		{http.MethodPost, "/v0/playlists"},
		{http.MethodGet, "/v0/playlists/pl-1/clips"},
		{http.MethodPost, "/v0/playlists/pl-1/clips"},
		{http.MethodDelete, "/v0/playlists/pl-1/clips"},
		{http.MethodGet, "/v0/workspaces"},
		{http.MethodPost, "/v0/workspaces"},
		{http.MethodPatch, "/v0/audio/abc"}, // editing a clip's title or lyrics
		{http.MethodPatch, "/v0/audio/abc/settings"},
		{http.MethodPost, "/v0/audio/abc/like"},
		{http.MethodDelete, "/v0/audio/abc/like"},
		{http.MethodPost, "/v0/audio/abc/listens"},
		{http.MethodGet, "/v0/audio/abc/download"}, // GET download is 404; POST is valid
	} {
		r := f.uc.Handle(context.Background(), SunoGatewayRequest{
			Method:      blocked.method,
			Path:        blocked.path,
			BearerToken: rawKey,
		})
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s: status=%d want 404", blocked.method, blocked.path, r.StatusCode)
		}
	}
}

func TestSunoGatewayQuotaEnforcement(t *testing.T) {
	f := newGatewayFixture()
	zero := int64(0)
	rawKey, _ := f.addKey(t, "limited", SunoKeyBillingCalls, &zero)
	f.addAccount(t, "acc1", 1, "tok1")

	called := false
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		called = true
		return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{}`)}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"prompt":"rock"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status=%d want 429, body=%s", resp.StatusCode, resp.Body)
	}
	if called {
		t.Fatal("upstream should not be called when API key quota is exceeded")
	}
}

func TestSunoGatewayFailoverAndClientErrorNoFailover(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")

	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		if req.Account.ID == a1.ID {
			return &SunoUpstreamResponse{StatusCode: 429, Body: []byte(`{"error":"rate limited"}`)}, nil
		}
		return &SunoUpstreamResponse{
			StatusCode: 200,
			Body:       []byte(`{"clips":[{"id":"clip-1","title":"Song 1","status":"streaming"}]}`),
		}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"prompt":"jazz","model":"suno-v5"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			Model:           "suno-v5",
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	if len(tried) != 2 || tried[0] != a1.ID || tried[1] != a2.ID {
		t.Fatalf("tried=%v want [%s, %s]", tried, a1.ID, a2.ID)
	}
	// a1 should now be in cooldown.
	acc1, _ := f.accRepo.Get(context.Background(), a1.ID)
	if acc1.CooldownUntil == nil || !acc1.CooldownUntil.After(time.Now().UTC()) {
		t.Fatalf("expected acc1 to be in cooldown after 429")
	}

	// Client error (400) must NOT fail over.
	_ = f.accRepo.ClearCooldown(context.Background(), a1.ID)
	tried = nil
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		return &SunoUpstreamResponse{StatusCode: 400, Body: []byte(`{"error":"bad prompt"}`)}, nil
	}
	resp2 := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"prompt":""}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp2.StatusCode != 400 {
		t.Fatalf("status=%d want 400", resp2.StatusCode)
	}
	if len(tried) != 1 {
		t.Fatalf("client error must not fail over, tried=%d", len(tried))
	}
}

func TestSunoGatewayResourceAffinityAndCrossKeyIsolation(t *testing.T) {
	f := newGatewayFixture()
	keyA, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	keyB, _ := f.addKey(t, "keyB", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	_ = f.addAccount(t, "acc2", 2, "tok2")

	var servedBy uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		servedBy = req.Account.ID
		if req.Method == http.MethodPost {
			return &SunoUpstreamResponse{
				StatusCode: 200,
				Body:       []byte(`{"clips":[{"id":"clip-owned","title":"Mine","status":"complete"}]}`),
			}, nil
		}
		return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-owned"}`)}, nil
	}

	// Key A creates clip-owned on a1.
	createResp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"prompt":"hi"}`),
		BearerToken: keyA,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if createResp.StatusCode != 200 {
		t.Fatalf("create status=%d", createResp.StatusCode)
	}
	if servedBy != a1.ID {
		t.Fatalf("expected create on a1")
	}

	// Key A reads clip-owned -> routes strictly to a1.
	servedBy = uuid.Nil
	readA := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/clip-owned",
		BearerToken: keyA,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			AffinityMode:  AffinityPreferred,
			AffinityType:  SunoResourceClip,
			AffinityID:    "clip-owned",
			LocalClipRead: true,
		},
	})
	if readA.StatusCode != 200 || servedBy != a1.ID {
		t.Fatalf("readA status=%d servedBy=%s want 200/%s", readA.StatusCode, servedBy, a1.ID)
	}

	// Key B reads clip-owned -> shared across valid gateway keys, still routes to owning account a1.
	servedBy = uuid.Nil
	readB := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/clip-owned",
		BearerToken: keyB,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			AffinityMode:  AffinityPreferred,
			AffinityType:  SunoResourceClip,
			AffinityID:    "clip-owned",
			LocalClipRead: true,
		},
	})
	if readB.StatusCode != http.StatusOK || servedBy != a1.ID {
		t.Fatalf("cross-key read: status=%d servedBy=%s want 200/%s", readB.StatusCode, servedBy, a1.ID)
	}
}

func TestSunoGatewayCapabilityRoutingBlocksUnsupportedCap(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")

	// POST /v0/voices requires SunoCapVoiceEnroll; driver does not advertise it -> 503 no_eligible_account.
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/voices",
		Body:        []byte(`{"name":"my-voice"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:    "generate",
			Capability:   SunoCapVoiceEnroll,
			AffinityMode: AffinityNone,
			EmitsType:    SunoResourceVoice,
		},
	})
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), `"no_eligible_account"`) {
		t.Fatalf("status=%d body=%s", resp.StatusCode, resp.Body)
	}
}

func TestSunoGateway401ForcedRefreshRetry(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "stale-tok")
	f.tokens.refresh[a1.ID] = "fresh-tok"

	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.AccessToken == "stale-tok" {
			return &SunoUpstreamResponse{StatusCode: 401, Body: []byte(`{"error":"expired"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"ok":true}`)}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/voices",
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:    "generate",
			Capability:   SunoCapVoiceRead,
			AffinityMode: AffinityNone,
		},
	})
	if resp.StatusCode != 200 || f.tokens.forced != 1 {
		t.Fatalf("status=%d forced=%d want 200/1", resp.StatusCode, f.tokens.forced)
	}
}

func TestSunoGatewaySoundsPersistsAllClipIDs(t *testing.T) {
	f := newGatewayFixture()
	rawKey, k := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")

	// POST /v0/sounds persists ALL clip_ids in suno_resources.
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode: 200,
			Body:       []byte(`{"id":"c1","clip_ids":["c1","c2"],"status":"submitted","created_at":"2026-11-20T14:20:47Z"}`),
		}, nil
	}
	r := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/sounds",
		Body:        []byte(`{"description":"soft rain"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "sounds",
			Capability:      SunoCapSounds,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if r.StatusCode != 200 {
		t.Fatalf("sounds status=%d body=%s", r.StatusCode, r.Body)
	}
	if got, _ := f.resRepo.Get(context.Background(), SunoResourceClip, "c2"); got == nil || got.APIKeyID != k.ID {
		t.Fatalf("expected second clip_id c2 to be persisted in resource affinity repo, got %+v", got)
	}
}

func TestSunoGatewaySoundsAsyncAllocatesTwoClips(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")

	clipRepo := newMemSunoClipRepo()
	clipQueue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, clipQueue, nil, nil, f.tokens, nil, nil)

	r := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/sounds",
		Body:        []byte(`{"description":"soft rain"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "sounds",
			Capability:      SunoCapSounds,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("sounds async status=%d body=%s", r.StatusCode, r.Body)
	}
	var out struct {
		ID      string   `json:"id"`
		ClipIDs []string `json:"clip_ids"`
	}
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(out.ClipIDs) != 2 || out.ID != out.ClipIDs[0] {
		t.Fatalf("expected 2 clip_ids with id==clip_ids[0], got id=%q clip_ids=%v", out.ID, out.ClipIDs)
	}
	if len(clipQueue.submits) != 1 || len(clipQueue.submits[0].ClipIDs) != 2 {
		t.Fatalf("expected 1 submit task with 2 clip IDs, got %+v", clipQueue.submits)
	}
}

// Suno answers a speech request with two clips and charges for both, so
// both are allocated, bound and tracked: official Suno names only the first.
func TestSunoGatewaySpeechAsyncAllocatesTwoClips(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")

	clipRepo := newMemSunoClipRepo()
	clipQueue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, clipQueue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode: http.StatusOK,
			Body:       []byte(`{"id":"up-1","status":"submitted","clip_ids":["up-1","up-2"]}`),
		}, nil
	}

	r := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/speech",
		Body:        []byte(`{"script":"welcome aboard"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "speech",
			Capability:      SunoCapSpeech,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("speech status=%d body=%s", r.StatusCode, r.Body)
	}
	var out struct {
		ID      string   `json:"id"`
		ClipIDs []string `json:"clip_ids"`
	}
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out.ID == "" || len(out.ClipIDs) != 2 || out.ClipIDs[0] != out.ID {
		t.Fatalf("expected two clip_ids with id==clip_ids[0], got %s", r.Body)
	}
	if len(clipQueue.submits) != 1 || len(clipQueue.submits[0].ClipIDs) != 2 {
		t.Fatalf("expected 1 submit task with 2 clip IDs, got %+v", clipQueue.submits)
	}

	if err := f.uc.SubmitClip(context.Background(), clipQueue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	for i, id := range out.ClipIDs {
		clip, err := clipRepo.GetByClipID(context.Background(), id)
		if err != nil || clip == nil {
			t.Fatalf("GetByClipID(%s): %v", id, err)
		}
		if want := []string{"up-1", "up-2"}[i]; clip.UpstreamClipID != want {
			t.Errorf("clip %s is bound to %q, want %q", id, clip.UpstreamClipID, want)
		}
		if clip.CreditsUsed != 5 {
			t.Errorf("clip %s credits_used = %d, want 5", id, clip.CreditsUsed)
		}
	}
	if used := f.keyRepo.keys[key.ID]; used.Credits != 10 || used.Songs != 2 {
		t.Errorf("key usage recorded = %d credits for %d clips, want 10 for 2", used.Credits, used.Songs)
	}
	entry, _ := f.logRepo.GetByRequestID(context.Background(), clipQueue.submits[0].RequestID)
	if entry == nil || entry.Credits != 10 || len(entry.Clips) != 2 {
		t.Errorf("usage log = %+v, want 10 credits for two clips", entry)
	}
}

func TestSunoGatewayStemsTrackClipsForLocalDownload(t *testing.T) {
	f := newGatewayFixture()
	rawKey, k := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	acc := f.addAccount(t, "acc1", 1, "tok1")
	_ = f.resRepo.UpsertMany(context.Background(), []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "src-clip-1",
		AccountID:    acc.ID,
		APIKeyID:     k.ID,
	}})

	clipRepo := newMemSunoClipRepo()
	clipQueue := &memSunoClipQueue{}
	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, clipQueue, store, nil, f.tokens, nil, nil)

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode: http.StatusOK,
			Body: []byte(`{
				"id":"grp-1",
				"source_audio_id":"src-clip-1",
				"mode":"extract",
				"status":"pending",
				"created_at":"2026-11-25T00:00:00Z",
				"stems":[{"name":"lead vocal","audio_id":"stem-clip-1","take":1,"status":"pending"}]
			}`),
		}, nil
	}

	// 1. POST /v0/audio/{id}/stems tracks stem-clip-1 in suno_clips and enqueues poll.
	r := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-clip-1/stems",
		Body:        []byte(`{"mode":"extract","stem_name":"Lead Vocal"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:    "stems",
			Capability:   SunoCapAudio,
			AffinityMode: AffinityRequired,
			AffinityType: SunoResourceClip,
			AffinityID:   "src-clip-1",
			EmitsType:    SunoResourceStemGroup,
		},
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("create stems status=%d body=%s", r.StatusCode, r.Body)
	}
	if _, err := clipRepo.GetByClipID(context.Background(), "stem-clip-1"); err != nil {
		t.Fatalf("expected stem-clip-1 to be tracked in suno_clips: %v", err)
	}
	if len(clipQueue.polls) != 1 || clipQueue.polls[0].ClipID != "stem-clip-1" {
		t.Fatalf("expected poll task enqueued for stem-clip-1, got %+v", clipQueue.polls)
	}

	// 2. POST /v0/audio/stem-clip-1/download is served locally (no 501!) once tracked.
	dlResp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/stem-clip-1/download",
		Body:        []byte(`{"confirm":true,"format":"mp3"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:     "export",
			Capability:    SunoCapAudio,
			AffinityMode:  AffinityPreferred,
			AffinityType:  SunoResourceClip,
			AffinityID:    "stem-clip-1",
			LocalClipRead: true,
			LocalDownload: true,
		},
	})
	if dlResp.StatusCode != http.StatusOK || !strings.Contains(string(dlResp.Body), `"status":"processing"`) {
		t.Fatalf("expected local download processing state for stem clip, got status=%d body=%s", dlResp.StatusCode, dlResp.Body)
	}
}
