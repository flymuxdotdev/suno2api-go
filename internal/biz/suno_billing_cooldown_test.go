package biz

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestOutOfCreditsCooldownUntil(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	fallback := 15 * time.Minute
	future := now.Add(14 * 24 * time.Hour)
	past := now.Add(-time.Hour)

	cases := []struct {
		name       string
		billing    *SunoAccountBilling
		wantUntil  time.Time
		wantReason string
	}{
		{
			name:       "nil billing falls back",
			billing:    nil,
			wantUntil:  now.Add(fallback),
			wantReason: cooldownOutOfCredits,
		},
		{
			name: "monthly 0 credits with future next_billing_at cools to cycle end",
			billing: &SunoAccountBilling{
				Credits:       0,
				BillingPeriod: "month",
				NextBillingAt: &future,
			},
			wantUntil:  future,
			wantReason: cooldownOutOfCredits,
		},
		{
			name: "monthly 0 credits with past next_billing_at falls back",
			billing: &SunoAccountBilling{
				Credits:       0,
				BillingPeriod: "month",
				NextBillingAt: &past,
			},
			wantUntil:  now.Add(fallback),
			wantReason: cooldownOutOfCredits,
		},
		{
			name: "yearly 0 credits falls back instead of cooling a year",
			billing: &SunoAccountBilling{
				Credits:       0,
				BillingPeriod: "year",
				NextBillingAt: &future,
			},
			wantUntil:  now.Add(fallback),
			wantReason: cooldownOutOfCredits,
		},
		{
			name: "free plan 0 credits without next_billing_at falls back",
			billing: &SunoAccountBilling{
				Credits: 0,
				Replenish: &SunoAccountBillingReplenish{
					Credits:      50,
					IntervalSecs: 86400,
				},
			},
			wantUntil:  now.Add(fallback),
			wantReason: cooldownOutOfCredits,
		},
		{
			name: "past_due uses past_due reason with fallback",
			billing: &SunoAccountBilling{
				Credits:       100,
				IsPastDue:     true,
				BillingPeriod: "month",
				NextBillingAt: &future,
			},
			wantUntil:  now.Add(fallback),
			wantReason: cooldownPastDue,
		},
		{
			name: "positive credits on 402 falls back",
			billing: &SunoAccountBilling{
				Credits:       5,
				BillingPeriod: "month",
				NextBillingAt: &future,
			},
			wantUntil:  now.Add(fallback),
			wantReason: cooldownOutOfCredits,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			until, reason := outOfCreditsCooldownUntil(now, tc.billing, fallback)
			if !until.Equal(tc.wantUntil) || reason != tc.wantReason {
				t.Fatalf("got (%v, %q); want (%v, %q)", until, reason, tc.wantUntil, tc.wantReason)
			}
		})
	}
}

func TestRefreshBillingSyncsCooldownAndPreservesUnrelatedReasons(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	nextCycle := now.Add(12 * 24 * time.Hour)

	var currentBilling SunoOAuthBilling
	oauth := &fakeSunoOAuthClient{
		billingFn: func(context.Context, *url.URL, string, uuid.UUID) (*SunoOAuthBilling, error) {
			cp := currentBilling
			return &cp, nil
		},
	}
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	uc.now = func() time.Time { return now }
	ctx := superCtx()

	// 1. Importing a 0-credit monthly account immediately cools it to next_billing_at.
	currentBilling = SunoOAuthBilling{
		Tier: SunoTierPro,
		Billing: SunoAccountBilling{
			Credits:       0,
			BillingPeriod: "month",
			NextBillingAt: &nextCycle,
			FetchedAt:     now,
		},
	}
	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "rt-1"},
	})
	if err != nil {
		t.Fatalf("ImportAccount: %v", err)
	}
	if acc.CooldownUntil == nil || !acc.CooldownUntil.Equal(nextCycle) || acc.CooldownReason != cooldownOutOfCredits {
		t.Fatalf("imported cooldown = (%v, %q); want (%v, %q)", acc.CooldownUntil, acc.CooldownReason, nextCycle, cooldownOutOfCredits)
	}

	// 2. RefreshBilling when credits return clears out_of_credits cooldown.
	currentBilling = SunoOAuthBilling{
		Tier: SunoTierPro,
		Billing: SunoAccountBilling{
			Credits:       2500,
			BillingPeriod: "month",
			NextBillingAt: &nextCycle,
			FetchedAt:     now.Add(time.Minute),
		},
	}
	refreshed, err := uc.RefreshBilling(ctx, acc.ID)
	if err != nil {
		t.Fatalf("RefreshBilling (recovered): %v", err)
	}
	if refreshed.CooldownUntil != nil || refreshed.CooldownReason != "" {
		t.Fatalf("after credits returned cooldown = (%v, %q); want cleared", refreshed.CooldownUntil, refreshed.CooldownReason)
	}

	// 3. RefreshBilling with credits > 0 must NOT clear an unrelated rate_limited cooldown.
	rlUntil := now.Add(5 * time.Minute)
	if err := repo.SetCooldown(ctx, acc.ID, rlUntil, cooldownRateLimited); err != nil {
		t.Fatal(err)
	}
	if _, err := uc.RefreshBilling(ctx, acc.ID); err != nil {
		t.Fatalf("RefreshBilling (rate_limited): %v", err)
	}
	stored, err := repo.Get(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.CooldownUntil == nil || !stored.CooldownUntil.Equal(rlUntil) || stored.CooldownReason != cooldownRateLimited {
		t.Fatalf("rate_limited cooldown altered to (%v, %q); want preserved", stored.CooldownUntil, stored.CooldownReason)
	}
}

