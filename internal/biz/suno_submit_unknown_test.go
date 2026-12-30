package biz

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// submitUnknownFixture queues one generation and returns what SubmitClip
// needs, with a driver that answers per account.
type submitUnknownFixture struct {
	f       *gatewayFixture
	tasks   *memSunoTaskRepo
	queue   *memSunoClipQueue
	payload SunoSubmitClipPayload

	mu    sync.Mutex
	calls map[uuid.UUID]int
}

func newSubmitUnknownFixture(t *testing.T, failoverAttempts int, answer func(acc *SunoAccount) *SunoUpstreamResponse, accounts ...string) (*submitUnknownFixture, []*SunoAccount) {
	t.Helper()
	f := newGatewayFixture()
	if failoverAttempts > 0 {
		tuning := DefaultSunoTuning()
		tuning.FailoverAttempts = failoverAttempts
		f.uc.UseTuning(tuning)
	}
	clips := newMemSunoClipRepo()
	tasks := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, tasks, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	rawKey, _ := f.addKey(t, "k-"+t.Name())
	accs := make([]*SunoAccount, 0, len(accounts))
	for i, name := range accounts {
		accs = append(accs, f.addAccount(t, name, i+1, "tok-"+name))
	}
	sf := &submitUnknownFixture{f: f, tasks: tasks, queue: queue, calls: map[uuid.UUID]int{}}
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		sf.mu.Lock()
		sf.calls[req.Account.ID]++
		sf.mu.Unlock()
		return answer(req.Account), nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"test song","model":"v6"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			Model:           "v6",
			RequiredModel:   StudioModelV6,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusOK || len(queue.submits) != 1 {
		t.Fatalf("enqueue = %d submits=%d; want 200 with 1 submit", resp.StatusCode, len(queue.submits))
	}
	sf.payload = queue.submits[0]
	sf.payload.DeadlineAt = time.Now().Add(30 * time.Minute)
	return sf, accs
}

func (sf *submitUnknownFixture) totalCalls() int {
	sf.mu.Lock()
	defer sf.mu.Unlock()
	n := 0
	for _, c := range sf.calls {
		n += c
	}
	return n
}

func submitUnknownAnswer() *SunoUpstreamResponse {
	return &SunoUpstreamResponse{
		StatusCode: http.StatusBadGateway,
		Body:       []byte(`{"error":"Suno accepted the generation but its answer could not be read","code":"` + SunoCodeSubmitUnknown + `"}`),
	}
}

func acceptedAnswer() *SunoUpstreamResponse {
	return &SunoUpstreamResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        []byte(`{"id":"up-1","status":"submitted","clip_ids":["up-1","up-2"]}`),
	}
}

func assertAccountUntouched(t *testing.T, f *gatewayFixture, id uuid.UUID) {
	t.Helper()
	got, err := f.accRepo.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("get account: %v", err)
	}
	if got.CooldownUntil != nil || got.FailureCount != 0 {
		t.Fatalf("account held to a charged answer: cooldown=%v failures=%d", got.CooldownUntil, got.FailureCount)
	}
}

func TestLeasedSubmitFailsOverOnSubmitUnknown(t *testing.T) {
	var accs []*SunoAccount
	sf, accs := newSubmitUnknownFixture(t, 2, func(acc *SunoAccount) *SunoUpstreamResponse {
		if acc.ID == accs[0].ID {
			return submitUnknownAnswer()
		}
		return acceptedAnswer()
	}, "a", "b")
	ctx := WithDeliveryLease(t.Context(), &BackgroundJob{ID: uuid.New(), Token: "owner"})
	if err := sf.f.uc.SubmitClip(ctx, sf.payload); err != nil {
		t.Fatal(err)
	}
	task, err := sf.tasks.Get(ctx, sf.payload.TaskID)
	if err != nil || task.Status != ClipUpstreamQueued || sf.totalCalls() != 2 {
		t.Fatalf("expected failover to healthy account on submit_unknown: task=%+v err=%v calls=%d", task, err, sf.totalCalls())
	}
}

func TestInterruptedSubmitRetriesCleanlyAfterCrash(t *testing.T) {
	var attempt int
	sf, _ := newSubmitUnknownFixture(t, 2, func(*SunoAccount) *SunoUpstreamResponse {
		attempt++
		if attempt == 1 {
			panic("worker crash")
		}
		return acceptedAnswer()
	}, "account")
	ctx := t.Context()
	func() {
		defer func() {
			if recover() != "worker crash" {
				t.Fatal("expected simulated crash")
			}
		}()
		_ = sf.f.uc.SubmitClip(ctx, sf.payload)
	}()
	sf.payload.Attempt++
	if err := sf.f.uc.SubmitClip(ctx, sf.payload); err != nil {
		t.Fatal(err)
	}
	task, err := sf.tasks.Get(ctx, sf.payload.TaskID)
	if err != nil || task.Status != ClipUpstreamQueued || sf.totalCalls() != 2 {
		t.Fatalf("expected clean retry after worker crash before IsSubmitted: task=%+v err=%v calls=%d", task, err, sf.totalCalls())
	}
}

