package biz

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

type memSunoFileRepo struct {
	mu    sync.Mutex
	files map[uuid.UUID]*SunoFile
}

func newMemSunoFileRepo() *memSunoFileRepo {
	return &memSunoFileRepo{files: map[uuid.UUID]*SunoFile{}}
}

func (r *memSunoFileRepo) Create(_ context.Context, f *SunoFile) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *f
	cp.UploadURL = ""
	r.files[f.ID] = &cp
	return nil
}

func (r *memSunoFileRepo) Get(_ context.Context, id uuid.UUID) (*SunoFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.files[id]
	if !ok {
		return nil, ErrSunoFileNotFound
	}
	cp := *f
	return &cp, nil
}

func (r *memSunoFileRepo) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.files, id)
	return nil
}

func (r *memSunoFileRepo) UpdateStatus(_ context.Context, id uuid.UUID, from string, upd SunoFileUpdate) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.files[id]
	if !ok || f.Status != from {
		return false, nil
	}
	if upd.Status != "" {
		f.Status = upd.Status
	}
	if upd.Size != nil {
		f.Size = *upd.Size
	}
	if upd.Filename != nil {
		f.Filename = *upd.Filename
	}
	if upd.ErrorCode != nil {
		f.ErrorCode = *upd.ErrorCode
	}
	if upd.ErrorMessage != nil {
		f.ErrorMessage = *upd.ErrorMessage
	}
	f.UpdatedAt = time.Now()
	return true, nil
}

func (r *memSunoFileRepo) TouchUsed(_ context.Context, id uuid.UUID, at time.Time, minInterval time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if f, ok := r.files[id]; ok && (f.LastUsedAt == nil || f.LastUsedAt.Before(at.Add(-minInterval))) {
		f.LastUsedAt = &at
	}
	return nil
}

func (r *memSunoFileRepo) ListPurgeable(_ context.Context, now, errorBefore time.Time, idleBefore *time.Time, limit int) ([]*SunoFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoFile
	for _, f := range r.files {
		used := f.CreatedAt
		if f.LastUsedAt != nil {
			used = *f.LastUsedAt
		}
		switch {
		case f.Status == SunoFileAwaitingUpload && f.UploadExpiresAt != nil && f.UploadExpiresAt.Before(now),
			f.Status == SunoFileError && f.UpdatedAt.Before(errorBefore),
			idleBefore != nil && f.Status == SunoFileReady && used.Before(*idleBefore):
			cp := *f
			out = append(out, &cp)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *memSunoFileRepo) ListExpiredUploads(_ context.Context, since, now time.Time, limit int) ([]*SunoFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoFile
	for _, f := range r.files {
		if f.Source == SunoFileSourcePresigned && f.Status != SunoFileAwaitingUpload && f.UploadExpiresAt != nil &&
			!f.UploadExpiresAt.Before(since) && f.UploadExpiresAt.Before(now) {
			cp := *f
			out = append(out, &cp)
		}
	}
	return out, nil
}

// backdate moves a file's times back, as if it had been made or used then.
func (r *memSunoFileRepo) backdate(id uuid.UUID, created, updated time.Time, used *time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f := r.files[id]
	f.CreatedAt, f.UpdatedAt, f.LastUsedAt = created, updated, used
}

type memSunoFileQueue struct {
	mu       sync.Mutex
	fetches  []SunoFileFetchPayload
	promotes []SunoFilePromotePayload
}

func (q *memSunoFileQueue) EnqueueFileFetch(_ context.Context, p SunoFileFetchPayload) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.fetches = append(q.fetches, p)
	return nil
}

func (q *memSunoFileQueue) EnqueueFilePromote(_ context.Context, p SunoFilePromotePayload) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.promotes = append(q.promotes, p)
	return nil
}

type fakeRemoteFetcher struct {
	data     []byte
	filename string
	err      error
	calls    int
}

