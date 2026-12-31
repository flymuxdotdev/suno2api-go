package biz

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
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
		refreshFn: func(_ context.Context, _ ProxyChain, refreshToken, sessionID, _ string) (*SunoOAuthTokenSet, error) {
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
		during = nil
		if _, uerr := repo.UpdateTokens(ctx, acc.ID, SunoAccountTokenUpdate{CredentialsEncrypted: sealedByAdmin}); uerr != nil {
			t.Errorf("the administrator's re-import: %v", uerr)
		}
	}

	token, got, err := uc.AccessToken(ctx, acc.ID)
	if err != nil || token != "jwt_for_clerk_new" {
		t.Fatalf("AccessToken = %q, %v; want fresh token from admin's new credentials, never the old one", token, err)
	}
	if got.CredentialsEncrypted != sealedByAdmin {
		t.Fatalf("credentials were written over the administrator's")
	}
	if got.Status != SunoAccountStatusError {
		t.Fatalf("status = %s; the refresh should not have taken the account back", got.Status)
	}
	// The fresh JWT minted from the new credentials is cached, never the stale old one.
	if cached, _, cerr := state.GetOAuthJWT(ctx, acc.ID); cerr != nil || cached != "jwt_for_clerk_new" {
		t.Fatalf("cached JWT = %q, %v; want jwt_for_clerk_new", cached, cerr)
	}

	// The next caller gets the cached JWT from the administrator's credentials.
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
		refreshFn: func(_ context.Context, _ ProxyChain, _, sessionID, _ string) (*SunoOAuthTokenSet, error) {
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

// anotherReplica stands in for another replica of the service: it holds the
// right to refresh an account and, unless told otherwise, finishes its
// refresh a little later.
func anotherReplica(state *memSunoStateRepo, id uuid.UUID) {
	state.mu.Lock()
	state.refreshLock[id] = "held-by-another-replica"
	state.mu.Unlock()
}

func (s *memSunoStateRepo) lockHeldBy(id uuid.UUID) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshLock[id]
}

// The right to refresh an account is held by one replica at a time. The
// others wait for its result and take it from the cache: Clerk is asked
// once, and the right is given back when the refresh is done.
func TestRefreshTakesTheHoldersResultFromTheCache(t *testing.T) {
	var clerkCalls atomic.Int32
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, _, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			clerkCalls.Add(1)
			return &SunoOAuthTokenSet{AccessToken: "jwt_minted_here", SessionID: sessionID, ExpiresAt: time.Now().Add(2 * time.Minute).UTC()}, nil
		},
	}
	uc, _, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()
	acc := importOAuthAccount(t, uc, state, &clerkCalls, "clerk_refresh")

	anotherReplica(state, acc.ID)
	type answer struct {
		token string
		err   error
	}
	got := make(chan answer, 1)
	go func() {
		token, _, err := uc.AccessToken(ctx, acc.ID)
		got <- answer{token, err}
	}()

	// The other replica finishes while this one waits.
	time.Sleep(3 * sunoRefreshLockStep)
	exp := time.Now().Add(2 * time.Minute).UTC()
	_ = state.SetOAuthJWT(ctx, acc.ID, "jwt_minted_there", exp, time.Minute)
	_ = state.ReleaseRefreshLock(ctx, acc.ID, "held-by-another-replica")

	select {
	case a := <-got:
		if a.err != nil || a.token != "jwt_minted_there" {
			t.Fatalf("AccessToken = %q, %v; want the holder's JWT from the cache", a.token, a.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh did not take the holder's result")
	}
	if clerkCalls.Load() != 0 {
		t.Fatalf("Clerk was asked %d times; the holder's refresh was enough", clerkCalls.Load())
	}
	if held := state.lockHeldBy(acc.ID); held != "" {
		t.Fatalf("the right is still held by %q; it should have been given back", held)
	}

	// With the right to itself, the refresh is made, and the right given back.
	if token, _, err := uc.AccessToken(ctx, acc.ID); err != nil || token != "jwt_minted_there" {
		t.Fatalf("AccessToken = %q, %v; the cached JWT was still fresh", token, err)
	}
	_ = state.DeleteOAuthJWT(ctx, acc.ID)
	if token, _, err := uc.AccessToken(ctx, acc.ID); err != nil || token != "jwt_minted_here" {
		t.Fatalf("AccessToken = %q, %v; want a refresh of its own", token, err)
	}
	if clerkCalls.Load() != 1 || state.lockHeldBy(acc.ID) != "" {
		t.Fatalf("Clerk asked %d times, right held by %q; want one refresh and the right given back", clerkCalls.Load(), state.lockHeldBy(acc.ID))
	}
}

// A holder that fails or takes longer than RefreshLockWait is NOT bypassed:
// returning a retryable timeout error prevents concurrent Clerk refreshes
// while leaving the other replica's lock intact.
func TestRefreshStopsWaitingForAHolderThatNeverFinishes(t *testing.T) {
	var clerkCalls atomic.Int32
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, _, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			clerkCalls.Add(1)
			return &SunoOAuthTokenSet{AccessToken: "jwt_minted_here", SessionID: sessionID, ExpiresAt: time.Now().Add(2 * time.Minute).UTC()}, nil
		},
	}
	uc, _, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	uc.tuning.RefreshLockWait = 300 * time.Millisecond
	ctx := superCtx()
	acc := importOAuthAccount(t, uc, state, &clerkCalls, "clerk_refresh")

	anotherReplica(state, acc.ID)
	_, _, err := uc.AccessToken(ctx, acc.ID)
	if !errors.Is(err, ErrSunoRefreshLockTimeout) || !errors.Is(err, ErrSunoTokenRefreshFailed) {
		t.Fatalf("AccessToken err = %v; want ErrSunoRefreshLockTimeout wrapping ErrSunoTokenRefreshFailed", err)
	}
	if clerkCalls.Load() != 0 || state.lockHeldBy(acc.ID) != "held-by-another-replica" {
		t.Fatalf("Clerk asked %d times, right held by %q; must not bypass lock or steal it", clerkCalls.Load(), state.lockHeldBy(acc.ID))
	}
}

