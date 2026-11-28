package biz

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestUserManagedAccountModelsAndProbeFetch(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	upstreamModels := []SunoAccountModel{
		{Name: "v6", MV: StudioModelV6, IsDefault: true},
		{Name: "v6-wild", MV: StudioModelV6Wild},
		{Name: "v6-mini", MV: StudioModelV6Mini},
	}
	oauth := &fakeSunoOAuthClient{
		billingFn: func(_ context.Context, _ *url.URL, _ string, _ uuid.UUID) (*SunoOAuthBilling, error) {
			return &SunoOAuthBilling{
				Tier:    SunoTierPremier,
				Billing: SunoAccountBilling{PlanID: "plan-premier", Credits: 5000, FetchedAt: now},
				Models:  upstreamModels,
			}, nil
		},
	}
	uc, repo, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	uc.now = func() time.Time { return now }
	ctx := superCtx()

	// 1. ProbeAccountModels fetches live models without creating an account.
	probe, err := uc.ProbeAccountModels(ctx, SunoCredentialsInput{
		AuthType:          SunoAuthTypeOAuth,
		OAuthRefreshToken: "rt-probe",
	}, nil)
	if err != nil {
		t.Fatalf("ProbeAccountModels: %v", err)
	}
	if probe.Tier != SunoTierPremier || len(probe.Models) != 3 {
		t.Fatalf("probe = %+v; want premier + 3 models", probe)
	}
	if list, _ := repo.List(ctx); len(list) != 0 {
		t.Fatalf("ProbeAccountModels should not create an account, got %d", len(list))
	}

	// 2. ImportAccount keeps ONLY the admin's chosen subset (e.g. v6-wild only),
	// even though Suno's billing returned 3 models.
	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "rt-subset"},
		Models:      []SunoAccountModel{{Name: "v6-wild", MV: StudioModelV6Wild}},
	})
	if err != nil {
		t.Fatalf("ImportAccount: %v", err)
	}
	if len(acc.Models) != 1 || acc.Models[0].MV != StudioModelV6Wild {
		t.Fatalf("imported models = %+v; want [v6-wild]", acc.Models)
	}

	// 3. RefreshBilling and BatchGetBilling must NEVER overwrite user-managed models.
	if refreshed, err := uc.RefreshBilling(ctx, acc.ID); err != nil {
		t.Fatalf("RefreshBilling: %v", err)
	} else if len(refreshed.Models) != 1 || refreshed.Models[0].MV != StudioModelV6Wild {
		t.Fatalf("RefreshBilling overwrote models = %+v; want [v6-wild]", refreshed.Models)
	}
	if _, err := uc.BatchGetBilling(ctx, []uuid.UUID{acc.ID}, true); err != nil {
		t.Fatalf("BatchGetBilling: %v", err)
	}
	if stored, _ := repo.Get(ctx, acc.ID); len(stored.Models) != 1 || stored.Models[0].MV != StudioModelV6Wild {
		t.Fatalf("BatchGetBilling overwrote models = %+v; want [v6-wild]", stored.Models)
	}

	// 4. FetchAccountModels returns all 3 live upstream models without mutating DB.
	fetched, err := uc.FetchAccountModels(ctx, acc.ID)
	if err != nil {
		t.Fatalf("FetchAccountModels: %v", err)
	}
	if len(fetched.Models) != 3 {
		t.Fatalf("FetchAccountModels = %+v; want 3 upstream models", fetched.Models)
	}
	if stored, _ := repo.Get(ctx, acc.ID); len(stored.Models) != 1 {
		t.Fatalf("FetchAccountModels mutated stored models = %+v; want unchanged [v6-wild]", stored.Models)
	}

	// 5. UpdateAccount persists new model list and clears runtime model blocks.
	_ = state.MarkModelUnsupported(ctx, acc.ID, StudioModelV6)
	updated, err := uc.UpdateAccount(ctx, acc.ID, SunoAccountUpdateInput{
		Name:   acc.Name,
		Weight: 1,
		Models: []SunoAccountModel{{Name: "v6", MV: StudioModelV6}},
	})
	if err != nil {
		t.Fatalf("UpdateAccount: %v", err)
	}
	if len(updated.Models) != 1 || updated.Models[0].MV != StudioModelV6 {
		t.Fatalf("updated models = %+v; want [v6]", updated.Models)
	}
	if blocked, _ := state.UnsupportedModels(ctx, acc.ID); len(blocked) != 0 {
		t.Fatalf("UpdateAccount did not clear runtime blocked models: %v", blocked)
	}

	// 6. Empty Models clears restrictions (all models).
	cleared, err := uc.UpdateAccount(ctx, acc.ID, SunoAccountUpdateInput{
		Name:   acc.Name,
		Weight: 1,
		Models: nil,
	})
	if err != nil {
		t.Fatalf("UpdateAccount clear models: %v", err)
	}
	if len(cleared.Models) != 0 {
		t.Fatalf("cleared models = %+v; want empty (unrestricted)", cleared.Models)
	}
}

