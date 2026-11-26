package data

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunoclip"
)

// The sweep asks for the clips still being made that nothing has been
// written to for a while, the oldest first, and for nothing else.
func TestSunoClipRepoListStaleIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo := NewSunoClipRepo(d)
	now := time.Now().UTC()

	add := func(t *testing.T, id, upstream, media string, lastWritten time.Duration) {
		t.Helper()
		if err := repo.UpsertSubmitted(ctx, &biz.SunoClip{
			ClipID: id, UpstreamStatus: upstream, MediaStatus: media, Operation: "generate",
		}); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if err := d.db.SunoClip.Update().Where(sunoclip.ClipIDEQ(id)).SetUpdatedAt(now.Add(-lastWritten)).Exec(ctx); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	add(t, "waiting-long", biz.ClipUpstreamQueued, biz.ClipMediaPending, 20*time.Minute)
	add(t, "waiting", biz.ClipUpstreamStreaming, biz.ClipMediaPending, 8*time.Minute)
	add(t, "ingesting", biz.ClipUpstreamComplete, biz.ClipMediaProcessing, 8*time.Minute)
	add(t, "unrecorded", biz.ClipUpstreamSubmitted, biz.ClipMediaPending, 8*time.Minute)
	// Not stale, or not in the making any more.
	add(t, "fresh", biz.ClipUpstreamQueued, biz.ClipMediaPending, time.Minute)
	add(t, "ready", biz.ClipUpstreamComplete, biz.ClipMediaReady, 24*time.Hour)
	add(t, "media-failed", biz.ClipUpstreamComplete, biz.ClipMediaFailed, 24*time.Hour)
	add(t, "failed", biz.ClipUpstreamError, biz.ClipMediaPending, 24*time.Hour)
	add(t, "unknown", biz.ClipUpstreamUnknown, biz.ClipMediaPending, 24*time.Hour)

	stale, err := repo.ListStale(ctx, now.Add(-5*time.Minute), 100)
	if err != nil {
		t.Fatalf("ListStale: %v", err)
	}
	var ids []string
	for _, c := range stale {
		ids = append(ids, c.ClipID)
	}
	// The three written to at the same moment come in any order among
	// themselves, after the one left waiting the longest.
	if len(ids) != 4 || ids[0] != "waiting-long" {
		t.Fatalf("stale = %v; want the four still being made, the longest left first", ids)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"ingesting", "unrecorded", "waiting", "waiting-long"}) {
		t.Fatalf("stale = %v; a clip that is done, failed or fresh was asked for", ids)
	}

	// A limit leaves the rest for the next sweep.
	limited, err := repo.ListStale(ctx, now.Add(-5*time.Minute), 2)
	if err != nil || len(limited) != 2 || limited[0].ClipID != "waiting-long" {
		t.Fatalf("ListStale limited = %d clips, %v; want the two oldest", len(limited), err)
	}
}

// What the pipeline leans on: a clip that has ended is not written over by
// an answer that comes late, and media once ready stays ready.
func TestSunoClipRepoGuardsIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo := NewSunoClipRepo(d)
	add := func(t *testing.T, id, upstream, media string) *biz.SunoClip {
		t.Helper()
		if err := repo.UpsertSubmitted(ctx, &biz.SunoClip{
			ClipID: id, UpstreamStatus: upstream, MediaStatus: media, Operation: "generate", CreditsUsed: 5,
		}); err != nil {
			t.Fatal(err)
		}
		c, err := repo.GetByClipID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	failed := add(t, "failed", biz.ClipUpstreamError, biz.ClipMediaPending)
	unknown := add(t, "unknown", biz.ClipUpstreamUnknown, biz.ClipMediaPending)
	ready := add(t, "ready", biz.ClipUpstreamComplete, biz.ClipMediaReady)

	for _, c := range []*biz.SunoClip{failed, unknown} {
		complete := biz.ClipUpstreamComplete
		if updated, applied, err := repo.UpdateUpstream(ctx, c.ClipID, biz.SunoClipUpstreamUpdate{UpstreamStatus: complete}); err != nil || applied || updated.UpstreamStatus != c.UpstreamStatus {
			t.Fatalf("UpdateUpstream on a clip in %s = %v, %v; a late answer must not write over the end", c.UpstreamStatus, applied, err)
		}
	}
	processing := biz.ClipMediaProcessing
	if updated, applied, err := repo.UpdateMedia(ctx, ready.ClipID, biz.SunoClipMediaUpdate{MediaStatus: &processing}); err != nil || applied || updated.MediaStatus != biz.ClipMediaReady {
		t.Fatalf("UpdateMedia on ready media = %v, %v; it must stay ready", applied, err)
	}

	// A clip in the making is bound to Suno once.
	if err := repo.BindUpstream(ctx, ready.ClipID, ready.ID, "up-1"); err != nil {
		t.Fatalf("BindUpstream: %v", err)
	}
	if err := repo.BindUpstream(ctx, ready.ClipID, ready.ID, "up-2"); err != nil {
		t.Fatalf("BindUpstream again: %v", err)
	}
	if c, _ := repo.GetByClipID(ctx, ready.ClipID); c.EffectiveUpstreamClipID() != "up-1" {
		t.Fatalf("upstream clip = %q; want the first binding kept", c.EffectiveUpstreamClipID())
	}
}

// A request whose every clip has ended does not stay running, whatever
// became of the task that was to close it.
func TestUsageLogEndsOnceEveryClipHasEndedIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	logs := NewSunoUsageLogRepo(d)
	if err := logs.Create(ctx, &biz.SunoUsageLog{
		ID: "req-1", Operation: "generate", Status: biz.UsageStatusRunning,
		Clips: []biz.SunoUsageClip{{ID: "clip-1", Status: biz.ClipUpstreamSubmitted}, {ID: "clip-2", Status: biz.ClipUpstreamSubmitted}},
	}); err != nil {
		t.Fatal(err)
	}
	ended := biz.SunoUsageClip{ID: "clip-1", Status: biz.ClipUpstreamError, ErrorStage: biz.ClipErrStageSubmitTimeout}
	if err := logs.SyncClipByRequestID(ctx, "req-1", ended, "", 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := logs.GetByRequestID(ctx, "req-1"); got.Status != biz.UsageStatusRunning {
		t.Fatalf("status = %s; a clip is still being made", got.Status)
	}
	ended.ID = "clip-2"
	if err := logs.SyncClipByRequestID(ctx, "req-1", ended, "", 0); err != nil {
		t.Fatal(err)
	}
	got, err := logs.GetByRequestID(ctx, "req-1")
	if err != nil || got.Status != biz.UsageStatusFailed {
		t.Fatalf("log = %s, %v; want the request closed as failed", got.Status, err)
	}
}
