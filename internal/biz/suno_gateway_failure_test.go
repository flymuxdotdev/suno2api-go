package biz

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// tokenErrProvider cannot hand out a token.
type tokenErrProvider struct {
	fakeTokenProvider
	err error
}

func (p *tokenErrProvider) AccessToken(context.Context, uuid.UUID) (string, *SunoAccount, error) {
	return "", nil, p.err
}

const okClip = `{"id":"clip-1","status":"submitted"}`

func syncAudio(rawKey string) SunoGatewayRequest {
	return SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		BearerToken: rawKey,
		Body:        []byte(`{"lyrics":"la la","style":"pop"}`),
		Route: &SunoGatewayRoute{
			Operation:    "generate",
			Capability:   SunoCapAudio,
			AffinityMode: AffinityNone,
			EmitsType:    SunoResourceClip,
		},
	}
}

func accountOf(t *testing.T, f *gatewayFixture, id uuid.UUID) *SunoAccount {
	t.Helper()
	a, err := f.accRepo.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("account: %v", err)
	}
	return a
}

func okDriver(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
	return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
}

func refuse(status int, body string) func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
	return func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{StatusCode: status, Body: []byte(body)}, nil
	}
}

// A token that could not be had just now is no reason to retire the
// account: it is left alone for a while and tried again.
func TestSunoGatewayTokenFailureCoolsTheAccountDown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		reason string
		want   time.Duration
	}{
		{"Clerk failed just now", fmt.Errorf("%w: clerk 503", ErrSunoTokenRefreshFailed), cooldownTokenRefresh, DefaultSunoTuning().CooldownTokenRefresh},
		{"the account's proxy cannot be used", ErrSunoProxyInvalid, cooldownProxyInvalid, DefaultSunoTuning().CooldownProxyInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGatewayFixture()
			rawKey, _ := f.addKey(t, "k1")
			acc := f.addAccount(t, "acc1", 1, "tok1")
			f.uc.tokens = &tokenErrProvider{err: tc.err}
			f.driver.fn = okDriver

			before := f.uc.now()
			f.uc.Handle(context.Background(), syncAudio(rawKey))
			got := accountOf(t, f, acc.ID)
			if got.Status != SunoAccountStatusActive {
				t.Fatalf("the account was set to %s for a fault that may pass", got.Status)
			}
			if got.CooldownUntil == nil || got.CooldownReason != tc.reason {
				t.Fatalf("cooldown = %v %q; want one with reason %q", got.CooldownUntil, got.CooldownReason, tc.reason)
			}
			if left := got.CooldownUntil.Sub(before); left < tc.want || left > tc.want+time.Minute {
				t.Fatalf("cooldown lasts %s; want about %s", left, tc.want)
			}
		})
	}
}

func TestSunoGatewayLeavesTheAccountAloneForFaultsNotItsOwn(t *testing.T) {
	revoked := fmt.Errorf("%w: %w: %w", ErrSunoTokenRevoked, ErrSunoTokenRefreshFailed, errors.New("session revoked"))
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"a revoked session, which the token provider already recorded", revoked},
		{"a database error", errors.New("pq: connection reset")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGatewayFixture()
			rawKey, _ := f.addKey(t, "k1")
			acc := f.addAccount(t, "acc1", 1, "tok1")
			f.uc.tokens = &tokenErrProvider{err: tc.err}
			f.driver.fn = okDriver

			f.uc.Handle(context.Background(), syncAudio(rawKey))
			got := accountOf(t, f, acc.ID)
			if got.Status != SunoAccountStatusActive || got.CooldownUntil != nil {
				t.Fatalf("account = %s with cooldown %v; it should be as it was", got.Status, got.CooldownUntil)
			}
		})
	}
}

