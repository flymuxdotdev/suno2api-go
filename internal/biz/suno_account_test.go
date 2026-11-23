package biz

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

type memSunoAccountRepo struct {
	mu                sync.Mutex
	accounts          map[uuid.UUID]*SunoAccount
	updateTokensCalls int
}

func newMemSunoAccountRepo() *memSunoAccountRepo {
	return &memSunoAccountRepo{accounts: map[uuid.UUID]*SunoAccount{}}
}

func cloneSunoAccount(a *SunoAccount) *SunoAccount {
	if a == nil {
		return nil
	}
	cp := *a
	if a.MCP != nil {
		m := *a.MCP
		m.Scopes = append([]string(nil), a.MCP.Scopes...)
		cp.MCP = &m
	}
	if a.TokenExpiresAt != nil {
		t := *a.TokenExpiresAt
		cp.TokenExpiresAt = &t
	}
	if a.CooldownUntil != nil {
		t := *a.CooldownUntil
		cp.CooldownUntil = &t
	}
	return &cp
}

func (r *memSunoAccountRepo) List(_ context.Context) ([]*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*SunoAccount, 0, len(r.accounts))
	for _, a := range r.accounts {
		out = append(out, cloneSunoAccount(a))
	}
	return out, nil
}

func (r *memSunoAccountRepo) Get(_ context.Context, id uuid.UUID) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrSunoAccountNotFound
	}
	return cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) Create(_ context.Context, a *SunoAccount) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := cloneSunoAccount(a)
	if cp.ID == uuid.Nil {
		cp.ID = uuid.Must(uuid.NewV7())
	}
	cp.CreatedAt = time.Now()
	cp.UpdatedAt = cp.CreatedAt
	r.accounts[cp.ID] = cp
	return cloneSunoAccount(cp), nil
}

func (r *memSunoAccountRepo) Update(_ context.Context, id uuid.UUID, in SunoAccountUpdateInput) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrSunoAccountNotFound
	}
	a.Name = in.Name
	a.Note = in.Note
	a.Priority = in.Priority
	a.Weight = in.Weight
	a.GroupID = in.GroupID
	a.ProxyID = in.ProxyID
	return cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) UpdateTokens(_ context.Context, id uuid.UUID, upd SunoAccountTokenUpdate) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updateTokensCalls++
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrSunoAccountNotFound
	}
	a.CredentialsEncrypted = upd.CredentialsEncrypted
	if upd.MCPClientID != nil {
		if a.MCP == nil {
			a.MCP = &SunoMCPGrant{}
		}
		a.MCP.ClientID = *upd.MCPClientID
	}
	if upd.MCPScopes != nil {
		if a.MCP == nil {
			a.MCP = &SunoMCPGrant{}
		}
		a.MCP.Scopes = append([]string(nil), upd.MCPScopes...)
	}
	if upd.TokenExpiresAt != nil {
		t := *upd.TokenExpiresAt
		a.TokenExpiresAt = &t
	}
	if upd.Tier != nil {
		a.Tier = *upd.Tier
	}
	if upd.Status != nil {
		a.Status = *upd.Status
	}
	if upd.StatusMessage != nil {
		a.StatusMessage = *upd.StatusMessage
	}
	if upd.RefreshFailureCount != nil {
		a.RefreshFailureCount = *upd.RefreshFailureCount
	}
	return cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) UpdateTier(_ context.Context, id uuid.UUID, tier string) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrSunoAccountNotFound
	}
	a.Tier = tier
	return cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) SetStatus(_ context.Context, id uuid.UUID, status, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	a.Status = status
	a.StatusMessage = message
	return nil
}

func (r *memSunoAccountRepo) SetCooldown(_ context.Context, id uuid.UUID, until time.Time, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	u := until
	a.CooldownUntil = &u
	a.CooldownReason = reason
	return nil
}

func (r *memSunoAccountRepo) ClearCooldown(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	a.CooldownUntil = nil
	a.CooldownReason = ""
	return nil
}

func (r *memSunoAccountRepo) RecordCallResult(_ context.Context, id uuid.UUID, success bool, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	t := at
	a.LastUsedAt = &t
	if success {
		a.SuccessCount++
	} else {
		a.FailureCount++
	}
	return nil
}