func TestClassifySubmitUnknownFailsOverAndCoolsDown(t *testing.T) {
	fe := classifyUpstreamParts(http.StatusBadGateway, SunoCodeSubmitUnknown, "answer could not be read")
	if fe.Scope != ScopeAccount || fe.Action != ActionFailover || fe.Effect != EffectCooldown || fe.CooldownReason != cooldownUpstream || !fe.RetryableLater || !fe.CountsAgainstAccount() {
		t.Fatalf("submit_unknown = %+v; want ScopeAccount/ActionFailover/EffectCooldown(upstream_error)/RetryableLater=true", fe)
	}
}

func TestUnleasedSubmitFailsOverToHealthyAccountOnSubmitUnknown(t *testing.T) {
	var accs []*SunoAccount
	sf, accs := newSubmitUnknownFixture(t, 0, func(acc *SunoAccount) *SunoUpstreamResponse {
		if acc.ID == accs[0].ID {
			return submitUnknownAnswer()
		}
		return acceptedAnswer()
	}, "acc-unknown", "acc-ok")

	if err := sf.f.uc.SubmitClip(context.Background(), sf.payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if got := sf.totalCalls(); got != 2 {
		t.Fatalf("attempts = %d; want 2 (fail over from submit_unknown to healthy account)", got)
	}
	task, err := sf.tasks.Get(context.Background(), sf.payload.TaskID)
	if err != nil || task.Status != ClipUpstreamQueued {
		t.Fatalf("task = %+v err=%v; want queued on healthy account", task, err)
	}
	badAcc, err := sf.f.accRepo.Get(context.Background(), accs[0].ID)
	if err != nil || badAcc.CooldownUntil == nil {
		t.Fatalf("expected failed account cooled down: acc=%+v err=%v", badAcc, err)
	}
}

func TestAsyncSubmitUnknownCapsRoundFailoverAndRequeuesWithinDeadline(t *testing.T) {
	sf, _ := newSubmitUnknownFixture(t, 3, func(*SunoAccount) *SunoUpstreamResponse {
		return submitUnknownAnswer()
	}, "a1", "a2", "a3", "a4", "a5", "a6")

	if err := sf.f.uc.SubmitClip(context.Background(), sf.payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if got := sf.totalCalls(); got != 3 {
		t.Fatalf("attempts = %d; want 3 (capped by FailoverAttempts per round)", got)
	}
	if len(sf.queue.submits) != 2 {
		t.Fatalf("submits = %d; want delayed requeue within deadline", len(sf.queue.submits))
	}
}

func TestAsyncSubmitRateLimitThenUnknownRequeuesWithinDeadline(t *testing.T) {
	var accs []*SunoAccount
	sf, accs := newSubmitUnknownFixture(t, 2, func(acc *SunoAccount) *SunoUpstreamResponse {
		if acc.ID == accs[0].ID {
			return &SunoUpstreamResponse{StatusCode: http.StatusTooManyRequests, Body: []byte(`{"error":"rate limited"}`)}
		}
		return submitUnknownAnswer()
	}, "acc-429", "acc-unknown", "acc-spare")

	if err := sf.f.uc.SubmitClip(context.Background(), sf.payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if got := sf.totalCalls(); got != 2 {
		t.Fatalf("attempts = %d; want 2 (round capped at FailoverAttempts=2)", got)
	}
	if len(sf.queue.submits) != 2 {
		t.Fatalf("submits = %d; want requeue within deadline to try spare account", len(sf.queue.submits))
	}
}

func TestAsyncSubmitCancelledContextRedeliversCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var accs []*SunoAccount
	sf, accs := newSubmitUnknownFixture(t, 0, func(acc *SunoAccount) *SunoUpstreamResponse {
		if acc.ID == accs[0].ID {
			cancel()
			return submitUnknownAnswer()
		}
		return acceptedAnswer()
	}, "acc-unknown", "acc-cancelled")

	if err := sf.f.uc.SubmitClip(ctx, sf.payload); !errors.Is(err, context.Canceled) {
		t.Fatalf("SubmitClip = %v; want context.Canceled so queue redelivers cleanly", err)
	}
	task, err := sf.tasks.Get(context.Background(), sf.payload.TaskID)
	if err != nil || task.Status != ClipUpstreamSubmitted {
		t.Fatalf("task = %+v err=%v; want submitted (retryable on redelivery)", task, err)
	}
}

func TestAsyncSubmitUnknownRequeuesAcrossDeliveryBeforeDeadline(t *testing.T) {
	sf, _ := newSubmitUnknownFixture(t, 1, func(*SunoAccount) *SunoUpstreamResponse {
		return submitUnknownAnswer()
	}, "acc-unknown")

	if err := sf.f.uc.SubmitClip(context.Background(), sf.payload); err != nil {
		t.Fatalf("SubmitClip = %v; want nil after requeue", err)
	}
	if got := sf.totalCalls(); got != 1 {
		t.Fatalf("attempts = %d; want 1", got)
	}
	if len(sf.queue.submits) != 2 {
		t.Fatalf("submits = %d; want requeue before deadline", len(sf.queue.submits))
	}
}

func TestFailoverChargedAttemptsShareBudget(t *testing.T) {
	preview := &SunoFailoverError{Scope: ScopeAccountCapability, Action: ActionFailover, UpstreamCode: SunoCodePreviewUnresolved}
	auth := &SunoFailoverError{Scope: ScopeAccount, Action: ActionFailover, Effect: EffectAuthStrike}
	cases := []struct {
		name    string
		answers []*SunoFailoverError
		want    int
	}{
		{"all preview", []*SunoFailoverError{preview, preview, preview, preview, preview, preview, preview, preview, preview, preview}, 3},
		{"auth then preview", []*SunoFailoverError{auth, preview, preview, preview, preview}, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			accRepo := newMemSunoAccountRepo()
			candidates := make([]*SunoAccount, len(tc.answers))
			for i := range candidates {
				a, err := accRepo.Create(context.Background(), &SunoAccount{Name: "acc", Status: SunoAccountStatusActive})
				if err != nil {
					t.Fatal(err)
				}
				candidates[i] = a
			}
			tuning := DefaultSunoTuning()
			tuning.FailoverAttempts = 3
			calls := 0
			res := executeFailover(context.Background(), failoverDeps{
				accounts:      accRepo,
				currentTuning: func(context.Context) SunoTuning { return tuning },
			}, candidates, SunoGatewayRoute{}, nil, nil, func(context.Context, *SunoAccount) (struct{}, int, *SunoFailoverError) {
				fe := tc.answers[calls]
				calls++
				return struct{}{}, http.StatusBadGateway, fe
			})
			if calls != tc.want {
				t.Fatalf("attempts = %d; want %d", calls, tc.want)
			}
			if !res.SawChargedFailure || res.AnyRetryable {
				t.Fatalf("result = %+v; want a charged round that is not retried later", res)
			}
		})
	}
}

func TestAsyncSubmitUnknownOnCancelledContextRedelivers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sf, _ := newSubmitUnknownFixture(t, 3, func(*SunoAccount) *SunoUpstreamResponse {
		cancel()
		return submitUnknownAnswer()
	}, "acc-1", "acc-2")

	if err := sf.f.uc.SubmitClip(ctx, sf.payload); !errors.Is(err, context.Canceled) {
		t.Fatalf("SubmitClip = %v; want context.Canceled so queue redelivers", err)
	}
	if got := sf.totalCalls(); got != 1 {
		t.Fatalf("attempts = %d; want 1 when context is already cancelled", got)
	}
	task, err := sf.tasks.Get(context.Background(), sf.payload.TaskID)
	if err != nil || task.Status != ClipUpstreamSubmitted {
		t.Fatalf("task = %+v err=%v; want submitted (retryable)", task, err)
	}
}

func TestAsyncSubmitBudgetExhaustedRequeuesWithoutPenalizingAccount(t *testing.T) {
	sf, accs := newSubmitUnknownFixture(t, 3, func(*SunoAccount) *SunoUpstreamResponse {
		return &SunoUpstreamResponse{
			StatusCode: http.StatusServiceUnavailable,
			Body:       []byte(`{"error":"Insufficient time remaining","code":"submit_budget_exhausted"}`),
		}
	}, "acc-1", "acc-2")

	if err := sf.f.uc.SubmitClip(context.Background(), sf.payload); err != nil {
		t.Fatalf("SubmitClip = %v; want nil after safe requeue", err)
	}
	if got := sf.totalCalls(); got != 1 {
		t.Fatalf("attempts = %d; want 1 (ActionRequeue stops round immediately)", got)
	}
	if len(sf.queue.submits) != 2 {
		t.Fatalf("submits = %d; want a clean requeued attempt", len(sf.queue.submits))
	}
	assertAccountUntouched(t, sf.f, accs[0].ID)
}