func (f *fakeRemoteFetcher) FetchToStore(ctx context.Context, _ string, maxBytes int64, dst ObjectStore, key string) (*SunoRemoteFile, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if int64(len(f.data)) > maxBytes {
		return nil, &SunoRemoteFetchError{Code: RemoteFetchTooLarge}
	}
	if _, err := dst.Put(ctx, key, bytes.NewReader(f.data), int64(len(f.data)), "application/octet-stream"); err != nil {
		return nil, err
	}
	return &SunoRemoteFile{Filename: f.filename, Size: int64(len(f.data))}, nil
}

type fileFixture struct {
	uc      *SunoFileUsecase
	repo    *memSunoFileRepo
	store   *memObjectStore
	queue   *memSunoFileQueue
	fetcher *fakeRemoteFetcher
	tuning  *staticTuning
	keyA    string
	keyB    string
}

// staticTuning is a SunoTuningSource that returns what it holds.
type staticTuning struct{ t SunoTuning }

func (s *staticTuning) Current(context.Context) SunoTuning { return s.t }

func newFileFixture(t *testing.T) *fileFixture {
	t.Helper()
	g := newGatewayFixture()
	keyA, _ := g.addKey(t, "a")
	keyB, _ := g.addKey(t, "b")
	f := &fileFixture{
		repo:    newMemSunoFileRepo(),
		store:   newMemObjectStore(),
		queue:   &memSunoFileQueue{},
		fetcher: &fakeRemoteFetcher{data: []byte("audio-bytes"), filename: "song.mp3"},
		tuning:  &staticTuning{t: DefaultSunoTuning()},
		keyA:    keyA,
		keyB:    keyB,
	}
	f.uc = NewSunoFileUsecase(f.repo, f.store, f.queue, f.fetcher, g.uc.keys, f.tuning)
	return f
}

func fileReason(err error) string {
	if se := new(kerrors.Error); errors.As(err, &se) {
		return se.Reason
	}
	return ""
}

func TestFileUploadedInlineIsReadyUnderItsIDOnly(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	file, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Data: []byte("ID3data"), Filename: "../../etc/x\x00.mid"})
	if err != nil {
		t.Fatal(err)
	}
	if file.Status != SunoFileReady || file.Size != 7 || file.Source != SunoFileSourceUpload {
		t.Fatalf("file = %+v", file)
	}
	// The storage key is the id alone, whatever the client called the file.
	if file.ObjectKey != "files/"+file.ID.String() || f.store.objects[file.ObjectKey] == nil {
		t.Fatalf("object key = %q, objects = %v", file.ObjectKey, f.store.objects)
	}
	if file.Filename != "x.mid" {
		t.Fatalf("filename = %q; want the cleaned display name", file.Filename)
	}
	if file.ID.Version() != 4 {
		t.Fatalf("file id version = %d; want a random UUIDv4", file.ID.Version())
	}
	if _, err := f.uc.Create(ctx, "sk-suno-nope", SunoFileCreateInput{Data: []byte("x")}); fileReason(err) != "UNAUTHORIZED" {
		t.Fatalf("create with a bad key = %v; want UNAUTHORIZED", err)
	}
	if _, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Data: []byte{}}); err == nil {
		t.Fatal("an empty file was accepted")
	}
}