type fakeBillingRefresherProvider struct {
	*fakeTokenProvider
	refreshFn func(ctx context.Context, id uuid.UUID) (*SunoAccount, error)
	calls     int
}

func (p *fakeBillingRefresherProvider) RefreshAccountBilling(ctx context.Context, id uuid.UUID) (*SunoAccount, error) {
	p.calls++
	return p.refreshFn(ctx, id)
}

func TestGateway402CalibratesBillingOnDemand(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	nextCycle := now.Add(10 * 24 * time.Hour)

	t.Run("monthly 0 credits cools to next_billing_at and fails over", func(t *testing.T) {
		f := newGatewayFixture()
		f.uc.now = func() time.Time { return now }
		rawKey, _ := f.addKey(t, "k1")
		acc1 := f.addAccount(t, "acc1", 1, "tok1")
		acc2 := f.addAccount(t, "acc2", 2, "tok2")

		refresher := &fakeBillingRefresherProvider{
			fakeTokenProvider: f.tokens,
			refreshFn: func(ctx context.Context, id uuid.UUID) (*SunoAccount, error) {
				b := &SunoAccountBilling{
					Credits:       0,
					BillingPeriod: "month",
					NextBillingAt: &nextCycle,
					FetchedAt:     now,
				}
				_ = f.stateRepo.SetBillingCache(ctx, id, &SunoAccountCachedBilling{Billing: b}, 0)
				_ = f.accRepo.SetCooldown(ctx, id, nextCycle, cooldownOutOfCredits)
				got, _ := f.accRepo.Get(ctx, id)
				got.Billing = b
				return got, nil
			},
		}
		f.uc.tokens = refresher

		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			if req.Account.ID == acc1.ID {
				return &SunoUpstreamResponse{
					StatusCode: http.StatusPaymentRequired,
					Body:       []byte(`{"error":"insufficient credits","code":"out_of_credits"}`),
				}, nil
			}
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
		}

		resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; want 200 after failover to acc2", resp.StatusCode)
		}
		if refresher.calls != 1 {
			t.Fatalf("billing refresh calls = %d; want 1", refresher.calls)
		}
		got1 := accountOf(t, f, acc1.ID)
		if got1.CooldownUntil == nil || !got1.CooldownUntil.Equal(nextCycle) || got1.CooldownReason != cooldownOutOfCredits {
			t.Fatalf("acc1 cooldown = (%v, %q); want (%v, %q)", got1.CooldownUntil, got1.CooldownReason, nextCycle, cooldownOutOfCredits)
		}
		if got2 := accountOf(t, f, acc2.ID); got2.CooldownUntil != nil {
			t.Fatalf("acc2 should not be cooled, got %v", got2.CooldownUntil)
		}
	})

	t.Run("positive credits on 402 falls back to CooldownOutOfCredits", func(t *testing.T) {
		f := newGatewayFixture()
		f.uc.now = func() time.Time { return now }
		rawKey, _ := f.addKey(t, "k1")
		acc1 := f.addAccount(t, "acc1", 1, "tok1")
		refresher := &fakeBillingRefresherProvider{
			fakeTokenProvider: f.tokens,
			refreshFn: func(_ context.Context, id uuid.UUID) (*SunoAccount, error) {
				return &SunoAccount{
					ID: id,
					Billing: &SunoAccountBilling{
						Credits:       5,
						BillingPeriod: "month",
						NextBillingAt: &nextCycle,
						FetchedAt:     now,
					},
				}, nil
			},
		}
		f.uc.tokens = refresher
		f.driver.fn = refuse(http.StatusPaymentRequired, `{"error":"insufficient credits"}`)

		f.uc.Handle(context.Background(), syncAudio(rawKey))
		got := accountOf(t, f, acc1.ID)
		want := now.Add(DefaultSunoTuning().CooldownOutOfCredits)
		if got.CooldownUntil == nil || !got.CooldownUntil.Equal(want) || got.CooldownReason != cooldownOutOfCredits {
			t.Fatalf("acc1 cooldown = (%v, %q); want (%v, %q)", got.CooldownUntil, got.CooldownReason, want, cooldownOutOfCredits)
		}
	})

	t.Run("calibration error falls back to CooldownOutOfCredits", func(t *testing.T) {
		f := newGatewayFixture()
		f.uc.now = func() time.Time { return now }
		rawKey, _ := f.addKey(t, "k1")
		acc1 := f.addAccount(t, "acc1", 1, "tok1")
		f.uc.tokens = &fakeBillingRefresherProvider{
			fakeTokenProvider: f.tokens,
			refreshFn: func(context.Context, uuid.UUID) (*SunoAccount, error) {
				return nil, ErrSunoUpstreamFailed
			},
		}
		f.driver.fn = refuse(http.StatusPaymentRequired, `{"error":"insufficient credits"}`)

		f.uc.Handle(context.Background(), syncAudio(rawKey))
		got := accountOf(t, f, acc1.ID)
		want := now.Add(DefaultSunoTuning().CooldownOutOfCredits)
		if got.CooldownUntil == nil || !got.CooldownUntil.Equal(want) || got.CooldownReason != cooldownOutOfCredits {
			t.Fatalf("acc1 cooldown = (%v, %q); want (%v, %q)", got.CooldownUntil, got.CooldownReason, want, cooldownOutOfCredits)
		}
	})
}

