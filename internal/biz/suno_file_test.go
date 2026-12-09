package biz

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

type memSunoFileRepo struct {
	mu     sync.Mutex
	files  map[uuid.UUID]*SunoFile
	getErr error
}

func newMemSunoFileRepo() *memSunoFileRepo {
	return &memSunoFileRepo{files: map[uuid.UUID]*SunoFile{}}
}

func (r *memSunoFileRepo) Create(_ context.Context, f *SunoFile) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *f
	r.files[f.ID] = &cp
	return nil
}

func (r *memSunoFileRepo) Get(_ context.Context, id uuid.UUID) (*SunoFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getErr != nil {
		return nil, r.getErr
	}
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

func (r *memSunoFileRepo) ListPurgeable(_ context.Context, uploadBefore, errorBefore time.Time, idleBefore *time.Time, limit int) ([]*SunoFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoFile
	for _, f := range r.files {
		used := f.CreatedAt
		if f.LastUsedAt != nil {
			used = *f.LastUsedAt
		}
		switch {
		case f.Status == SunoFileProcessing && f.Source == SunoFileSourceUpload && f.UpdatedAt.Before(uploadBefore),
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

// backdate moves a file's times back, as if it had been made or used then.
func (r *memSunoFileRepo) backdate(id uuid.UUID, created, updated time.Time, used *time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f := r.files[id]
	f.CreatedAt, f.UpdatedAt, f.LastUsedAt = created, updated, used
}

type memSunoFileQueue struct {
	mu      sync.Mutex
	fetches []SunoFileFetchPayload
}

func (q *memSunoFileQueue) EnqueueFileFetch(_ context.Context, p SunoFileFetchPayload) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.fetches = append(q.fetches, p)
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
	file, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Body: strings.NewReader("ID3data"), Filename: "../../etc/x\x00.mid"})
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
	if _, err := f.uc.Create(ctx, "sk-suno-nope", SunoFileCreateInput{Body: strings.NewReader("x")}); fileReason(err) != "UNAUTHORIZED" {
		t.Fatalf("create with a bad key = %v; want UNAUTHORIZED", err)
	}
	if _, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Body: strings.NewReader("")}); err == nil {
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

func TestFileUploadIsStoredAsItArrives(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	// Larger than any one read, so it arrives in pieces.
	data := bytes.Repeat([]byte("0123456789abcdef"), 64<<10)
	file, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Body: iotest.OneByteReader(bytes.NewReader(data[:4096])), Filename: "a.wav"})
	if err != nil || file.Size != 4096 {
		t.Fatalf("one byte at a time: %+v, %v", file, err)
	}
	file, err = f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Body: bytes.NewReader(data)})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.repo.Get(ctx, file.ID)
	if got.Status != SunoFileReady || got.Size != int64(len(data)) || !bytes.Equal(f.store.objects[file.ObjectKey], data) {
		t.Fatalf("file = %+v, stored %d bytes; want ready with all %d", got, len(f.store.objects[file.ObjectKey]), len(data))
	}
	if _, err := f.uc.Resolve(ctx, file.ID.String()); err != nil {
		t.Fatalf("Resolve = %v; want the uploaded file usable at once", err)
	}
}

