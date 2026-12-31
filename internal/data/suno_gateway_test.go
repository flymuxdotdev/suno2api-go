package data

import (
	"context"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

func TestSunoResourceAndUsageLogReposIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()

	resources := NewSunoResourceRepo(d)
	logs := NewSunoUsageLogRepo(d)

	accID := uuid.New()
	keyID := uuid.New()

	// UpsertMany is idempotent on (resource_type, resource_id).
	items := []biz.SunoResource{
		{ResourceType: biz.SunoResourceClip, ResourceID: "clip-int-1", AccountID: accID, APIKeyID: keyID},
		{ResourceType: biz.SunoResourceVoice, ResourceID: "voice-int-1", AccountID: accID, APIKeyID: keyID},
	}
	if err := resources.UpsertMany(ctx, items); err != nil {
		t.Fatalf("UpsertMany first: %v", err)
	}
	if err := resources.UpsertMany(ctx, items); err != nil {
		t.Fatalf("UpsertMany duplicate: %v", err)
	}

	got, err := resources.Get(ctx, biz.SunoResourceClip, "clip-int-1")
	if err != nil || got == nil || got.AccountID != accID || got.APIKeyID != keyID {
		t.Fatalf("Get clip: got=%+v err=%v", got, err)
	}

	// Usage log persistence & filtering.
	now := time.Now().UTC()
	status200 := 200
	status429 := 429
	dur := 180
	if err := logs.Create(ctx, &biz.SunoUsageLog{
		ID:          "req-int-" + uuid.NewString(),
		At:          now,
		KeyID:       keyID,
		KeyName:     "int-key",
		Operation:   "generate",
		Model:       "suno-v5",
		Endpoint:    "POST /v0/audio",
		Status:      biz.UsageStatusSuccess,
		AccountID:   &accID,
		AccountName: "int-acc",
		Attempts: []biz.SunoUsageAttempt{
			{N: 1, AccountID: uuid.NewString(), AccountName: "acc-0", Outcome: biz.UsageErrRateLimited, HTTPStatus: &status429, DurationMs: 120, Error: "429"},
			{N: 2, AccountID: accID.String(), AccountName: "int-acc", Outcome: biz.UsageStatusSuccess, HTTPStatus: &status200, DurationMs: 340},
		},
		Clips: []biz.SunoUsageClip{
			{ID: "clip-int-1", Title: "Integration Track", DurationSec: &dur, Status: "complete"},
		},
		Credits:    10,
		DurationMs: 460,
		ClientIP:   "127.0.0.1",
		UserAgent:  "test-agent",
	}); err != nil {
		t.Fatalf("Create usage log: %v", err)
	}

	listed, total, err := logs.List(ctx, biz.SunoUsageFilter{
		Since:        now.Add(-time.Hour),
		KeyID:        &keyID,
		FailoverOnly: true,
		Query:        "Integration Track",
		Limit:        10,
	})
	if err != nil || total != 1 || len(listed) != 1 {
		t.Fatalf("List failover: len=%d total=%d err=%v", len(listed), total, err)
	}
	if len(listed[0].Attempts) != 2 || len(listed[0].Clips) != 1 {
		t.Fatalf("unexpected attempts/clips: %+v", listed[0])
	}

	models, err := logs.DistinctModels(ctx)
	if err != nil || len(models) == 0 {
		t.Fatalf("DistinctModels: %v err=%v", models, err)
	}

	// Fast SQL pagination path (Query == "" && !FailoverOnly).
	for i := 0; i < 3; i++ {
		if err := logs.Create(ctx, &biz.SunoUsageLog{
			ID:        "req-page-" + uuid.NewString(),
			At:        now.Add(time.Duration(i+1) * time.Second),
			KeyID:     keyID,
			KeyName:   "int-key",
			Operation: "generate",
			Model:     "v6",
			Endpoint:  "POST /v0/audio",
			Status:    biz.UsageStatusSuccess,
		}); err != nil {
			t.Fatalf("Create page log %d: %v", i, err)
		}
	}
	page1, totalAll, err := logs.List(ctx, biz.SunoUsageFilter{
		Since:  now.Add(-time.Hour),
		KeyID:  &keyID,
		Limit:  2,
		Offset: 1,
	})
	if err != nil || totalAll != 4 || len(page1) != 2 {
		t.Fatalf("List SQL page: len=%d total=%d err=%v; want len=2 total=4", len(page1), totalAll, err)
	}
}
