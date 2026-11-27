package biz

import (
	"context"
	"testing"
	"time"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

type dashboardSpyStateRepo struct {
	*memSunoStateRepo
	singleCalls int
	batchCalls  int
}

func (s *dashboardSpyStateRepo) GetBillingCache(ctx context.Context, id uuid.UUID) (*SunoAccountCachedBilling, error) {
	s.singleCalls++
	return s.memSunoStateRepo.GetBillingCache(ctx, id)
}

func (s *dashboardSpyStateRepo) GetBillingCaches(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]*SunoAccountCachedBilling, error) {
	s.batchCalls++
	return s.memSunoStateRepo.GetBillingCaches(ctx, ids)
}

func TestSunoUsageDashboardPipelinedBillingTrendAndKeyExclusions(t *testing.T) {
	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.New(), Email: "admin@example.com"},
		Access: &Access{IsSuper: true},
	})
	now := time.Date(2026, 11, 27, 15, 30, 0, 0, time.UTC)

	logs := newMemSunoUsageLogRepo()
	accRepo := newMemSunoAccountRepo()
	state := &dashboardSpyStateRepo{memSunoStateRepo: newMemSunoStateRepo()}
	keyRepo := newMemSunoAPIKeyRepo()

	a1, _ := accRepo.Create(ctx, &SunoAccount{Name: "a1", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive})
	a2, _ := accRepo.Create(ctx, &SunoAccount{Name: "a2", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive})
	_ = state.SetBillingCache(ctx, a1.ID, &SunoAccountCachedBilling{Billing: &SunoAccountBilling{Credits: 100}}, time.Minute)
	_ = state.SetBillingCache(ctx, a2.ID, &SunoAccountCachedBilling{Billing: &SunoAccountBilling{Credits: 250}}, time.Minute)

	clientKeyID := uuid.New()
	// 1. Succeeded client request
	_ = logs.Create(ctx, &SunoUsageLog{
		ID: "r1", At: now.Add(-10 * time.Minute), KeyID: clientKeyID, KeyName: "prod-key",
		Operation: "generate", Model: "v6", Status: UsageStatusSuccess, Credits: 10,
	})
	// 2. Running client request -> must NOT count as Succeeded in trend!
	_ = logs.Create(ctx, &SunoUsageLog{
		ID: "r2", At: now.Add(-5 * time.Minute), KeyID: clientKeyID, KeyName: "prod-key",
		Operation: "generate", Model: "v6", Status: UsageStatusRunning, Credits: 0,
	})
	// 3. Failed client request
	_ = logs.Create(ctx, &SunoUsageLog{
		ID: "r3", At: now.Add(-2 * time.Minute), KeyID: clientKeyID, KeyName: "prod-key",
		Operation: "generate", Model: "v6", Status: UsageStatusFailed, Credits: 0,
	})
	// 4. Admin Live Test (KeyID == uuid.Nil) -> must be excluded from ActiveKeys and Keys.Top!
	_ = logs.Create(ctx, &SunoUsageLog{
		ID: "r-admin", At: now.Add(-1 * time.Minute), KeyID: uuid.Nil, KeyName: "Admin Test",
		Operation: "test_generate", Model: "v6", Status: UsageStatusSuccess, Credits: 10,
	})

	// 5. Within 24 hours but before the first hour the trend shows: left
	// out of the summary as it is of the trend, so that the two add up.
	_ = logs.Create(ctx, &SunoUsageLog{
		ID: "r-edge", At: now.Add(-24*time.Hour + 10*time.Minute), KeyID: clientKeyID, KeyName: "prod-key",
		Operation: "generate", Model: "v6", Status: UsageStatusSuccess, Credits: 10,
	})

	uc := NewSunoUsageUsecase(logs, accRepo, state, keyRepo, nil, nil)
	uc.now = func() time.Time { return now }

	stats, err := uc.GetDashboard(ctx, "24h")
	if err != nil {
		t.Fatalf("GetDashboard: %v", err)
	}

	if state.singleCalls != 0 || state.batchCalls != 1 {
		t.Fatalf("billing cache calls: single=%d batch=%d; want single=0 batch=1 (pipelined)", state.singleCalls, state.batchCalls)
	}
	if stats.Pool.CreditsLeft != 350 {
		t.Fatalf("Pool.CreditsLeft = %d; want 350", stats.Pool.CreditsLeft)
	}
	if stats.Summary.ActiveKeys != 1 {
		t.Fatalf("Summary.ActiveKeys = %d; want 1 (admin uuid.Nil excluded)", stats.Summary.ActiveKeys)
	}
	if len(stats.Keys.Top) != 1 || stats.Keys.Top[0].ID != clientKeyID.String() {
		t.Fatalf("Keys.Top = %+v; want only clientKeyID (admin uuid.Nil excluded)", stats.Keys.Top)
	}
	var totalSucceeded, totalFailed int64
	for _, pt := range stats.Trend {
		totalSucceeded += pt.Succeeded
		totalFailed += pt.Failed
	}
	// r1 + r-admin succeeded (2), r3 failed (1), r2 running (0 in Succeeded and 0 in Failed).
	if totalSucceeded != 2 || totalFailed != 1 {
		t.Fatalf("trend totals: succeeded=%d failed=%d; want succeeded=2 failed=1 (running not counted as succeeded)", totalSucceeded, totalFailed)
	}
	if stats.Summary.Tasks != 4 {
		t.Fatalf("Summary.Tasks = %d; want 4, the trend's window", stats.Summary.Tasks)
	}
}

func TestSunoUsageGetClipMediaRejectsPathTraversal(t *testing.T) {
	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.New(), Email: "admin@example.com"},
		Access: &Access{IsSuper: true},
	})
	uc := NewSunoUsageUsecase(nil, nil, nil, nil, newMemSunoClipRepo(), newMemObjectStore())

	for _, bad := range []string{"../secret", "a/b", `a\b`, "clip\x00id"} {
		_, err := uc.GetClipMedia(ctx, bad)
		if err == nil || kerrors.FromError(err).Code != 400 {
			t.Fatalf("GetClipMedia(%q) = %v; want 400 BadRequest", bad, err)
		}
	}
}