// Studio refusing a freshly signed token can be a hiccup. The account is
// retired on the third in a row, and not before.
func TestSunoGatewayStudio401Strikes(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc1", 1, "tok1")
	f.tokens.refresh[acc.ID] = "fresh-tok"
	threshold := f.uc.tuning.TokenRefusalThreshold
	calls := 0
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		calls++
		return &SunoUpstreamResponse{StatusCode: http.StatusUnauthorized, Body: []byte(`{"error":"invalid token","code":"unauthorized"}`)}, nil
	}
	ctx := context.Background()

	for strike := 1; strike < threshold; strike++ {
		resp := f.uc.Handle(ctx, syncAudio(rawKey))
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), SunoCodePoolUnavailable) {
			t.Fatalf("strike %d: status = %d body = %s; upstream 401 must be sanitized as 503 %s", strike, resp.StatusCode, resp.Body, SunoCodePoolUnavailable)
		}
		if got := accountOf(t, f, acc.ID); got.Status != SunoAccountStatusActive {
			t.Fatalf("strike %d: the account was already set to %s", strike, got.Status)
		}
	}
	if f.tokens.forced != threshold-1 {
		t.Fatalf("each 401 should force one refresh: forced = %d", f.tokens.forced)
	}

	f.uc.Handle(ctx, syncAudio(rawKey))
	if got := accountOf(t, f, acc.ID); got.Status != SunoAccountStatusError {
		t.Fatalf("after %d refusals in a row the account is %s; want error", threshold, got.Status)
	}

	// A retired account is not tried again.
	before := calls
	resp := f.uc.Handle(ctx, syncAudio(rawKey))
	if calls != before || resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), SunoCodePoolUnavailable) {
		t.Fatalf("status = %d body = %s calls = %d (were %d); the retired account should be left alone", resp.StatusCode, resp.Body, calls, before)
	}
}