func TestFileFromALinkIsFetchedAtOnce(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	file, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{URL: "https://cdn.example.com/a/b/clip.wav?X-Signature=secret"})
	if err != nil {
		t.Fatal(err)
	}
	if file.Status != SunoFileProcessing || file.SourceHost != "cdn.example.com" || file.Filename != "clip.wav" {
		t.Fatalf("file = %+v", file)
	}
	if len(f.queue.fetches) != 1 || f.queue.fetches[0].FileID != file.ID || time.Until(f.queue.fetches[0].DeadlineAt) > SunoFileFetchDeadline {
		t.Fatalf("fetches = %+v; want one, queued at once with its deadline", f.queue.fetches)
	}
	if err := f.uc.ProcessFetch(ctx, f.queue.fetches[0]); err != nil {
		t.Fatal(err)
	}
	got, _ := f.repo.Get(ctx, file.ID)
	if got.Status != SunoFileReady || got.Size != int64(len("audio-bytes")) || got.Filename != "song.mp3" {
		t.Fatalf("file = %+v; want ready with the site's name", got)
	}
	if string(f.store.objects["files/"+file.ID.String()]) != "audio-bytes" {
		t.Fatalf("stored = %q", f.store.objects["files/"+file.ID.String()])
	}
	// A redelivery after it is ready does nothing.
	calls := f.fetcher.calls
	if err := f.uc.ProcessFetch(ctx, f.queue.fetches[0]); err != nil || f.fetcher.calls != calls {
		t.Fatalf("redelivery = %v, fetches %d; want nothing done", err, f.fetcher.calls-calls)
	}
}

func TestFileLinkFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("an expired link fails at once", func(t *testing.T) {
		f := newFileFixture(t)
		f.fetcher.err = &SunoRemoteFetchError{Code: RemoteFetchForbidden, Message: "the link refused access or has expired"}
		file, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{URL: "https://cdn.example.com/x.mp3"})
		if err := f.uc.ProcessFetch(ctx, f.queue.fetches[0]); err != nil {
			t.Fatalf("ProcessFetch = %v; want no retry", err)
		}
		got, _ := f.repo.Get(ctx, file.ID)
		if got.Status != SunoFileError || got.ErrorCode != RemoteFetchForbidden {
			t.Fatalf("file = %+v", got)
		}
	})
	t.Run("a busy link is retried until the deadline", func(t *testing.T) {
		f := newFileFixture(t)
		f.fetcher.err = &SunoRemoteFetchError{Code: RemoteFetchUnreachable, Message: "busy", Temporary: true}
		file, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{URL: "https://cdn.example.com/x.mp3"})
		p := f.queue.fetches[0]
		if err := f.uc.ProcessFetch(ctx, p); err == nil {
			t.Fatal("a temporary failure was not retried")
		}
		if got, _ := f.repo.Get(ctx, file.ID); got.Status != SunoFileProcessing {
			t.Fatalf("file = %+v; want still processing", got)
		}
		p.DeadlineAt = time.Now().Add(-time.Second)
		if err := f.uc.ProcessFetch(ctx, p); err != nil {
			t.Fatalf("past the deadline = %v; want the file failed, not retried", err)
		}
		if got, _ := f.repo.Get(ctx, file.ID); got.Status != SunoFileError {
			t.Fatalf("file = %+v; want error past the deadline", got)
		}
	})
	t.Run("a link that is not a public http(s) URL is refused", func(t *testing.T) {
		f := newFileFixture(t)
		for _, u := range []string{"ftp://x/y", "https://user:pw@x/y", "notaurl", "https:///nohost"} {
			if _, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{URL: u}); err == nil {
				t.Errorf("%q was accepted", u)
			}
		}
		if len(f.queue.fetches) != 0 {
			t.Fatalf("fetches = %d; want none", len(f.queue.fetches))
		}
	})
}

