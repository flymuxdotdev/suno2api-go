package biz

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
)

type fakeSunoGroupRepo struct {
	lastInput SunoGroupInput
	deleted   []uuid.UUID
}

func (f *fakeSunoGroupRepo) List(_ context.Context) ([]*SunoGroup, error) {
	return []*SunoGroup{}, nil
}

func (f *fakeSunoGroupRepo) Get(_ context.Context, _ uuid.UUID) (*SunoGroup, error) {
	return nil, ErrSunoGroupNotFound
}

func (f *fakeSunoGroupRepo) Create(_ context.Context, in SunoGroupInput) (*SunoGroup, error) {
	f.lastInput = in
	return &SunoGroup{
		ID:            uuid.Must(uuid.NewV7()),
		Name:          in.Name,
		Description:   in.Description,
		Dispatch:      in.Dispatch,
		PriorityOrder: in.PriorityOrder,
		Models:        in.Models,
	}, nil
}

func (f *fakeSunoGroupRepo) Update(_ context.Context, id uuid.UUID, in SunoGroupInput) (*SunoGroup, error) {
	f.lastInput = in
	return &SunoGroup{
		ID:            id,
		Name:          in.Name,
		Description:   in.Description,
		Dispatch:      in.Dispatch,
		PriorityOrder: in.PriorityOrder,
		Models:        in.Models,
	}, nil
}

func (f *fakeSunoGroupRepo) Delete(_ context.Context, ids []uuid.UUID) (int, error) {
	f.deleted = ids
	return len(ids), nil
}

func TestSunoGroupUsecaseValidationAndRBAC(t *testing.T) {
	repo := &fakeSunoGroupRepo{}
	uc := NewSunoGroupUsecase(repo)

	// Missing permission rejected.
	roCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.Must(uuid.NewV7()), Status: UserActive},
		Access: &Access{Permissions: []string{PermGroupRead}},
	})
	if _, err := uc.Create(roCtx, SunoGroupInput{Name: "Premium"}); err == nil {
		t.Fatal("expected Create to fail without group:create")
	}
	if _, err := uc.Delete(roCtx, []uuid.UUID{uuid.New()}); err == nil {
		t.Fatal("expected Delete to fail without group:delete")
	}

	ctx := superCtx()
	// Defaults and model deduplication.
	g, err := uc.Create(ctx, SunoGroupInput{
		Name:   "  Premium  ",
		Models: []string{"v6", " v6 ", "", "v6-wild"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if g.Name != "Premium" || g.Dispatch != SunoGroupDispatchInherit || g.PriorityOrder != SunoGroupPriorityInherit {
		t.Fatalf("unexpected group: %+v", g)
	}
	if !slices.Equal(g.Models, []string{"v6", "v6-wild"}) {
		t.Fatalf("models = %v, want [v6 v6-wild]", g.Models)
	}

	// Invalid dispatch rejected.
	if _, err := uc.Create(ctx, SunoGroupInput{Name: "Bad", Dispatch: "random"}); err == nil {
		t.Fatal("expected invalid dispatch to fail")
	}
}