func TestExpiredCreditCooldownOptimisticScheduling(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	expiredAt := now.Add(-5 * time.Minute)
	staleFetchedAt := expiredAt.Add(-time.Hour)

	t.Run("proceeds directly without pre-flight billing probe once cooldown expires", func(t *testing.T) {
		f := newGatewayFixture()
		f.uc.now = func() time.Time { return now }
		rawKey, _ := f.addKey(t, "k1")
		acc := f.addAccount(t, "acc1", 1, "tok1")
		ctx := context.Background()

		_ = f.accRepo.SetCooldown(ctx, acc.ID, expiredAt, cooldownOutOfCredits)
		_ = f.stateRepo.SetBillingCache(ctx, acc.ID, &SunoAccountCachedBilling{
			Billing: &SunoAccountBilling{Credits: 0, FetchedAt: staleFetchedAt},
		}, 0)

		refresher := &fakeBillingRefresherProvider{
			fakeTokenProvider: f.tokens,
			refreshFn: func(context.Context, uuid.UUID) (*SunoAccount, error) {
				t.Error("unexpected pre-flight billing refresh")
				return nil, nil
			},
		}
		f.uc.tokens = refresher
		var driverCalls int
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			driverCalls++
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
		}

		resp := f.uc.Handle(ctx, syncAudio(rawKey))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; want 200 on optimistic retry", resp.StatusCode)
		}
		if refresher.calls != 0 || driverCalls != 1 {
			t.Fatalf("refresh calls = %d, driver calls = %d; want (0, 1)", refresher.calls, driverCalls)
		}
	})

	t.Run("402 on optimistic retry calibrates and fails over to next account", func(t *testing.T) {
		f := newGatewayFixture()
		f.uc.now = func() time.Time { return now }
		rawKey, _ := f.addKey(t, "k1")
		acc1 := f.addAccount(t, "acc1", 1, "tok1")
		acc2 := f.addAccount(t, "acc2", 2, "tok2")
		ctx := context.Background()

		_ = f.accRepo.SetCooldown(ctx, acc1.ID, expiredAt, cooldownOutOfCredits)
		nextCycle := now.Add(30 * 24 * time.Hour)
		refresher := &fakeBillingRefresherProvider{
			fakeTokenProvider: f.tokens,
			refreshFn: func(ctx context.Context, id uuid.UUID) (*SunoAccount, error) {
				b := &SunoAccountBilling{
					Credits:       0,
					BillingPeriod: "month",
					NextBillingAt: &nextCycle,
					FetchedAt:     now,
				}
				_ = f.stateRepo.SetBillingCache(ctx, id, &SunoAccountCachedBilling{Billing: b}, sunoBillingCacheTTL)
				_ = f.accRepo.SetCooldown(ctx, id, nextCycle, cooldownOutOfCredits)
				got, _ := f.accRepo.Get(ctx, id)
				got.Billing = b
				return got, nil
			},
		}
		f.uc.tokens = refresher
		var tried []uuid.UUID
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			tried = append(tried, req.Account.ID)
			if req.Account.ID == acc1.ID {
				return &SunoUpstreamResponse{
					StatusCode: http.StatusPaymentRequired,
					Body:       []byte(`{"error":"insufficient credits","code":"out_of_credits"}`),
				}, nil
			}
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
		}

		resp := f.uc.Handle(ctx, syncAudio(rawKey))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; want 200 after failover to acc2", resp.StatusCode)
		}
		if refresher.calls != 1 {
			t.Fatalf("refresh calls = %d; want 1 (only on 402)", refresher.calls)
		}
		if len(tried) != 2 || tried[0] != acc1.ID || tried[1] != acc2.ID {
			t.Fatalf("driver tried = %v; want [acc1, acc2]", tried)
		}
		got1 := accountOf(t, f, acc1.ID)
		if got1.CooldownUntil == nil || !got1.CooldownUntil.Equal(nextCycle) {
			t.Fatalf("acc1 cooldown = %v; want %v", got1.CooldownUntil, nextCycle)
		}
	})
}