func (r *memSunoAccountRepo) ResetSuccess(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	a.SuccessCount = 0
	return nil
}

func (r *memSunoAccountRepo) ResetFailures(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	a.FailureCount = 0
	a.RefreshFailureCount = 0
	return nil
}

func (r *memSunoAccountRepo) RecordRefreshFailure(_ context.Context, id uuid.UUID, markError bool, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	a.RefreshFailureCount++
	if markError {
		a.Status = SunoAccountStatusError
	}
	a.StatusMessage = message
	return nil
}

func (r *memSunoAccountRepo) Reorder(_ context.Context, ids []uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, id := range ids {
		if a, ok := r.accounts[id]; ok {
			a.Position = i
		}
	}
	return nil
}

func (r *memSunoAccountRepo) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.accounts[id]; !ok {
		return ErrSunoAccountNotFound
	}
	delete(r.accounts, id)
	return nil
}

type memOAuthJWT struct {
	jwt string
	exp time.Time
}

type memSunoStateRepo struct {
	mu      sync.Mutex
	flows   map[string]*PendingMCPFlow
	locks   map[uuid.UUID]bool
	billing map[uuid.UUID]*SunoAccountCachedBilling
	jwts    map[uuid.UUID]memOAuthJWT
}

func newMemSunoStateRepo() *memSunoStateRepo {
	return &memSunoStateRepo{
		flows:   map[string]*PendingMCPFlow{},
		locks:   map[uuid.UUID]bool{},
		billing: map[uuid.UUID]*SunoAccountCachedBilling{},
		jwts:    map[uuid.UUID]memOAuthJWT{},
	}
}

func (s *memSunoStateRepo) SaveMCPFlow(_ context.Context, flowID string, flow *PendingMCPFlow, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *flow
	s.flows[flowID] = &cp
	return nil
}

func (s *memSunoStateRepo) TakeMCPFlow(_ context.Context, flowID string) (*PendingMCPFlow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.flows[flowID]
	if !ok {
		return nil, nil
	}
	delete(s.flows, flowID)
	return f, nil
}

func (s *memSunoStateRepo) AcquireRefreshLock(_ context.Context, id uuid.UUID, _ time.Duration) (func(context.Context), bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks[id] {
		return nil, false, nil
	}
	s.locks[id] = true
	return func(context.Context) {
		s.mu.Lock()
		delete(s.locks, id)
		s.mu.Unlock()
	}, true, nil
}

func (s *memSunoStateRepo) GetBillingCache(_ context.Context, id uuid.UUID) (*SunoAccountCachedBilling, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.billing[id], nil
}

func (s *memSunoStateRepo) SetBillingCache(_ context.Context, id uuid.UUID, b *SunoAccountCachedBilling, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.billing[id] = b
	return nil
}

func (s *memSunoStateRepo) DeleteBillingCache(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.billing, id)
	return nil
}

func (s *memSunoStateRepo) GetOAuthJWT(_ context.Context, id uuid.UUID) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.jwts[id]
	if !ok {
		return "", time.Time{}, nil
	}
	return v.jwt, v.exp, nil
}

func (s *memSunoStateRepo) SetOAuthJWT(_ context.Context, id uuid.UUID, jwt string, expiresAt time.Time, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jwts[id] = memOAuthJWT{jwt: jwt, exp: expiresAt}
	return nil
}

func (s *memSunoStateRepo) DeleteOAuthJWT(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.jwts, id)
	return nil
}

type fakeSunoOAuthClient struct {
	refreshFn func(ctx context.Context, proxyURL *url.URL, refreshToken, sessionID, clerkVersion string) (*SunoOAuthTokenSet, error)
	billingFn func(ctx context.Context, proxyURL *url.URL, accessToken string) (*SunoOAuthBilling, error)
}

func (f *fakeSunoOAuthClient) RefreshSession(ctx context.Context, proxyURL *url.URL, refreshToken, sessionID, clerkVersion string) (*SunoOAuthTokenSet, error) {
	if f.refreshFn != nil {
		return f.refreshFn(ctx, proxyURL, refreshToken, sessionID, clerkVersion)
	}
	if sessionID == "" {
		sessionID = "sess_discovered_1"
	}
	return &SunoOAuthTokenSet{
		AccessToken:  "clerk_jwt_1",
		SessionID:    sessionID,
		ExpiresAt:    time.Now().Add(5 * time.Minute).UTC(),
		Email:        "artist@example.com",
		ClerkVersion: "5.117.0",
	}, nil
}