func TestSunoGatewayAuthStrikesAreConsecutive(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc1", 1, "tok1")
	f.tokens.refresh[acc.ID] = "fresh-tok"
	refusing := true
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if refusing {
			return &SunoUpstreamResponse{StatusCode: http.StatusUnauthorized, Body: []byte(`{"error":"invalid token"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}
	ctx := context.Background()
	refuse := func() { f.uc.Handle(ctx, syncAudio(rawKey)) }

	refuse()
	refuse()
	refusing = false
	f.uc.Handle(ctx, syncAudio(rawKey))
	refusing = true
	refuse()
	refuse()
	if got := accountOf(t, f, acc.ID); got.Status != SunoAccountStatusActive {
		t.Fatalf("a success in between should start the count again; the account is %s", got.Status)
	}
	refuse()
	if got := accountOf(t, f, acc.ID); got.Status != SunoAccountStatusError {
		t.Fatalf("three in a row should retire the account; it is %s", got.Status)
	}
}

func TestSunoAccountCooldownIsOnlyExtended(t *testing.T) {
	f := newGatewayFixture()
	acc := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	base := f.uc.now()

	long := base.Add(15 * time.Minute)
	if err := f.accRepo.SetCooldown(ctx, acc.ID, long, cooldownOutOfCredits); err != nil {
		t.Fatal(err)
	}
	// A shorter one arriving late, as one does when two requests listed the
	// account before either had answered, must not cut it short.
	if err := f.accRepo.SetCooldown(ctx, acc.ID, base.Add(time.Minute), cooldownUpstream); err != nil {
		t.Fatal(err)
	}
	if got := accountOf(t, f, acc.ID); !got.CooldownUntil.Equal(long) || got.CooldownReason != cooldownOutOfCredits {
		t.Fatalf("cooldown = %v %q; want it kept at %v %q", got.CooldownUntil, got.CooldownReason, long, cooldownOutOfCredits)
	}

	longer := base.Add(25 * time.Minute)
	if err := f.accRepo.SetCooldown(ctx, acc.ID, longer, cooldownProxyInvalid); err != nil {
		t.Fatal(err)
	}
	if got := accountOf(t, f, acc.ID); !got.CooldownUntil.Equal(longer) || got.CooldownReason != cooldownProxyInvalid {
		t.Fatalf("cooldown = %v %q; want it extended to %v %q", got.CooldownUntil, got.CooldownReason, longer, cooldownProxyInvalid)
	}
}

// `disabled` is the administrator's. Whatever automation was about to write
// over it waits: the failure is still counted and described, but only an
// active account is set to error.
func TestSunoGatewayAutomationLeavesADisabledAccountAlone(t *testing.T) {
	f := newGatewayFixture()
	acc := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	if err := f.accRepo.SetStatus(ctx, acc.ID, SunoAccountStatusDisabled, ""); err != nil {
		t.Fatal(err)
	}

	f.uc.applyAccountEffect(ctx, acc, SunoGatewayRoute{Operation: "generate"}, &SunoFailoverError{Effect: EffectMarkError, Message: "credentials could not be read"})
	if err := f.accRepo.RecordRefreshFailure(ctx, acc.ID, true, "invalid_grant"); err != nil {
		t.Fatal(err)
	}
	got := accountOf(t, f, acc.ID)
	if got.Status != SunoAccountStatusDisabled {
		t.Fatalf("account = %s %q; the administrator's disabled should have been kept", got.Status, got.StatusMessage)
	}
	if got.RefreshFailureCount != 1 {
		t.Fatalf("the failure should still have been counted: %d", got.RefreshFailureCount)
	}

	// An account in error keeps the message that put it there.
	if err := f.accRepo.SetStatus(ctx, acc.ID, SunoAccountStatusActive, ""); err != nil {
		t.Fatal(err)
	}
	if applied, err := f.accRepo.MarkError(ctx, acc.ID, "first reason"); err != nil || !applied {
		t.Fatalf("MarkError = %v, %v", applied, err)
	}
	if applied, err := f.accRepo.MarkError(ctx, acc.ID, "second reason"); err != nil || applied {
		t.Fatalf("MarkError on an account already in error = %v, %v; want it left alone", applied, err)
	}
	if got := accountOf(t, f, acc.ID); got.StatusMessage != "first reason" {
		t.Fatalf("message = %q; want the first reason kept", got.StatusMessage)
	}
}

// The words are Studio's own for an account whose plan does not offer the
// operation (2026-11-26). The account is healthy, so it is neither cooled
// nor failed: the operation is simply not sent there again.
func TestSunoGatewayRemembersAnOperationThePlanLacks(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc1 := f.addAccount(t, "acc1", 1, "tok1")
	acc2 := f.addAccount(t, "acc2", 2, "tok2")

	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		if req.Account.ID == acc1.ID {
			return &SunoUpstreamResponse{StatusCode: http.StatusForbidden, Body: []byte(`{"error":"This feature isn't available on your current plan. (User does not have access to this feature.)","code":"forbidden"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}
	ctx := context.Background()

	if resp := f.uc.Handle(ctx, syncAudio(rawKey)); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s; the next account should have been tried", resp.StatusCode, resp.Body)
	}
	if len(tried) != 2 || tried[0] != acc1.ID || tried[1] != acc2.ID {
		t.Fatalf("tried %v; want the first account, then the second", tried)
	}
	if got := accountOf(t, f, acc1.ID); got.Status != SunoAccountStatusActive || got.CooldownUntil != nil {
		t.Fatalf("the first account = %s with cooldown %v; a plan restriction is not a fault", got.Status, got.CooldownUntil)
	}
	if ops, _ := f.stateRepo.UnsupportedOperations(ctx, acc1.ID); len(ops) != 1 || ops[0] != "generate" {
		t.Fatalf("remembered unsupported operations = %v; want generate", ops)
	}

	tried = nil
	f.uc.Handle(ctx, syncAudio(rawKey))
	if len(tried) != 1 || tried[0] != acc2.ID {
		t.Fatalf("tried %v; the first account should have been left out", tried)
	}
}

func TestSunoGatewaySchedulesOptimisticallyDespiteStaleCreditCache(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc1 := f.addAccount(t, "acc1", 1, "tok1")
	acc2 := f.addAccount(t, "acc2", 2, "tok2")
	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}
	ctx := context.Background()

	// Credit cache alone does not block scheduling: acc1 is scheduled optimistically
	// when not cooled down in Postgres.
	if err := f.stateRepo.SetBillingCache(ctx, acc1.ID, &SunoAccountCachedBilling{Billing: &SunoAccountBilling{Credits: 0}}, 0); err != nil {
		t.Fatal(err)
	}
	f.uc.Handle(ctx, syncAudio(rawKey))
	if len(tried) != 1 || tried[0] != acc1.ID {
		t.Fatalf("tried %v; uncooled account should be scheduled optimistically even with 0-credit cache", tried)
	}

	// Once cooled down in Postgres for out_of_credits / past_due, scheduling skips it.
	if err := f.accRepo.SetCooldown(ctx, acc1.ID, f.uc.now().Add(time.Minute), cooldownOutOfCredits); err != nil {
		t.Fatal(err)
	}
	tried = nil
	f.uc.Handle(ctx, syncAudio(rawKey))
	if len(tried) != 1 || tried[0] != acc2.ID {
		t.Fatalf("tried %v; cooled account should be skipped in favor of acc2", tried)
	}

	if err := f.accRepo.SetCooldown(ctx, acc2.ID, f.uc.now().Add(time.Minute), cooldownPastDue); err != nil {
		t.Fatal(err)
	}
	tried = nil
	resp := f.uc.Handle(ctx, syncAudio(rawKey))
	if len(tried) != 0 || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d tried %v; past-due cooled account should be skipped too", resp.StatusCode, tried)
	}
}

