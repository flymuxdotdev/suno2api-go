package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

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
	if d == nil || d.fn == nil {
		return nil, errors.New("fake driver forward not configured")
	}
	return d.fn(ctx, req)
}

type fakeTokenProvider struct {
	mu       sync.Mutex
	tokens   map[uuid.UUID]string
	refresh  map[uuid.UUID]string
	forceErr error
	forced   int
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
	if p.forceErr != nil {
		return "", nil, p.forceErr
	}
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

func (f *gatewayFixture) addKey(t *testing.T, name string) (string, *SunoAPIKey) {
	t.Helper()
	raw := "sk-suno-" + secure.NewToken()
	in := SunoAPIKeyInput{Name: name}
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
		Tier:     SunoTierPro,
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
	rawKey, _ := f.addKey(t, "k1")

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

func TestSunoGatewayFailoverAndClientErrorNoFailover(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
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
	keyA, _ := f.addKey(t, "keyA")
	keyB, _ := f.addKey(t, "keyB")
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
	// LocalClipRead never falls through to upstream when a clip is absent from suno_clips.
	servedBy = uuid.Nil
	miss := f.uc.Handle(context.Background(), SunoGatewayRequest{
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
	if miss.StatusCode != http.StatusNotFound || servedBy != uuid.Nil {
		t.Fatalf("local clip miss status=%d servedBy=%s want 404/nil", miss.StatusCode, servedBy)
	}

	// Derivative read by Key A routes to owning account a1 via suno_resources.
	servedBy = uuid.Nil
	readA := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/clip-owned/analysis",
		BearerToken: keyA,
		Route: &SunoGatewayRoute{
			Operation:    "lyrics",
			Capability:   SunoCapAudio,
			AffinityMode: AffinityPreferred,
			AffinityType: SunoResourceClip,
			AffinityID:   "clip-owned",
		},
	})
	if readA.StatusCode != 200 || servedBy != a1.ID {
		t.Fatalf("readA status=%d servedBy=%s want 200/%s", readA.StatusCode, servedBy, a1.ID)
	}

	// Key B reads clip-owned/analysis -> shared across valid gateway keys, still routes to owning account a1.
	servedBy = uuid.Nil
	readB := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/clip-owned/analysis",
		BearerToken: keyB,
		Route: &SunoGatewayRoute{
			Operation:    "lyrics",
			Capability:   SunoCapAudio,
			AffinityMode: AffinityPreferred,
			AffinityType: SunoResourceClip,
			AffinityID:   "clip-owned",
		},
	})
	if readB.StatusCode != http.StatusOK || servedBy != a1.ID {
		t.Fatalf("cross-key read: status=%d servedBy=%s want 200/%s", readB.StatusCode, servedBy, a1.ID)
	}
}

func TestSunoGatewayCapabilityRoutingBlocksUnsupportedCap(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	f.addAccount(t, "acc1", 1, "tok1")

	// POST /v0/voices requires SunoCapVoiceEnroll; driver does not advertise it -> 503 pool_unavailable.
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
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), `"`+SunoCodePoolUnavailable+`"`) {
		t.Fatalf("status=%d body=%s", resp.StatusCode, resp.Body)
	}
}

func TestSunoGateway401ForcedRefreshRetry(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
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
	rawKey, k := f.addKey(t, "k1")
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

func TestSunoGatewaySoundsAsyncReturnsTaskID(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	f.addAccount(t, "acc1", 1, "tok1")

	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	clipQueue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, clipQueue, nil, nil, f.tokens, nil, nil)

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
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if out.TaskID == "" || out.Status != ClipUpstreamSubmitted {
		t.Fatalf("expected task_id receipt, got %s", r.Body)
	}
	if len(clipQueue.submits) != 1 || clipQueue.submits[0].TaskID.String() != out.TaskID {
		t.Fatalf("expected 1 submit task for %s, got %+v", out.TaskID, clipQueue.submits)
	}
}