func (f *fakeSunoOAuthClient) GetBilling(ctx context.Context, proxyURL *url.URL, accessToken string) (*SunoOAuthBilling, error) {
	if f.billingFn != nil {
		return f.billingFn(ctx, proxyURL, accessToken)
	}
	return &SunoOAuthBilling{
		Tier: "premier",
		Billing: SunoAccountBilling{
			Credits:      10000,
			MonthlyLimit: 10000,
			FetchedAt:    time.Now().UTC(),
		},
		Models: []SunoAccountModel{
			{Name: "v6", MV: "chirp-crow", Label: "v6", IsDefault: true},
		},
	}, nil
}

type fakeSunoMCPClient struct {
	registerFn func(ctx context.Context, proxyURL *url.URL, name, redirect string) (string, error)
	exchangeFn func(ctx context.Context, proxyURL *url.URL, clientID, code, redirect, verifier string) (*SunoMCPTokenSet, error)
	refreshFn  func(ctx context.Context, proxyURL *url.URL, clientID, refreshToken string) (*SunoMCPTokenSet, error)
	meFn       func(ctx context.Context, proxyURL *url.URL, accessToken string) (*SunoProfile, error)
	usageFn    func(ctx context.Context, proxyURL *url.URL, accessToken string) (*SunoUsage, error)
}

func (f *fakeSunoMCPClient) RegisterClient(ctx context.Context, proxyURL *url.URL, name, redirect string) (string, error) {
	if f.registerFn != nil {
		return f.registerFn(ctx, proxyURL, name, redirect)
	}
	return "client_test_123", nil
}

func (f *fakeSunoMCPClient) ExchangeCode(ctx context.Context, proxyURL *url.URL, clientID, code, redirect, verifier string) (*SunoMCPTokenSet, error) {
	if f.exchangeFn != nil {
		return f.exchangeFn(ctx, proxyURL, clientID, code, redirect, verifier)
	}
	return &SunoMCPTokenSet{
		AccessToken:  "acc_initial",
		RefreshToken: "ref_initial",
		ExpiresIn:    900,
		Scope:        SunoMCPDefaultScope,
	}, nil
}

func (f *fakeSunoMCPClient) RefreshToken(ctx context.Context, proxyURL *url.URL, clientID, refreshToken string) (*SunoMCPTokenSet, error) {
	if f.refreshFn != nil {
		return f.refreshFn(ctx, proxyURL, clientID, refreshToken)
	}
	return &SunoMCPTokenSet{
		AccessToken:  "acc_rotated",
		RefreshToken: "ref_rotated",
		ExpiresIn:    900,
		Scope:        SunoMCPDefaultScope,
	}, nil
}

func (f *fakeSunoMCPClient) GetMe(ctx context.Context, proxyURL *url.URL, accessToken string) (*SunoProfile, error) {
	if f.meFn != nil {
		return f.meFn(ctx, proxyURL, accessToken)
	}
	return &SunoProfile{Handle: "studio-handle"}, nil
}

func (f *fakeSunoMCPClient) GetUsage(ctx context.Context, proxyURL *url.URL, accessToken string) (*SunoUsage, error) {
	if f.usageFn != nil {
		return f.usageFn(ctx, proxyURL, accessToken)
	}
	return &SunoUsage{
		Tier:          "Premier",
		AllowedModels: []string{"v6-mini", "v6", "v6-wild"},
		Billing: SunoAccountBilling{
			Credits:            10000,
			DownloadsRemaining: 67,
			BillingPeriod:      "month",
			FetchedAt:          time.Now().UTC(),
		},
	}, nil
}

func superCtx() context.Context {
	return WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.Must(uuid.NewV7()), Status: UserActive},
		Access: &Access{IsSuper: true},
	})
}

func newTestSunoAccountUsecase(t *testing.T, mcp *fakeSunoMCPClient) (*SunoAccountUsecase, *memSunoAccountRepo, *memSunoStateRepo) {
	return newTestSunoAccountUsecaseWithOAuth(t, &fakeSunoOAuthClient{}, mcp)
}

