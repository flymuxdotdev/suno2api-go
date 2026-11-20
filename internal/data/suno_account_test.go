package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

func TestSunoAccountRepoIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo := NewSunoAccountRepo(d)
	state := NewSunoAccountStateRepo(d)

	// Also exercise Redis state in standalone integration mode.
	exerciseSunoAccountState(t, state)

	exp := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Microsecond)
	a1, err := repo.Create(ctx, &biz.SunoAccount{
		Name:                 "mcp-one",
		AuthType:             biz.SunoAuthTypeMCP,
		MCP:                  &biz.SunoMCPGrant{ClientID: "cid_1", Scopes: []string{"api:v0", "offline_access"}},
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierPremier,
		CredentialsEncrypted: "sealed_1",
		Weight:               2,
		TokenExpiresAt:       &exp,
	})
	if err != nil {
		t.Fatalf("Create a1: %v", err)
	}
	a2, err := repo.Create(ctx, &biz.SunoAccount{
		Name:                 "mcp-two",
		AuthType:             biz.SunoAuthTypeMCP,
		MCP:                  &biz.SunoMCPGrant{ClientID: "cid_2", Scopes: []string{"api:v0"}},
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierPro,
		CredentialsEncrypted: "sealed_2",
		Weight:               1,
	})
	if err != nil {
		t.Fatalf("Create a2: %v", err)
	}

	// Reorder reverses display order.
	if err := repo.Reorder(ctx, []uuid.UUID{a2.ID, a1.ID}); err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 2 || list[0].ID != a2.ID || list[1].ID != a1.ID {
		t.Fatalf("List after reorder: %+v, err=%v", list, err)
	}

	// Update metadata.
	updated, err := repo.Update(ctx, a1.ID, biz.SunoAccountUpdateInput{
		Name:     "mcp-one-renamed",
		Note:     "primary",
		Priority: 10,
		Weight:   3,
	})
	if err != nil || updated.Name != "mcp-one-renamed" || updated.Priority != 10 || updated.Weight != 3 {
		t.Fatalf("Update: %+v, err=%v", updated, err)
	}

	// RecordRefreshFailure marks error and increments counter.
	if err := repo.RecordRefreshFailure(ctx, a1.ID, true, "invalid_grant"); err != nil {
		t.Fatalf("RecordRefreshFailure: %v", err)
	}
	got, err := repo.Get(ctx, a1.ID)
	if err != nil || got.Status != biz.SunoAccountStatusError || got.RefreshFailureCount != 1 || got.StatusMessage != "invalid_grant" {
		t.Fatalf("Get after failure: %+v, err=%v", got, err)
	}

	// Delete removes account and subsequent Get returns ErrSunoAccountNotFound.
	if err := repo.Delete(ctx, a1.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := repo.Get(ctx, a1.ID); !errors.Is(err, biz.ErrSunoAccountNotFound) {
		t.Fatalf("Get deleted: %v, want ErrSunoAccountNotFound", err)
	}
}