// An answer the driver made itself is not Suno's: another account would be
// told the same, and none of them is at fault.
func TestSunoGatewayOwnFailureIsNotHeldAgainstTheAccount(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	calls := 0
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		calls++
		return &SunoUpstreamResponse{StatusCode: http.StatusServiceUnavailable, Body: []byte(`{"error":"Upstream requires CAPTCHA but captcha solver is disabled","code":"captcha_required"}`)}, nil
	}

	resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), SunoCodePoolUnavailable) {
		t.Fatalf("status = %d body = %s; captcha failure should converge to 503 %s", resp.StatusCode, resp.Body, SunoCodePoolUnavailable)
	}
	if calls != 1 {
		t.Fatalf("the driver was asked %d times; no other account should have been tried", calls)
	}
	if got := accountOf(t, f, acc1.ID); got.CooldownUntil != nil || got.Status != SunoAccountStatusActive || got.FailureCount != 0 {
		t.Fatalf("account = %s, cooldown %v, failures %d; nothing should have been held against it", got.Status, got.CooldownUntil, got.FailureCount)
	}
}

func TestSunoGatewayClientErrorIsNotHeldAgainstTheAccount(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc1", 1, "tok1")
	f.driver.fn = refuse(http.StatusBadRequest, `{"error":"end_s must be greater than start_s","code":"invalid_request"}`)

	resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d; the client's error should reach the client", resp.StatusCode)
	}
	if got := accountOf(t, f, acc.ID); got.CooldownUntil != nil || got.FailureCount != 0 {
		t.Fatalf("cooldown %v, failures %d; the client's error is not the account's", got.CooldownUntil, got.FailureCount)
	}
}

// asyncFixture wires the pipeline so that generations are submitted in the
// background, and returns the queue the submit task lands in.
func asyncFixture(t *testing.T) (*gatewayFixture, string, *SunoAccount, *memSunoClipRepo, *memSunoTaskRepo, *memSunoClipQueue) {
	t.Helper()
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc1", 1, "tok1")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
	return f, rawKey, acc, clipRepo, taskRepo, queue
}

func enqueueAsync(f *gatewayFixture, rawKey string) *SunoGatewayResponse {
	req := syncAudio(rawKey)
	req.Route.TracksAsyncClip = true
	return f.uc.Handle(context.Background(), req)
}

