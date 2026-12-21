package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
)

type memSettingRepo struct {
	mu    sync.Mutex
	data  map[string][]byte
	err   error
	loads map[string]int
}

func newMemSettingRepo() *memSettingRepo {
	return &memSettingRepo{
		data:  map[string][]byte{},
		loads: map[string]int{},
	}
}

func (m *memSettingRepo) Load(_ context.Context, key string, v any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loads[key]++
	if m.err != nil {
		return false, m.err
	}
	raw, ok := m.data[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, v)
}

func (m *memSettingRepo) Save(_ context.Context, key string, v any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m.data[key] = raw
	return nil
}

func (m *memSettingRepo) loadCount(key string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loads[key]
}

func testMediaSigningKey(t *testing.T) []byte {
	t.Helper()
	key, err := biz.NewMediaSigningKey(&conf.Auth{SecretKey: strings.Repeat("s", 48)})
	if err != nil {
		t.Fatalf("NewMediaSigningKey: %v", err)
	}
	return key
}

func TestLocalBackendRoundTripAtomicPureLayoutAndEmptyDirCleanup(t *testing.T) {
	ctx := context.Background()
	rootDir := filepath.Join(t.TempDir(), "media-lazy")

	// Filesystem rejects non-empty KeyPrefix.
	if _, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider:  biz.ObjectStorageProviderFilesystem,
		KeyPrefix: "tenant1",
	}, LocalStorageOptions{
		LocalDir:   rootDir,
		SigningKey: testMediaSigningKey(t),
	}); err == nil {
		t.Fatal("expected buildFilesystemBackend to reject non-empty KeyPrefix")
	}

	b, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider: biz.ObjectStorageProviderFilesystem,
	}, LocalStorageOptions{
		LocalDir:   rootDir,
		SigningKey: testMediaSigningKey(t),
	})
	if err != nil {
		t.Fatalf("buildFilesystemBackend: %v", err)
	}

	// Lazy root creation: directory must NOT exist before first Put/Test.
	if _, err := os.Stat(rootDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rootDir should not be created eagerly; stat err = %v", err)
	}
	// Missing reads return ErrObjectNotFound and Delete is a no-op.
	if _, err := b.Stat(ctx, "clips/c1/audio.mp3"); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Stat before creation = %v, want ErrObjectNotFound", err)
	}
	if _, err := b.Open(ctx, "clips/c1/audio.mp3"); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Open before creation = %v, want ErrObjectNotFound", err)
	}
	if err := b.Delete(ctx, "clips/c1/audio.mp3"); err != nil {
		t.Fatalf("Delete before creation = %v, want nil", err)
	}

	// Test() writes and cleans up probe inside .suno2api-tmp without polluting business dirs.
	ok, err := b.Test(ctx)
	if err != nil || !ok {
		t.Fatalf("Test = (%v, %v), want (true, nil)", ok, err)
	}
	tmpEntries, err := os.ReadDir(filepath.Join(rootDir, biz.LocalStorageTempDir))
	if err != nil || len(tmpEntries) != 0 {
		t.Fatalf("expected 0 probe files left in %s, got (%d, %v)", biz.LocalStorageTempDir, len(tmpEntries), err)
	}

	// Put known size with MP3 magic bytes.
	payload := append([]byte("ID3\x03\x00\x00\x00\x00\x00\x00"), []byte("hello-suno-audio")...)
	info, err := b.Put(ctx, "clips/c1/audio.mp3", bytes.NewReader(payload), int64(len(payload)), "audio/mpeg")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if info.Key != "clips/c1/audio.mp3" || info.Size != int64(len(payload)) || info.ETag == "" || info.ContentType != "audio/mpeg" {
		t.Fatalf("unexpected Put info: %+v", info)
	}

	// Put, Stat, and openMedia all return the exact same unified ETag.
	stClip, err := b.Stat(ctx, "clips/c1/audio.mp3")
	if err != nil || stClip.ETag != info.ETag {
		t.Fatalf("Stat ETag = %q (err=%v), want Put ETag %q", stClip.ETag, err, info.ETag)
	}
	signedURL, err := b.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil {
		t.Fatal(err)
	}
	parsedSigned, _ := url.Parse(signedURL)
	mf, err := b.openMedia(ctx, biz.LocalMediaRequest{
		Key:    "clips/c1/audio.mp3",
		Exp:    parsedSigned.Query().Get("exp"),
		Sig:    parsedSigned.Query().Get("sig"),
		HasExp: true,
		HasSig: true,
	})
	if err != nil {
		t.Fatalf("openMedia: %v", err)
	}
	_ = mf.Content.Close()
	if mf.Info.ETag != info.ETag || mf.Public || mf.ExpiresAt.IsZero() {
		t.Fatalf("openMedia = (etag=%q public=%v exp=%v), want etag=%q public=false non-zero exp", mf.Info.ETag, mf.Public, mf.ExpiresAt, info.ETag)
	}

	// Verify exact 1:1 mirror layout, permissions (0750/0640 on Unix, respecting umask), and zero stray files.
	wantDiskPath := filepath.Join(rootDir, "clips", "c1", "audio.mp3")
	diskBytes, err := os.ReadFile(wantDiskPath)
	if err != nil || !bytes.Equal(diskBytes, payload) {
		t.Fatalf("1:1 disk file read = (%d bytes, %v)", len(diskBytes), err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(wantDiskPath)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o007 != 0 {
			t.Fatalf("media file mode = %o, want no world permissions", fi.Mode().Perm())
		}
		if fi.Mode().Perm()&0o640 != 0o640 && fi.Mode().Perm()&0o600 == 0 {
			t.Fatalf("unexpected media file mode = %o", fi.Mode().Perm())
		}
	}
	var allFiles []string
	if err := filepath.WalkDir(rootDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(rootDir, p)
			allFiles = append(allFiles, filepath.ToSlash(rel))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(allFiles) != 1 || allFiles[0] != "clips/c1/audio.mp3" {
		t.Fatalf("expected pure 1:1 layout with only target file, got %v", allFiles)
	}

	// Open returns a real seekable file independent of root lifetime.
	rc, err := b.Open(ctx, "clips/c1/audio.mp3")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	seeker, ok := rc.(io.ReadSeekCloser)
	if !ok {
		t.Fatalf("Open returned %T, want io.ReadSeekCloser", rc)
	}
	if _, err := seeker.Seek(10, io.SeekStart); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	tail, err := io.ReadAll(seeker)
	_ = seeker.Close()
	if err != nil || string(tail) != "hello-suno-audio" {
		t.Fatalf("Seek+Read = (%q, %v), want hello-suno-audio", tail, err)
	}

	// Put unknown length (-1) without extension -> Stat sniffs ContentType from file header.
	wavHeader := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 32)...)
	if _, err := b.Put(ctx, "files/f1", iotest.OneByteReader(bytes.NewReader(wavHeader)), -1, ""); err != nil {
		t.Fatalf("Put(-1): %v", err)
	}
	st, err := b.Stat(ctx, "files/f1")
	if err != nil {
		t.Fatalf("Stat(files/f1): %v", err)
	}
	if st.Size != int64(len(wavHeader)) || st.ContentType != "audio/wav" || st.ETag == "" || st.LastModified.IsZero() {
		t.Fatalf("unexpected Stat(files/f1): %+v", st)
	}

	// Delete removes regular file, cleans up empty parent dirs (up to 3 levels),
	// is idempotent, and refuses deleting directories.
	if _, err := b.Put(ctx, "voices/recordings/r1/sample.wav", bytes.NewReader(wavHeader), int64(len(wavHeader)), "audio/wav"); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(ctx, "voices/recordings/r1/sample.wav"); err != nil {
		t.Fatalf("Delete voice recording: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "voices")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected empty ancestor dirs up to 3 levels to be cleaned, stat(voices) = %v", err)
	}
	if err := b.Delete(ctx, "files/f1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "files")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected empty files/ dir to be cleaned, stat(files) = %v", err)
	}
	if err := b.Delete(ctx, "files/f1"); err != nil {
		t.Fatalf("second Delete should succeed: %v", err)
	}
	if err := b.Delete(ctx, "clips/c1"); err == nil {
		t.Fatal("Delete on directory must fail (non-recursive)")
	}
	if _, err := b.Stat(ctx, "clips/c1/audio.mp3"); err != nil {
		t.Fatalf("directory delete attempt must not remove child files: %v", err)
	}
}

