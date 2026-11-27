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
			k.TotalCalls, k.SuccessfulCalls, k.Songs = 0, 0, 0
			n++
		}
	}
	return n, nil
}

func (r *memSunoAPIKeyRepo) RecordUsage(_ context.Context, id uuid.UUID, success bool, songs int64, at time.Time) error {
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
	t := at
	k.LastUsedAt = &t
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
	if _, err := uc.Create(roCtx, SunoAPIKeyInput{Name: "app"}); err == nil {
		t.Fatal("expected Create to fail without api_key:create")
	}

	ctx := superCtx()
	issued, err := uc.Create(ctx, SunoAPIKeyInput{Name: "mobile-app"})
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

// Suno gives an account its credits back when it fails a clip; the usage
// log, which records what the upstream spent, follows.
func TestUsageLogClipObserver_GivesUpstreamCreditsBackOnFailure(t *testing.T) {
	logs := &memSunoUsageLogRepo{}
	keyID := uuid.Must(uuid.NewV7())
	_ = logs.Create(context.Background(), &SunoUsageLog{
		ID:      "req-refund-1",
		KeyID:   keyID,
		Credits: 10,
		Clips:   []SunoUsageClip{{ID: "clip-1", Status: ClipUpstreamSubmitted}},
	})

	obs := NewUsageLogClipObserver(logs)
	obs.OnClipEvent(context.Background(), ClipEvent{
		Type: ClipEventUpstreamFailed,
		Clip: &SunoClip{
			ClipID:         "clip-1",
			APIKeyID:       keyID,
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
		t.Fatalf("expected usage log credits to drop to 5, got %d", entry.Credits)
	}
}