func TestFileUploadURLIsPromotedAndCannotBeOverwritten(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	file, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{})
	if err != nil {
		t.Fatal(err)
	}
	incoming := "files/incoming/" + file.ID.String()
	if file.Status != SunoFileAwaitingUpload || !strings.Contains(file.UploadURL, incoming) || file.UploadExpiresAt == nil {
		t.Fatalf("file = %+v; want an upload_url on the incoming key", file)
	}
	// Nothing sent yet.
	if got, _ := f.uc.Get(ctx, f.keyA, file.ID.String()); got.Status != SunoFileAwaitingUpload {
		t.Fatalf("before the PUT: %+v", got)
	}
	if _, err := f.uc.Resolve(ctx, file.ID.String()); fileReason(err) != "FILE_NOT_READY" {
		t.Fatalf("Resolve before the PUT = %v; want FILE_NOT_READY", err)
	}
	f.store.objects[incoming] = []byte("MThd-first")
	// Another key looks at it: files belong to no key.
	got, err := f.uc.Get(ctx, f.keyB, file.ID.String())
	if err != nil || got.Status != SunoFileProcessing || len(f.queue.promotes) != 1 {
		t.Fatalf("after the PUT: %+v, %v, promotes %d", got, err, len(f.queue.promotes))
	}
	if err := f.uc.ProcessPromote(ctx, f.queue.promotes[0]); err != nil {
		t.Fatal(err)
	}
	final := "files/" + file.ID.String()
	got, _ = f.repo.Get(ctx, file.ID)
	if got.Status != SunoFileReady || string(f.store.objects[final]) != "MThd-first" || f.store.objects[incoming] != nil {
		t.Fatalf("after promotion: %+v, final %q, incoming %q", got, f.store.objects[final], f.store.objects[incoming])
	}
	// The upload_url still works for a while: writing it again changes
	// nothing about the ready file.
	f.store.objects[incoming] = []byte("something else")
	if _, err := f.uc.Get(ctx, f.keyA, file.ID.String()); err != nil {
		t.Fatal(err)
	}
	if err := f.uc.ProcessPromote(ctx, SunoFilePromotePayload{FileID: file.ID}); err != nil {
		t.Fatal(err)
	}
	if string(f.store.objects[final]) != "MThd-first" {
		t.Fatalf("final = %q; a later PUT changed a ready file", f.store.objects[final])
	}
	// The purge clears what was written after the upload_url ran out.
	f.repo.mu.Lock()
	past := time.Now().Add(-time.Minute)
	f.repo.files[file.ID].UploadExpiresAt = &past
	f.repo.mu.Unlock()
	if _, err := f.uc.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if f.store.objects[incoming] != nil || f.store.objects[final] == nil {
		t.Fatalf("after purge: incoming %q, final %q; want the stray upload gone, the file kept", f.store.objects[incoming], f.store.objects[final])
	}
}

func TestFileUploadTooLargeFails(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	file, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{})
	incoming := "files/incoming/" + file.ID.String()
	f.store.objects[incoming] = make([]byte, SunoFileMaxBytes+1)
	_, _ = f.uc.Get(ctx, f.keyA, file.ID.String())
	if err := f.uc.ProcessPromote(ctx, f.queue.promotes[0]); err != nil {
		t.Fatal(err)
	}
	got, _ := f.repo.Get(ctx, file.ID)
	if got.Status != SunoFileError || got.ErrorCode != SunoFileErrTooLarge || f.store.objects[incoming] != nil {
		t.Fatalf("file = %+v; want error, the upload deleted", got)
	}
}

func TestFileBelongsToNoKey(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	file, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Data: []byte("abc")})
	if _, err := f.uc.Get(ctx, f.keyB, file.ID.String()); err != nil {
		t.Fatalf("another key could not read the file: %v", err)
	}
	if err := f.uc.Delete(ctx, f.keyB, file.ID.String()); err != nil {
		t.Fatalf("another key could not delete the file: %v", err)
	}
	if _, err := f.repo.Get(ctx, file.ID); !errors.Is(err, ErrSunoFileNotFound) || len(f.store.objects) != 0 {
		t.Fatalf("after delete: %v, objects %v", err, f.store.objects)
	}
	if _, err := f.uc.Get(ctx, f.keyA, "not-a-uuid"); !errors.Is(err, ErrSunoFileNotFound) {
		t.Fatalf("a bad id = %v; want not found", err)
	}
}