func newTestSunoAccountUsecaseWithOAuth(t *testing.T, oauth *fakeSunoOAuthClient, mcp *fakeSunoMCPClient) (*SunoAccountUsecase, *memSunoAccountRepo, *memSunoStateRepo) {
	t.Helper()
	box, err := secure.NewBox(strings.Repeat("k", 32), sunoCredBoxPurpose)
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSunoAccountRepo()
	state := newMemSunoStateRepo()
	return NewSunoAccountUsecaseWithBox(repo, state, oauth, mcp, nil, box), repo, state
}

func TestSunoAccountOAuthImportAndRejectMCP(t *testing.T) {
	uc, repo, state := newTestSunoAccountUsecaseWithOAuth(t, &fakeSunoOAuthClient{}, &fakeSunoMCPClient{})
	ctx := superCtx()

	// New MCP enrollment is rejected per AGENTS.md.
	if _, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{
			AuthType:        SunoAuthTypeMCP,
			MCPClientID:     "cid_1",
			MCPRefreshToken: "ref_1",
		},
	}); err != ErrSunoUnsupportedAuthType {
		t.Fatalf("expected ErrSunoUnsupportedAuthType for new MCP import, got %v", err)
	}

	// OAuth import with only __client cookie (session_id auto-discovered).
	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{
			AuthType:          SunoAuthTypeOAuth,
			OAuthRefreshToken: "clerk_client_cookie_secret",
		},
		Weight: 2,
	})
	if err != nil {
		t.Fatalf("ImportAccount oauth: %v", err)
	}
	if acc.AuthType != SunoAuthTypeOAuth || acc.Name != "artist@example.com" || acc.Tier != SunoTierPremier || acc.Weight != 2 {
		t.Fatalf("unexpected oauth account: %+v", acc)
	}
	if acc.Billing == nil || acc.Billing.Credits != 10000 || len(acc.Models) != 1 {
		t.Fatalf("expected billing and models cached, got billing=%+v models=%+v", acc.Billing, acc.Models)
	}

	// Stored credentials must be sealed and must NOT contain the short-lived JWT.
	stored, _ := repo.Get(ctx, acc.ID)
	if strings.Contains(stored.CredentialsEncrypted, "clerk_client_cookie_secret") || strings.Contains(stored.CredentialsEncrypted, "clerk_jwt_1") {
		t.Fatalf("credentials stored in plaintext!")
	}
	unsealed, err := uc.unsealCredentials(stored.CredentialsEncrypted)
	if err != nil {
		t.Fatalf("unseal: %v", err)
	}
	if unsealed.RefreshToken != "clerk_client_cookie_secret" || unsealed.SessionID != "sess_discovered_1" || unsealed.AccessToken != "" {
		t.Fatalf("unexpected sealed oauth credentials: %+v", unsealed)
	}

	// Short-lived JWT must be cached in Redis.
	cachedJWT, _, _ := state.GetOAuthJWT(ctx, acc.ID)
	if cachedJWT != "clerk_jwt_1" {
		t.Fatalf("expected clerk_jwt_1 in Redis cache, got %q", cachedJWT)
	}
}

