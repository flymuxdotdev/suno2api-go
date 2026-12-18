package data

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

func TestMemorySuno(t *testing.T) {
	now := time.Now()
	s := NewSunoAccountStateRepo(&Data{local: newMemoryState(func() time.Time { return now })})
	exerciseSunoAccountState(t, s)
	ctx := t.Context()
	id := uuid.New()
	ids := []uuid.UUID{id}
	var wg sync.WaitGroup
	var count atomic.Int32
	for i := range 60 {
		wg.Go(func() {
			if ok, _ := s.AcquireAccountSlot(ctx, id, 3, fmt.Sprintf("s%d", i), time.Minute); ok {
				count.Add(1)
			}
		})
	}
	wg.Wait()
	if count.Load() != 3 {
		t.Fatal(count.Load())
	}
	now = now.Add(time.Minute)
	for _, k := range []string{"b", "a"} {
		if ok, _ := s.AcquireAccountSlot(ctx, id, 0, k, time.Minute); !ok {
			t.Fatal(k)
		}
	}
	if ok, _ := s.AcquireAccountSlot(ctx, id, 0, "a", time.Minute); ok {
		t.Fatal("duplicate")
	}
	if ok, _ := s.AcquireOrResumeAccountSlot(ctx, id, 1, "a", time.Second); !ok {
		t.Fatal("resume")
	}
	now = now.Add(5 * time.Second)
	if got, _ := s.ListAccountSlotMembers(ctx, ids, 1); !slices.Equal(got[id], []string{"a"}) {
		t.Fatal(got)
	}
	_ = s.ReleaseAccountSlot(ctx, id, "a")
	if got, _ := s.GetAccountSlotCounts(ctx, ids); got[id] != 1 {
		t.Fatal(got)
	}
	_ = s.EnterAccountWait(ctx, id, "x", time.Minute)
	_ = s.EnterPoolWait(ctx, "", "x", time.Minute)
	if got, _ := s.GetAccountWaitCounts(ctx, ids); got[id] != 1 {
		t.Fatal(got)
	}
	if got, _ := s.GetPoolWaitCounts(ctx, []string{"", biz.PoolWaitKeyDefault}); got[""] != 1 || got[biz.PoolWaitKeyDefault] != 1 {
		t.Fatal(got)
	}
	_ = s.LeaveAccountWait(ctx, id, "x")
	_ = s.LeavePoolWait(ctx, "", "x")
	if got, _ := s.GetAccountWaitCounts(ctx, ids); got[id] != 0 {
		t.Fatal(got)
	}
	if got, _ := s.GetPoolWaitCounts(ctx, []string{""}); got[""] != 0 {
		t.Fatal(got)
	}
	if ok, _ := s.AcquireTaskSubmitClaim(ctx, id, "a", time.Second); !ok {
		t.Fatal("claim")
	}
	if ok, _ := s.AcquireTaskSubmitClaim(ctx, id, "a", time.Second); ok {
		t.Fatal("reentry")
	}
	now = now.Add(time.Second)
	if ok, _ := s.AcquireTaskSubmitClaim(ctx, id, "b", time.Second); !ok {
		t.Fatal("new owner")
	}
	_ = s.ReleaseTaskSubmitClaim(ctx, id, "a")
	if ok, _ := s.RefreshTaskSubmitClaim(ctx, id, "b", time.Minute); !ok {
		t.Fatal("stale release")
	}
	if ok, _ := s.RefreshTaskSubmitClaim(ctx, id, "a", time.Minute); ok {
		t.Fatal("stale refresh")
	}
	_ = s.SetMP3ExportError(ctx, "k", &biz.SunoWAVExportError{Code: "a"}, 0)
	if got, _ := s.TakeMP3ExportError(ctx, "k"); got == nil || got.Code != "a" {
		t.Fatal(got)
	}
	if got, _ := s.TakeMP3ExportError(ctx, "k"); got != nil {
		t.Fatal("replay")
	}
	_ = s.MarkOperationUnsupported(ctx, id, "test")
	_ = s.ClearUnsupportedOperations(ctx, id)
	if got, _ := s.UnsupportedOperations(ctx, id); len(got) != 0 {
		t.Fatal(got)
	}
	b := &biz.SunoAccountCachedBilling{Billing: &biz.SunoAccountBilling{Credits: 10}}
	_ = s.SetBillingCache(ctx, id, b, time.Minute)
	b.Billing.Credits = 0
	got, _ := s.GetBillingCaches(ctx, ids)
	if got[id].Billing.Credits != 10 {
		t.Fatal(got)
	}
}