func TestFailoverModelDeniedBlocksRuntimeAndPreservesHealthBudget(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc1 := f.addAccount(t, "free-1", 1, "tok1")
	acc2 := f.addAccount(t, "free-2", 2, "tok2")
	acc3 := f.addAccount(t, "paid-3", 3, "tok3")

	// Set FailoverAttempts = 1 to verify capability mismatches (ScopeAccountCapability)
	// do NOT burn the account-health failover budget.
	tuning := DefaultSunoTuning()
	tuning.FailoverAttempts = 1
	f.uc.UseTuning(tuning)

	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		if req.Account.ID == acc1.ID || req.Account.ID == acc2.ID {
			return &SunoUpstreamResponse{
				StatusCode: http.StatusForbidden,
				Body:       []byte(`{"error":"You don't have access to this model. Upgrade your plan to use it.","code":"forbidden"}`),
			}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}

	ctx := context.Background()
	resp := f.uc.Handle(ctx, modelAudio(rawKey, "v6"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first request status = %d body=%s; want 200 via failover to paid-3", resp.StatusCode, resp.Body)
	}
	if len(tried) != 3 || tried[2] != acc3.ID {
		t.Fatalf("tried = %v; want [acc1, acc2, acc3]", tried)
	}

	// Neither acc1 nor acc2 should have FailureCount incremented or cooldown set.
	for _, id := range []uuid.UUID{acc1.ID, acc2.ID} {
		a := accountOf(t, f, id)
		if a.FailureCount != 0 || a.CooldownUntil != nil || a.Status != SunoAccountStatusActive {
			t.Fatalf("account %s penalized by capability mismatch: failures=%d cooldown=%v status=%s",
				a.Name, a.FailureCount, a.CooldownUntil, a.Status)
		}
		blocked, _ := f.uc.state.UnsupportedModels(ctx, id)
		if len(blocked) != 1 || blocked[0] != StudioModelV6 {
			t.Fatalf("account %s blocked models = %v; want [%s]", a.Name, blocked, StudioModelV6)
		}
	}

	// Second request for v6 goes straight to paid-3 (skipping runtime-blocked acc1 & acc2).
	tried = nil
	resp2 := f.uc.Handle(ctx, modelAudio(rawKey, "v6"))
	if resp2.StatusCode != http.StatusOK || len(tried) != 1 || tried[0] != acc3.ID {
		t.Fatalf("second v6 request: status=%d tried=%v; want direct hit on paid-3", resp2.StatusCode, tried)
	}

	// acc1 is still eligible for v6-mini (per-model scope!).
	tried = nil
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}
	resp3 := f.uc.Handle(ctx, modelAudio(rawKey, "v6-mini"))
	if resp3.StatusCode != http.StatusOK || len(tried) != 1 || tried[0] != acc1.ID {
		t.Fatalf("v6-mini request: status=%d tried=%v; want acc1 still usable for v6-mini", resp3.StatusCode, tried)
	}
}