func TestLocalBackendSizeMismatchAndSymlinkProtection(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	b, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider: biz.ObjectStorageProviderFilesystem,
	}, LocalStorageOptions{
		LocalDir:   rootDir,
		SigningKey: testMediaSigningKey(t),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Declared size mismatch must fail and clean up temp file.
	if _, err := b.Put(ctx, "clips/c1/badsize.mp3", strings.NewReader("short"), 10, "audio/mpeg"); err == nil {
		t.Fatal("expected size mismatch error")
	}
	if tmpEntries, err := os.ReadDir(filepath.Join(rootDir, biz.LocalStorageTempDir)); err != nil || len(tmpEntries) != 0 {
		t.Fatalf("temp file leaked after failed Put: (%d, %v)", len(tmpEntries), err)
	}

	// 2. Invalid key segments rejected before local path operations.
	for _, bad := range []string{
		"",
		"/etc/passwd",
		"..",
		"clips/../files/a",
		"clips/./a.mp3",
		"clips//a.mp3",
		`clips\a.mp3`,
		"clips/a\x00.mp3",
		"C:/clips/a.mp3",
		".suno2api-tmp/probe",
		"clips/.suno2api-tmp/a.mp3",
	} {
		if _, err := b.Put(ctx, bad, strings.NewReader("x"), 1, "audio/mpeg"); err == nil {
			t.Fatalf("Put accepted invalid key %q", bad)
		}
		if _, err := b.Open(ctx, bad); err == nil {
			t.Fatalf("Open accepted invalid key %q", bad)
		}
		if _, err := b.PresignGet(ctx, bad, time.Minute, ""); err == nil {
			t.Fatalf("PresignGet accepted invalid key %q", bad)
		}
	}

	// 3. Symlink escaping root rejected on file and intermediate directory by os.Root.
	if runtime.GOOS != "windows" {
		outsideDir := t.TempDir()
		outside := filepath.Join(outsideDir, "secret.txt")
		if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(rootDir, "clips", "c1"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(rootDir, "clips", "c1", "link.mp3")); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Open(ctx, "clips/c1/link.mp3"); err == nil {
			t.Fatal("Open must reject symlink escaping root")
		}
		if _, err := b.Stat(ctx, "clips/c1/link.mp3"); err == nil {
			t.Fatal("Stat must reject symlink escaping root")
		}
		if err := b.Delete(ctx, "clips/c1/link.mp3"); err == nil {
			t.Fatal("Delete must reject symlink leaf")
		}
		if _, err := b.Put(ctx, "clips/c1/link.mp3", strings.NewReader("overwrite"), 9, "audio/mpeg"); err == nil {
			t.Fatal("Put must reject overwriting symlink leaf")
		}
		if err := os.Symlink(outsideDir, filepath.Join(rootDir, "clips", "escape")); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Open(ctx, "clips/escape/secret.txt"); err == nil {
			t.Fatal("Open must reject symlink directory escaping root")
		}
		bPub, err := buildFilesystemBackend(biz.ObjectStorageConfig{
			Provider:   biz.ObjectStorageProviderFilesystem,
			PublicRead: true,
		}, LocalStorageOptions{
			LocalDir:   rootDir,
			SigningKey: testMediaSigningKey(t),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bPub.openMedia(ctx, biz.LocalMediaRequest{Key: "clips/escape/audio.mp3"}); err == nil || errors.Is(err, biz.ErrObjectNotFound) {
			t.Fatalf("openMedia via escaping symlink dir = %v, want non-nil non-not-found error", err)
		}
		if raw, err := os.ReadFile(outside); err != nil || string(raw) != "top-secret" {
			t.Fatalf("outside file must remain intact: (%q, %v)", raw, err)
		}
	}
}

func TestCleanupStaleLocalTempFiles(t *testing.T) {
	rootDir := t.TempDir()
	// Missing .suno2api-tmp is a clean no-op.
	if n, err := CleanupStaleLocalTempFiles(rootDir, 2*time.Hour); err != nil || n != 0 {
		t.Fatalf("CleanupStaleLocalTempFiles(missing) = (%d, %v), want (0, nil)", n, err)
	}

	tmpDir := filepath.Join(rootDir, biz.LocalStorageTempDir)
	if err := os.MkdirAll(tmpDir, 0o750); err != nil {
		t.Fatal(err)
	}
	stalePath := filepath.Join(tmpDir, "put-stale")
	freshPath := filepath.Join(tmpDir, "put-fresh")
	if err := os.WriteFile(stalePath, []byte("orphan"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshPath, []byte("active"), 0o640); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(stalePath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	n, err := CleanupStaleLocalTempFiles(rootDir, 2*time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("CleanupStaleLocalTempFiles = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := os.Stat(stalePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale temp file should be deleted, stat err = %v", err)
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Fatalf("fresh temp file must be kept, stat err = %v", err)
	}
}

func TestObjectStoreFirstClassFilesystemNoSilentDowngradeAndPublicWhitelist(t *testing.T) {
	ctx := context.Background()
	box, err := secure.NewBox(strings.Repeat("x", 32), "test-store-fallback")
	if err != nil {
		t.Fatal(err)
	}
	sigKey := testMediaSigningKey(t)

	// 1. Empty DB + empty local_dir -> ErrObjectStorageNotConfigured.
	emptyRepo := newMemSettingRepo()
	unconfigured := NewObjectStore(emptyRepo, box, LocalStorageOptions{SigningKey: sigKey})
	if _, err := unconfigured.Stat(ctx, "clips/c1/a.mp3"); !errors.Is(err, ErrObjectStorageNotConfigured) {
		t.Fatalf("empty DB + empty local_dir err = %v, want ErrObjectStorageNotConfigured", err)
	}
	if _, err := biz.ResolveLocalMediaReader(unconfigured).OpenLocalMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/a.mp3"}); !errors.Is(err, biz.ErrMediaUnavailable) {
		t.Fatalf("OpenLocalMedia on unconfigured = %v, want ErrMediaUnavailable", err)
	}

	// 2. Empty DB + non-empty local_dir -> first-class private filesystem (PublicRead=false).
	localDir := t.TempDir()
	store := NewObjectStore(emptyRepo, box, LocalStorageOptions{
		LocalDir:   localDir,
		SigningKey: sigKey,
		Settings:   emptyRepo,
	})
	if _, err := store.Put(ctx, "clips/c1/audio.mp3", strings.NewReader("clip-data"), 9, "audio/mpeg"); err != nil {
		t.Fatalf("default filesystem Put: %v", err)
	}
	dl, err := biz.ResolveDownloadURL(ctx, store, time.Now(), "clips/c1/audio.mp3", time.Hour, "song.mp3")
	if err != nil || dl.ExpiresAt == nil || !strings.Contains(dl.URL, "sig=") {
		t.Fatalf("default filesystem DownloadURL = (%+v, %v), want signed private URL with ExpiresAt", dl, err)
	}

	// 3. Filesystem with PublicRead=true: ONLY canonical 3-segment published
	// clips/<id>/<artifact> are public and return clean URLs without ?filename=;
	// clips/test/..., nested clips/archive/files/..., files/ and voices/ stay strictly private.
	if err := emptyRepo.Save(ctx, "object_storage", map[string]any{
		"provider":          biz.ObjectStorageProviderFilesystem,
		"local_public_read": true,
	}); err != nil {
		t.Fatal(err)
	}
	InvalidateObjectStoreCache(store)
	for _, pubKey := range []string{
		"clips/c1/audio.mp3",
		"clips/c1/audio.wav",
		"clips/c1/audio_fallback.wav",
		"clips/c1/cover.jpg",
		"clips/c1/cover_large.jpg",
		"clips/c1/transcription.mid",
	} {
		clipDL, err := biz.ResolveDownloadURL(ctx, store, time.Now(), pubKey, time.Hour, "Song.mp3")
		if err != nil || clipDL.ExpiresAt != nil || strings.Contains(clipDL.URL, "sig=") || strings.Contains(clipDL.URL, "filename=") {
			t.Fatalf("public %s DownloadURL = (%+v, %v), want clean unsigned permanent URL without filename", pubKey, clipDL, err)
		}
	}
	for _, privKey := range []string{
		"files/f1",
		"voices/recordings/r1/sample.wav",
		"clips/archive/files/f1",
		"clips/test/c1/audio.mp3",
		"clips/c1/notes.json",
		"clips/c1/evil.html",
	} {
		if _, err := store.Put(ctx, privKey, strings.NewReader("private"), 7, "audio/wav"); err != nil {
			t.Fatalf("Put(%s): %v", privKey, err)
		}
		privDL, err := biz.ResolveDownloadURL(ctx, store, time.Now(), privKey, time.Hour, "")
		if err != nil || privDL.ExpiresAt == nil || !strings.Contains(privDL.URL, "sig=") {
			t.Fatalf("DownloadURL(%s) with publicRead=true = (%+v, %v), want signed URL with ExpiresAt", privKey, privDL, err)
		}
		// Unsigned access MUST be forbidden even when PublicRead=true.
		if _, err := biz.ResolveLocalMediaReader(store).OpenLocalMedia(ctx, biz.LocalMediaRequest{Key: privKey}); !errors.Is(err, biz.ErrMediaForbidden) {
			t.Fatalf("unsigned OpenLocalMedia(%s) = %v, want ErrMediaForbidden", privKey, err)
		}
	}

	// 4. Cloud storage failure MUST NOT silently fall back to filesystem,
	// and anonymous OpenLocalMedia must return ErrMediaUnavailable (404) without
	// decrypting cloud secrets or contacting any remote endpoint.
	var s3Hits atomic.Int32
	fakeS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s3Hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer fakeS3.Close()

	if err := emptyRepo.Save(ctx, "object_storage", map[string]any{
		"provider":       biz.ObjectStorageProviderS3,
		"endpoint":       fakeS3.URL,
		"bucket":         "bkt",
		"access_key":     "ak",
		"secret_key_box": "corrupted-ciphertext",
		"create_bucket":  true,
	}); err != nil {
		t.Fatal(err)
	}
	InvalidateObjectStoreCache(store)
	if _, err := store.Stat(ctx, "clips/c1/audio.mp3"); err == nil {
		t.Fatal("corrupt S3 secret must fail directly, not fall back to filesystem")
	}
	if _, err := biz.ResolveLocalMediaReader(store).OpenLocalMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/audio.mp3"}); !errors.Is(err, biz.ErrMediaUnavailable) {
		t.Fatalf("OpenLocalMedia on corrupt S3 config = %v, want ErrMediaUnavailable (404)", err)
	}
	if s3Hits.Load() != 0 {
		t.Fatalf("OpenLocalMedia contacted remote S3 %d times, want 0", s3Hits.Load())
	}

	// 5. DB read error MUST NOT silently fall back to filesystem (and must not be cached).
	InvalidateObjectStoreCache(store)
	emptyRepo.err = errors.New("db offline")
	if _, err := store.Stat(ctx, "clips/c1/audio.mp3"); err == nil {
		t.Fatal("DB error must not silently fall back to filesystem")
	}
	emptyRepo.err = nil

	// 6. Valid S3 (even with CreateBucket=true) -> OpenLocalMedia returns
	// ErrMediaUnavailable (404) with zero S3 network calls.
	if err := emptyRepo.Save(ctx, "object_storage", map[string]any{
		"provider":       biz.ObjectStorageProviderS3,
		"endpoint":       fakeS3.URL,
		"region":         "us-east-1",
		"bucket":         "bkt",
		"access_key":     "ak",
		"secret_key_box": box.Seal("sk"),
		"create_bucket":  true,
	}); err != nil {
		t.Fatal(err)
	}
	InvalidateObjectStoreCache(store)
	if _, err := biz.ResolveLocalMediaReader(store).OpenLocalMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/audio.mp3"}); !errors.Is(err, biz.ErrMediaUnavailable) {
		t.Fatalf("OpenLocalMedia when S3 is active = %v, want ErrMediaUnavailable", err)
	}
	if s3Hits.Load() != 0 {
		t.Fatalf("OpenLocalMedia triggered %d S3 calls (e.g. BucketExists/MakeBucket), want 0", s3Hits.Load())
	}
}

func TestObjectStoreTTLCacheAndInvalidation(t *testing.T) {
	ctx := context.Background()
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("c", 32), "test-store-cache")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := NewObjectStore(repo, box, LocalStorageOptions{
		LocalDir:   t.TempDir(),
		SigningKey: testMediaSigningKey(t),
		Settings:   repo,
	}).(*objectStore)
	store.now = func() time.Time { return now }

	if err := repo.Save(ctx, "auth", biz.AuthSettings{PublicBaseURL: "https://one.example.com"}); err != nil {
		t.Fatal(err)
	}

	// Multiple PresignGet calls within TTL hit cache: 1 object_storage load + 1 auth load.
	for i := 0; i < 6; i++ {
		u, err := store.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
		if err != nil || !strings.HasPrefix(u, "https://one.example.com/media/clips/c1/audio.mp3?") {
			t.Fatalf("PresignGet #%d = (%q, %v)", i, u, err)
		}
	}
	if got := repo.loadCount("object_storage"); got != 1 {
		t.Fatalf("object_storage DB loads within TTL = %d, want 1", got)
	}
	if got := repo.loadCount("auth"); got != 1 {
		t.Fatalf("auth DB loads within TTL = %d, want 1", got)
	}

	// Saving new settings without invalidation still serves cached values until TTL expires.
	if err := repo.Save(ctx, "auth", biz.AuthSettings{PublicBaseURL: "https://two.example.com"}); err != nil {
		t.Fatal(err)
	}
	uCached, err := store.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil || !strings.HasPrefix(uCached, "https://one.example.com/") {
		t.Fatalf("cached PresignGet = (%q, %v), want cached https://one.example.com/...", uCached, err)
	}

	// Explicit invalidation takes effect immediately.
	InvalidateObjectStoreCache(store)
	uFresh, err := store.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil || !strings.HasPrefix(uFresh, "https://two.example.com/") {
		t.Fatalf("invalidated PresignGet = (%q, %v), want https://two.example.com/...", uFresh, err)
	}

	// Advancing clock past TTL also reloads fresh settings.
	if err := repo.Save(ctx, "auth", biz.AuthSettings{PublicBaseURL: "https://three.example.com"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(objectStoreCacheTTL + time.Second)
	uExpired, err := store.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil || !strings.HasPrefix(uExpired, "https://three.example.com/") {
		t.Fatalf("post-TTL PresignGet = (%q, %v), want https://three.example.com/...", uExpired, err)
	}
}

func TestObjectStoreLocalMediaCheckNeverResurrectsStaleCloudBackend(t *testing.T) {
	ctx := context.Background()
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("d", 32), "test-store-cloud-cache")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	store := NewObjectStore(repo, box, LocalStorageOptions{
		LocalDir:   t.TempDir(),
		SigningKey: testMediaSigningKey(t),
		Settings:   repo,
	}).(*objectStore)
	store.now = func() time.Time { return now }

	saveS3 := func(pubEndpoint string) {
		t.Helper()
		if err := repo.Save(ctx, "object_storage", map[string]any{
			"provider":        biz.ObjectStorageProviderS3,
			"cloud_provider":  biz.ObjectStorageProviderS3,
			"endpoint":        "https://s3.us-east-1.amazonaws.com",
			"public_endpoint": pubEndpoint,
			"region":          "us-east-1",
			"bucket":          "my-bucket",
			"access_key":      "ak",
			"secret_key_box":  box.Seal("sk"),
			"bucket_lookup":   "auto",
			"public_read":     true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Prime cache with S3 v1.
	saveS3("https://s3-v1.example.com")
	u1, err := store.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil || u1 != "https://s3-v1.example.com/clips/c1/audio.mp3" {
		t.Fatalf("v1 PresignGet = (%q, %v), want https://s3-v1.example.com/...", u1, err)
	}

	// 2. Update S3 to v2 + InvalidateCache, then send /media/* BEFORE PresignGet.
	// activeLocalBackend must NOT resurrect v1 or extend backendCacheExp.
	saveS3("https://s3-v2.example.com")
	InvalidateObjectStoreCache(store)
	if _, err := store.OpenLocalMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/audio.mp3"}); !errors.Is(err, biz.ErrMediaUnavailable) {
		t.Fatalf("OpenLocalMedia after v2 save = %v, want ErrMediaUnavailable", err)
	}
	u2, err := store.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil || u2 != "https://s3-v2.example.com/clips/c1/audio.mp3" {
		t.Fatalf("v2 PresignGet after OpenLocalMedia = (%q, %v), want https://s3-v2.example.com/...", u2, err)
	}

	// 3. Update S3 to v3 without InvalidateCache (simulating another replica),
	// advance past TTL, and hit OpenLocalMedia BEFORE PresignGet:
	// activeLocalBackend must NOT renew backendCacheExp for expired v2!
	saveS3("https://s3-v3.example.com")
	now = now.Add(objectStoreCacheTTL + time.Second)
	if _, err := store.OpenLocalMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/audio.mp3"}); !errors.Is(err, biz.ErrMediaUnavailable) {
		t.Fatalf("OpenLocalMedia after TTL expiry = %v, want ErrMediaUnavailable", err)
	}
	u3, err := store.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil || u3 != "https://s3-v3.example.com/clips/c1/audio.mp3" {
		t.Fatalf("v3 PresignGet after TTL expiry + OpenLocalMedia = (%q, %v), want https://s3-v3.example.com/...", u3, err)
	}
}

func TestLocalBackendConcurrentPutAndTestStress(t *testing.T) {
	ctx := context.Background()
	rootDir := filepath.Join(t.TempDir(), "concurrent-media")
	b, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider: biz.ObjectStorageProviderFilesystem,
	}, LocalStorageOptions{
		LocalDir:   rootDir,
		SigningKey: testMediaSigningKey(t),
	})
	if err != nil {
		t.Fatal(err)
	}

	const workers = 8
	const iters = 20
	errCh := make(chan error, workers*iters*2)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			payload := []byte("concurrent-audio-payload")
			for i := 0; i < iters; i++ {
				key := "clips/worker-" + string(rune('a'+id)) + "/audio.mp3"
				if _, err := b.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)), "audio/mpeg"); err != nil {
					errCh <- err
					return
				}
				if ok, err := b.Test(ctx); err != nil || !ok {
					errCh <- errors.New("concurrent Test failed: " + err.Error())
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent Put/Test failure: %v", err)
	}
	tmpEntries, err := os.ReadDir(filepath.Join(rootDir, biz.LocalStorageTempDir))
	if err != nil || len(tmpEntries) != 0 {
		t.Fatalf("expected 0 leftover temp files after concurrent stress, got (%d, %v)", len(tmpEntries), err)
	}
}