type ttlSpyStateRepo struct {
	*memSunoStateRepo
	mu       sync.Mutex
	lastTTLs map[uuid.UUID]time.Duration
}

func (s *ttlSpyStateRepo) SetBillingCache(ctx context.Context, id uuid.UUID, b *SunoAccountCachedBilling, ttl time.Duration) error {
	s.mu.Lock()
	if s.lastTTLs == nil {
		s.lastTTLs = map[uuid.UUID]time.Duration{}
	}
	s.lastTTLs[id] = ttl
	s.mu.Unlock()
	return s.memSunoStateRepo.SetBillingCache(ctx, id, b, ttl)
}

func TestBatchGetBillingCacheHitMissAndProfilePersistence(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	var billingCalls atomic.Int32
	oauth := &fakeSunoOAuthClient{
		billingFn: func(_ context.Context, _ *url.URL, _ string, _ uuid.UUID) (*SunoOAuthBilling, error) {
			billingCalls.Add(1)
			return &SunoOAuthBilling{
				Tier: SunoTierPro,
				Billing: SunoAccountBilling{
					PlanID:    "plan-pro-uuid",
					Credits:   2500,
					FetchedAt: now,
				},
				Models: []SunoAccountModel{{Name: "v6", MV: StudioModelV6, IsDefault: true}},
			}, nil
		},
	}
	uc, repo, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	spyState := &ttlSpyStateRepo{memSunoStateRepo: state}
	uc.state = spyState
	uc.now = func() time.Time { return now }
	ctx := superCtx()

	accCached, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "rt-cached"},
		Models:      []SunoAccountModel{{Name: "v6", MV: StudioModelV6, IsDefault: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	accMiss, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "rt-miss"},
		Models:      []SunoAccountModel{{Name: "v6", MV: StudioModelV6, IsDefault: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	accDisabled, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "rt-disabled"},
		Models:      []SunoAccountModel{{Name: "v6", MV: StudioModelV6, IsDefault: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetStatus(ctx, accDisabled.ID, SunoAccountStatusDisabled, ""); err != nil {
		t.Fatal(err)
	}

	// Verify 30-minute TTL on import and persisted PlanID + user-managed Models in Postgres.
	if gotTTL := spyState.lastTTLs[accCached.ID]; gotTTL != 30*time.Minute {
		t.Fatalf("billing cache TTL = %v; want 30m", gotTTL)
	}
	stored, err := repo.Get(ctx, accMiss.ID)
	if err != nil || stored.PlanID != "plan-pro-uuid" || len(stored.Models) != 1 || stored.Models[0].MV != StudioModelV6 {
		t.Fatalf("persisted profile = (%q, %+v), err=%v; want plan-pro-uuid + [v6]", stored.PlanID, stored.Models, err)
	}

	// Simulate Redis 30m expiry for accMiss and accDisabled; keep accCached hot.
	_ = spyState.DeleteBillingCache(ctx, accMiss.ID)
	_ = spyState.DeleteBillingCache(ctx, accDisabled.ID)
	billingCalls.Store(0)

	// Read-only principal receives cached snapshots only (0 upstream calls, no writes).
	readerCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.New(), Status: UserActive},
		Access: &Access{Permissions: []string{PermAccountRead}},
	})
	readRes, err := uc.BatchGetBilling(readerCtx, []uuid.UUID{accCached.ID, accMiss.ID, accDisabled.ID}, false)
	if err != nil {
		t.Fatalf("BatchGetBilling(reader, force=false): %v", err)
	}
	if got := billingCalls.Load(); got != 0 {
		t.Fatalf("read-only upstream billing calls = %d; want 0", got)
	}
	if readRes.Items[accCached.ID] == nil || readRes.Items[accCached.ID].Billing == nil || readRes.Items[accCached.ID].Billing.Credits != 2500 {
		t.Fatalf("read-only cached item = %+v; want 2500 credits", readRes.Items[accCached.ID])
	}
	if readRes.Items[accMiss.ID] == nil || readRes.Items[accMiss.ID].Billing != nil {
		t.Fatalf("read-only miss item = %+v; want nil billing (not fetched)", readRes.Items[accMiss.ID])
	}

	// Principal with PermAccountUpdate lazily fetches only uncached active accounts.
	res, err := uc.BatchGetBilling(ctx, []uuid.UUID{accCached.ID, accMiss.ID, accDisabled.ID}, false)
	if err != nil {
		t.Fatalf("BatchGetBilling(force=false): %v", err)
	}
	// Only accMiss should have hit Suno; accCached hit Redis, accDisabled was skipped.
	if got := billingCalls.Load(); got != 1 {
		t.Fatalf("upstream billing calls = %d; want 1 (only accMiss)", got)
	}
	if res.Items[accCached.ID] == nil || res.Items[accCached.ID].Billing == nil || res.Items[accCached.ID].Billing.Credits != 2500 {
		t.Fatalf("cached item = %+v; want 2500 credits", res.Items[accCached.ID])
	}
	if res.Items[accMiss.ID] == nil || res.Items[accMiss.ID].Billing == nil || res.Items[accMiss.ID].Billing.Credits != 2500 {
		t.Fatalf("miss item = %+v; want freshly fetched 2500 credits", res.Items[accMiss.ID])
	}
	if res.Items[accDisabled.ID] == nil || res.Items[accDisabled.ID].Billing != nil {
		t.Fatalf("disabled item = %+v; want nil billing (skipped)", res.Items[accDisabled.ID])
	}
	// Disabled account still keeps its persisted user-managed Models in Postgres.
	storedDisabled, err := repo.Get(ctx, accDisabled.ID)
	if err != nil || len(storedDisabled.Models) != 1 || storedDisabled.Models[0].MV != StudioModelV6 {
		t.Fatalf("disabled persisted models = %+v, err=%v; want [v6]", storedDisabled.Models, err)
	}

	// Calling again with force=false hits cache for both active accounts (0 upstream calls).
	billingCalls.Store(0)
	if _, err := uc.BatchGetBilling(readerCtx, []uuid.UUID{accCached.ID, accMiss.ID}, false); err != nil {
		t.Fatalf("second BatchGetBilling(force=false): %v", err)
	}
	if got := billingCalls.Load(); got != 0 {
		t.Fatalf("second batch calls = %d; want 0 (all cached)", got)
	}

	// force=true requires PermAccountUpdate.
	if _, err := uc.BatchGetBilling(readerCtx, []uuid.UUID{accCached.ID}, true); err == nil {
		t.Fatal("expected PermAccountUpdate error for readerCtx with force=true")
	}

	// force=true with superCtx bypasses cache.
	if _, err := uc.BatchGetBilling(ctx, []uuid.UUID{accCached.ID}, true); err != nil {
		t.Fatalf("BatchGetBilling(force=true): %v", err)
	}
	if got := billingCalls.Load(); got != 1 {
		t.Fatalf("forced batch calls = %d; want 1", got)
	}
}