// failingReader returns data, then err.
type failingReader struct {
	data string
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.data == "" {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

// zeroReader reads zeros forever.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestFileUploadFailuresLeaveNothing(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		body   io.Reader
		putErr error
		status int
		reason string
	}{
		{"empty", strings.NewReader(""), nil, http.StatusBadRequest, "INVALID_REQUEST"},
		{"larger than allowed", io.LimitReader(zeroReader{}, SunoFileMaxBytes+1), nil, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE"},
		{"cut by the server's body limit", &failingReader{data: "abc", err: &http.MaxBytesError{Limit: 3}}, nil, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE"},
		{"cut short by the client", &failingReader{data: "abc", err: io.ErrUnexpectedEOF}, nil, http.StatusBadRequest, "INVALID_REQUEST"},
		{"cut before the first byte", &failingReader{err: io.ErrUnexpectedEOF}, nil, http.StatusBadRequest, "INVALID_REQUEST"},
		{"storage down", strings.NewReader("abc"), errors.New("connection refused"), http.StatusServiceUnavailable, "STORAGE_UNAVAILABLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFileFixture(t)
			f.store.putErr = tc.putErr
			_, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Body: tc.body})
			if se := kerrors.FromError(err); se.Code != int32(tc.status) || se.Reason != tc.reason {
				t.Fatalf("Create = %v; want %d %s", err, tc.status, tc.reason)
			}
			if len(f.repo.files) != 0 || len(f.store.objects) != 0 {
				t.Fatalf("left behind: files %d, objects %d", len(f.repo.files), len(f.store.objects))
			}
		})
	}
	// A failed store is the client's doing when it went away, the
	// storage's when it ran out of time after the whole body had arrived.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	late, cancelLate := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancelLate()
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		status int
		reason string
	}{
		{"client gone after sending everything", gone, http.StatusBadRequest, "INVALID_REQUEST"},
		{"storage still busy at the deadline", late, http.StatusServiceUnavailable, "STORAGE_UNAVAILABLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFileFixture(t)
			f.store.putErr = tc.ctx.Err()
			_, err := f.uc.Create(tc.ctx, f.keyA, SunoFileCreateInput{Body: strings.NewReader("abc")})
			if se := kerrors.FromError(err); se.Code != int32(tc.status) || se.Reason != tc.reason {
				t.Fatalf("Create = %v; want %d %s", err, tc.status, tc.reason)
			}
			if len(f.repo.files) != 0 || len(f.store.objects) != 0 {
				t.Fatalf("left behind: files %d, objects %d", len(f.repo.files), len(f.store.objects))
			}
		})
	}
	if !uploadAbandoned(late, &uploadReader{}) {
		t.Error("a deadline reached while the client was still sending is the client's doing")
	}

	f := newFileFixture(t)
	if _, err := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{}); !errors.Is(err, ErrSunoFileSourceRequired) {
		t.Fatalf("neither a file nor a link = %v; want ErrSunoFileSourceRequired", err)
	}
}

