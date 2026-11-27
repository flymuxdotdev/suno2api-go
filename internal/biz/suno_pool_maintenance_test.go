package biz

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// poolFixture is an account pool whose answers from Clerk and from Suno's
// billing are decided per account by its refresh token.
type poolFixture struct {
	uc    *SunoAccountUsecase
	repo  *memSunoAccountRepo
	state *memSunoStateRepo
	// session is what refreshing the account's session answers.
	session map[string]error
	// credits is what Suno says the account has left.
	credits map[string]int32
	// pastDue is what Suno says the account owes.
	pastDue map[string]bool
	// asked counts the refreshes made per account.
	asked map[string]int
	// refused names the accounts whose tokens Studio turns away.
	refused map[string]bool
}

func newPoolFixture(t *testing.T) *poolFixture {
	t.Helper()
	f := &poolFixture{
		session: map[string]error{},
		credits: map[string]int32{},
		pastDue: map[string]bool{},
		asked:   map[string]int{},
		refused: map[string]bool{},
	}
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ *url.URL, refreshToken, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			f.asked[refreshToken]++
			if err := f.session[refreshToken]; err != nil {
				return nil, err
			}
			return &SunoOAuthTokenSet{
				AccessToken: "jwt_for_" + refreshToken, SessionID: sessionID,
				ExpiresAt: time.Now().Add(2 * time.Minute).UTC(), ClerkVersion: "5.117.0",
			}, nil
		},
		billingFn: func(_ context.Context, _ *url.URL, accessToken string, _ uuid.UUID) (*SunoOAuthBilling, error) {
			name := strings.TrimPrefix(accessToken, "jwt_for_")
			if f.refused[name] {
				return nil, &SunoUpstreamError{StatusCode: 401, Code: "unauthorized", Message: "token refused"}
			}
			return &SunoOAuthBilling{
				Tier: SunoTierPro,
				Billing: SunoAccountBilling{
					Credits: f.credits[name], IsPastDue: f.pastDue[name], FetchedAt: time.Now().UTC(),
				},
			}, nil
		},
	}
	uc, repo, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	f.uc, f.repo, f.state = uc, repo, state
	return f
}

// add imports an account named by its refresh token, in the status given,
// with a hundred credits. The import's JWT is dropped, so that the pool's
// go over it is what refreshes the session.
func (f *poolFixture) add(t *testing.T, name, status string) *SunoAccount {
	t.Helper()
	acc, err := f.uc.ImportAccount(superCtx(), SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: name, OAuthSessionID: "sess_1"},
	})
	if err != nil {
		t.Fatalf("import %s: %v", name, err)
	}
	if err := f.state.DeleteOAuthJWT(context.Background(), acc.ID); err != nil {
		t.Fatal(err)
	}
	if status != SunoAccountStatusActive {
		if err := f.repo.SetStatus(context.Background(), acc.ID, status, "as set"); err != nil {
			t.Fatal(err)
		}
	}
	f.credits[name] = 100
	return acc
}

