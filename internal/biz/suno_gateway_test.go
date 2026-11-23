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

func (r *memSunoUsageLogRepo) SyncClipByRequestID(_ context.Context, requestID string, clip SunoUsageClip, model string) error {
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
		if l.Model == "" && model != "" {
			l.Model = model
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

	// Blocked internal & personal routes -> 404.
	for _, blocked := range []struct{ method, path string }{
		{http.MethodGet, "/v0/me"},
		{http.MethodGet, "/v0/account/usage"},
		{http.MethodGet, "/v0/library"},
		{http.MethodGet, "/v0/playlists"},
		{http.MethodPost, "/v0/audio/abc/like"},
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

func TestSunoGatewayVoiceStatusAndUnavailableError(t *testing.T) {
	f := newGatewayFixture()
	keyA, kA := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	keyB, _ := f.addKey(t, "keyB", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "oauth1", 1, "tok1")

	_ = f.resRepo.UpsertMany(context.Background(), []SunoResource{{
		ResourceType: SunoResourceVoice,
		ResourceID:   "voice-1",
		AccountID:    a1.ID,
		APIKeyID:     kA.ID,
	}})

	voiceStatusRoute := &SunoGatewayRoute{
		Operation:     "generate",
		IsVoiceStatus: true,
		AffinityMode:  AffinityRequired,
		AffinityType:  SunoResourceVoice,
		AffinityID:    "voice-1",
	}

	// Active account -> valid=true.
	r1 := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/voices/voice-1/status",
		BearerToken: keyA,
		Route:       voiceStatusRoute,
	})
	if r1.StatusCode != 200 || !strings.Contains(string(r1.Body), `"valid":true`) {
		t.Fatalf("status=%d body=%s", r1.StatusCode, r1.Body)
	}

	// Cross-key check is allowed (valid API keys share gateway resources).
	rCross := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/voices/voice-1/status",
		BearerToken: keyB,
		Route:       voiceStatusRoute,
	})
	if rCross.StatusCode != 200 || !strings.Contains(string(rCross.Body), `"valid":true`) {
		t.Fatalf("cross-key status=%d body=%s want 200 valid=true", rCross.StatusCode, rCross.Body)
	}

	// Exhausted cached billing -> valid=false, reason=account_exhausted, POST /v0/audio returns 409 voice_unavailable.
	_ = f.stateRepo.SetBillingCache(context.Background(), a1.ID, &SunoAccountCachedBilling{
		Billing: &SunoAccountBilling{Credits: 0},
	}, time.Minute)
	r2 := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/voices/voice-1/status",
		BearerToken: keyA,
		Route:       voiceStatusRoute,
	})
	var parsed map[string]any
	_ = json.Unmarshal(r2.Body, &parsed)
	if parsed["valid"] != false || parsed["reason"] != "account_exhausted" || parsed["requires_re_enrollment"] != true {
		t.Fatalf("unexpected voice status payload: %s", r2.Body)
	}

	rGen := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"prompt":"sing","voice_id":"voice-1"}`),
		BearerToken: keyA,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapVoiceGenerate,
			AffinityMode:    AffinityRequired,
			AffinityType:    SunoResourceVoice,
			AffinityID:      "voice-1",
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if rGen.StatusCode != http.StatusConflict || !strings.Contains(string(rGen.Body), `"voice_unavailable"`) {
		t.Fatalf("expected 409 voice_unavailable, got %d %s", rGen.StatusCode, rGen.Body)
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
