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
	mu       sync.Mutex
	accounts map[uuid.UUID]*SunoAccount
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

type memSunoStateRepo struct {
	mu      sync.Mutex
	flows   map[string]*PendingMCPFlow
	locks   map[uuid.UUID]bool
	billing map[uuid.UUID]*SunoAccountCachedBilling
}

func newMemSunoStateRepo() *memSunoStateRepo {
	return &memSunoStateRepo{
		flows:   map[string]*PendingMCPFlow{},
		locks:   map[uuid.UUID]bool{},
		billing: map[uuid.UUID]*SunoAccountCachedBilling{},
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
	t.Helper()
	box, err := secure.NewBox(strings.Repeat("k", 32), sunoCredBoxPurpose)
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSunoAccountRepo()
	state := newMemSunoStateRepo()
	return NewSunoAccountUsecaseWithBox(repo, state, mcp, nil, box), repo, state
}

func TestSunoAccountStartAndImportFlow(t *testing.T) {
	uc, repo, _ := newTestSunoAccountUsecase(t, &fakeSunoMCPClient{})
	ctx := superCtx()

	flow, err := uc.StartMcpAuth(ctx)
	if err != nil {
		t.Fatalf("StartMcpAuth: %v", err)
	}
	if flow.FlowID == "" || flow.State == "" || !strings.Contains(flow.AuthURL, "client_id=client_test_123") {
		t.Fatalf("unexpected flow: %+v", flow)
	}

	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{
			AuthType:  SunoAuthTypeMCP,
			MCPFlowID: flow.FlowID,
			MCPCode:   "auth_code_xyz",
		},
		Weight: 2,
	})
	if err != nil {
		t.Fatalf("ImportAccount: %v", err)
	}
	if acc.Name != "studio-handle" || acc.Tier != SunoTierPremier || acc.Weight != 2 {
		t.Fatalf("unexpected account: %+v", acc)
	}
	if acc.Billing == nil || acc.Billing.Credits != 10000 || len(acc.Models) != 3 {
		t.Fatalf("expected billing and models cached, got billing=%+v models=%+v", acc.Billing, acc.Models)
	}
	// Stored credentials must be sealed (not plaintext).
	stored, _ := repo.Get(ctx, acc.ID)
	if strings.Contains(stored.CredentialsEncrypted, "ref_initial") || strings.Contains(stored.CredentialsEncrypted, "acc_initial") {
		t.Fatalf("credentials stored in plaintext!")
	}

	// Replaying the same flow ID must fail with ErrSunoMCPFlowExpired.
	if _, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{
			AuthType:  SunoAuthTypeMCP,
			MCPFlowID: flow.FlowID,
			MCPCode:   "auth_code_xyz",
		},
	}); err != ErrSunoMCPFlowExpired {
		t.Fatalf("expected ErrSunoMCPFlowExpired on replay, got %v", err)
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
	if _, err := uc.StartMcpAuth(roCtx); err == nil {
		t.Fatal("expected StartMcpAuth to fail without account:create")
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
