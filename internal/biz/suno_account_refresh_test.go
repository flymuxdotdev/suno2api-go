package biz

import (
	"context"
	"net/url"
	"testing"
	"time"
)

// A refresh reads the account, asks Clerk, and writes back. The
// administrator may re-import the account in between: what the refresh
// minted came from the old credentials, so none of it is kept, and nothing
// is written over what they set.
func TestRefreshGivesWayToAnAccountChangedMeanwhile(t *testing.T) {
	// What Clerk answers names the refresh token it was asked with, so
	// that a token minted from the old credentials is told from one minted
	// from the new.
	var during func()
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ *url.URL, refreshToken, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			if during != nil {
				during()
			}
			return &SunoOAuthTokenSet{
				AccessToken:  "jwt_for_" + refreshToken,
				SessionID:    sessionID,
				ExpiresAt:    time.Now().Add(2 * time.Minute).UTC(),
				ClerkVersion: "5.117.0",
			}, nil
		},
	}
	uc, repo, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()

	sealed, err := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "clerk_old", SessionID: "sess_old"})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := repo.Create(ctx, &SunoAccount{
		Name: "superseded", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		Tier: SunoTierFree, CredentialsEncrypted: sealed, Weight: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	// In error, so that the next refresh has something to write back.
	if err := repo.SetStatus(ctx, acc.ID, SunoAccountStatusError, "was broken"); err != nil {
		t.Fatal(err)
	}
	sealedByAdmin, err := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "clerk_new", SessionID: "sess_new"})
	if err != nil {
		t.Fatal(err)
	}
	// The administrator re-imports the account while the refresh is under way.
	during = func() {
		if _, uerr := repo.UpdateTokens(ctx, acc.ID, SunoAccountTokenUpdate{CredentialsEncrypted: sealedByAdmin}); uerr != nil {
			t.Errorf("the administrator's re-import: %v", uerr)
		}
	}

	token, got, err := uc.AccessToken(ctx, acc.ID)
	if err != nil || token != "jwt_for_clerk_old" {
		t.Fatalf("AccessToken = %q, %v; the caller still gets the token that was minted", token, err)
	}
	if got.CredentialsEncrypted != sealedByAdmin {
		t.Fatalf("credentials were written over the administrator's")
	}
	if got.Status != SunoAccountStatusError {
		t.Fatalf("status = %s; the refresh should not have taken the account back", got.Status)
	}
	// The stale JWT is not kept for the next caller.
	if cached, _, cerr := state.GetOAuthJWT(ctx, acc.ID); cerr != nil || cached != "" {
		t.Fatalf("cached JWT = %q, %v; one minted from the old credentials should not be kept", cached, cerr)
	}

	// The next caller refreshes with the administrator's credentials.
	during = nil
	again, _, aerr := uc.AccessToken(ctx, acc.ID)
	if aerr != nil || again != "jwt_for_clerk_new" {
		t.Fatalf("AccessToken again = %q, %v; want it minted from the new credentials", again, aerr)
	}
	if cached, _, _ := state.GetOAuthJWT(ctx, acc.ID); cached != "jwt_for_clerk_new" {
		t.Fatalf("cached JWT = %q; a refresh that changed nothing should be kept", cached)
	}
}

// A session that works again takes its account out of error, and one the
// administrator disabled in the meantime stays as they left it.
func TestRefreshRecoversOnlyWhatItMay(t *testing.T) {
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ *url.URL, _, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			return &SunoOAuthTokenSet{AccessToken: "jwt_ok", SessionID: sessionID, ExpiresAt: time.Now().Add(2 * time.Minute).UTC()}, nil
		},
	}
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()

	sealed, _ := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "clerk_secret", SessionID: "sess_1"})
	for _, status := range []string{SunoAccountStatusError, SunoAccountStatusDisabled} {
		acc, err := repo.Create(ctx, &SunoAccount{
			Name: "account-" + status, AuthType: SunoAuthTypeOAuth, Status: status,
			Tier: SunoTierFree, CredentialsEncrypted: sealed, Weight: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := uc.ForceRefreshAccessToken(ctx, acc.ID); err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		after, _ := repo.Get(ctx, acc.ID)
		want := map[string]string{SunoAccountStatusError: SunoAccountStatusActive, SunoAccountStatusDisabled: SunoAccountStatusDisabled}[status]
		if after.Status != want {
			t.Errorf("an account in %s came back %s; want %s", status, after.Status, want)
		}
	}
}