// A solver or a store that failed just now may work in a minute: nothing has
// reached Suno, so the task is put back until its deadline instead of the
// task being failed, and the account is not held responsible.
func TestAsyncSubmitWaitsOutTheGatewaysOwnHiccup(t *testing.T) {
	f, rawKey, acc, clipRepo, taskRepo, queue := asyncFixture(t)
	calls := 0
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		calls++
		if calls == 1 {
			return &SunoUpstreamResponse{StatusCode: http.StatusServiceUnavailable, Body: []byte(`{"error":"Failed to solve upstream CAPTCHA","code":"captcha_solve_failed"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-1","status":"submitted"}`)}, nil
	}
	ctx := context.Background()

	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
	}
	payload := queue.submits[0]
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v; a hiccup is waited out, not handed to the worker's retries", err)
	}
	if len(queue.submits) != 2 || queue.submits[1].Attempt != payload.Attempt+1 || !queue.submits[1].DeadlineAt.Equal(payload.DeadlineAt) {
		t.Fatalf("submits = %+v; want the task put back once, as its next attempt under the same deadline", queue.submits)
	}
	task, err := taskRepo.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamSubmitted {
		t.Fatalf("task = %+v, %v; it should still be waiting to be submitted", task, err)
	}
	if got := accountOf(t, f, acc.ID); got.CooldownUntil != nil || got.Status != SunoAccountStatusActive {
		t.Fatalf("account = %s with cooldown %v; the gateway's hiccup is not its fault", got.Status, got.CooldownUntil)
	}

	if err := f.uc.SubmitClip(ctx, queue.submits[1]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if clip, err := clipRepo.GetByClipID(ctx, "up-1"); err != nil || clip.TaskID == nil || *clip.TaskID != payload.TaskID {
		t.Fatalf("clip = %+v, %v; want real clip up-1 linked to task", clip, err)
	}
}

// The deadline is where the waiting ends: near it the task is handed back,
// and the delivery that follows closes the task as timed out.
func TestAsyncSubmitStopsWaitingAtItsDeadline(t *testing.T) {
	f, rawKey, _, _, taskRepo, queue := asyncFixture(t)
	f.driver.fn = refuse(http.StatusServiceUnavailable, `{"error":"Failed to solve upstream CAPTCHA","code":"captcha_solve_failed"}`)
	ctx := context.Background()

	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
	}
	payload := queue.submits[0]
	payload.DeadlineAt = time.Now().Add(5 * time.Second)
	if err := f.uc.SubmitClip(ctx, payload); err == nil {
		t.Fatal("near its deadline the task should be handed back to the worker's retries")
	}
	if len(queue.submits) != 1 {
		t.Fatalf("submits = %d; nothing should have been put back so close to the deadline", len(queue.submits))
	}

	payload.DeadlineAt = time.Now().Add(-time.Second)
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	task, _ := taskRepo.Get(ctx, payload.TaskID)
	if task.Status != ClipUpstreamUnknown || task.ErrorStage != ClipErrStageSubmitTimeout {
		t.Fatalf("task = %+v; want it closed as submit_timeout", task)
	}
}

// A generation Suno answered is never asked for again. When the gateway
// cannot record it, the bookkeeping is tried again, and the task is then
// given up as unknown, which claims neither success nor failure.
func TestAsyncSubmitGivesUpAsUnknownWhenItCannotRecordTheClip(t *testing.T) {
	f, rawKey, acc, clipRepo, taskRepo, queue := asyncFixture(t)
	f.driver.fn = refuse(http.StatusOK, `{"id":"up-1","status":"submitted"}`)
	ctx := context.Background()

	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
	}
	payload := queue.submits[0]

	// A clip write that fails twice still goes through on the third try.
	clipRepo.bindErrs = sunoBindAttempts - 1
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if clip, err := clipRepo.GetByClipID(ctx, "up-1"); err != nil || clip.UpstreamStatus != ClipUpstreamSubmitted {
		t.Fatalf("clip = %+v, %v; want it stored on the try that got through", clip, err)
	}

	// One that never gets through leaves the task unknown, and Suno is not
	// asked for the song twice.
	next := enqueueAsync(f, rawKey)
	if next.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", next.StatusCode, next.Body)
	}
	payload = queue.submits[1]
	clipRepo.bindErrs = sunoBindAttempts
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	task, _ := taskRepo.Get(ctx, payload.TaskID)
	if task.Status != ClipUpstreamUnknown || task.ErrorStage != ClipErrStageSubmitUnknown || strings.Contains(task.ErrorMessage, "storage is down") || task.ErrorMessage == "" {
		t.Fatalf("task = %+v; want it unknown with sanitized client message", task)
	}
	if entry, _ := f.logRepo.GetByRequestID(ctx, payload.RequestID); entry == nil || entry.Status != UsageStatusFailed || !strings.Contains(entry.ErrorMessage, "storage is down") {
		t.Fatalf("usage log = %+v; want failed with raw admin error detail", entry)
	}
	if got := accountOf(t, f, acc.ID); got.Status != SunoAccountStatusActive {
		t.Fatalf("account = %s; the gateway's storage is not its fault", got.Status)
	}
}