// A refresh forced by a refused JWT waits for the right too, and takes a
// JWT minted meanwhile for the one it would have asked for.
func TestForcedRefreshTakesAJWTMintedMeanwhile(t *testing.T) {
	var clerkCalls atomic.Int32
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, _, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			clerkCalls.Add(1)
			return &SunoOAuthTokenSet{AccessToken: "jwt_minted_here", SessionID: sessionID, ExpiresAt: time.Now().Add(2 * time.Minute).UTC()}, nil
		},
	}
	uc, _, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()
	acc := importOAuthAccount(t, uc, state, &clerkCalls, "clerk_refresh")

	anotherReplica(state, acc.ID)
	type answer struct {
		token string
		err   error
	}
	got := make(chan answer, 1)
	go func() {
		token, _, err := uc.ForceRefreshAccessToken(ctx, acc.ID)
		got <- answer{token, err}
	}()
	// The holder releases the right before its JWT is in the cache, so
	// that this one gets the right and has to look once more.
	time.Sleep(3 * sunoRefreshLockStep)
	_ = state.ReleaseRefreshLock(ctx, acc.ID, "held-by-another-replica")
	_ = state.SetOAuthJWT(ctx, acc.ID, "jwt_minted_there", time.Now().Add(2*time.Minute).UTC(), time.Minute)

	select {
	case a := <-got:
		if a.err != nil || a.token != "jwt_minted_there" {
			t.Fatalf("ForceRefreshAccessToken = %q, %v; want the JWT minted meanwhile", a.token, a.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the forced refresh did not finish")
	}
	if clerkCalls.Load() != 0 || state.lockHeldBy(acc.ID) != "" {
		t.Fatalf("Clerk asked %d times, right held by %q; want no refresh and the right given back", clerkCalls.Load(), state.lockHeldBy(acc.ID))
	}
}

// A cache that cannot be reached costs no refresh: the right is done
// without, as before there was one.
func TestRefreshGoesOnWhenTheCacheCannotBeReached(t *testing.T) {
	var clerkCalls atomic.Int32
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, _, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			clerkCalls.Add(1)
			return &SunoOAuthTokenSet{AccessToken: "jwt_minted_here", SessionID: sessionID, ExpiresAt: time.Now().Add(2 * time.Minute).UTC()}, nil
		},
	}
	uc, _, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()
	acc := importOAuthAccount(t, uc, state, &clerkCalls, "clerk_refresh")

	state.lockErr = errors.New("redis is down")
	if token, _, err := uc.AccessToken(ctx, acc.ID); err != nil || token != "jwt_minted_here" {
		t.Fatalf("AccessToken = %q, %v; the cache being down should cost no refresh", token, err)
	}
	if clerkCalls.Load() != 1 {
		t.Fatalf("Clerk was asked %d times; want once", clerkCalls.Load())
	}
}

