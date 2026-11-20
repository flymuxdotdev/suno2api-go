package data

import (
	"context"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

func TestSunoAPIKeyRepoAndGroupIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	groups := NewSunoGroupRepo(d)
	keys := NewSunoAPIKeyRepo(d)

	g, err := groups.Create(ctx, biz.SunoGroupInput{
		Name:          "Partner",
		Dispatch:      biz.SunoGroupDispatchPriority,
		PriorityOrder: biz.SunoGroupPriorityHigh,
	})
	if err != nil {
		t.Fatalf("Create group: %v", err)
	}

	limit := int64(1000)
	hash := secure.HashToken("sk-suno-test-secret")
	created, err := keys.Create(ctx, biz.SunoAPIKeyInput{
		Name:        "partner-key",
		Description: "prod",
		GroupID:     &g.ID,
		BillingMode: biz.SunoKeyBillingCredits,
		CreditLimit: &limit,
	}, hash, "sk-suno-…cret")
	if err != nil {
		t.Fatalf("Create key: %v", err)
	}
	if created.GroupName != "Partner" {
		t.Fatalf("created.GroupName = %q, want Partner", created.GroupName)
	}

	// Group list reflects real key_count = 1.
	gList, err := groups.List(ctx)
	if err != nil || len(gList) != 1 || gList[0].KeyCount != 1 {
		t.Fatalf("groups.List = %+v, err=%v; want KeyCount=1", gList, err)
	}

	// Lookup by hash returns the key with GroupName.
	byHash, err := keys.GetByHash(ctx, hash)
	if err != nil || byHash.ID != created.ID || byHash.GroupName != "Partner" {
		t.Fatalf("GetByHash = %+v, err=%v", byHash, err)
	}

	// Deleting the group unbinds the API key cleanly.
	if _, err := groups.Delete(ctx, []uuid.UUID{g.ID}); err != nil {
		t.Fatalf("groups.Delete: %v", err)
	}
	afterDel, err := keys.Get(ctx, created.ID)
	if err != nil || afterDel.GroupID != nil || afterDel.GroupName != "" {
		t.Fatalf("key after group delete = %+v, err=%v", afterDel, err)
	}
}