// A solver that is off will not come back by itself: the task is failed
// with the reason, and the account is still not held responsible.
func TestAsyncSubmitFailsCleanlyWhenCaptchaIsOff(t *testing.T) {
	f, rawKey, acc, _, taskRepo, queue := asyncFixture(t)
	f.driver.fn = refuse(http.StatusServiceUnavailable, `{"error":"Upstream requires CAPTCHA but captcha solver is disabled","code":"captcha_required"}`)

	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
	}
	payload := queue.submits[0]
	if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	task, _ := taskRepo.Get(context.Background(), payload.TaskID)
	if task.Status != ClipUpstreamError || !strings.Contains(task.ErrorMessage, "captcha solver is disabled") {
		t.Fatalf("task = %+v; want it failed with the driver's reason", task)
	}
	if got := accountOf(t, f, acc.ID); got.CooldownUntil != nil || got.Status != SunoAccountStatusActive {
		t.Fatalf("account = %s with cooldown %v; nothing should have been held against it", got.Status, got.CooldownUntil)
	}
}

func TestExecuteAttempt401RefreshFailureNotChargedAsAuthStrike(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc1", 1, "tok1")
	// ForceRefreshAccessToken fails with a transient refresh error (not a rejected fresh token).
	f.tokens.forceErr = ErrSunoTokenRefreshFailed
	f.driver.fn = refuse(http.StatusUnauthorized, `{"error":"unauthorized"}`)

	f.uc.Handle(context.Background(), syncAudio(rawKey))

	// Must NOT have incremented auth strike counter (which would misattribute a
	// transient refresh error as a 401 auth strike).
	if strikes := f.stateRepo.authFail[acc.ID]; strikes != 0 {
		t.Fatalf("authFail = %d; transient ForceRefreshAccessToken error must not count as auth strike", strikes)
	}
	if got := accountOf(t, f, acc.ID); got.Status != SunoAccountStatusActive || got.CooldownUntil == nil {
		t.Fatalf("account = status:%s cooldown:%v; want active + cooldown from classifyTokenFailure(ErrSunoTokenRefreshFailed)", got.Status, got.CooldownUntil)
	}
}