func TestSunoAccountOAuthRedisOnlyJWTRefresh(t *testing.T) {
	var refreshCalls atomic.Int32
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ *url.URL, refreshToken, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			n := refreshCalls.Add(1)
			time.Sleep(60 * time.Millisecond)
			return &SunoOAuthTokenSet{
				AccessToken:  "fresh_jwt_" + string(rune('0'+n)),
				SessionID:    sessionID,
				ExpiresAt:    time.Now().Add(2 * time.Minute).UTC(),
				ClerkVersion: "5.117.0",
			}, nil
		},
	}
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, oauth, &fakeSunoMCPClient{})
	ctx := superCtx()

	sealed, _ := uc.sealCredentials(SunoAccountCredentials{
		RefreshToken: "clerk_secret",
		SessionID:    "sess_existing",
		ClerkVersion: "5.117.0",
	})
	acc, err := repo.Create(ctx, &SunoAccount{
		Name:                 "oauth-redis-only",
		AuthType:             SunoAuthTypeOAuth,
		Status:               SunoAccountStatusActive,
		Tier:                 SunoTierPro,
		CredentialsEncrypted: sealed,
		Weight:               1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Two concurrent callers trigger a single Redis-locked refresh and ZERO Postgres writes.
	var wg sync.WaitGroup
	tokens := make(chan string, 2)
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, _, err := uc.AccessToken(ctx, acc.ID)
			errs <- err
			tokens <- tok
		}()
	}
	wg.Wait()
	close(errs)
	close(tokens)
	for err := range errs {
		if err != nil {
			t.Fatalf("AccessToken: %v", err)
		}
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("expected 1 Clerk refresh under distributed lock, got %d", got)
	}
	if repo.updateTokensCalls != 0 {
		t.Fatalf("expected 0 Postgres UpdateTokens calls on routine OAuth JWT refresh, got %d", repo.updateTokensCalls)
	}

	// Reimport updates Postgres credentials and replaces Redis JWT.
	reimported, err := uc.ReimportToken(ctx, acc.ID, SunoCredentialsInput{
		AuthType:          SunoAuthTypeOAuth,
		OAuthRefreshToken: "clerk_secret_v2",
		OAuthSessionID:    "sess_v2",
	})
	if err != nil {
		t.Fatalf("ReimportToken: %v", err)
	}
	if reimported.Tier != SunoTierPremier || repo.updateTokensCalls != 1 {
		t.Fatalf("expected tier=premier and 1 DB write on reimport, got tier=%s writes=%d", reimported.Tier, repo.updateTokensCalls)
	}
}

func TestSunoAccountConcurrentRefreshSingleFlight(t *testing.T) {
	var refreshCalls atomic.Int32
	mcp := &fakeSunoMCPClient{
		refreshFn: func(_ context.Context, _ *url.URL, clientID, refreshToken string) (*SunoMCPTokenSet, error) {
			refreshCalls.Add(1)
			time.Sleep(80 * time.Millisecond)
			return &SunoMCPTokenSet{
				AccessToken:  "acc_new",
				RefreshToken: "ref_new",
				ExpiresIn:    900,
			}, nil
		},
	}
	uc, repo, _ := newTestSunoAccountUsecase(t, mcp)
	ctx := superCtx()

	sealed, _ := uc.sealCredentials(SunoAccountCredentials{
		RefreshToken: "ref_old",
		AccessToken:  "acc_old",
	})
	expired := time.Now().Add(-time.Minute)
	acc, err := repo.Create(ctx, &SunoAccount{
		Name:                 "concurrent-test",
		AuthType:             SunoAuthTypeMCP,
		MCP:                  &SunoMCPGrant{ClientID: "cid_1"},
		Status:               SunoAccountStatusActive,
		Tier:                 SunoTierPro,
		CredentialsEncrypted: sealed,
		Weight:               1,
		TokenExpiresAt:       &expired,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Two concurrent callers (simulating two replicas) request a non-forced refresh.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := uc.RefreshAccountToken(ctx, acc.ID, false)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("RefreshAccountToken failed: %v", err)
		}
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 upstream refresh call under lock, got %d", got)
	}
}

func TestSunoAccountRevokedRefreshMarksError(t *testing.T) {
	mcp := &fakeSunoMCPClient{
		refreshFn: func(_ context.Context, _ *url.URL, _, _ string) (*SunoMCPTokenSet, error) {
			return nil, &SunoUpstreamError{StatusCode: 400, Code: "invalid_grant", Message: "token revoked", Revoked: true}
		},
	}
	uc, repo, _ := newTestSunoAccountUsecase(t, mcp)
	ctx := superCtx()

	sealed, _ := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "ref_bad"})
	acc, _ := repo.Create(ctx, &SunoAccount{
		Name:                 "revoked-acc",
		AuthType:             SunoAuthTypeMCP,
		MCP:                  &SunoMCPGrant{ClientID: "cid_bad"},
		Status:               SunoAccountStatusActive,
		Tier:                 SunoTierFree,
		CredentialsEncrypted: sealed,
		Weight:               1,
	})

	if _, err := uc.RefreshAccountToken(ctx, acc.ID, true); err != ErrSunoTokenRefreshFailed {
		t.Fatalf("expected ErrSunoTokenRefreshFailed, got %v", err)
	}
	after, _ := repo.Get(ctx, acc.ID)
	if after.Status != SunoAccountStatusError || after.RefreshFailureCount != 1 {
		t.Fatalf("expected error status and refresh_failure_count=1, got status=%s count=%d", after.Status, after.RefreshFailureCount)
	}
}