func TestLocalBackendURLBasePriorityAndSigning(t *testing.T) {
	ctx := context.Background()
	repo := newMemSettingRepo()
	sigKey := testMediaSigningKey(t)
	dir := t.TempDir()

	// Priority 4: nothing configured and no request origin -> relative /media/...
	b, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider: biz.ObjectStorageProviderFilesystem,
	}, LocalStorageOptions{LocalDir: dir, SigningKey: sigKey, Settings: repo})
	if err != nil {
		t.Fatal(err)
	}
	u4, err := b.PresignGet(ctx, "clips/c1/My Song.mp3", time.Hour, "My Song.mp3")
	if err != nil {
		t.Fatalf("PresignGet(p4): %v", err)
	}
	if !strings.HasPrefix(u4, "/media/clips/c1/My%20Song.mp3?") {
		t.Fatalf("priority 4 URL = %q, want relative /media/clips/c1/My%%20Song.mp3?...", u4)
	}

	// Default http://localhost:5173 in AuthSettings must be ignored (still falls through to Priority 3/4).
	if err := repo.Save(ctx, "auth", biz.AuthSettings{PublicBaseURL: biz.DefaultPublicBaseURL}); err != nil {
		t.Fatal(err)
	}
	u4Default, err := b.PresignGet(ctx, "clips/c1/a.mp3", time.Hour, "")
	if err != nil || !strings.HasPrefix(u4Default, "/media/clips/c1/a.mp3?") {
		t.Fatalf("default AuthSettings.PublicBaseURL must be ignored, got %q (%v)", u4Default, err)
	}

	// Priority 3: verified synchronous request context Origin (LAN IP, domain, proxy, or loopback).
	reqCtx := biz.WithRequestOrigin(ctx, "http://192.168.1.10:8000")
	u3, err := b.PresignGet(reqCtx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil || !strings.HasPrefix(u3, "http://192.168.1.10:8000/media/clips/c1/audio.mp3?") {
		t.Fatalf("priority 3 URL = %q (%v), want http://192.168.1.10:8000/media/...", u3, err)
	}

	// Priority 2: explicit AuthSettings.PublicBaseURL overrides request context Origin.
	if err := repo.Save(ctx, "auth", biz.AuthSettings{PublicBaseURL: "https://site.example.com"}); err != nil {
		t.Fatal(err)
	}
	u2, err := b.PresignGet(reqCtx, "clips/c1/a.mp3", time.Hour, "")
	if err != nil || !strings.HasPrefix(u2, "https://site.example.com/media/clips/c1/a.mp3?") {
		t.Fatalf("priority 2 URL = %q (%v), want https://site.example.com/media/...", u2, err)
	}

	// Priority 1: storage.PublicEndpoint overrides everything.
	bPub, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderFilesystem,
		PublicEndpoint: "https://cdn.example.com/",
	}, LocalStorageOptions{LocalDir: dir, SigningKey: sigKey, Settings: repo})
	if err != nil {
		t.Fatal(err)
	}
	u1, err := bPub.PresignGet(reqCtx, "clips/c1/a.mp3", time.Hour, "track.mp3")
	if err != nil || !strings.HasPrefix(u1, "https://cdn.example.com/media/clips/c1/a.mp3?") {
		t.Fatalf("priority 1 URL = %q (%v), want https://cdn.example.com/media/...", u1, err)
	}

	// Verify signed query structure & key binding.
	parsed, err := url.Parse(u1)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if q.Get("exp") == "" || q.Get("sig") == "" || q.Get("filename") != "track.mp3" {
		t.Fatalf("unexpected query params: %v", q)
	}
	// A signature minted for clips/c1/a.mp3 must NOT verify for another key.
	if _, err := b.openMedia(ctx, biz.LocalMediaRequest{
		Key:      "clips/c1/other.mp3",
		Exp:      q.Get("exp"),
		Sig:      q.Get("sig"),
		Filename: q.Get("filename"),
		HasExp:   true,
		HasSig:   true,
		HasName:  true,
	}); !errors.Is(err, biz.ErrMediaForbidden) {
		t.Fatalf("cross-key signature must fail with ErrMediaForbidden, got %v", err)
	}
}
