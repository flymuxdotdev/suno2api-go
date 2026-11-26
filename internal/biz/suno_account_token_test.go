package biz

import (
	"context"
	"net/url"
	"testing"
	"time"
)

// A generation sends the account's plan as metadata.user_tier, and the plan
// is only known from the billing cache: the account a token comes with
// carries the cached billing. With no cache there is none, and the driver
// goes without a plan.
func TestAccessTokenReturnsAccountWithCachedBilling(t *testing.T) {
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ *url.URL, _, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			return &SunoOAuthTokenSet{
				AccessToken:  "jwt_plan",
				SessionID:    sessionID,
				ExpiresAt:    time.Now().Add(2 * time.Minute).UTC(),
				ClerkVersion: "5.117.0",
			}, nil
		},
	}
	uc, repo, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()

	sealed, err := uc.sealCredentials(SunoAccountCredentials{
		RefreshToken: "clerk_secret",
		SessionID:    "sess_plan",
		ClerkVersion: "5.117.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := repo.Create(ctx, &SunoAccount{
		Name:                 "oauth-plan",
		AuthType:             SunoAuthTypeOAuth,
		Status:               SunoAccountStatusActive,
		Tier:                 SunoTierPro,
		CredentialsEncrypted: sealed,
		Weight:               1,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, cold, err := uc.AccessToken(ctx, acc.ID)
	if err != nil || cold == nil {
		t.Fatalf("AccessToken: %v", err)
	}
	if cold.Billing != nil {
		t.Fatalf("with no billing cache the account carries billing %+v", cold.Billing)
	}

	if err := state.SetBillingCache(ctx, acc.ID, &SunoAccountCachedBilling{
		Billing: &SunoAccountBilling{PlanID: "plan-premier-123", Credits: 2500},
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() (*SunoAccount, error){
		"AccessToken": func() (*SunoAccount, error) {
			_, acc, err := uc.AccessToken(ctx, acc.ID)
			return acc, err
		},
		"ForceRefreshAccessToken": func() (*SunoAccount, error) {
			_, acc, err := uc.ForceRefreshAccessToken(ctx, acc.ID)
			return acc, err
		},
	} {
		got, err := call()
		if err != nil || got == nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Billing == nil || got.Billing.PlanID != "plan-premier-123" {
			t.Errorf("%s returned plan %v, want plan-premier-123 from the billing cache", name, got.Billing)
		}
	}
}