func TestRefreshBillingSingleflightAndNegativeErrorCache(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	gate := make(chan struct{})
	var calls atomic.Int32
	var failMode atomic.Bool

	oauth := &fakeSunoOAuthClient{
		billingFn: func(_ context.Context, _ *url.URL, _ string, _ uuid.UUID) (*SunoOAuthBilling, error) {
			n := calls.Add(1)
			if failMode.Load() {
				return nil, &SunoUpstreamError{StatusCode: 503, Message: "studio down"}
			}
			if n == 2 {
				<-gate
			}
			return &SunoOAuthBilling{
				Tier:    SunoTierPro,
				Billing: SunoAccountBilling{PlanID: "plan-1", Credits: 500, FetchedAt: now},
			}, nil
		},
	}
	uc, _, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	spyState := &ttlSpyStateRepo{memSunoStateRepo: state}
	uc.state = spyState
	uc.now = func() time.Time { return now }
	ctx := superCtx()

	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "rt-sf"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Concurrent refreshes for the same account coalesce via singleflight.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = uc.RefreshAccountBilling(ctx, acc.ID)
		}()
	}
	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()
	if got := calls.Load(); got != 2 {
		t.Fatalf("total billing calls (1 import + 1 coalesced) = %d; want 2", got)
	}

	// On error, recordBillingError writes a 1-minute negative cache so BatchGetBilling(!force) does not retry storm.
	_ = spyState.DeleteBillingCache(ctx, acc.ID)
	failMode.Store(true)
	calls.Store(0)
	if _, err := uc.RefreshAccountBilling(ctx, acc.ID); err == nil {
		t.Fatal("expected error when upstream returns 503")
	}
	if gotTTL := spyState.lastTTLs[acc.ID]; gotTTL != time.Minute {
		t.Fatalf("error cache TTL = %v; want 1m", gotTTL)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d; want 1", calls.Load())
	}

	res, err := uc.BatchGetBilling(ctx, []uuid.UUID{acc.ID}, false)
	if err != nil {
		t.Fatalf("BatchGetBilling after error: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("BatchGetBilling should hit 1m negative error cache without calling upstream, calls=%d", calls.Load())
	}
	if res.Errors[acc.ID] == "" {
		t.Fatalf("expected cached error message in res.Errors, got %+v", res.Errors)
	}
}

