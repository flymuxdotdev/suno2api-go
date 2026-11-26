package biz

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type memSunoAPIKeyRepo struct {
	mu     sync.Mutex
	keys   map[uuid.UUID]*SunoAPIKey
	byHash map[string]uuid.UUID
}

func newMemSunoAPIKeyRepo() *memSunoAPIKeyRepo {
	return &memSunoAPIKeyRepo{
		keys:   map[uuid.UUID]*SunoAPIKey{},
		byHash: map[string]uuid.UUID{},
	}
}

func (r *memSunoAPIKeyRepo) List(_ context.Context) ([]*SunoAPIKey, error) {
	out := make([]*SunoAPIKey, 0, len(r.keys))
	for _, k := range r.keys {
		cp := *k
		out = append(out, &cp)
	}
	return out, nil
}

func (r *memSunoAPIKeyRepo) Get(_ context.Context, id uuid.UUID) (*SunoAPIKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.keys[id]
	if !ok {
		return nil, ErrSunoAPIKeyNotFound
	}
	cp := *k
	return &cp, nil
}

func (r *memSunoAPIKeyRepo) GetByHash(_ context.Context, keyHash string) (*SunoAPIKey, error) {
	r.mu.Lock()
	id, ok := r.byHash[keyHash]
	r.mu.Unlock()
	if !ok {
		return nil, ErrSunoAPIKeyNotFound
	}
	return r.Get(context.Background(), id)
}

func (r *memSunoAPIKeyRepo) Create(_ context.Context, in SunoAPIKeyInput, keyHash, maskedKey string) (*SunoAPIKey, error) {
	id := uuid.Must(uuid.NewV7())
	k := &SunoAPIKey{
		ID:          id,
		Name:        in.Name,
		Description: in.Description,
		MaskedKey:   maskedKey,
		GroupID:     in.GroupID,
		BillingMode: in.BillingMode,
		CreditLimit: in.CreditLimit,
		CallLimit:   in.CallLimit,
	}
	r.keys[id] = k
	r.byHash[keyHash] = id
	cp := *k
	return &cp, nil
}

func (r *memSunoAPIKeyRepo) Update(_ context.Context, id uuid.UUID, in SunoAPIKeyInput) (*SunoAPIKey, error) {
	k, ok := r.keys[id]
	if !ok {
		return nil, ErrSunoAPIKeyNotFound
	}
	k.Name = in.Name
	k.Description = in.Description
	k.GroupID = in.GroupID
	k.BillingMode = in.BillingMode
	k.CreditLimit = in.CreditLimit
	k.CallLimit = in.CallLimit
	cp := *k
	return &cp, nil
}

func (r *memSunoAPIKeyRepo) Rotate(_ context.Context, id uuid.UUID, keyHash, maskedKey string) (*SunoAPIKey, error) {
	k, ok := r.keys[id]
	if !ok {
		return nil, ErrSunoAPIKeyNotFound
	}
	for h, kid := range r.byHash {
		if kid == id {
			delete(r.byHash, h)
		}
	}
	k.MaskedKey = maskedKey
	r.byHash[keyHash] = id
	cp := *k
	return &cp, nil
}

func (r *memSunoAPIKeyRepo) SetDisabled(_ context.Context, ids []uuid.UUID, disabled bool) (int, error) {
	n := 0
	for _, id := range ids {
		if k, ok := r.keys[id]; ok {
			k.Disabled = disabled
			n++
		}
	}
	return n, nil
}

func (r *memSunoAPIKeyRepo) ResetStats(_ context.Context, ids []uuid.UUID) (int, error) {
	n := 0
	for _, id := range ids {
		if k, ok := r.keys[id]; ok {
			k.TotalCalls, k.SuccessfulCalls, k.Songs, k.Credits = 0, 0, 0, 0
			n++
		}
	}
	return n, nil
}