func TestSunoAccountPermissionsAndBulkAction(t *testing.T) {
	uc, repo, _ := newTestSunoAccountUsecase(t, &fakeSunoMCPClient{})

	// Read-only caller cannot start auth or delete.
	roCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.Must(uuid.NewV7()), Status: UserActive},
		Access: &Access{Permissions: []string{PermAccountRead}},
	})
	if _, err := uc.ImportAccount(roCtx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "r"},
	}); err == nil {
		t.Fatal("expected ImportAccount to fail without account:create")
	}

	ctx := superCtx()
	sealed, _ := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "r"})
	a1, _ := repo.Create(ctx, &SunoAccount{
		Name: "a1", AuthType: SunoAuthTypeMCP, Status: SunoAccountStatusActive, Tier: SunoTierFree, CredentialsEncrypted: sealed, Weight: 1,
	})
	missingID := uuid.Must(uuid.NewV7())

	res, err := uc.RunAction(ctx, "disable", []uuid.UUID{a1.ID, missingID})
	if err != nil {
		t.Fatalf("RunAction: %v", err)
	}
	if res.Succeeded != 1 || res.Failed != 1 {
		t.Fatalf("expected 1 succeeded and 1 failed, got %+v", res)
	}
	after, _ := repo.Get(ctx, a1.ID)
	if after.Status != SunoAccountStatusDisabled {
		t.Fatalf("expected disabled, got %s", after.Status)
	}
}

func TestSunoAccountSyncActiveAccounts(t *testing.T) {
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ *url.URL, refreshToken, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			if refreshToken == "revoked_secret" {
				return nil, &SunoUpstreamError{StatusCode: 401, Revoked: true, Message: "session expired"}
			}
			return &SunoOAuthTokenSet{
				AccessToken:  "jwt_" + refreshToken,
				SessionID:    sessionID,
				ExpiresAt:    time.Now().Add(2 * time.Minute).UTC(),
				ClerkVersion: "5.117.0",
			}, nil
		},
		billingFn: func(_ context.Context, _ *url.URL, accessToken string) (*SunoOAuthBilling, error) {
			if accessToken == "jwt_empty_secret" {
				return &SunoOAuthBilling{
					Tier:    SunoTierPro,
					Billing: SunoAccountBilling{Credits: 0},
				}, nil
			}
			return &SunoOAuthBilling{
				Tier:    SunoTierPro,
				Billing: SunoAccountBilling{Credits: 500},
			}, nil
		},
	}
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, oauth, &fakeSunoMCPClient{})
	ctx := context.Background()

	mkAcc := func(name, secret string) *SunoAccount {
		sealed, _ := uc.sealCredentials(SunoAccountCredentials{RefreshToken: secret, SessionID: "sess_" + name})
		acc, _ := repo.Create(ctx, &SunoAccount{
			Name:                 name,
			AuthType:             SunoAuthTypeOAuth,
			Status:               SunoAccountStatusActive,
			Tier:                 SunoTierPro,
			CredentialsEncrypted: sealed,
			Weight:               1,
		})
		return acc
	}
	okAcc := mkAcc("healthy", "ok_secret")
	emptyAcc := mkAcc("empty", "empty_secret")
	revokedAcc := mkAcc("revoked", "revoked_secret")

	synced, cooled, failed, err := uc.SyncActiveAccounts(ctx)
	if err != nil {
		t.Fatalf("SyncActiveAccounts: %v", err)
	}
	if synced != 2 || cooled != 1 || failed != 1 {
		t.Fatalf("got synced=%d cooled=%d failed=%d, want 2/1/1", synced, cooled, failed)
	}
	if got, _ := repo.Get(ctx, okAcc.ID); got.CooldownUntil != nil || got.Status != SunoAccountStatusActive {
		t.Fatalf("healthy account should stay active without cooldown: %+v", got)
	}
	if got, _ := repo.Get(ctx, emptyAcc.ID); got.CooldownUntil == nil {
		t.Fatalf("zero-credit account should be cooled down")
	}
	if got, _ := repo.Get(ctx, revokedAcc.ID); got.Status != SunoAccountStatusError {
		t.Fatalf("revoked account should be marked error, got %s", got.Status)
	}
}