func TestFileBelongsToNoKey(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	file, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Body: strings.NewReader("abc")})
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
	file, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Body: strings.NewReader("abc")})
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
		file, _ := f.uc.Create(ctx, f.keyA, SunoFileCreateInput{Body: strings.NewReader("x")})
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
	// An upload a stopped replica left processing, and one still arriving.
	abandoned := mk(SunoFileProcessing)
	f.repo.backdate(abandoned.ID, now.Add(-time.Hour), now.Add(-time.Hour), nil)
	arriving := mk(SunoFileProcessing)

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
		!slices.Contains(ids, arriving.ID) || slices.Contains(ids, failedOld.ID) || slices.Contains(ids, abandoned.ID) {
		t.Fatalf("left = %v", ids)
	}
	if f.store.objects["files/"+abandoned.ID.String()] != nil {
		t.Fatal("the abandoned upload's bytes were left behind")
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

func TestFileCreateFromURLForKeyAndWaitForReady(t *testing.T) {
	ctx := context.Background()
	f := newFileFixture(t)
	f.uc.waitPollInterval = time.Millisecond

	// 1. Operation-specific maxBytes is enforced by ProcessFetch.
	keyID := uuid.New()
	file, err := f.uc.CreateFromURLForKey(ctx, keyID, "https://cdn.example.com/score.mid?sig=secret", SunoMIDIUploadMaxBytes)
	if err != nil {
		t.Fatalf("CreateFromURLForKey: %v", err)
	}
	if file.Status != SunoFileProcessing || file.Source != SunoFileSourceURL || file.SourceHost != "cdn.example.com" {
		t.Fatalf("file = %+v; want processing url from cdn.example.com", file)
	}
	if len(f.queue.fetches) != 1 || f.queue.fetches[0].MaxBytes != SunoMIDIUploadMaxBytes {
		t.Fatalf("queued fetches = %+v; want MaxBytes=%d", f.queue.fetches, SunoMIDIUploadMaxBytes)
	}

	// Still processing when WaitForReady times out.
	if _, err := f.uc.WaitForReady(ctx, file.ID.String(), 3*time.Millisecond); !errors.Is(err, ErrSunoFileStillProcessing) {
		t.Fatalf("WaitForReady(processing) = %v; want ErrSunoFileStillProcessing", err)
	}

	// Exceeding MaxBytes marks the file failed and WaitForReady surfaces SunoFileFailedError.
	f.fetcher.data = make([]byte, SunoMIDIUploadMaxBytes+1)
	if err := f.uc.ProcessFetch(ctx, f.queue.fetches[0]); err != nil {
		t.Fatalf("ProcessFetch(too large): %v", err)
	}
	_, err = f.uc.WaitForReady(ctx, file.ID.String(), 10*time.Millisecond)
	var failed *SunoFileFailedError
	if !errors.As(err, &failed) || failed.Code != RemoteFetchTooLarge {
		t.Fatalf("WaitForReady(error) = %v; want SunoFileFailedError(%s)", err, RemoteFetchTooLarge)
	}

	// 2. Processing -> ready transition observed within the WaitForReady poll window.
	f.fetcher.data = []byte("MThd-midi")
	file2, err := f.uc.CreateFromURLForKey(ctx, keyID, "https://cdn.example.com/ok.mid", SunoMIDIUploadMaxBytes)
	if err != nil {
		t.Fatalf("CreateFromURLForKey(2): %v", err)
	}
	payload2 := f.queue.fetches[1]
	go func() {
		time.Sleep(5 * time.Millisecond)
		_ = f.uc.ProcessFetch(context.Background(), payload2)
	}()
	ready, err := f.uc.WaitForReady(ctx, file2.ID.String(), 200*time.Millisecond)
	if err != nil || ready == nil || ready.Status != SunoFileReady || ready.Size != int64(len("MThd-midi")) {
		t.Fatalf("WaitForReady(transition) = %+v, %v; want ready file", ready, err)
	}

	// 3. Unknown ID returns ErrSunoFileNotFound.
	if _, err := f.uc.WaitForReady(ctx, uuid.NewString(), 5*time.Millisecond); !errors.Is(err, ErrSunoFileNotFound) {
		t.Fatalf("WaitForReady(missing) = %v; want ErrSunoFileNotFound", err)
	}
}

type hookRemoteFetcher struct {
	onFetch func(ctx context.Context, dst ObjectStore, key string) (*SunoRemoteFile, error)
}

func (h *hookRemoteFetcher) FetchToStore(ctx context.Context, _ string, _ int64, dst ObjectStore, key string) (*SunoRemoteFile, error) {
	return h.onFetch(ctx, dst, key)
}

// DiscardNew revokes processing status before deleting storage/DB so a racing
// ProcessFetch cannot promote the file to ready and leave an orphaned object.
func TestDiscardNewPreventsOrphanObjectWhenFetchRaces(t *testing.T) {
	ctx := context.Background()
	f := newFileFixture(t)
	f.uc.fetcher = &hookRemoteFetcher{
		onFetch: func(ctx context.Context, dst ObjectStore, key string) (*SunoRemoteFile, error) {
			data := []byte("raced-bytes")
			if _, err := dst.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "application/octet-stream"); err != nil {
				return nil, err
			}
			// Simulate DiscardNew running after bytes are written but before
			// ProcessFetch calls UpdateStatus(processing -> ready).
			f.uc.DiscardNew(ctx, f.repo.files[f.queue.fetches[0].FileID])
			return &SunoRemoteFile{Filename: "raced.mp3", Size: int64(len(data))}, nil
		},
	}

	file, err := f.uc.CreateFromURLForKey(ctx, uuid.New(), "https://cdn.example.com/raced.mp3", SunoFileMaxBytes)
	if err != nil {
		t.Fatalf("CreateFromURLForKey: %v", err)
	}
	if err := f.uc.ProcessFetch(ctx, f.queue.fetches[0]); err != nil {
		t.Fatalf("ProcessFetch: %v", err)
	}
	got, err := f.repo.Get(ctx, file.ID)
	if err != nil || got.Status != SunoFileError || got.ErrorCode != "discarded" {
		t.Fatalf("discarded file row = (%+v, %v); want error/discarded kept for file:purge", got, err)
	}
	if _, err := f.store.Stat(ctx, file.ObjectKey); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("raced object %s leaked in ObjectStore: %v", file.ObjectKey, err)
	}
}

func TestFileErrorsHaveV0Codes(t *testing.T) {
	resp := fileErrorResponse("r1", ErrSunoFileNotFound)
	if resp.StatusCode != http.StatusNotFound || !bytes.Contains(resp.Body, []byte(`"file_not_found"`)) {
		t.Fatalf("resp = %d %s", resp.StatusCode, resp.Body)
	}
}