func (f *poolFixture) account(t *testing.T, id uuid.UUID) *SunoAccount {
	t.Helper()
	a, err := f.repo.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// The pool says what Suno says about its accounts. An account with nothing
// to pay with is left alone until it has, one whose session works again is
// taken back, and one whose session is gone is put in error.
func TestMaintainPoolMakesThePoolSayWhatSunoSays(t *testing.T) {
	f := newPoolFixture(t)
	ctx := context.Background()
	// The import's JWT is dropped with every account, so that the pool's
	// go over it is what refreshes.
	healthy := f.add(t, "healthy", SunoAccountStatusActive)
	broke := f.add(t, "broke", SunoAccountStatusActive)
	f.credits["broke"] = 0
	owing := f.add(t, "owing", SunoAccountStatusActive)
	f.credits["owing"] = 0
	f.pastDue["owing"] = true
	healed := f.add(t, "healed", SunoAccountStatusError)
	gone := f.add(t, "gone", SunoAccountStatusActive)
	f.session["gone"] = &SunoUpstreamError{StatusCode: 401, Code: "session_revoked", Message: "token revoked", Revoked: true}
	off := f.add(t, "off", SunoAccountStatusDisabled)

	res, err := f.uc.MaintainPool(ctx)
	if err != nil {
		t.Fatalf("MaintainPool: %v", err)
	}
	if res.Checked != 5 || res.Recovered != 1 || res.Revoked != 1 || res.Cooled != 2 || res.Cleared != 0 {
		t.Fatalf("maintenance = %+v; want five looked at, one back, one revoked, two left alone", res)
	}

	if a := f.account(t, healthy.ID); a.Status != SunoAccountStatusActive || a.CooldownUntil != nil {
		t.Fatalf("healthy account = %s with cooldown until %v", a.Status, a.CooldownUntil)
	}
	for _, id := range []uuid.UUID{broke.ID, owing.ID} {
		a := f.account(t, id)
		if a.Status != SunoAccountStatusActive || a.CooldownUntil == nil || time.Until(*a.CooldownUntil) < 14*time.Minute {
			t.Fatalf("account = %s with cooldown until %v; want it left alone for a while", a.Status, a.CooldownUntil)
		}
	}
	if reason := f.account(t, owing.ID).CooldownReason; reason != cooldownPastDue {
		t.Fatalf("cooldown reason = %q; want it to say the account owes", reason)
	}
	if a := f.account(t, healed.ID); a.Status != SunoAccountStatusActive {
		t.Fatalf("healed account = %s; a session that works again takes it back", a.Status)
	}
	if a := f.account(t, gone.ID); a.Status != SunoAccountStatusError {
		t.Fatalf("revoked account = %s; want it in error", a.Status)
	}
	// The administrator's decision stands, and Suno is not asked.
	if a := f.account(t, off.ID); a.Status != SunoAccountStatusDisabled || f.asked["off"] != 1 {
		t.Fatalf("disabled account = %s, refreshed %d times; it should have been left alone", a.Status, f.asked["off"])
	}
	// What Suno said about the balances is kept where scheduling reads it.
	for _, c := range []struct {
		name string
		id   uuid.UUID
		want int32
	}{{"healthy", healthy.ID, 100}, {"broke", broke.ID, 0}, {"owing", owing.ID, 0}} {
		cached, err := f.state.GetBillingCache(ctx, c.id)
		if err != nil || cached == nil || cached.Billing == nil || cached.Billing.Credits != c.want {
			t.Fatalf("%s's billing cache = %+v, %v; want %d credits", c.name, cached, err, c.want)
		}
	}
}

// An account Studio refused tokens for stays in error though Clerk signs new
// ones: it is taken back only once Studio takes its token.
func TestMaintainPoolKeepsAnAccountStudioStillRefuses(t *testing.T) {
	f := newPoolFixture(t)
	ctx := context.Background()
	banned := f.add(t, "banned", SunoAccountStatusError)
	f.refused["banned"] = true
	res, err := f.uc.MaintainPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Recovered != 0 {
		t.Fatalf("maintenance = %+v; want nothing taken back", res)
	}
	if a := f.account(t, banned.ID); a.Status != SunoAccountStatusError {
		t.Fatalf("account = %s; Studio still refuses it", a.Status)
	}
	f.refused["banned"] = false
	if res, _ = f.uc.MaintainPool(ctx); res.Recovered != 1 {
		t.Fatalf("maintenance = %+v; want the account back once Studio takes it", res)
	}
}

// Credits again lift the pause that want of them set, and only that one.
func TestMaintainPoolLiftsAPauseOnlyWhenCreditsCameBack(t *testing.T) {
	f := newPoolFixture(t)
	ctx := context.Background()
	refilled := f.add(t, "refilled", SunoAccountStatusActive)
	until := time.Now().UTC().Add(10 * time.Minute)
	if err := f.repo.SetCooldown(ctx, refilled.ID, until, cooldownOutOfCredits); err != nil {
		t.Fatal(err)
	}
	rateLimited := f.add(t, "rate_limited", SunoAccountStatusActive)
	if err := f.repo.SetCooldown(ctx, rateLimited.ID, until, cooldownRateLimited); err != nil {
		t.Fatal(err)
	}
	stillBroke := f.add(t, "still_broke", SunoAccountStatusActive)
	f.credits["still_broke"] = 0
	if err := f.repo.SetCooldown(ctx, stillBroke.ID, until, cooldownOutOfCredits); err != nil {
		t.Fatal(err)
	}

	res, err := f.uc.MaintainPool(ctx)
	if err != nil {
		t.Fatalf("MaintainPool: %v", err)
	}
	if res.Cleared != 1 || res.Cooled != 1 {
		t.Fatalf("maintenance = %+v; want one pause lifted and one kept", res)
	}
	if a := f.account(t, refilled.ID); a.CooldownUntil != nil {
		t.Fatalf("refilled account: cooldown until %v; want it schedulable again", a.CooldownUntil)
	}
	if a := f.account(t, rateLimited.ID); a.CooldownUntil == nil || !a.CooldownUntil.Equal(until) {
		t.Fatalf("rate-limited account: cooldown until %v; a pause set for another reason runs its course", a.CooldownUntil)
	}
	if a := f.account(t, stillBroke.ID); a.CooldownUntil == nil || a.CooldownReason != cooldownOutOfCredits {
		t.Fatalf("broke account: cooldown until %v %q; want it still left alone", a.CooldownUntil, a.CooldownReason)
	}
}

// A session that cannot be had just now is no verdict on the account: it is
// neither taken back nor put in error, and its balance is not guessed at.
func TestMaintainPoolLeavesAnAccountAloneWhenTheSessionCannotBeHad(t *testing.T) {
	f := newPoolFixture(t)
	ctx := context.Background()
	flaky := f.add(t, "flaky", SunoAccountStatusActive)
	f.session["flaky"] = &SunoUpstreamError{StatusCode: 503, Code: "unavailable", Message: "try later"}
	stuck := f.add(t, "stuck", SunoAccountStatusError)
	f.session["stuck"] = &SunoUpstreamError{StatusCode: 503, Code: "unavailable", Message: "try later"}

	res, err := f.uc.MaintainPool(ctx)
	if err != nil {
		t.Fatalf("MaintainPool: %v", err)
	}
	if res.Checked != 2 || res.Recovered+res.Revoked+res.Cooled+res.Cleared != 0 {
		t.Fatalf("maintenance = %+v; want nothing decided about either account", res)
	}
	if a := f.account(t, flaky.ID); a.Status != SunoAccountStatusActive || a.CooldownUntil != nil {
		t.Fatalf("account = %s with cooldown %v; a failed refresh is no verdict", a.Status, a.CooldownUntil)
	}
	if a := f.account(t, stuck.ID); a.Status != SunoAccountStatusError {
		t.Fatalf("account = %s; only a session that works takes it back", a.Status)
	}
}

func TestMaintainPoolReReadsFreshStatusClearsAuthFailAndPreservesConcurrentCooldown(t *testing.T) {
	f := newPoolFixture(t)
	ctx := context.Background()

	// 1. Account recovered out of error clears suno_auth_fail in Redis.
	healed := f.add(t, "healed-auth", SunoAccountStatusError)
	_, _ = f.state.CountAuthFailure(ctx, healed.ID, time.Hour)
	_, _ = f.state.CountAuthFailure(ctx, healed.ID, time.Hour)

	// 2. Account that was out_of_credits when listed, but concurrently gets
	// rate_limited before billing finishes: rate_limited cooldown must NOT be wiped.
	raced := f.add(t, "raced-cooldown", SunoAccountStatusActive)
	until := time.Now().UTC().Add(10 * time.Minute)
	_ = f.repo.SetCooldown(ctx, raced.ID, until, cooldownOutOfCredits)

	// 3. Account disabled right before maintainAccount runs must be skipped.
	disabledMidRun := f.add(t, "disabled-mid-run", SunoAccountStatusActive)

	origBilling := f.uc.oauth.(*fakeSunoOAuthClient).billingFn
	f.uc.oauth.(*fakeSunoOAuthClient).billingFn = func(ctx context.Context, proxyURL *url.URL, accessToken string, accountID uuid.UUID) (*SunoOAuthBilling, error) {
		if accountID == raced.ID {
			// Concurrent request sets a fresh longer rate_limited cooldown.
			_ = f.repo.SetCooldown(ctx, raced.ID, until.Add(5*time.Minute), cooldownRateLimited)
		}
		return origBilling(ctx, proxyURL, accessToken, accountID)
	}

	// Simulate disabledMidRun being disabled after List() by disabling it right
	// before MaintainPool calls maintainAccount directly.
	_ = f.repo.SetStatus(ctx, disabledMidRun.ID, SunoAccountStatusDisabled, "admin disabled")
	var singleRes SunoPoolMaintenance
	if checked := f.uc.maintainAccount(ctx, disabledMidRun.ID, &singleRes); checked || singleRes.Checked != 0 {
		t.Fatalf("maintainAccount on freshly disabled account returned checked=%v res=%+v; want skipped", checked, singleRes)
	}

	res, err := f.uc.MaintainPool(ctx)
	if err != nil {
		t.Fatalf("MaintainPool: %v", err)
	}
	if res.Recovered != 1 || res.Cleared != 0 {
		t.Fatalf("MaintainPool = %+v; want Recovered=1, Cleared=0 (rate_limited must not be cleared)", res)
	}
	if f.state.authFail[healed.ID] != 0 {
		t.Fatalf("expected suno_auth_fail cleared on recovery, got %d", f.state.authFail[healed.ID])
	}
	if a := f.account(t, raced.ID); a.CooldownUntil == nil || a.CooldownReason != cooldownRateLimited {
		t.Fatalf("raced account cooldown = %v %q; want rate_limited preserved", a.CooldownUntil, a.CooldownReason)
	}
}