// Suno answers a speech request with two clips and charges for both, so
// both real clips are recorded and tracked under the task.
func TestSunoGatewaySpeechAsyncTracksBothRealClips(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")
	f.addAccount(t, "acc1", 1, "tok1")

	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	clipQueue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, clipQueue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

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
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out.TaskID == "" || out.Status != ClipUpstreamSubmitted {
		t.Fatalf("expected task_id receipt, got %s", r.Body)
	}
	if len(clipQueue.submits) != 1 || clipQueue.submits[0].TaskID.String() != out.TaskID {
		t.Fatalf("expected 1 submit task for %s, got %+v", out.TaskID, clipQueue.submits)
	}

	if err := f.uc.SubmitClip(context.Background(), clipQueue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	for _, id := range []string{"up-1", "up-2"} {
		clip, err := clipRepo.GetByClipID(context.Background(), id)
		if err != nil || clip == nil {
			t.Fatalf("GetByClipID(%s): %v", id, err)
		}
		if clip.TaskID == nil || clip.TaskID.String() != out.TaskID {
			t.Errorf("clip %s task_id = %v, want %s", id, clip.TaskID, out.TaskID)
		}
		if clip.CreditsUsed != 5 {
			t.Errorf("clip %s credits_used = %d, want 5", id, clip.CreditsUsed)
		}
	}
	if used := f.keyRepo.keys[key.ID]; used.Songs != 2 {
		t.Errorf("key songs recorded = %d, want 2", used.Songs)
	}
	entry, _ := f.logRepo.GetByRequestID(context.Background(), clipQueue.submits[0].RequestID)
	if entry == nil || entry.Credits != 10 || len(entry.Clips) != 2 {
		t.Errorf("usage log = %+v, want 10 credits for two clips", entry)
	}
}

func TestSunoGatewayStemsTrackClipsForLocalDownload(t *testing.T) {
	f := newGatewayFixture()
	rawKey, k := f.addKey(t, "k1")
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
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, nil, clipQueue, store, nil, f.tokens, nil, nil)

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

type fakeMIDIDriver struct {
	*fakeSunoDriver
	midiFn func(ctx context.Context, req SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error)
}

func (d *fakeMIDIDriver) TranscribeMIDI(ctx context.Context, req SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error) {
	if d.midiFn != nil {
		return d.midiFn(ctx, req, clipID)
	}
	return &SunoMIDITranscriptionResult{Status: "processing"}, nil
}

func TestSunoGatewayAsyncStemsTaskFlow(t *testing.T) {
	f := newGatewayFixture()
	rawKey, k := f.addKey(t, "k-stems-async")
	acc := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "src-clip-1",
		AccountID:    acc.ID,
		APIKeyID:     k.ID,
	}})

	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	clipQueue := &memSunoClipQueue{}
	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, clipQueue, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	upstreamCalled := 0
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		upstreamCalled++
		return &SunoUpstreamResponse{
			StatusCode: http.StatusOK,
			Body: []byte(`{
				"id":"grp-1",
				"source_audio_id":"src-clip-1",
				"mode":"two",
				"status":"pending",
				"created_at":"2026-11-27T00:00:00Z",
				"stems":[
					{"name":"vocals","audio_id":"st-1","take":1,"status":"pending"},
					{"name":"instrumental","audio_id":"st-2","take":1,"status":"pending"},
					{"name":"vocals","audio_id":"st-3","take":2,"status":"pending"},
					{"name":"instrumental","audio_id":"st-4","take":2,"status":"pending"}
				]
			}`),
		}, nil
	}

	// 1. POST /v0/audio/{id}/stems returns task_id immediately without contacting upstream.
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-clip-1/stems",
		Body:        []byte(`{"mode":"two"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "stems",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityRequired,
			AffinityType:    SunoResourceClip,
			AffinityID:      "src-clip-1",
			EmitsType:       SunoResourceStemGroup,
			TracksAsyncClip: true,
			StemMode:        "two",
		},
	})
	if resp.StatusCode != http.StatusOK || upstreamCalled != 0 {
		t.Fatalf("enqueue stems status=%d upstreamCalled=%d body=%s", resp.StatusCode, upstreamCalled, resp.Body)
	}
	var sub struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(resp.Body, &sub); err != nil || sub.TaskID == "" || sub.Status != ClipUpstreamSubmitted {
		t.Fatalf("unexpected submission receipt: %s", resp.Body)
	}
	if len(clipQueue.submits) != 1 {
		t.Fatalf("expected 1 queued submit, got %+v", clipQueue.submits)
	}

	// 2. Worker executes SubmitClip -> persists task.Result.Stems + 4 stem clips with exact credit sum=10.
	if err := f.uc.SubmitClip(ctx, clipQueue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(clipQueue.polls) != 4 {
		t.Fatalf("expected 4 poll tasks, got %d", len(clipQueue.polls))
	}
	totalClipCredits := 0
	for _, id := range []string{"st-1", "st-2", "st-3", "st-4"} {
		c, err := clipRepo.GetByClipID(ctx, id)
		if err != nil {
			t.Fatalf("missing stem clip %s: %v", id, err)
		}
		totalClipCredits += c.CreditsUsed
		// Simulate upstream completion + local ObjectStore media ingestion.
		dur := 95.5
		_, _, _ = clipRepo.UpdateUpstream(ctx, id, SunoClipUpstreamUpdate{UpstreamStatus: ClipUpstreamComplete, Duration: &dur})
		ready := ClipMediaReady
		objKey := "clips/" + id + "/audio.mp3"
		_, _, _ = clipRepo.UpdateMedia(ctx, id, SunoClipMediaUpdate{MediaStatus: &ready, AudioObjectKey: &objKey})
	}
	if totalClipCredits != 10 {
		t.Fatalf("stem clip credits sum = %d, want 10", totalClipCredits)
	}

	// 3. GET /v0/tasks/{id} returns complete status, clips, and stems with local signed audio_url.
	taskResp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/tasks/" + sub.TaskID,
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			AffinityID:    sub.TaskID,
			LocalTaskRead: true,
		},
	})
	if taskResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v0/tasks/%s status=%d body=%s", sub.TaskID, taskResp.StatusCode, taskResp.Body)
	}
	var out V0TaskResponse
	if err := json.Unmarshal(taskResp.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Status != ClipUpstreamComplete || len(out.Clips) != 4 || out.Stems == nil || out.Stems.Status != "complete" || len(out.Stems.Stems) != 4 {
		t.Fatalf("unexpected stems task response: %+v", out)
	}
	if out.Stems.Stems[0].Name != "vocals" || out.Stems.Stems[0].Take != 1 || out.Stems.Stems[0].AudioURL == nil || !strings.Contains(*out.Stems.Stems[0].AudioURL, "clips/st-1/audio.mp3") {
		t.Fatalf("unexpected first stem: %+v", out.Stems.Stems[0])
	}
	// Twelve stems are recorded as 50 upstream credits.
	if got := estimateCredits(SunoGatewayRoute{Operation: "stems", TracksAsyncClip: true, StemMode: "twelve"}, nil, 0); got != 50 {
		t.Fatalf("twelve stems upstream credits = %d, want 50", got)
	}
}

func TestSunoGatewayAsyncMIDITaskFlow(t *testing.T) {
	f := newGatewayFixture()
	rawKey, k := f.addKey(t, "k-midi-async")
	acc := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "clip-midi-1",
		AccountID:    acc.ID,
		APIKeyID:     k.ID,
	}})

	midiDrv := &fakeMIDIDriver{fakeSunoDriver: f.driver}
	f.uc.drivers[SunoAuthTypeOAuth] = midiDrv

	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	clipQueue := &memSunoClipQueue{}
	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, clipQueue, store, f.accRepo, f.tokens, nil, []SunoDriver{midiDrv})

	// 1. Unknown clip -> 404 before enqueueing.
	missing := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/no-such-clip/midi",
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "midi",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityRequired,
			AffinityType:    SunoResourceClip,
			AffinityID:      "no-such-clip",
			TracksAsyncMIDI: true,
		},
	})
	if missing.StatusCode != http.StatusNotFound || len(clipQueue.midis) != 0 {
		t.Fatalf("missing clip midi status=%d queued=%d want 404/0", missing.StatusCode, len(clipQueue.midis))
	}

	// 2. Valid clip -> returns task_id immediately.
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/clip-midi-1/midi",
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "midi",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityRequired,
			AffinityType:    SunoResourceClip,
			AffinityID:      "clip-midi-1",
			TracksAsyncMIDI: true,
		},
	})
	if resp.StatusCode != http.StatusOK || len(clipQueue.midis) != 1 {
		t.Fatalf("enqueue midi status=%d queued=%+v body=%s", resp.StatusCode, clipQueue.midis, resp.Body)
	}
	var sub struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(resp.Body, &sub)

	// 3. First worker attempt sees "processing" -> moves task to queued and requeues attempt 2.
	midiDrv.midiFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoMIDITranscriptionResult, error) {
		return &SunoMIDITranscriptionResult{Status: "processing"}, nil
	}
	if err := f.uc.ProcessMIDI(ctx, clipQueue.midis[0]); err != nil {
		t.Fatalf("ProcessMIDI(processing): %v", err)
	}
	if len(clipQueue.midis) != 2 || clipQueue.midis[1].Attempt != 2 {
		t.Fatalf("expected requeued attempt 2, got %+v", clipQueue.midis)
	}

	// 4. Second worker attempt sees "ok" -> completes task and persists MIDI result.
	midiDrv.midiFn = func(_ context.Context, _ SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error) {
		return &SunoMIDITranscriptionResult{
			Status:    "ok",
			ObjectKey: "clips/" + clipID + "/transcription.mid",
			Instruments: []SunoMIDIInstrument{
				{Name: "Piano", Program: 0, IsDrum: false, NoteCount: 24},
			},
		}, nil
	}
	if err := f.uc.ProcessMIDI(ctx, clipQueue.midis[1]); err != nil {
		t.Fatalf("ProcessMIDI(ok): %v", err)
	}

	// 5. GET /v0/tasks/{id} dynamically mints presigned local URL and reports 10 credits.
	taskResp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/tasks/" + sub.TaskID,
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			AffinityID:    sub.TaskID,
			LocalTaskRead: true,
		},
	})
	if taskResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v0/tasks/%s status=%d body=%s", sub.TaskID, taskResp.StatusCode, taskResp.Body)
	}
	var out V0TaskResponse
	if err := json.Unmarshal(taskResp.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Status != ClipUpstreamComplete || out.MIDI == nil || out.MIDI.Status != "ok" ||
		out.MIDI.URL == nil || !strings.Contains(*out.MIDI.URL, "clips/clip-midi-1/transcription.mid") ||
		len(out.MIDI.Instruments) != 1 || out.MIDI.Instruments[0].Name != "Piano" {
		t.Fatalf("unexpected midi task response: %+v", out)
	}

	// 6. A failed MIDI transcription is counted as a failed call.
	resp2 := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/clip-midi-1/midi",
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "midi",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityRequired,
			AffinityType:    SunoResourceClip,
			AffinityID:      "clip-midi-1",
			TracksAsyncMIDI: true,
		},
	})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("second midi enqueue: %d %s", resp2.StatusCode, resp2.Body)
	}
	midiDrv.midiFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoMIDITranscriptionResult, error) {
		return &SunoMIDITranscriptionResult{Status: "failed", Message: "unsupported audio"}, nil
	}
	if err := f.uc.ProcessMIDI(ctx, clipQueue.midis[len(clipQueue.midis)-1]); err != nil {
		t.Fatalf("ProcessMIDI(failed): %v", err)
	}
	storedKey, _ := f.keyRepo.Get(ctx, k.ID)
	// The refused unknown clip, then two transcriptions of which one failed.
	if storedKey.TotalCalls != 3 || storedKey.SuccessfulCalls != 1 {
		t.Fatalf("key = %+v; want three calls, one of them successful", storedKey)
	}
}

func TestSunoGatewayUploadTracksLocalClip(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k-upload")
	f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()

	clipRepo := newMemSunoClipRepo()
	clipQueue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, newMemSunoTaskRepo(), clipQueue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode: http.StatusOK,
			Body:       []byte(`{"id":"uploaded-clip-1","status":"complete","created_at":"2026-11-27T00:00:00Z"}`),
		}, nil
	}

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/uploads",
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:    "export",
			Capability:   SunoCapUpload,
			AffinityMode: AffinityNone,
			EmitsType:    SunoResourceClip,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload failed: %d %s", resp.StatusCode, resp.Body)
	}
	clip, err := clipRepo.GetByClipID(ctx, "uploaded-clip-1")
	if err != nil || clip.Operation != "upload" {
		t.Fatalf("uploaded clip not tracked in suno_clips: %+v, %v", clip, err)
	}
	if len(clipQueue.polls) != 1 || clipQueue.polls[0].ClipID != "uploaded-clip-1" {
		t.Fatalf("expected poll enqueued for uploaded clip, got %+v", clipQueue.polls)
	}
}

type memSunoGroupRepo struct {
	groups map[uuid.UUID]*SunoGroup
}

func newMemSunoGroupRepo() *memSunoGroupRepo {
	return &memSunoGroupRepo{groups: map[uuid.UUID]*SunoGroup{}}
}

func (r *memSunoGroupRepo) List(_ context.Context) ([]*SunoGroup, error) { return nil, nil }
func (r *memSunoGroupRepo) Get(_ context.Context, id uuid.UUID) (*SunoGroup, error) {
	if g, ok := r.groups[id]; ok {
		return g, nil
	}
	return nil, ErrSunoGroupNotFound
}
func (r *memSunoGroupRepo) Create(_ context.Context, in SunoGroupInput) (*SunoGroup, error) {
	g := &SunoGroup{ID: uuid.New(), Name: in.Name, Models: in.Models, Dispatch: in.Dispatch, PriorityOrder: in.PriorityOrder}
	r.groups[g.ID] = g
	return g, nil
}
func (r *memSunoGroupRepo) Update(_ context.Context, id uuid.UUID, in SunoGroupInput) (*SunoGroup, error) {
	g := &SunoGroup{ID: id, Name: in.Name, Models: in.Models, Dispatch: in.Dispatch, PriorityOrder: in.PriorityOrder}
	r.groups[id] = g
	return g, nil
}
func (r *memSunoGroupRepo) Delete(_ context.Context, _ []uuid.UUID) (int, error) { return 0, nil }

type spyStateRepo struct {
	*memSunoStateRepo
	unsupportedLookups []uuid.UUID
	billingBatchIDs    [][]uuid.UUID
}

func (s *spyStateRepo) GetBillingCaches(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]*SunoAccountCachedBilling, error) {
	cp := append([]uuid.UUID(nil), ids...)
	s.billingBatchIDs = append(s.billingBatchIDs, cp)
	return s.memSunoStateRepo.GetBillingCaches(ctx, ids)
}

func (s *spyStateRepo) UnsupportedOperations(ctx context.Context, id uuid.UUID) ([]string, error) {
	s.unsupportedLookups = append(s.unsupportedLookups, id)
	return s.memSunoStateRepo.UnsupportedOperations(ctx, id)
}

func TestSelectCandidatesPreFiltersBeforeRedisAndHonoursGroupModels(t *testing.T) {
	f := newGatewayFixture()
	spy := &spyStateRepo{memSunoStateRepo: f.stateRepo}
	f.uc.state = spy
	ctx := context.Background()

	groupID := uuid.New()
	otherGroupID := uuid.New()
	now := time.Now().UTC()
	future := now.Add(10 * time.Minute)

	eligible := f.addAccount(t, "eligible", 1, "t1")
	eligible.GroupID = &groupID
	f.accRepo.accounts[eligible.ID].GroupID = &groupID

	disabled := f.addAccount(t, "disabled", 1, "t2")
	f.accRepo.accounts[disabled.ID].GroupID = &groupID
	f.accRepo.accounts[disabled.ID].Status = SunoAccountStatusDisabled

	cooling := f.addAccount(t, "cooling", 1, "t3")
	f.accRepo.accounts[cooling.ID].GroupID = &groupID
	f.accRepo.accounts[cooling.ID].CooldownUntil = &future

	otherGroup := f.addAccount(t, "other-group", 1, "t4")
	f.accRepo.accounts[otherGroup.ID].GroupID = &otherGroupID

	modelLacking := f.addAccount(t, "free-plan", 1, "t5")
	f.accRepo.accounts[modelLacking.ID].GroupID = &groupID
	f.accRepo.accounts[modelLacking.ID].Models = []SunoAccountModel{{MV: StudioModelV6Mini}}

	all, _ := f.accRepo.List(ctx)
	got := f.uc.selectCandidates(ctx, all, &groupID, SunoGatewayRoute{
		Operation:     "generate",
		Capability:    SunoCapAudio,
		Model:         "v6",
		RequiredModel: StudioModelV6,
	}, now)
	if len(got) != 1 || got[0].ID != eligible.ID {
		t.Fatalf("candidates = %+v; want only eligible", got)
	}
	// UnsupportedOperations must ONLY have been queried for eligible (NOT disabled, cooling, otherGroup, or modelLacking).
	if len(spy.unsupportedLookups) != 1 || spy.unsupportedLookups[0] != eligible.ID {
		t.Fatalf("UnsupportedOperations queried for %v; want only [%s]", spy.unsupportedLookups, eligible.ID)
	}

	// Optional group.Models allowlist check via UseGroups.
	groupRepo := newMemSunoGroupRepo()
	grp, err := groupRepo.Create(ctx, SunoGroupInput{Name: "mini-only", Models: []string{"v6-mini"}})
	if err != nil {
		t.Fatal(err)
	}
	f.accRepo.accounts[eligible.ID].GroupID = &grp.ID
	f.uc.UseGroups(groupRepo)
	all, _ = f.accRepo.List(ctx)

	// The allowlist is the entry's to apply (checkGroupModel), not the
	// scheduler's: a refusal is the client's to fix, not a want of accounts.
	if err := f.uc.checkGroupModel(ctx, &grp.ID, SunoGatewayRoute{
		Operation: "generate", Capability: SunoCapAudio, Model: "v6", RequiredModel: StudioModelV6,
	}); !errors.Is(err, errModelNotAllowed) {
		t.Fatalf("expected group.Models=[v6-mini] to reject v6, got %v", err)
	}
	if err := f.uc.checkGroupModel(ctx, &grp.ID, SunoGatewayRoute{
		Operation: "generate", Capability: SunoCapAudio, Model: "v6-mini", RequiredModel: StudioModelV6Mini,
	}); err != nil {
		t.Fatalf("expected group.Models=[v6-mini] to allow v6-mini, got %v", err)
	}
	if allowed := f.uc.selectCandidates(ctx, all, &grp.ID, SunoGatewayRoute{
		Operation: "generate", Capability: SunoCapAudio, Model: "v6-mini", RequiredModel: StudioModelV6Mini,
	}, now); len(allowed) != 1 || allowed[0].ID != eligible.ID {
		t.Fatalf("expected group.Models=[v6-mini] to allow v6-mini, got %+v", allowed)
	}
}

type failingGetClipRepo struct {
	SunoClipRepo
	getErr error
}

func (r *failingGetClipRepo) GetByClipID(ctx context.Context, clipID string) (*SunoClip, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return r.SunoClipRepo.GetByClipID(ctx, clipID)
}

type failingPresignStore struct {
	*memObjectStore
	presignErr error
}

func (s *failingPresignStore) PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error) {
	if s.presignErr != nil {
		return "", s.presignErr
	}
	return s.memObjectStore.PresignGet(ctx, key, ttl, filename)
}

func TestTryLocalClipReadErrorsAndDownloadFormats(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	baseClips := newMemSunoClipRepo()
	clips := &failingGetClipRepo{SunoClipRepo: baseClips}
	store := &failingPresignStore{memObjectStore: newMemObjectStore()}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, newMemSunoTaskRepo(), nil, store, f.accRepo, f.tokens, nil, nil)
	ctx := context.Background()

	_ = baseClips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-ready", UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
		AudioObjectKey: "clips/c-ready/audio.m4a", Title: "My Song",
	})

	// 1. DB error on GetClip returns 500 (NOT masked as 404).
	clips.getErr = errors.New("pq: connection refused")
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodGet, Path: "/v0/audio/c-ready", BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "c-ready", LocalClipRead: true},
	})
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("DB error on GetClip status = %d body=%s; want 500", resp.StatusCode, resp.Body)
	}
	clips.getErr = nil

	// 2. PresignGet error on download returns 503 (NOT masked as 404).
	store.presignErr = errors.New("minio unreachable")
	resp = f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-ready/download",
		Body: []byte(`{"format":"m4a","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "c-ready", LocalClipRead: true, LocalDownload: true},
	})
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("PresignGet error status = %d body=%s; want 503", resp.StatusCode, resp.Body)
	}
	store.presignErr = nil

	// 3. Requesting format="wav" or format="mp3" (on an m4a clip) without a background queue returns 503 queue_unavailable.
	resp = f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-ready/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "c-ready", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), "queue_unavailable") {
		t.Fatalf("wav download without queue status = %d body=%s; want 503 queue_unavailable", resp.StatusCode, resp.Body)
	}
	resp = f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-ready/download",
		Body: []byte(`{"confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "c-ready", LocalClipRead: true, LocalDownload: true},
	})
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), "queue_unavailable") {
		t.Fatalf("mp3 download without queue status = %d body=%s; want 503 queue_unavailable", resp.StatusCode, resp.Body)
	}

	// 4. Explicit format="m4a" serves AudioObjectKey directly with .m4a filename.
	resp = f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-ready/download",
		Body: []byte(`{"format":"m4a","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "c-ready", LocalClipRead: true, LocalDownload: true},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(resp.Body), "My Song.m4a") {
		t.Fatalf("m4a download status = %d body=%s; want 200 with .m4a filename", resp.StatusCode, resp.Body)
	}
}

