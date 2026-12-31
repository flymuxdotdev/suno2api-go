package data

import (
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func TestMemoryUpdate(t *testing.T) {
	now := time.Now()
	s := NewSystemUpdateStore(&Data{local: newMemoryState(func() time.Time { return now })})
	exerciseSystemUpdateStore(t, s)
	ctx := t.Context()
	entry := &biz.SystemUpdateCacheEntry{Release: biz.ReleaseInfo{Assets: []biz.ReleaseAsset{{Name: "a"}}}}
	_ = s.SetCachedRelease(ctx, entry, time.Minute)
	entry.Release.Assets[0].Name = "mutated"
	if v, _ := s.GetCachedRelease(ctx); v.Release.Assets[0].Name != "a" {
		t.Fatal(v)
	}
	old, _, _ := s.AcquireUpdateLock(ctx, time.Minute)
	now = now.Add(time.Minute)
	if got, _ := s.GetCachedRelease(ctx); got != nil {
		t.Fatal(got)
	}
	token, ok, _ := s.AcquireUpdateLock(ctx, time.Minute)
	if !ok || token == old {
		t.Fatal("lock not renewed")
	}
	_ = s.ReleaseUpdateLock(ctx, old)
	if _, ok, _ := s.AcquireUpdateLock(ctx, time.Minute); ok {
		t.Fatal("stale owner released")
	}
}