func (r *memSunoAPIKeyRepo) RecordUsage(_ context.Context, id uuid.UUID, success bool, songs, credits int64, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.keys[id]
	if !ok {
		return ErrSunoAPIKeyNotFound
	}
	k.TotalCalls++
	if success {
		k.SuccessfulCalls++
	}
	k.Songs += songs
	k.Credits += credits
	t := at
	k.LastUsedAt = &t
	return nil
}

func (r *memSunoAPIKeyRepo) ReserveQuota(_ context.Context, id uuid.UUID, credits int64, at time.Time) (bool, error) {
	if credits < 0 {
		credits = 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.keys[id]
	if !ok {
		return false, ErrSunoAPIKeyNotFound
	}
	if k.Disabled {
		return false, nil
	}
	if k.BillingMode == SunoKeyBillingCalls {
		if k.CallLimit != nil && k.SuccessfulCalls+1 > *k.CallLimit {
			return false, nil
		}
		k.TotalCalls++
		k.SuccessfulCalls++
	} else {
		if k.CreditLimit != nil {
			if (credits > 0 && k.Credits+credits > *k.CreditLimit) || (credits == 0 && k.Credits >= *k.CreditLimit) {
				return false, nil
			}
		}
		k.TotalCalls++
		k.Credits += credits
	}
	t := at
	k.LastUsedAt = &t
	return true, nil
}

func (r *memSunoAPIKeyRepo) AdjustUsage(_ context.Context, id uuid.UUID, deltaTotalCalls, deltaSuccessCalls, deltaSongs, deltaCredits int64, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.keys[id]
	if !ok {
		return ErrSunoAPIKeyNotFound
	}
	clamp := func(v int64) int64 {
		if v < 0 {
			return 0
		}
		return v
	}
	k.TotalCalls = clamp(k.TotalCalls + deltaTotalCalls)
	k.SuccessfulCalls = clamp(k.SuccessfulCalls + deltaSuccessCalls)
	k.Songs = clamp(k.Songs + deltaSongs)
	k.Credits = clamp(k.Credits + deltaCredits)
	if !at.IsZero() {
		t := at
		k.LastUsedAt = &t
	}
	return nil
}

func (r *memSunoAPIKeyRepo) Delete(_ context.Context, ids []uuid.UUID) (int, error) {
	n := 0
	for _, id := range ids {
		if _, ok := r.keys[id]; ok {
			delete(r.keys, id)
			for h, kid := range r.byHash {
				if kid == id {
					delete(r.byHash, h)
				}
			}
			n++
		}
	}
	return n, nil
}

func TestSunoAPIKeyLifecycleAndAuth(t *testing.T) {
	repo := newMemSunoAPIKeyRepo()
	uc := NewSunoAPIKeyUsecase(repo)

	// Read-only caller cannot create keys.
	roCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.Must(uuid.NewV7()), Status: UserActive},
		Access: &Access{Permissions: []string{PermAPIKeyRead}},
	})
	if _, err := uc.Create(roCtx, SunoAPIKeyInput{Name: "app", BillingMode: SunoKeyBillingCredits}); err == nil {
		t.Fatal("expected Create to fail without api_key:create")
	}

	ctx := superCtx()
	limit := int64(500)
	issued, err := uc.Create(ctx, SunoAPIKeyInput{
		Name:        "mobile-app",
		BillingMode: SunoKeyBillingCredits,
		CreditLimit: &limit,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(issued.Key, sunoAPIKeyPrefix) {
		t.Fatalf("unexpected key prefix: %q", issued.Key)
	}

	// Plaintext key authenticates cleanly.
	authed, err := uc.AuthenticateKey(ctx, issued.Key)
	if err != nil || authed == nil || authed.ID != issued.ID {
		t.Fatalf("AuthenticateKey = %+v, %v", authed, err)
	}

	// Disabling blocks authentication.
	if _, err := uc.RunAction(ctx, "disable", []uuid.UUID{issued.ID}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if got, err := uc.AuthenticateKey(ctx, issued.Key); err != nil || got != nil {
		t.Fatalf("disabled key authenticated: %+v, %v", got, err)
	}

	// Re-enable and rotate: old key stops working, new key works.
	_, _ = uc.RunAction(ctx, "enable", []uuid.UUID{issued.ID})
	rotated, err := uc.Rotate(ctx, issued.ID)
	if err != nil || rotated.Key == issued.Key {
		t.Fatalf("Rotate: %+v, %v", rotated, err)
	}
	if got, err := uc.AuthenticateKey(ctx, issued.Key); err != nil || got != nil {
		t.Fatalf("old key still worked after rotate: %+v, %v", got, err)
	}
	if got, err := uc.AuthenticateKey(ctx, rotated.Key); err != nil || got == nil || got.ID != issued.ID {
		t.Fatalf("new rotated key failed auth: %+v, %v", got, err)
	}
}

func TestAPIKeyQuota_AtomicReservePreventsConcurrentOverspend(t *testing.T) {
	repo := newMemSunoAPIKeyRepo()
	limit := int64(20)
	created, err := repo.Create(context.Background(), SunoAPIKeyInput{
		Name:        "quota-key",
		BillingMode: SunoKeyBillingCredits,
		CreditLimit: &limit,
	}, "hash-quota", "sk-suno-****")
	if err != nil {
		t.Fatal(err)
	}

	const workers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, rerr := repo.ReserveQuota(context.Background(), created.ID, 10, time.Now())
			if rerr != nil {
				t.Errorf("ReserveQuota error: %v", rerr)
				return
			}
			if ok {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if allowed != 2 {
		t.Fatalf("expected exactly 2 reservations to succeed for 20-credit limit, got %d", allowed)
	}
	got, err := repo.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Credits != 20 {
		t.Fatalf("expected reserved credits = 20, got %d", got.Credits)
	}
}

func TestUsageLogClipObserver_RefundsCreditsOnUpstreamFailure(t *testing.T) {
	logs := &memSunoUsageLogRepo{}
	keys := newMemSunoAPIKeyRepo()
	created, err := keys.Create(context.Background(), SunoAPIKeyInput{
		Name:        "refund-key",
		BillingMode: SunoKeyBillingCredits,
	}, "hash-refund", "sk-suno-****")
	if err != nil {
		t.Fatal(err)
	}
	_ = keys.RecordUsage(context.Background(), created.ID, true, 2, 10, time.Now())
	_ = logs.Create(context.Background(), &SunoUsageLog{
		ID:      "req-refund-1",
		KeyID:   created.ID,
		Credits: 10,
		Clips:   []SunoUsageClip{{ID: "clip-1", Status: ClipUpstreamSubmitted}},
	})

	obs := NewUsageLogClipObserver(logs, keys)
	obs.OnClipEvent(context.Background(), ClipEvent{
		Type: ClipEventUpstreamFailed,
		Clip: &SunoClip{
			ClipID:         "clip-1",
			APIKeyID:       created.ID,
			RequestID:      "req-refund-1",
			UpstreamStatus: ClipUpstreamError,
			ErrorStage:     ClipErrStageUpstream,
			ErrorMessage:   "moderation rejected",
		},
		RefundCredits: 5,
	})

	entry, err := logs.GetByRequestID(context.Background(), "req-refund-1")
	if err != nil || entry == nil {
		t.Fatalf("GetByRequestID: %v", err)
	}
	if entry.Credits != 5 {
		t.Fatalf("expected usage log credits refunded to 5, got %d", entry.Credits)
	}
	keyAfter, err := keys.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if keyAfter.Credits != 5 || keyAfter.Songs != 1 {
		t.Fatalf("expected api key credits=5 songs=1 after refund, got credits=%d songs=%d", keyAfter.Credits, keyAfter.Songs)
	}
}
