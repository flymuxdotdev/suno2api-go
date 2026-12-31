package data

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func TestSunoFileRepoIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo, other := NewSunoFileRepo(d), NewSunoFileRepo(d)
	keyID := uuid.New()

	mkAt := func(status, source string, created time.Time) *biz.SunoFile {
		t.Helper()
		id := uuid.New()
		f := &biz.SunoFile{
			ID: id, CreatedByKeyID: keyID, Status: status, Source: source,
			Filename: "song.mp3", ObjectKey: biz.SunoFileObjectKey(id), SourceHost: "cdn.example.com",
			CreatedAt: created,
		}
		must(t, repo.Create(ctx, f))
		return f
	}
	mk := func(status, source string) *biz.SunoFile {
		t.Helper()
		return mkAt(status, source, time.Time{})
	}

	t.Run("create, get and delete", func(t *testing.T) {
		f := mk(biz.SunoFileReady, biz.SunoFileSourceUpload)
		got, err := other.Get(ctx, f.ID)
		must(t, err)
		if got.ID != f.ID || got.CreatedByKeyID != keyID || got.ObjectKey != "files/"+f.ID.String() || got.Filename != "song.mp3" || got.SourceHost != "cdn.example.com" {
			t.Fatalf("got = %+v", got)
		}
		must(t, other.Delete(ctx, f.ID))
		if _, err := repo.Get(ctx, f.ID); !errors.Is(err, biz.ErrSunoFileNotFound) {
			t.Fatalf("after delete: %v; want ErrSunoFileNotFound", err)
		}
	})

	t.Run("a change applies only from the status it names", func(t *testing.T) {
		f := mk(biz.SunoFileProcessing, biz.SunoFileSourceURL)
		size := int64(42)
		ok, err := repo.UpdateStatus(ctx, f.ID, biz.SunoFileProcessing, biz.SunoFileUpdate{Status: biz.SunoFileReady, Size: &size})
		must(t, err)
		if !ok {
			t.Fatal("processing -> ready did not apply")
		}
		ok, err = other.UpdateStatus(ctx, f.ID, biz.SunoFileProcessing, biz.SunoFileUpdate{Status: biz.SunoFileError})
		must(t, err)
		if ok {
			t.Fatal("a stale change applied to a ready file")
		}
		got, _ := repo.Get(ctx, f.ID)
		if got.Status != biz.SunoFileReady || got.Size != 42 {
			t.Fatalf("got = %+v", got)
		}
	})

	// Replicas settle a processing file at once (a download finishing as the
	// purge or another delivery gets to it): one change applies.
	t.Run("one of many replicas takes a file", func(t *testing.T) {
		for round := range 10 {
			f := mk(biz.SunoFileProcessing, biz.SunoFileSourceURL)
			var won atomic.Int32
			var wg sync.WaitGroup
			for i := range 8 {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					r := NewSunoFileRepo(d)
					if ok, err := r.UpdateStatus(ctx, f.ID, biz.SunoFileProcessing, biz.SunoFileUpdate{Status: biz.SunoFileReady}); err != nil {
						t.Errorf("round %d replica %d: %v", round, i, err)
					} else if ok {
						won.Add(1)
					}
				}(i)
			}
			wg.Wait()
			if won.Load() != 1 {
				t.Fatalf("round %d: %d replicas took the file; want 1", round, won.Load())
			}
		}
	})

	t.Run("a use is written at most once an interval", func(t *testing.T) {
		f := mk(biz.SunoFileReady, biz.SunoFileSourceUpload)
		now := time.Now().UTC().Truncate(time.Microsecond)
		must(t, repo.TouchUsed(ctx, f.ID, now, time.Hour))
		must(t, other.TouchUsed(ctx, f.ID, now.Add(time.Minute), time.Hour))
		got, _ := repo.Get(ctx, f.ID)
		if got.LastUsedAt == nil || !got.LastUsedAt.Equal(now) {
			t.Fatalf("last used = %v; want %v", got.LastUsedAt, now)
		}
	})

	t.Run("purge listing", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		old := now.Add(-60 * 24 * time.Hour)
		uploadBefore := now.Add(-15 * time.Minute)
		// An upload a stopped replica left processing, one still arriving,
		// and a link download (which ends at its own deadline) as old.
		abandoned := mk(biz.SunoFileProcessing, biz.SunoFileSourceUpload)
		_, err := d.db.SunoFile.UpdateOneID(abandoned.ID).SetUpdatedAt(now.Add(-time.Hour)).Save(ctx)
		must(t, err)
		arriving := mk(biz.SunoFileProcessing, biz.SunoFileSourceUpload)
		downloading := mk(biz.SunoFileProcessing, biz.SunoFileSourceURL)
		_, err = d.db.SunoFile.UpdateOneID(downloading.ID).SetUpdatedAt(now.Add(-time.Hour)).Save(ctx)
		must(t, err)
		failedOld := mk(biz.SunoFileError, biz.SunoFileSourceURL)
		_, err = d.db.SunoFile.UpdateOneID(failedOld.ID).SetUpdatedAt(old).Save(ctx)
		must(t, err)
		failedNew := mk(biz.SunoFileError, biz.SunoFileSourceURL)
		idle := mkAt(biz.SunoFileReady, biz.SunoFileSourceUpload, old)
		used := mkAt(biz.SunoFileReady, biz.SunoFileSourceUpload, old)
		_, err = d.db.SunoFile.UpdateOneID(used.ID).SetLastUsedAt(now.Add(-time.Hour)).Save(ctx)
		must(t, err)

		ids := func(files []*biz.SunoFile) []uuid.UUID {
			out := make([]uuid.UUID, 0, len(files))
			for _, f := range files {
				out = append(out, f.ID)
			}
			return out
		}
		got, err := repo.ListPurgeable(ctx, uploadBefore, now.Add(-24*time.Hour), nil, 1000)
		must(t, err)
		list := ids(got)
		if !slices.Contains(list, abandoned.ID) || !slices.Contains(list, failedOld.ID) ||
			slices.Contains(list, arriving.ID) || slices.Contains(list, downloading.ID) ||
			slices.Contains(list, failedNew.ID) || slices.Contains(list, idle.ID) || slices.Contains(list, used.ID) {
			t.Fatalf("without idle cleanup: %v", list)
		}
		idleBefore := now.Add(-30 * 24 * time.Hour)
		got, err = repo.ListPurgeable(ctx, uploadBefore, now.Add(-24*time.Hour), &idleBefore, 1000)
		must(t, err)
		list = ids(got)
		if !slices.Contains(list, idle.ID) || slices.Contains(list, used.ID) {
			t.Fatalf("with idle cleanup: %v; want the idle file, not the recently used one", list)
		}

	})
}