func TestMissingCreditsFieldDoesNotCooldownAndReadOnlyBatchDoesNotFetch(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	var billingCalls atomic.Int32
	oauth := &fakeSunoOAuthClient{
		billingFn: func(context.Context, *url.URL, string, uuid.UUID) (*SunoOAuthBilling, error) {
			billingCalls.Add(1)
			return &SunoOAuthBilling{
				Tier: SunoTierPro,
				Billing: SunoAccountBilling{
					Credits:        0,
					CreditsMissing: true,
					FetchedAt:      now,
				},
			}, nil
		},
	}
	uc, _, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	uc.now = func() time.Time { return now }

	acc, err := uc.ImportAccount(superCtx(), SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "rt-missing"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if acc.CooldownUntil != nil {
		t.Fatalf("account with CreditsMissing=true should not be cooled down, got (%v, %q)", acc.CooldownUntil, acc.CooldownReason)
	}

	// Read-only caller calling BatchGetBilling on an uncached account must not
	// hit Suno upstream or mutate account state.
	_ = state.DeleteBillingCache(context.Background(), acc.ID)
	callsBefore := billingCalls.Load()
	readOnlyCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.New(), Status: UserActive},
		Access: &Access{Permissions: []string{PermAccountRead}},
	})
	if _, err := uc.BatchGetBilling(readOnlyCtx, []uuid.UUID{acc.ID}, false); err != nil {
		t.Fatalf("BatchGetBilling read-only: %v", err)
	}
	if billingCalls.Load() != callsBefore {
		t.Fatalf("read-only BatchGetBilling triggered upstream fetch: calls=%d want %d", billingCalls.Load(), callsBefore)
	}
}