// importOAuthAccount imports an account the way the console does, which
// asks Clerk once and keeps that JWT. The JWT is dropped, so that the next
// caller has to refresh, and Clerk is counted from zero.
func importOAuthAccount(t *testing.T, uc *SunoAccountUsecase, state *memSunoStateRepo, clerkCalls *atomic.Int32, refreshToken string) *SunoAccount {
	t.Helper()
	acc, err := uc.ImportAccount(superCtx(), SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: refreshToken, OAuthSessionID: "sess_1"},
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if err := state.DeleteOAuthJWT(context.Background(), acc.ID); err != nil {
		t.Fatal(err)
	}
	clerkCalls.Store(0)
	return acc
}

// ReimportToken acquires the per-account refresh lock before replacing
// credentials and Redis JWT, so an in-flight refresh finishes first and cannot
// overwrite the new JWT with a stale one.
func TestReimportTokenWaitsForInFlightRefreshLock(t *testing.T) {
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, refreshToken, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			return &SunoOAuthTokenSet{
				AccessToken:  "jwt_for_" + refreshToken,
				SessionID:    sessionID,
				ExpiresAt:    time.Now().Add(2 * time.Minute).UTC(),
				ClerkVersion: "5.117.0",
			}, nil
		},
	}
	uc, _, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()

	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "old_tok"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate another replica mid-refresh holding the lock.
	anotherReplica(state, acc.ID)
	done := make(chan error, 1)
	go func() {
		_, rerr := uc.ReimportToken(ctx, acc.ID, SunoCredentialsInput{
			AuthType:          SunoAuthTypeOAuth,
			OAuthRefreshToken: "new_tok",
		})
		done <- rerr
	}()

	// While lock is held, the other replica writes its old JWT and releases.
	time.Sleep(2 * sunoRefreshLockStep)
	_ = state.SetOAuthJWT(ctx, acc.ID, "jwt_for_old_tok", time.Now().Add(2*time.Minute).UTC(), time.Minute)
	_ = state.ReleaseRefreshLock(ctx, acc.ID, "held-by-another-replica")

	select {
	case rerr := <-done:
		if rerr != nil {
			t.Fatalf("ReimportToken: %v", rerr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReimportToken timed out waiting for lock")
	}

	// Redis must contain the NEW JWT, never poisoned by the old one.
	if cached, _, _ := state.GetOAuthJWT(ctx, acc.ID); cached != "jwt_for_new_tok" {
		t.Fatalf("cached JWT = %q; want jwt_for_new_tok", cached)
	}
	if held := state.lockHeldBy(acc.ID); held != "" {
		t.Fatalf("lock still held by %q after ReimportToken", held)
	}
}

// When RefreshSession discovers a rotated session ID, getOAuthAccessToken
// persists the updated SessionID back to Postgres.
func TestRefreshPersistsRediscoveredSessionID(t *testing.T) {
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, _, _, _ string) (*SunoOAuthTokenSet, error) {
			return &SunoOAuthTokenSet{
				AccessToken:  "jwt_rotated",
				SessionID:    "sess_rotated_2",
				ExpiresAt:    time.Now().Add(2 * time.Minute).UTC(),
				ClerkVersion: "5.117.0",
			}, nil
		},
	}
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()

	sealed, _ := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "tok", SessionID: "sess_old_1", ClerkVersion: "5.117.0"})
	acc, _ := repo.Create(ctx, &SunoAccount{
		Name: "rotated-session", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		Tier: SunoTierPro, CredentialsEncrypted: sealed, Weight: 1,
	})

	tok, _, err := uc.AccessToken(ctx, acc.ID)
	if err != nil || tok != "jwt_rotated" {
		t.Fatalf("AccessToken = %q, %v", tok, err)
	}
	stored, _ := repo.Get(ctx, acc.ID)
	creds, err := uc.unsealCredentials(stored.CredentialsEncrypted)
	if err != nil || creds.SessionID != "sess_rotated_2" {
		t.Fatalf("stored session_id = %q (err=%v); want sess_rotated_2", creds.SessionID, err)
	}
}