func TestPlan403OnMaxModeDoesNotBlockNormalGenerate(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc1 := f.addAccount(t, "free-acc", 1, "tok1")
	acc2 := f.addAccount(t, "pro-acc", 2, "tok2")

	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		if req.Account.ID == acc1.ID && strings.Contains(string(req.Body), `"max_mode":true`) {
			return &SunoUpstreamResponse{
				StatusCode: http.StatusForbidden,
				Body:       []byte(`{"error":"This feature isn't available on your current plan.","code":"forbidden"}`),
			}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}
	ctx := context.Background()

	maxReq := syncAudio(rawKey)
	maxReq.Body = []byte(`{"description":"test","max_mode":true}`)
	maxReq.Route.MaxMode = true
	if resp := f.uc.Handle(ctx, maxReq); resp.StatusCode != http.StatusOK {
		t.Fatalf("max_mode status = %d body = %s; want 200 after failover", resp.StatusCode, resp.Body)
	}
	if ops, _ := f.stateRepo.UnsupportedOperations(ctx, acc1.ID); len(ops) != 1 || ops[0] != "max_mode" {
		t.Fatalf("unsupported ops on acc1 = %v; want only [max_mode], never [generate]", ops)
	}

	// Normal generation must still schedule acc1 first.
	tried = nil
	if resp := f.uc.Handle(ctx, syncAudio(rawKey)); resp.StatusCode != http.StatusOK {
		t.Fatalf("normal generate status = %d body = %s", resp.StatusCode, resp.Body)
	}
	if len(tried) != 1 || tried[0] != acc1.ID {
		t.Fatalf("normal generate tried %v; want [acc1] (not blocked by max_mode 403)", tried)
	}

	// Subsequent max_mode request skips acc1 and goes straight to acc2.
	tried = nil
	if resp := f.uc.Handle(ctx, maxReq); resp.StatusCode != http.StatusOK {
		t.Fatalf("second max_mode status = %d body = %s", resp.StatusCode, resp.Body)
	}
	if len(tried) != 1 || tried[0] != acc2.ID {
		t.Fatalf("second max_mode tried %v; want [acc2]", tried)
	}

	// Multi-modifier 403 (max_mode + duration) blocks each optional modifier
	// without blocking normal "generate" so repeated 403s do not loop.
	acc3 := f.addAccount(t, "free-acc-2", 0, "tok3")
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == acc3.ID {
			return &SunoUpstreamResponse{
				StatusCode: http.StatusForbidden,
				Body:       []byte(`{"error":"This feature isn't available on your current plan.","code":"forbidden"}`),
			}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}
	comboReq := syncAudio(rawKey)
	comboReq.Route.MaxMode = true
	comboReq.Route.HasDuration = true
	if resp := f.uc.Handle(ctx, comboReq); resp.StatusCode != http.StatusOK {
		t.Fatalf("combo status = %d body = %s", resp.StatusCode, resp.Body)
	}
	ops3, _ := f.stateRepo.UnsupportedOperations(ctx, acc3.ID)
	if !slices.Contains(ops3, "max_mode") || !slices.Contains(ops3, "custom_duration") || slices.Contains(ops3, "generate") {
		t.Fatalf("multi-modifier 403 recorded %v; want [max_mode custom_duration] without generate", ops3)
	}
}

func TestSyncRouteSanitizesUpstreamAccountFaults(t *testing.T) {
	cases := []struct {
		name           string
		upstreamStatus int
		upstreamBody   string
		wantStatus     int
		wantCode       string
		forbidSubstr   string
	}{
		{
			name:           "upstream 401 session expired",
			upstreamStatus: http.StatusUnauthorized,
			upstreamBody:   `{"error":"invalid token","code":"unauthorized"}`,
			wantStatus:     http.StatusServiceUnavailable,
			wantCode:       SunoCodePoolUnavailable,
			forbidSubstr:   "invalid token",
		},
		{
			name:           "upstream 402 out of credits",
			upstreamStatus: http.StatusPaymentRequired,
			upstreamBody:   `{"error":"Insufficient credits remaining","code":"payment_required"}`,
			wantStatus:     http.StatusServiceUnavailable,
			wantCode:       SunoCodePoolUnavailable,
			forbidSubstr:   "credit",
		},
		{
			name:           "upstream 429 rate limited",
			upstreamStatus: http.StatusTooManyRequests,
			upstreamBody:   `{"error":"rate limit exceeded"}`,
			wantStatus:     http.StatusServiceUnavailable,
			wantCode:       SunoCodePoolUnavailable,
			forbidSubstr:   "rate limit",
		},
		{
			name:           "client 422 moderation error still passes through",
			upstreamStatus: http.StatusUnprocessableEntity,
			upstreamBody:   `{"error":"Prompt flagged by moderation","code":"content_rejected"}`,
			wantStatus:     http.StatusUnprocessableEntity,
			wantCode:       "content_rejected",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGatewayFixture()
			rawKey, _ := f.addKey(t, "k1")
			f.addAccount(t, "acc1", 1, "tok1")
			f.driver.fn = refuse(tc.upstreamStatus, tc.upstreamBody)

			resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d body = %s; want %d", resp.StatusCode, resp.Body, tc.wantStatus)
			}
			if !strings.Contains(string(resp.Body), tc.wantCode) {
				t.Fatalf("body = %s; want code %q", resp.Body, tc.wantCode)
			}
			if tc.forbidSubstr != "" && strings.Contains(strings.ToLower(string(resp.Body)), tc.forbidSubstr) {
				t.Fatalf("body = %s; leaked forbidden substring %q", resp.Body, tc.forbidSubstr)
			}
		})
	}
}