type fakeWAVAndExternalDriver struct {
	*fakeSunoDriver
	wavFn      func(ctx context.Context, in SunoUpstreamRequest, clipID string) (*SunoWAVExportResult, error)
	extAudioFn func(ctx context.Context, in SunoUpstreamRequest, clipID string) (*SunoExternalClipAudioResult, error)
	wavCalls   int
	extCalls   int
}

func (d *fakeWAVAndExternalDriver) ExportWAV(ctx context.Context, in SunoUpstreamRequest, clipID string) (*SunoWAVExportResult, error) {
	d.wavCalls++
	if d.wavFn != nil {
		return d.wavFn(ctx, in, clipID)
	}
	return &SunoWAVExportResult{Status: "unavailable"}, nil
}

func (d *fakeWAVAndExternalDriver) FetchExternalClipAudio(ctx context.Context, in SunoUpstreamRequest, clipID string) (*SunoExternalClipAudioResult, error) {
	d.extCalls++
	if d.extAudioFn != nil {
		return d.extAudioFn(ctx, in, clipID)
	}
	return &SunoExternalClipAudioResult{Status: "not_found"}, nil
}

func TestSunoGatewayThreeDimensionalCooldown(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc-zero-credits", 1, "tok-1")
	ctx := context.Background()

	// Put the only account in out_of_credits cooldown.
	if err := f.accRepo.SetCooldown(ctx, acc.ID, f.uc.now().Add(time.Hour), cooldownOutOfCredits); err != nil {
		t.Fatal(err)
	}

	// 1. Paid generate route MUST still skip the credit-cooled account.
	paidResp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio",
		Body: []byte(`{"description":"test"}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{Operation: "generate", Capability: SunoCapAudio, RequiredModel: StudioModelV6},
	})
	if paidResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("paid generate on credit-cooled pool = %d %s; want 503", paidResp.StatusCode, paidResp.Body)
	}

	// 2. Zero-credit route (FreeCredits=true, e.g. POST /v0/lyrics) MUST succeed!
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{StatusCode: 200, ContentType: "application/json", Body: []byte(`{"title":"T","text":"L"}`)}, nil
	}
	freeResp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/lyrics",
		Body: []byte(`{"prompt":"rain"}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{Operation: "lyrics", Capability: SunoCapAudio, FreeCredits: true},
	})
	if freeResp.StatusCode != http.StatusOK {
		t.Fatalf("free lyrics on credit-cooled pool = %d %s; want 200", freeResp.StatusCode, freeResp.Body)
	}

	// 3. Fault/rate-limit cooldown MUST still block even FreeCredits routes.
	if err := f.accRepo.SetCooldown(ctx, acc.ID, f.uc.now().Add(time.Hour), cooldownRateLimited); err != nil {
		t.Fatal(err)
	}
	rlResp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/lyrics",
		Body: []byte(`{"prompt":"rain"}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{Operation: "lyrics", Capability: SunoCapAudio, FreeCredits: true},
	})
	if rlResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("free lyrics on rate-limited pool = %d %s; want 503", rlResp.StatusCode, rlResp.Body)
	}
}

func TestSunoGatewayWAVExportAndExternalClipFallback(t *testing.T) {
	f := newGatewayFixture()
	drv := &fakeWAVAndExternalDriver{fakeSunoDriver: f.driver}
	f.uc.drivers[SunoAuthTypeOAuth] = drv
	store := newMemObjectStore()
	clips := newMemSunoClipRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, nil, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{drv})
	f.uc.UseAudioConverter(&fakeAudioConverter{wav: []byte("RIFF\x24\x00\x00\x00WAVEfmt-transcoded")})

	rawKey, k := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc-1", 1, "tok-1")
	ctx := context.Background()

	// Seed local clip with stored MP3/M4A bytes in S3.
	_, _ = store.Put(ctx, "clips/c-local/audio.m4a", bytes.NewReader([]byte("fake-m4a-bytes")), int64(len("fake-m4a-bytes")), "audio/mp4")
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-local", AccountID: acc.ID, APIKeyID: k.ID, Title: "Local Hit",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
		AudioObjectKey: "clips/c-local/audio.m4a",
	})

	// 1. Cold HTTP request MUST NOT block: enqueues suno:export_wav and returns 200 processing immediately.
	drv.wavFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoWAVExportResult, error) {
		return &SunoWAVExportResult{Status: "quota_exhausted", CooldownTTL: time.Hour}, nil
	}
	r1 := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-local/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "c-local", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if r1.StatusCode != http.StatusOK || !strings.Contains(string(r1.Body), `"status":"processing"`) {
		t.Fatalf("cold wav download = %d %s; want 200 processing", r1.StatusCode, r1.Body)
	}
	if len(queue.wavExports) != 1 || queue.wavExports[0].ClipID != "c-local" {
		t.Fatalf("enqueued wav exports = %+v; want 1 for c-local", queue.wavExports)
	}

	// Worker processes the queued job: owner quota_exhausted sets independent Redis WAV cooldown,
	// does NOT cool down account's main CooldownUntil, and falls back to stereo WAV transcode + S3 cache.
	if err := f.uc.ProcessExportWAV(ctx, queue.wavExports[0], 0, 8); err != nil {
		t.Fatalf("ProcessExportWAV(c-local): %v", err)
	}
	if cooled, _, _ := f.stateRepo.IsWAVDownloadCooledDown(ctx, acc.ID); !cooled {
		t.Fatal("expected independent Redis WAV cooldown to be set on owner account")
	}
	storedAcc, _ := f.accRepo.Get(ctx, acc.ID)
	if storedAcc.CooldownUntil != nil {
		t.Fatalf("account main CooldownUntil = %v; WAV quota must NOT cool down generation", storedAcc.CooldownUntil)
	}

	// 2. Next HTTP poll hits S3 cache directly (no extra enqueue, no extra upstream call).
	callsBefore := drv.wavCalls
	enqueuesBefore := len(queue.wavExports)
	r2 := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-local/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "c-local", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if r2.StatusCode != http.StatusOK || !strings.Contains(string(r2.Body), "Local Hit.wav") ||
		drv.wavCalls != callsBefore || len(queue.wavExports) != enqueuesBefore {
		t.Fatalf("cached wav download = %d %s calls=%d/%d enqueues=%d/%d",
			r2.StatusCode, r2.Body, drv.wavCalls, callsBefore, len(queue.wavExports), enqueuesBefore)
	}

	// 3. External migrated clip_id (not in local DB or S3): HTTP enqueues immediately;
	// worker fetches via FetchExternalClipAudio even when account is in out_of_credits cooldown,
	// then transcodes to WAV and caches both source and WAV in S3!
	if err := f.accRepo.SetCooldown(ctx, acc.ID, f.uc.now().Add(time.Hour), cooldownOutOfCredits); err != nil {
		t.Fatal(err)
	}
	drv.extAudioFn = func(_ context.Context, _ SunoUpstreamRequest, clipID string) (*SunoExternalClipAudioResult, error) {
		if clipID == "ext-missing" {
			return &SunoExternalClipAudioResult{Status: "not_found"}, nil
		}
		return &SunoExternalClipAudioResult{
			Title:       "Migrated Hit",
			Audio:       []byte("decrypted-m4a-bytes"),
			ContentType: "audio/mp4",
			Status:      "complete",
		}, nil
	}
	r3 := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/ext-migrated/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "ext-migrated", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if r3.StatusCode != http.StatusOK || !strings.Contains(string(r3.Body), `"status":"processing"`) {
		t.Fatalf("external wav enqueue = %d %s; want 200 processing", r3.StatusCode, r3.Body)
	}
	if err := f.uc.ProcessExportWAV(ctx, queue.wavExports[len(queue.wavExports)-1], 0, 8); err != nil {
		t.Fatalf("ProcessExportWAV(ext-migrated): %v", err)
	}
	r3Done := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/ext-migrated/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "ext-migrated", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if r3Done.StatusCode != http.StatusOK || !strings.Contains(string(r3Done.Body), "ext-migrated.wav") {
		t.Fatalf("external wav ready = %d %s; want 200 with .wav", r3Done.StatusCode, r3Done.Body)
	}
	if drv.extCalls != 1 {
		t.Fatalf("extCalls = %d; want 1", drv.extCalls)
	}

	// 4. Nonexistent external clip writes one-shot 404 error and returns nil (no wasted retries).
	if err := f.uc.ProcessExportWAV(ctx, SunoExportWAVPayload{ClipID: "ext-missing"}, 0, 8); err != nil {
		t.Fatalf("ProcessExportWAV(ext-missing) = %v; want nil so TaskID frees immediately", err)
	}
	r4 := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/ext-missing/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "ext-missing", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if r4.StatusCode != http.StatusNotFound {
		t.Fatalf("missing clip poll = %d %s; want 404", r4.StatusCode, r4.Body)
	}
}

func TestSunoGatewayWAVOwnerGroupAndTransientProtection(t *testing.T) {
	f := newGatewayFixture()
	drv := &fakeWAVAndExternalDriver{fakeSunoDriver: f.driver}
	f.uc.drivers[SunoAuthTypeOAuth] = drv
	store := newMemObjectStore()
	clips := newMemSunoClipRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, nil, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{drv})
	f.uc.UseAudioConverter(&fakeAudioConverter{wav: []byte("RIFF\x24\x00\x00\x00WAVEfmt-fallback")})

	ctx := context.Background()
	groupA := uuid.New()
	groupB := uuid.New()

	rawKeyA, keyA := f.addKey(t, "key-group-a")
	keyA.GroupID = &groupA
	f.keyRepo.keys[keyA.ID] = keyA

	rawKeyB, keyB := f.addKey(t, "key-group-b")
	keyB.GroupID = &groupB
	f.keyRepo.keys[keyB.ID] = keyB

	accB := f.addAccount(t, "acc-group-b", 1, "tok-b")
	accB.GroupID = &groupB
	f.accRepo.accounts[accB.ID] = accB

	_, _ = store.Put(ctx, "clips/c-grp/audio.m4a", bytes.NewReader([]byte("m4a-bytes")), 9, "audio/mp4")
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-grp", AccountID: accB.ID, APIKeyID: keyB.ID, Title: "Group B Clip",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
		AudioObjectKey: "clips/c-grp/audio.m4a",
	})

	// 1. Key in Group A must NOT spend Group B owner's lossless WAV quota,
	// writes only audio_fallback.wav, and MUST NOT pollute lossless audio.wav
	// so Group B can still export and promote the true lossless WAV afterwards.
	drv.wavFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoWAVExportResult, error) {
		return &SunoWAVExportResult{Status: "ok", WAV: []byte("RIFF\x24\x00\x00\x00WAVEfmt-lossless")}, nil
	}
	rCross := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-grp/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKeyA,
		Route: &SunoGatewayRoute{AffinityID: "c-grp", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rCross.StatusCode != http.StatusOK || !strings.Contains(string(rCross.Body), `"status":"processing"`) {
		t.Fatalf("cross-group enqueue = %d %s; want 200 processing", rCross.StatusCode, rCross.Body)
	}
	if err := f.uc.ProcessExportWAV(ctx, queue.wavExports[len(queue.wavExports)-1], 0, 8); err != nil {
		t.Fatalf("ProcessExportWAV(cross-group): %v", err)
	}
	if drv.wavCalls != 0 {
		t.Fatalf("cross-group wavCalls=%d; want 0 owner lossless calls", drv.wavCalls)
	}
	if _, err := store.Stat(ctx, "clips/c-grp/audio_fallback.wav"); err != nil {
		t.Fatalf("cross-group fallback should cache audio_fallback.wav, stat err=%v", err)
	}
	if _, err := store.Stat(ctx, "clips/c-grp/audio.wav"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("cross-group fallback must NOT pollute lossless audio.wav, stat err=%v", err)
	}
	// Group A poll hits audio_fallback.wav directly.
	rCrossDone := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-grp/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKeyA,
		Route: &SunoGatewayRoute{AffinityID: "c-grp", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rCrossDone.StatusCode != http.StatusOK || !strings.Contains(string(rCrossDone.Body), "audio_fallback.wav") {
		t.Fatalf("group A poll = %d %s; want 200 with audio_fallback.wav", rCrossDone.StatusCode, rCrossDone.Body)
	}
	// Group B poll skips audio_fallback.wav and enqueues lossless export for Group B's owner!
	rGroupBEnqueue := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-grp/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKeyB,
		Route: &SunoGatewayRoute{AffinityID: "c-grp", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rGroupBEnqueue.StatusCode != http.StatusOK || !strings.Contains(string(rGroupBEnqueue.Body), `"status":"processing"`) {
		t.Fatalf("group B enqueue = %d %s; want 200 processing (skipping lossy fallback)", rGroupBEnqueue.StatusCode, rGroupBEnqueue.Body)
	}
	if err := f.uc.ProcessExportWAV(ctx, queue.wavExports[len(queue.wavExports)-1], 0, 8); err != nil {
		t.Fatalf("ProcessExportWAV(group B lossless): %v", err)
	}
	if drv.wavCalls != 1 {
		t.Fatalf("group B lossless wavCalls=%d; want 1", drv.wavCalls)
	}
	if _, err := store.Stat(ctx, "clips/c-grp/audio.wav"); err != nil {
		t.Fatalf("group B should promote lossless audio.wav, stat err=%v", err)
	}
	// Once lossless audio.wav exists, both Group B and Group A hit lossless audio.wav.
	rGroupBDone := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-grp/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKeyB,
		Route: &SunoGatewayRoute{AffinityID: "c-grp", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rGroupBDone.StatusCode != http.StatusOK || !strings.Contains(string(rGroupBDone.Body), "/audio.wav?") {
		t.Fatalf("group B lossless poll = %d %s; want 200 with lossless audio.wav", rGroupBDone.StatusCode, rGroupBDone.Body)
	}

	// 2. Owner transient upstream failure returns retryable error before maxRetry,
	// and on final attempt records 502 error + returns nil, NEVER writing lossy WAV to S3.
	_, _ = store.Put(ctx, "clips/c-trans/audio.m4a", bytes.NewReader([]byte("m4a-bytes")), 9, "audio/mp4")
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-trans", AccountID: accB.ID, APIKeyID: keyB.ID, Title: "Transient Clip",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
		AudioObjectKey: "clips/c-trans/audio.m4a",
	})
	drv.wavFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoWAVExportResult, error) {
		return nil, &SunoUpstreamError{StatusCode: http.StatusBadGateway, Message: "gateway timeout"}
	}
	payloadB := SunoExportWAVPayload{ClipID: "c-trans", GroupID: &groupB}
	if err := f.uc.ProcessExportWAV(ctx, payloadB, 0, 8); err == nil {
		t.Fatal("transient wav failure on attempt 0 should return non-nil error for Asynq retry")
	}
	if storedB, _ := f.accRepo.Get(ctx, accB.ID); storedB.CooldownUntil == nil || storedB.CooldownReason != cooldownUpstream {
		t.Fatalf("accB cooldown = (%v, %q); want upstream_error cooldown after 502", storedB.CooldownUntil, storedB.CooldownReason)
	}
	if err := f.uc.ProcessExportWAV(ctx, payloadB, 8, 8); err != nil {
		t.Fatalf("transient wav failure on final attempt should record error and return nil, got %v", err)
	}
	if _, err := store.Stat(ctx, "clips/c-trans/audio.wav"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("transient failure must NOT cache lossy audio.wav in S3, stat err=%v", err)
	}
	rTrans := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-trans/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKeyB,
		Route: &SunoGatewayRoute{AffinityID: "c-trans", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rTrans.StatusCode != http.StatusBadGateway && rTrans.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("transient wav poll = %d %s; want 502 or 503", rTrans.StatusCode, rTrans.Body)
	}

	// Clear accB's fault cooldown before testing per-clip denial.
	_ = f.accRepo.ClearCooldown(ctx, accB.ID)

	// 3. Per-clip denial ("clip_unavailable") falls back to local transcode
	// WITHOUT putting the account into WAV cooldown.
	drv.wavFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoWAVExportResult, error) {
		return &SunoWAVExportResult{Status: "clip_unavailable", Message: "no_permission"}, nil
	}
	if err := f.uc.ProcessExportWAV(ctx, payloadB, 0, 8); err != nil {
		t.Fatalf("ProcessExportWAV(clip_unavailable): %v", err)
	}
	if _, err := store.Stat(ctx, "clips/c-trans/audio.wav"); err != nil {
		t.Fatalf("clip_unavailable should cache fallback audio.wav, stat err=%v", err)
	}
	if cooled, _, _ := f.stateRepo.IsWAVDownloadCooledDown(ctx, accB.ID); cooled {
		t.Fatal("clip_unavailable must NOT cool down WAV exports for the entire account")
	}

	// 4. Disabled/expired owner proxy deterministically falls back to audio_fallback.wav,
	// and once the proxy is restored, the same caller upgrades to lossless audio.wav.
	proxyID := uuid.New()
	proxyState := &stubWAVProxyResolver{err: ErrSunoProxyInvalid}
	f.uc.proxies = proxyState
	accB.ProxyID = &proxyID
	f.accRepo.accounts[accB.ID] = accB
	_, _ = store.Put(ctx, "clips/c-proxy/audio.m4a", bytes.NewReader([]byte("m4a-bytes")), 9, "audio/mp4")
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-proxy", AccountID: accB.ID, APIKeyID: keyB.ID, Title: "Proxy Clip",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
		AudioObjectKey: "clips/c-proxy/audio.m4a",
	})
	drv.wavFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoWAVExportResult, error) {
		return &SunoWAVExportResult{Status: "ok", WAV: []byte("RIFF\x24\x00\x00\x00WAVEfmt-lossless")}, nil
	}
	payloadProxy := SunoExportWAVPayload{ClipID: "c-proxy", GroupID: &groupB}
	if err := f.uc.ProcessExportWAV(ctx, payloadProxy, 0, 8); err != nil {
		t.Fatalf("ProcessExportWAV(disabled proxy): %v", err)
	}
	if _, err := store.Stat(ctx, "clips/c-proxy/audio_fallback.wav"); err != nil {
		t.Fatalf("disabled proxy should fall back to audio_fallback.wav, stat err=%v", err)
	}
	if _, err := store.Stat(ctx, "clips/c-proxy/audio.wav"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("disabled proxy fallback must NOT pollute lossless audio.wav, stat err=%v", err)
	}
	rProxyFB := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-proxy/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKeyB,
		Route: &SunoGatewayRoute{AffinityID: "c-proxy", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rProxyFB.StatusCode != http.StatusOK || !strings.Contains(string(rProxyFB.Body), "audio_fallback.wav") {
		t.Fatalf("disabled proxy poll = %d %s; want 200 with audio_fallback.wav", rProxyFB.StatusCode, rProxyFB.Body)
	}
	// Restore proxy -> caller skips audio_fallback.wav and upgrades to lossless audio.wav.
	proxyState.err = nil
	rProxyUp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-proxy/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKeyB,
		Route: &SunoGatewayRoute{AffinityID: "c-proxy", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rProxyUp.StatusCode != http.StatusOK || !strings.Contains(string(rProxyUp.Body), `"status":"processing"`) {
		t.Fatalf("restored proxy poll = %d %s; want 200 processing to upgrade to lossless", rProxyUp.StatusCode, rProxyUp.Body)
	}
	if err := f.uc.ProcessExportWAV(ctx, payloadProxy, 0, 8); err != nil {
		t.Fatalf("ProcessExportWAV(restored proxy lossless): %v", err)
	}
	if _, err := store.Stat(ctx, "clips/c-proxy/audio.wav"); err != nil {
		t.Fatalf("restored proxy should promote lossless audio.wav, stat err=%v", err)
	}
}

type stubWAVProxyResolver struct {
	err error
}

func (s *stubWAVProxyResolver) ResolveProxyChain(_ context.Context, _ *uuid.UUID) (ProxyChain, error) {
	if s.err != nil {
		return nil, s.err
	}
	return nil, nil
}

func TestSoundsSchedulesV6MiniOnlyAccount(t *testing.T) {
	f := newGatewayFixture()
	acc := f.addAccount(t, "free-mini-only", 0, "tok-mini")
	acc.Models = []SunoAccountModel{{Name: "v6-mini", MV: StudioModelV6Mini}}
	f.accRepo.accounts[acc.ID] = acc

	rawKey, _ := f.addKey(t, "k-sounds")
	var gotModel string
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		gotModel = req.ResolvedModel
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"sfx-1","status":"submitted"}`),
		}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/sounds",
		Body:        []byte(`{"description":"rain on tin roof"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:    "sounds",
			Capability:   SunoCapSounds,
			AffinityMode: AffinityNone,
			EmitsType:    SunoResourceClip,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sounds status=%d body=%s; want 200 on v6-mini-only account", resp.StatusCode, resp.Body)
	}
	if gotModel != "" {
		t.Fatalf("sounds ResolvedModel = %q, want empty (unmapped)", gotModel)
	}
}

type stubExternalAudioDriver struct {
	*fakeSunoDriver
	extFn func(ctx context.Context, req SunoUpstreamRequest, clipID string) (*SunoExternalClipAudioResult, error)
}

func (d *stubExternalAudioDriver) FetchExternalClipAudio(ctx context.Context, req SunoUpstreamRequest, clipID string) (*SunoExternalClipAudioResult, error) {
	return d.extFn(ctx, req, clipID)
}

func TestFetchExternalAudioCoolsDownFaultyAccountAndFailsOver(t *testing.T) {
	f := newGatewayFixture()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	f.uc.now = func() time.Time { return now }

	acc1 := f.addAccount(t, "acc-1", 0, "tok1")
	acc2 := f.addAccount(t, "acc-2", 1, "tok2")

	extDrv := &stubExternalAudioDriver{
		fakeSunoDriver: f.driver,
		extFn: func(_ context.Context, req SunoUpstreamRequest, _ string) (*SunoExternalClipAudioResult, error) {
			if req.Account.ID == acc1.ID {
				return nil, &SunoUpstreamError{StatusCode: http.StatusTooManyRequests, Message: "rate limited"}
			}
			return &SunoExternalClipAudioResult{
				Status:      "complete",
				Audio:       []byte("ID3-external-mp3"),
				ContentType: "audio/mpeg",
			}, nil
		},
	}
	f.uc.drivers[extDrv.AuthType()] = extDrv

	res, errState := f.uc.fetchExternalAudioByGroup(context.Background(), "req-ext-429", nil, "ext-clip-1")
	if errState != nil || res == nil || string(res.Audio) != "ID3-external-mp3" {
		t.Fatalf("fetchExternalAudioByGroup = (%+v, %+v); want success via acc2", res, errState)
	}
	stored1, _ := f.accRepo.Get(context.Background(), acc1.ID)
	if stored1.CooldownUntil == nil || stored1.CooldownReason != cooldownRateLimited {
		t.Fatalf("acc1 cooldown = (%v, %q); want rate_limited cooldown", stored1.CooldownUntil, stored1.CooldownReason)
	}
	_ = acc2
}

func TestSunoGatewayExternalAudioDownloadReturns503WhenPoolEmpty(t *testing.T) {
	f := newGatewayFixture()
	drv := &fakeWAVAndExternalDriver{fakeSunoDriver: f.driver}
	f.uc.drivers[SunoAuthTypeOAuth] = drv
	store := newMemObjectStore()
	clips := newMemSunoClipRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, nil, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{drv})
	f.uc.UseAudioConverter(&fakeAudioConverter{wav: []byte("RIFF\x24\x00\x00\x00WAVEfmt")})

	rawKey, _ := f.addKey(t, "k-empty-pool")
	ctx := context.Background()

	// M4A download for an external clip when no active accounts exist must return 503, not 404.
	rM4A := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/ext-123/download",
		Body: []byte(`{"format":"m4a","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "ext-123", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rM4A.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("external m4a with empty pool = %d %s; want 503", rM4A.StatusCode, rM4A.Body)
	}

	// MP3 download for an uncached external clip fails fast with 503 pool_unavailable instead of returning 200 processing.
	rMP3 := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/ext-123/download",
		Body: []byte(`{"format":"mp3","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "ext-123", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rMP3.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(rMP3.Body), `"`+SunoCodePoolUnavailable+`"`) {
		t.Fatalf("external mp3 with empty pool = %d %s; want 503 %s", rMP3.StatusCode, rMP3.Body, SunoCodePoolUnavailable)
	}
	if len(queue.mp3Exports) != 0 {
		t.Fatalf("mp3Exports = %d; want 0 when pool has no eligible account", len(queue.mp3Exports))
	}

	// WAV download for an uncached external clip also fails fast with 503 pool_unavailable.
	rWAV := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/ext-123/download",
		Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "ext-123", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rWAV.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(rWAV.Body), `"`+SunoCodePoolUnavailable+`"`) {
		t.Fatalf("external wav with empty pool = %d %s; want 503 %s", rWAV.StatusCode, rWAV.Body, SunoCodePoolUnavailable)
	}
	if len(queue.wavExports) != 0 {
		t.Fatalf("wavExports = %d; want 0 when pool has no eligible account", len(queue.wavExports))
	}

	// When the only account is in a non-credit cooldown, external MP3/WAV exports still fail fast with 503.
	acc := f.addAccount(t, "acc-cooled", 1, "tok-cooled")
	if err := f.accRepo.SetCooldown(ctx, acc.ID, f.uc.now().Add(time.Hour), cooldownRateLimited); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"mp3", "wav"} {
		resp := f.uc.Handle(ctx, SunoGatewayRequest{
			Method: http.MethodPost, Path: "/v0/audio/ext-123/download",
			Body: []byte(`{"format":"` + format + `","confirm":true}`), BearerToken: rawKey,
			Route: &SunoGatewayRoute{AffinityID: "ext-123", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
		})
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), `"`+SunoCodePoolUnavailable+`"`) {
			t.Fatalf("external %s with cooled pool = %d %s; want 503 %s", format, resp.StatusCode, resp.Body, SunoCodePoolUnavailable)
		}
	}

	// Workers running when the pool later becomes unavailable still return a retryable error (not terminal 404).
	if err := f.uc.ProcessExportMP3(ctx, SunoExportMP3Payload{ClipID: "ext-123"}, 0, 6); err == nil {
		t.Fatal("ProcessExportMP3 with unavailable pool returned nil; want retryable error")
	}
	if errState, _ := f.stateRepo.TakeMP3ExportError(ctx, mp3ErrorKey("ext-123", nil)); errState != nil {
		t.Fatalf("expected no terminal MP3 error written on retryable unavailable-pool attempt, got %+v", errState)
	}

	if err := f.uc.ProcessExportWAV(ctx, SunoExportWAVPayload{ClipID: "ext-123"}, 0, 8); err == nil {
		t.Fatal("ProcessExportWAV with unavailable pool returned nil; want retryable error")
	}
	if errState, _ := f.stateRepo.TakeWAVExportError(ctx, wavErrorKey("ext-123", nil)); errState != nil {
		t.Fatalf("expected no terminal WAV error written on retryable unavailable-pool attempt, got %+v", errState)
	}
}

func TestSunoGatewayMP3TranscodeFlowAndErrors(t *testing.T) {
	f := newGatewayFixture()
	drv := &fakeWAVAndExternalDriver{fakeSunoDriver: f.driver}
	f.uc.drivers[SunoAuthTypeOAuth] = drv
	store := newMemObjectStore()
	clips := newMemSunoClipRepo()
	queue := &memSunoClipQueue{}
	conv := &fakeAudioConverter{mp3: []byte("ID3-transcoded-mp3")}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, nil, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{drv})
	f.uc.UseAudioConverter(conv)

	rawKey, k := f.addKey(t, "k-mp3")
	acc := f.addAccount(t, "acc-1", 10, "tok-1")
	ctx := context.Background()

	dlReq := func(clipID, body string) *SunoGatewayResponse {
		return f.uc.Handle(ctx, SunoGatewayRequest{
			Method: http.MethodPost, Path: "/v0/audio/" + clipID + "/download",
			Body: []byte(body), BearerToken: rawKey,
			Route: &SunoGatewayRoute{AffinityID: clipID, LocalClipRead: true, LocalDownload: true, FreeCredits: true},
		})
	}

	// 1. Tracked M4A clip: default format transcodes locally to MP3, caches it, never spends upstream WAV/download quota.
	_, _ = store.Put(ctx, "clips/c-m4a/audio.m4a", strings.NewReader("m4a-source"), 10, "audio/mp4")
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-m4a", AccountID: acc.ID, APIKeyID: k.ID, Title: "Summer Breeze",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
		AudioObjectKey: "clips/c-m4a/audio.m4a",
	})

	r1 := dlReq("c-m4a", `{"confirm":true}`)
	if r1.StatusCode != http.StatusOK || !strings.Contains(string(r1.Body), `"status":"processing"`) || !strings.Contains(string(r1.Body), `"format":"mp3"`) {
		t.Fatalf("first default download = %d %s; want 200 processing(mp3)", r1.StatusCode, r1.Body)
	}
	if drv.wavCalls != 0 || drv.extCalls != 0 {
		t.Fatalf("must not touch upstream for local mp3 transcode: wavCalls=%d extCalls=%d", drv.wavCalls, drv.extCalls)
	}
	if len(queue.mp3Exports) != 1 || queue.mp3Exports[0].ClipID != "c-m4a" || queue.mp3Exports[0].GroupID != nil {
		t.Fatalf("unexpected mp3 queue payload: %+v", queue.mp3Exports)
	}
	if err := f.uc.ProcessExportMP3(ctx, queue.mp3Exports[0], 0, 6); err != nil {
		t.Fatalf("ProcessExportMP3: %v", err)
	}
	if conv.calls != 1 || conv.exts[0] != ".m4a" {
		t.Fatalf("expected 1 ToMP3(.m4a) call, got calls=%d exts=%v", conv.calls, conv.exts)
	}
	r2 := dlReq("c-m4a", `{"format":"mp3","confirm":true}`)
	if r2.StatusCode != http.StatusOK || !strings.Contains(string(r2.Body), `"status":"ok"`) || !strings.Contains(string(r2.Body), `"format":"mp3"`) || !strings.Contains(string(r2.Body), "Summer Breeze.mp3") {
		t.Fatalf("cached mp3 download = %d %s; want 200 ok(mp3) with Summer Breeze.mp3", r2.StatusCode, r2.Body)
	}

	// 2. Native MP3 clip: instant ok for mp3 (zero transcoding), 422 unsupported_format for m4a.
	_, _ = store.Put(ctx, "clips/c-mp3/audio.mp3", strings.NewReader("ID3-native"), 10, "audio/mpeg")
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-mp3", AccountID: acc.ID, APIKeyID: k.ID, Title: "Native Track",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
		AudioObjectKey: "clips/c-mp3/audio.mp3",
	})
	prevCalls := conv.calls
	rNative := dlReq("c-mp3", `{"format":"mp3","confirm":true}`)
	if rNative.StatusCode != http.StatusOK || !strings.Contains(string(rNative.Body), `"format":"mp3"`) || conv.calls != prevCalls {
		t.Fatalf("native mp3 download = %d %s (calls=%d->%d); want instant 200 ok without transcode", rNative.StatusCode, rNative.Body, prevCalls, conv.calls)
	}
	rNoM4A := dlReq("c-mp3", `{"format":"m4a","confirm":true}`)
	if rNoM4A.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(rNoM4A.Body), "unsupported_format") {
		t.Fatalf("m4a on native mp3 clip = %d %s; want 422 unsupported_format", rNoM4A.StatusCode, rNoM4A.Body)
	}

	// 3. External clip served by upstream as MP3 skips re-encoding.
	drv.extAudioFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoExternalClipAudioResult, error) {
		return &SunoExternalClipAudioResult{Title: "Ext MP3", Audio: []byte("ID3-upstream-mp3"), ContentType: "audio/mpeg", Status: "complete"}, nil
	}
	rExt := dlReq("ext-mp3", `{"format":"mp3","confirm":true}`)
	if rExt.StatusCode != http.StatusOK || !strings.Contains(string(rExt.Body), `"status":"processing"`) {
		t.Fatalf("ext mp3 enqueue = %d %s; want 200 processing", rExt.StatusCode, rExt.Body)
	}
	prevCalls = conv.calls
	if err := f.uc.ProcessExportMP3(ctx, SunoExportMP3Payload{ClipID: "ext-mp3"}, 0, 6); err != nil {
		t.Fatalf("ProcessExportMP3(ext-mp3): %v", err)
	}
	if conv.calls != prevCalls {
		t.Fatalf("external mp3 should not be re-encoded: calls=%d->%d", prevCalls, conv.calls)
	}
	rExtOK := dlReq("ext-mp3", `{"format":"mp3","confirm":true}`)
	if rExtOK.StatusCode != http.StatusOK || !strings.Contains(string(rExtOK.Body), `"status":"ok"`) || !strings.Contains(string(rExtOK.Body), `"format":"mp3"`) {
		t.Fatalf("ext mp3 ready = %d %s; want 200 ok(mp3)", rExtOK.StatusCode, rExtOK.Body)
	}

	// 4. Terminal transcode error is surfaced once (GETDEL) and subsequent retry re-enqueues.
	_, _ = store.Put(ctx, "clips/c-bad/audio.m4a", strings.NewReader("corrupt"), 7, "audio/mp4")
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-bad", AccountID: acc.ID, APIKeyID: k.ID, Title: "Broken",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
		AudioObjectKey: "clips/c-bad/audio.m4a",
	})
	conv.err = errors.New("corrupt m4a")
	if err := f.uc.ProcessExportMP3(ctx, SunoExportMP3Payload{ClipID: "c-bad"}, 0, 6); err != nil {
		t.Fatalf("non-retryable transcode error should return nil to release TaskID, got %v", err)
	}
	conv.err = nil
	rFail := dlReq("c-bad", `{"format":"mp3","confirm":true}`)
	if rFail.StatusCode != http.StatusInternalServerError || !strings.Contains(string(rFail.Body), "mp3_transcode_failed") {
		t.Fatalf("expected surfaced 500 mp3_transcode_failed, got %d %s", rFail.StatusCode, rFail.Body)
	}
	rRetry := dlReq("c-bad", `{"format":"mp3","confirm":true}`)
	if rRetry.StatusCode != http.StatusOK || !strings.Contains(string(rRetry.Body), `"status":"processing"`) {
		t.Fatalf("second poll after error should re-enqueue, got %d %s", rRetry.StatusCode, rRetry.Body)
	}

	// 5. AbandonExportMP3 records terminal 503 mp3_timeout.
	f.uc.AbandonExportMP3(ctx, SunoExportMP3Payload{ClipID: "c-bad"}, errors.New("deadline exceeded"))
	rAbandon := dlReq("c-bad", `{"format":"mp3","confirm":true}`)
	if rAbandon.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(rAbandon.Body), "mp3_timeout") {
		t.Fatalf("expected surfaced 503 mp3_timeout after abandon, got %d %s", rAbandon.StatusCode, rAbandon.Body)
	}

	// 6. Group-bound key on a tracked clip whose local S3 source is missing must
	// preserve GroupID and never fall back to an ungrouped/other-group account.
	groupID := uuid.New()
	boundRawKey, boundKey := f.addKey(t, "k-grouped")
	boundKey.GroupID = &groupID
	f.keyRepo.keys[boundKey.ID] = boundKey
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-missing-src", AccountID: acc.ID, APIKeyID: boundKey.ID, Title: "Missing Local",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
		AudioObjectKey: "clips/c-missing-src/audio.m4a", // intentionally absent from store
	})
	prevExtCalls := drv.extCalls
	queue.mp3Exports = nil
	rGrouped := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/c-missing-src/download",
		Body: []byte(`{"format":"mp3","confirm":true}`), BearerToken: boundRawKey,
		Route: &SunoGatewayRoute{AffinityID: "c-missing-src", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if rGrouped.StatusCode != http.StatusOK || !strings.Contains(string(rGrouped.Body), `"status":"processing"`) {
		t.Fatalf("grouped mp3 enqueue = %d %s; want 200 processing", rGrouped.StatusCode, rGrouped.Body)
	}
	if len(queue.mp3Exports) != 1 || queue.mp3Exports[0].GroupID == nil || *queue.mp3Exports[0].GroupID != groupID {
		t.Fatalf("expected GroupID=%s preserved on mp3 task, got %+v", groupID, queue.mp3Exports)
	}
	// acc is ungrouped; ProcessExportMP3 must NOT call it when local S3 source is missing.
	if err := f.uc.ProcessExportMP3(ctx, queue.mp3Exports[0], 0, 6); err == nil {
		t.Fatal("expected retryable error when group has no eligible accounts and local source is missing")
	}
	if drv.extCalls != prevExtCalls {
		t.Fatalf("grouped key leaked to ungrouped account: extCalls=%d->%d", prevExtCalls, drv.extCalls)
	}
}

type failingStatKeyStore struct {
	*memObjectStore
	failKey string
	err     error
}

func (s *failingStatKeyStore) Stat(ctx context.Context, key string) (*ObjectInfo, error) {
	if key == s.failKey && s.err != nil {
		return nil, s.err
	}
	return s.memObjectStore.Stat(ctx, key)
}

func TestExternalM4ADownloadReturns503OnTransientStatError(t *testing.T) {
	f := newGatewayFixture()
	baseStore := newMemObjectStore()
	ctx := context.Background()
	_, _ = baseStore.Put(ctx, "clips/ext-stat-err/audio.mp3", strings.NewReader("ID3-mp3"), 7, "audio/mpeg")
	store := &failingStatKeyStore{
		memObjectStore: baseStore,
		failKey:        "clips/ext-stat-err/audio.m4a",
		err:            errors.New("s3 timeout"),
	}
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), nil, &memSunoClipQueue{}, store, f.accRepo, f.tokens, nil, nil)
	rawKey, _ := f.addKey(t, "k-stat")

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/ext-stat-err/download",
		Body: []byte(`{"format":"m4a","confirm":true}`), BearerToken: rawKey,
		Route: &SunoGatewayRoute{AffinityID: "ext-stat-err", LocalClipRead: true, LocalDownload: true, FreeCredits: true},
	})
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), "storage_unavailable") {
		t.Fatalf("transient m4a Stat error = %d %s; want 503 storage_unavailable (not 422)", resp.StatusCode, resp.Body)
	}
}

func TestFetchExternalAudioMediaInvalidDoesNotCoolDownHealthyAccounts(t *testing.T) {
	f := newGatewayFixture()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	f.uc.now = func() time.Time { return now }

	acc1 := f.addAccount(t, "acc-1", 0, "tok1")
	acc2 := f.addAccount(t, "acc-2", 1, "tok2")

	var tried []uuid.UUID
	extDrv := &stubExternalAudioDriver{
		fakeSunoDriver: f.driver,
		extFn: func(_ context.Context, req SunoUpstreamRequest, _ string) (*SunoExternalClipAudioResult, error) {
			tried = append(tried, req.Account.ID)
			return nil, fmt.Errorf("%w: suno decrypt: plaintext is not a recognized audio container", ErrSunoMediaInvalid)
		},
	}
	f.uc.drivers[extDrv.AuthType()] = extDrv

	res, errState := f.uc.fetchExternalAudioByGroup(context.Background(), "req-ext-media-invalid", nil, "bad-clip")
	if res != nil || errState == nil || errState.StatusCode != http.StatusBadGateway {
		t.Fatalf("fetchExternalAudioByGroup = (%+v, %+v); want 502 error", res, errState)
	}
	if len(tried) != 1 || tried[0] != acc1.ID {
		t.Fatalf("tried accounts = %v; want only [%s] (no failover on ErrSunoMediaInvalid)", tried, acc1.ID)
	}
	if stored1, _ := f.accRepo.Get(context.Background(), acc1.ID); stored1.CooldownUntil != nil {
		t.Fatalf("acc1 must NOT be cooled down on ErrSunoMediaInvalid, got cooldown=%v (%q)", stored1.CooldownUntil, stored1.CooldownReason)
	}
	if stored2, _ := f.accRepo.Get(context.Background(), acc2.ID); stored2.CooldownUntil != nil {
		t.Fatalf("acc2 must NOT be cooled down, got cooldown=%v", stored2.CooldownUntil)
	}
}

func TestProcessExportWAVOwnerRefreshCooldownFallbackAndRetry(t *testing.T) {
	f := newGatewayFixture()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	f.uc.now = func() time.Time { return now }

	drv := &fakeWAVAndExternalDriver{fakeSunoDriver: f.driver}
	f.uc.drivers[SunoAuthTypeOAuth] = drv
	store := newMemObjectStore()
	clips := newMemSunoClipRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, nil, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{drv})
	f.uc.UseAudioConverter(&fakeAudioConverter{wav: []byte("RIFF\x24\x00\x00\x00WAVEfmt")})

	rawKey, key := f.addKey(t, "k-wav-owner")
	acc := f.addAccount(t, "acc-owner", 0, "tok-stale")
	ctx := context.Background()

	// 1. 401 on first ExportWAV refreshes token and succeeds on retry.
	f.tokens.refresh[acc.ID] = "tok-fresh"
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-401", AccountID: acc.ID, APIKeyID: key.ID, Title: "401 Clip",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
	})
	var seenTokens []string
	drv.wavFn = func(_ context.Context, req SunoUpstreamRequest, _ string) (*SunoWAVExportResult, error) {
		seenTokens = append(seenTokens, req.AccessToken)
		if req.AccessToken == "tok-stale" {
			return nil, &SunoUpstreamError{StatusCode: http.StatusUnauthorized, Message: "token expired"}
		}
		return &SunoWAVExportResult{Status: "ok", WAV: []byte("RIFF\x24\x00\x00\x00WAVEfmt lossless")}, nil
	}
	if err := f.uc.ProcessExportWAV(ctx, SunoExportWAVPayload{ClipID: "c-401"}, 0, 8); err != nil {
		t.Fatalf("ProcessExportWAV(401->200): %v", err)
	}
	if len(seenTokens) != 2 || seenTokens[0] != "tok-stale" || seenTokens[1] != "tok-fresh" {
		t.Fatalf("seen tokens = %v; want [tok-stale tok-fresh]", seenTokens)
	}

	// 2. 429 cools down owner account and returns retryable error without writing lossy WAV.
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-429", AccountID: acc.ID, APIKeyID: key.ID, Title: "429 Clip",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
	})
	drv.wavFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoWAVExportResult, error) {
		return nil, &SunoUpstreamError{StatusCode: http.StatusTooManyRequests, Message: "too many requests"}
	}
	if err := f.uc.ProcessExportWAV(ctx, SunoExportWAVPayload{ClipID: "c-429"}, 0, 8); err == nil {
		t.Fatal("ProcessExportWAV(429) on attempt 0 should return retryable error")
	}
	if stored, _ := f.accRepo.Get(ctx, acc.ID); stored.CooldownUntil == nil || stored.CooldownReason != cooldownRateLimited {
		t.Fatalf("owner cooldown = (%v, %q); want rate_limited", stored.CooldownUntil, stored.CooldownReason)
	}
	_ = f.accRepo.ClearCooldown(ctx, acc.ID)

	// 3. A definitive refusal or unusable payload (non-WAV bytes, a CDN 403)
	// falls back to a local transcode at once: written to the fallback key,
	// never to audio.wav, with no terminal error and the owner left alone.
	definitive := map[string]error{
		"c-badwav": fmt.Errorf("%w: suno wav download returned non-WAV payload", ErrSunoMediaInvalid),
		"c-cdn403": &SunoUpstreamError{StatusCode: http.StatusForbidden, Code: SunoCodeMediaDownloadFailed, Message: "suno wav download status=403"},
	}
	for clipID, exportErr := range definitive {
		audioKey := "clips/" + clipID + "/audio.mp3"
		if _, err := store.Put(ctx, audioKey, bytes.NewReader([]byte("ID3-fake-mp3")), 12, "audio/mpeg"); err != nil {
			t.Fatalf("seed source audio: %v", err)
		}
		_ = clips.UpsertSubmitted(ctx, &SunoClip{
			ClipID: clipID, AccountID: acc.ID, APIKeyID: key.ID, Title: "Fallback Clip",
			UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady, AudioObjectKey: audioKey,
		})
		exportErr := exportErr
		drv.wavFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoWAVExportResult, error) {
			return nil, exportErr
		}
		if err := f.uc.ProcessExportWAV(ctx, SunoExportWAVPayload{ClipID: clipID}, 0, 8); err != nil {
			t.Fatalf("ProcessExportWAV(%s) should fall back at once (nil), got %v", clipID, err)
		}
		if stored, _ := f.accRepo.Get(ctx, acc.ID); stored.CooldownUntil != nil {
			t.Fatalf("%s: owner must NOT be cooled down, got %v", clipID, stored.CooldownUntil)
		}
		if info, _ := store.Stat(ctx, clipFallbackWAVObjectKey(clipID)); info == nil {
			t.Fatalf("%s: want the transcoded copy at the fallback key", clipID)
		}
		if info, _ := store.Stat(ctx, clipWAVObjectKey(clipID)); info != nil {
			t.Fatalf("%s: a lossy copy must never take audio.wav", clipID)
		}
		if errState, _ := f.stateRepo.TakeWAVExportError(ctx, wavErrorKey(clipID, nil)); errState != nil {
			t.Fatalf("%s: no terminal WAV error expected, got %+v", clipID, errState)
		}

		// The caller polls again: the owner is still usable, yet the transcoded
		// copy is served at once instead of another "processing" and export.
		callsBefore, enqueuesBefore := drv.wavCalls, len(queue.wavExports)
		poll := f.uc.Handle(ctx, SunoGatewayRequest{
			Method: http.MethodPost, Path: "/v0/audio/" + clipID + "/download",
			Body: []byte(`{"format":"wav","confirm":true}`), BearerToken: rawKey,
			Route: &SunoGatewayRoute{AffinityID: clipID, LocalClipRead: true, LocalDownload: true, FreeCredits: true},
		})
		if poll.StatusCode != http.StatusOK || strings.Contains(string(poll.Body), `"status":"processing"`) ||
			!strings.Contains(string(poll.Body), "Fallback Clip.wav") ||
			drv.wavCalls != callsBefore || len(queue.wavExports) != enqueuesBefore {
			t.Fatalf("%s: poll after fallback = %d %s calls=%d/%d enqueues=%d/%d; want the fallback served",
				clipID, poll.StatusCode, poll.Body, drv.wavCalls, callsBefore, len(queue.wavExports), enqueuesBefore)
		}
		// A worker that still runs for it does not ask the owner again.
		if err := f.uc.ProcessExportWAV(ctx, SunoExportWAVPayload{ClipID: clipID}, 0, 8); err != nil || drv.wavCalls != callsBefore {
			t.Fatalf("%s: rerun worker = %v, calls=%d/%d; want no upstream call while marked", clipID, err, drv.wavCalls, callsBefore)
		}
	}

	// 4. A refusal Studio gives no known reason for (a 502 wav_export_rejected)
	// is retried without cooling the owner down for generation or counting a
	// failure against it, and nothing lossy is written.
	_ = clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-rejected", AccountID: acc.ID, APIKeyID: key.ID, Title: "Rejected Clip",
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
	})
	failuresBefore := f.accRepo.accounts[acc.ID].FailureCount
	drv.wavFn = func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoWAVExportResult, error) {
		return nil, &SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: SunoCodeWAVExportRejected, Message: `suno download/authorize rejected: reason="service_busy"`}
	}
	if err := f.uc.ProcessExportWAV(ctx, SunoExportWAVPayload{ClipID: "c-rejected"}, 0, 8); err == nil {
		t.Fatal("ProcessExportWAV(wav_export_rejected) on attempt 0 should return a retryable error")
	}
	stored, _ := f.accRepo.Get(ctx, acc.ID)
	if stored.CooldownUntil != nil || stored.FailureCount != failuresBefore {
		t.Fatalf("owner after wav_export_rejected = cooldown %v, failures %d (was %d); want untouched", stored.CooldownUntil, stored.FailureCount, failuresBefore)
	}
	for _, k := range []string{clipWAVObjectKey("c-rejected"), clipFallbackWAVObjectKey("c-rejected")} {
		if info, _ := store.Stat(ctx, k); info != nil {
			t.Fatalf("nothing may be written for a retried refusal, found %s", k)
		}
	}
}

func TestExtractV0ResourcesAndClipsPreservesTitleWithoutDuplicates(t *testing.T) {
	route := SunoGatewayRoute{Operation: "generate", EmitsType: SunoResourceClip}
	body := []byte(`{
		"id": "c-1",
		"title": "Song One",
		"status": "submitted",
		"clip_ids": ["c-1", "c-2"],
		"clips": [
			{"id": "c-1", "title": "Song One", "status": "submitted"},
			{"id": "c-2", "title": "Song Two", "status": "submitted"}
		]
	}`)
	res, clips := extractV0ResourcesAndClips(route, body)
	if len(res) != 2 || len(clips) != 2 {
		t.Fatalf("got %d resources, %d clips; want 2 and 2: %+v", len(res), len(clips), clips)
	}
	if clips[0].ID != "c-1" || clips[0].Title != "Song One" || clips[1].ID != "c-2" || clips[1].Title != "Song Two" {
		t.Fatalf("clips = %+v; want titles preserved without duplication", clips)
	}

	// Single-clip upload/full-song response with top-level id + title.
	singleRes, singleClips := extractV0ResourcesAndClips(route, []byte(`{"id":"c-up","title":"Uploaded Track","status":"complete"}`))
	if len(singleRes) != 1 || len(singleClips) != 1 || singleClips[0].Title != "Uploaded Track" {
		t.Fatalf("single extract = (%+v, %+v); want 1 clip with title Uploaded Track", singleRes, singleClips)
	}
}