func TestFileResolveRecordsUseAtMostHourly(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	file, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Data: []byte("abc")})
	first := time.Now().Add(-10 * time.Minute)
	f.uc.now = func() time.Time { return first }
	if _, err := f.uc.Resolve(ctx, file.ID.String()); err != nil {
		t.Fatal(err)
	}
	f.uc.now = time.Now
	if _, err := f.uc.Resolve(ctx, file.ID.String()); err != nil {
		t.Fatal(err)
	}
	got, _ := f.repo.Get(ctx, file.ID)
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(first) {
		t.Fatalf("last used = %v; want the first use kept within the hour", got.LastUsedAt)
	}
}

func TestFilePurge(t *testing.T) {
	ctx := context.Background()
	f := newFileFixture(t)
	now := time.Now()
	old := now.Add(-60 * 24 * time.Hour)
	mk := func(status string) *SunoFile {
		file, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Data: []byte("x")})
		f.repo.mu.Lock()
		f.repo.files[file.ID].Status = status
		f.repo.mu.Unlock()
		return file
	}
	readyOld := mk(SunoFileReady)
	f.repo.backdate(readyOld.ID, old, old, nil)
	readyUsed := mk(SunoFileReady)
	recent := now.Add(-time.Hour)
	f.repo.backdate(readyUsed.ID, old, old, &recent)
	failedOld := mk(SunoFileError)
	f.repo.backdate(failedOld.ID, old, old, nil)
	failedNew := mk(SunoFileError)
	waiting, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{})
	expired := now.Add(-time.Minute)
	f.repo.mu.Lock()
	f.repo.files[waiting.ID].UploadExpiresAt = &expired
	f.repo.mu.Unlock()

	left := func() []uuid.UUID {
		var ids []uuid.UUID
		for id := range f.repo.files {
			ids = append(ids, id)
		}
		return ids
	}
	// Idle cleanup off (the default): ready files stay forever.
	if n, err := f.uc.PurgeExpired(ctx); err != nil || n != 2 {
		t.Fatalf("purge = %d, %v; want the old failure and the abandoned upload", n, err)
	}
	ids := left()
	if !slices.Contains(ids, readyOld.ID) || !slices.Contains(ids, readyUsed.ID) || !slices.Contains(ids, failedNew.ID) ||
		slices.Contains(ids, failedOld.ID) || slices.Contains(ids, waiting.ID) {
		t.Fatalf("left = %v", ids)
	}
	// On, at 30 days: only the file unused for that long goes.
	f.tuning.t.FileIdleRetention = 30 * 24 * time.Hour
	if n, err := f.uc.PurgeExpired(ctx); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v; want the idle file", n, err)
	}
	ids = left()
	if slices.Contains(ids, readyOld.ID) || !slices.Contains(ids, readyUsed.ID) {
		t.Fatalf("left = %v; want the idle file gone, the recently used one kept", ids)
	}
	if f.store.objects["files/"+readyOld.ID.String()] != nil {
		t.Fatal("the idle file's bytes were left behind")
	}
}

func TestCleanSunoFileName(t *testing.T) {
	for in, want := range map[string]string{
		"song.mp3":               "song.mp3",
		"../../etc/passwd":       "passwd",
		`C:\Users\x\voice.wav`:   "voice.wav",
		"a\x00b\x1fc.mid":        "abc.mid",
		"..":                     "",
		"  spaced name.flac  ":   "spaced name.flac",
		strings.Repeat("长", 200): strings.Repeat("长", 85),
	} {
		if got := CleanSunoFileName(in); got != want {
			t.Errorf("CleanSunoFileName(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestFileErrorsHaveV0Codes(t *testing.T) {
	resp := fileErrorResponse("r1", ErrSunoFileNotFound)
	if resp.StatusCode != http.StatusNotFound || !bytes.Contains(resp.Body, []byte(`"file_not_found"`)) {
		t.Fatalf("resp = %d %s", resp.StatusCode, resp.Body)
	}
}
