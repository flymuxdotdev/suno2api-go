package data

import (
	"context"
	"errors"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

func TestSunoGroupRepoIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	groups := NewSunoGroupRepo(d)
	accounts := NewSunoAccountRepo(d)

	g1, err := groups.Create(ctx, biz.SunoGroupInput{
		Name:          "Premium",
		Description:   "Premier pool",
		Dispatch:      biz.SunoGroupDispatchBalanced,
		PriorityOrder: biz.SunoGroupPriorityHigh,
		Models:        []string{"v6", "v6-wild"},
	})
	if err != nil {
		t.Fatalf("Create g1: %v", err)
	}

	// Duplicate name returns ErrSunoGroupNameTaken.
	if _, err := groups.Create(ctx, biz.SunoGroupInput{
		Name:          "Premium",
		Dispatch:      biz.SunoGroupDispatchInherit,
		PriorityOrder: biz.SunoGroupPriorityInherit,
	}); !errors.Is(err, biz.ErrSunoGroupNameTaken) {
		t.Fatalf("duplicate Create = %v, want ErrSunoGroupNameTaken", err)
	}

	// Bind an account to g1 and verify account count + account.GroupName enrichment.
	acc, err := accounts.Create(ctx, &biz.SunoAccount{
		Name:                 "acc-in-group",
		AuthType:             biz.SunoAuthTypeOAuth,
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierPremier,
		CredentialsEncrypted: "sealed",
		Weight:               1,
		GroupID:              &g1.ID,
	})
	if err != nil {
		t.Fatalf("Create account: %v", err)
	}
	if acc.GroupName != "Premium" {
		t.Fatalf("acc.GroupName = %q, want Premium", acc.GroupName)
	}

	list, err := groups.List(ctx)
	if err != nil || len(list) != 1 || list[0].AccountCount != 1 {
		t.Fatalf("List = %+v, err=%v; want 1 group with account_count=1", list, err)
	}

	// Renaming group propagates to subsequent account reads.
	if _, err := groups.Update(ctx, g1.ID, biz.SunoGroupInput{
		Name:          "VIP",
		Dispatch:      biz.SunoGroupDispatchPriority,
		PriorityOrder: biz.SunoGroupPriorityLow,
		Models:        []string{"v6"},
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	gotAcc, err := accounts.Get(ctx, acc.ID)
	if err != nil || gotAcc.GroupName != "VIP" {
		t.Fatalf("Get account after rename: GroupName=%q err=%v", gotAcc.GroupName, err)
	}

	// Deleting the group unbinds accounts cleanly.
	deleted, err := groups.Delete(ctx, []uuid.UUID{g1.ID})
	if err != nil || deleted != 1 {
		t.Fatalf("Delete = %d, %v; want 1", deleted, err)
	}
	afterAcc, err := accounts.Get(ctx, acc.ID)
	if err != nil || afterAcc.GroupID != nil || afterAcc.GroupName != "" {
		t.Fatalf("account after group delete: GroupID=%v GroupName=%q err=%v", afterAcc.GroupID, afterAcc.GroupName, err)
	}
}
