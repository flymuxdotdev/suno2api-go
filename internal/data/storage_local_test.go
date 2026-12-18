package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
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
	data map[string][]byte
	err  error
}

func newMemSettingRepo() *memSettingRepo {
	return &memSettingRepo{data: map[string][]byte{}}
}

func (m *memSettingRepo) Load(_ context.Context, key string, v any) (bool, error) {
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

func testMediaSigningKey(t *testing.T) []byte {
	t.Helper()
	key, err := biz.NewMediaSigningKey(&conf.Auth{SecretKey: strings.Repeat("s", 48)})
	if err != nil {
		t.Fatalf("NewMediaSigningKey: %v", err)
	}
	return key
}

func TestLocalBackendRoundTripAtomicAndPureLayout(t *testing.T) {
	ctx := context.Background()
	rootDir := filepath.Join(t.TempDir(), "media-lazy")

	b, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider:  biz.ObjectStorageProviderFilesystem,
		KeyPrefix: "tenant1",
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
	// Only the empty .suno2api-tmp staging directory may exist; zero business files or probes.
	tmpEntries, err := os.ReadDir(filepath.Join(rootDir, biz.LocalStorageTempDir))
	if err != nil {
		t.Fatalf("ReadDir(.suno2api-tmp) after Test: %v", err)
	}
	if len(tmpEntries) != 0 {
		t.Fatalf("expected 0 probe files left in %s, got %d", biz.LocalStorageTempDir, len(tmpEntries))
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

	// Verify exact 1:1 mirror layout and zero sidecar/temp files.
	wantDiskPath := filepath.Join(rootDir, "tenant1", "clips", "c1", "audio.mp3")
	diskBytes, err := os.ReadFile(wantDiskPath)
	if err != nil || !bytes.Equal(diskBytes, payload) {
		t.Fatalf("1:1 disk file read = (%d bytes, %v)", len(diskBytes), err)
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
	if len(allFiles) != 1 || allFiles[0] != "tenant1/clips/c1/audio.mp3" {
		t.Fatalf("expected pure 1:1 layout with only target file, got %v", allFiles)
	}
	tmpEntries, err = os.ReadDir(filepath.Join(rootDir, biz.LocalStorageTempDir))
	if err != nil || len(tmpEntries) != 0 {
		t.Fatalf("expected %s to contain 0 stray files when idle, got (%d, %v)", biz.LocalStorageTempDir, len(tmpEntries), err)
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

	// Delete removes regular file, is idempotent, and refuses deleting directories.
	if err := b.Delete(ctx, "files/f1"); err != nil {
		t.Fatalf("Delete: %v", err)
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

func TestLocalBackendDiskSpaceSizeMismatchAndSymlinkProtection(t *testing.T) {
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

	// 1. Insufficient disk space must reject Put and leave no temp files.
	b.diskFree = func(string) (uint64, error) { return 100 << 20, nil } // < 256 MiB
	if _, err := b.Put(ctx, "clips/c1/a.mp3", strings.NewReader("abc"), 3, "audio/mpeg"); !errors.Is(err, biz.ErrObjectStorageInsufficientSpace) {
		t.Fatalf("low disk Put err = %v, want ErrObjectStorageInsufficientSpace", err)
	}
	// Margin + declared size exceeded.
	b.diskFree = func(string) (uint64, error) { return defaultMinFreeDiskBytes + 10, nil }
	if _, err := b.Put(ctx, "clips/c1/a.mp3", strings.NewReader(strings.Repeat("x", 20)), 20, "audio/mpeg"); !errors.Is(err, biz.ErrObjectStorageInsufficientSpace) {
		t.Fatalf("low disk + size Put err = %v, want ErrObjectStorageInsufficientSpace", err)
	}
	// Restore healthy free space.
	b.diskFree = func(string) (uint64, error) { return 10 << 30, nil }

	// 2. Declared size mismatch must fail and clean up temp file.
	if _, err := b.Put(ctx, "clips/c1/badsize.mp3", strings.NewReader("short"), 10, "audio/mpeg"); err == nil {
		t.Fatal("expected size mismatch error")
	}
	if tmpEntries, err := os.ReadDir(filepath.Join(rootDir, biz.LocalStorageTempDir)); err != nil || len(tmpEntries) != 0 {
		t.Fatalf("temp file leaked after failed Put: (%d, %v)", len(tmpEntries), err)
	}

	// 3. Invalid key segments rejected before joinObjectKey.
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
		"clips/CON",
		"clips/nul.mp3",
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

	// 4. Symlink rejection on file and intermediate directory.
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "secret.txt")
		if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(rootDir, "clips", "c1"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(rootDir, "clips", "c1", "link.mp3")); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Open(ctx, "clips/c1/link.mp3"); err == nil {
			t.Fatal("Open must reject symlink file")
		}
		if _, err := b.Stat(ctx, "clips/c1/link.mp3"); err == nil {
			t.Fatal("Stat must reject symlink file")
		}
		if err := b.Delete(ctx, "clips/c1/link.mp3"); err == nil {
			t.Fatal("Delete must reject symlink file")
		}
		if _, err := b.Put(ctx, "clips/c1/link.mp3", strings.NewReader("overwrite"), 9, "audio/mpeg"); err == nil {
			t.Fatal("Put must reject overwriting symlink file")
		}

		// Symlink directory inside root pointing to another dir inside root.
		if err := os.MkdirAll(filepath.Join(rootDir, "realdir"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rootDir, "realdir", "secret.mp3"), []byte("inside"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("realdir", filepath.Join(rootDir, "clips", "symdir")); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Open(ctx, "clips/symdir/secret.mp3"); err == nil {
			t.Fatal("Open must reject symlink intermediate directory even inside root")
		}
	}
}

func TestObjectStoreFallbackNoSilentDowngradeAndPublicWhitelist(t *testing.T) {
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

	// 2. Empty DB + non-empty local_dir -> auto-activates private filesystem (PublicRead=false).
	localDir := t.TempDir()
	store := NewObjectStore(emptyRepo, box, LocalStorageOptions{
		LocalDir:   localDir,
		SigningKey: sigKey,
		Settings:   emptyRepo,
	})
	if _, err := store.Put(ctx, "clips/c1/audio.mp3", strings.NewReader("clip-data"), 9, "audio/mpeg"); err != nil {
		t.Fatalf("fallback Put: %v", err)
	}
	dl, err := biz.ResolveDownloadURL(ctx, store, time.Now(), "clips/c1/audio.mp3", time.Hour, "song.mp3")
	if err != nil || dl.ExpiresAt == nil || !strings.Contains(dl.URL, "sig=") {
		t.Fatalf("fallback DownloadURL = (%+v, %v), want signed private URL with ExpiresAt", dl, err)
	}

	// 3. Enabled filesystem with PublicRead=true: ONLY canonical 3-segment published
	// clips/<id>/<artifact> are public; clips/test/..., nested clips/archive/files/...,
	// files/ and voices/ stay strictly private.
	if err := emptyRepo.Save(ctx, "object_storage", map[string]any{
		"enabled":     true,
		"provider":    biz.ObjectStorageProviderFilesystem,
		"public_read": true,
	}); err != nil {
		t.Fatal(err)
	}
	for _, pubKey := range []string{
		"clips/c1/audio.mp3",
		"clips/c1/audio.wav",
		"clips/c1/audio_fallback.wav",
		"clips/c1/cover.jpg",
		"clips/c1/cover_large.jpg",
		"clips/c1/transcription.mid",
	} {
		clipDL, err := biz.ResolveDownloadURL(ctx, store, time.Now(), pubKey, time.Hour, "")
		if err != nil || clipDL.ExpiresAt != nil || strings.Contains(clipDL.URL, "sig=") {
			t.Fatalf("public %s DownloadURL = (%+v, %v), want unsigned permanent URL", pubKey, clipDL, err)
		}
	}
	for _, privKey := range []string{
		"files/f1",
		"voices/recordings/r1/sample.wav",
		"clips/archive/files/f1",
		"clips/test/c1/audio.mp3",
		"clips/test/audio.mp3",
		"clips/files/audio.mp3",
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

	// 4. Enabled cloud storage failure MUST NOT silently fall back to filesystem,
	// and anonymous OpenLocalMedia must return ErrMediaUnavailable (404) without
	// decrypting cloud secrets or contacting any remote endpoint.
	var s3Hits atomic.Int32
	fakeS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s3Hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer fakeS3.Close()

	if err := emptyRepo.Save(ctx, "object_storage", map[string]any{
		"enabled":        true,
		"provider":       biz.ObjectStorageProviderS3,
		"endpoint":       fakeS3.URL,
		"bucket":         "bkt",
		"access_key":     "ak",
		"secret_key_box": "corrupted-ciphertext",
		"create_bucket":  true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Stat(ctx, "clips/c1/audio.mp3"); err == nil {
		t.Fatal("corrupt S3 secret must fail directly, not fall back to filesystem")
	}
	if _, err := biz.ResolveLocalMediaReader(store).OpenLocalMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/audio.mp3"}); !errors.Is(err, biz.ErrMediaUnavailable) {
		t.Fatalf("OpenLocalMedia on corrupt S3 config = %v, want ErrMediaUnavailable (404)", err)
	}
	if s3Hits.Load() != 0 {
		t.Fatalf("OpenLocalMedia contacted remote S3 %d times, want 0", s3Hits.Load())
	}

	// 5. DB read error MUST NOT silently fall back to filesystem.
	emptyRepo.err = errors.New("db offline")
	if _, err := store.Stat(ctx, "clips/c1/audio.mp3"); err == nil {
		t.Fatal("DB error must not silently fall back to filesystem")
	}
	emptyRepo.err = nil

	// 6. Valid enabled S3 (even with CreateBucket=true) -> OpenLocalMedia returns
	// ErrMediaUnavailable (404) with zero S3 network calls.
	if err := emptyRepo.Save(ctx, "object_storage", map[string]any{
		"enabled":        true,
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
	if _, err := biz.ResolveLocalMediaReader(store).OpenLocalMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/audio.mp3"}); !errors.Is(err, biz.ErrMediaUnavailable) {
		t.Fatalf("OpenLocalMedia when S3 is active = %v, want ErrMediaUnavailable", err)
	}
	if s3Hits.Load() != 0 {
		t.Fatalf("OpenLocalMedia triggered %d S3 calls (e.g. BucketExists/MakeBucket), want 0", s3Hits.Load())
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

func TestAvailableDiskBytesWalksUpMissingDirectory(t *testing.T) {
	deepMissing := filepath.Join(t.TempDir(), "not", "yet", "created", "media")
	avail, err := availableDiskBytes(deepMissing)
	if err != nil || avail == 0 {
		t.Fatalf("availableDiskBytes(%q) = (%d, %v), want (>0, nil)", deepMissing, avail, err)
	}
}

func TestLocalBackendRejectsSymlinkPrefixAndRootInternalSymlinks(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	sigKey := testMediaSigningKey(t)

	// 1. Legitimate multi-segment prefix + multi-segment key works end-to-end.
	validBackend, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider:   biz.ObjectStorageProviderFilesystem,
		KeyPrefix:  "tenant/prod/v2",
		PublicRead: true,
	}, LocalStorageOptions{
		LocalDir:   rootDir,
		SigningKey: sigKey,
	})
	if err != nil {
		t.Fatalf("buildFilesystemBackend(valid): %v", err)
	}
	payload := []byte("ID3\x03\x00\x00\x00\x00\x00\x00multi-segment-ok")
	if _, err := validBackend.Put(ctx, "clips/c1/audio.mp3", bytes.NewReader(payload), int64(len(payload)), "audio/mpeg"); err != nil {
		t.Fatalf("Put multi-segment: %v", err)
	}
	rc, err := validBackend.Open(ctx, "clips/c1/audio.mp3")
	if err != nil {
		t.Fatalf("Open multi-segment: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("Open multi-segment body = %q, want %q", got, payload)
	}
	if st, err := validBackend.Stat(ctx, "clips/c1/audio.mp3"); err != nil || st.Size != int64(len(payload)) {
		t.Fatalf("Stat multi-segment = (%+v, %v)", st, err)
	}
	mf, err := validBackend.openMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/audio.mp3"})
	if err != nil {
		t.Fatalf("openMedia multi-segment: %v", err)
	}
	_ = mf.Content.Close()
	if err := validBackend.Delete(ctx, "clips/c1/audio.mp3"); err != nil {
		t.Fatalf("Delete multi-segment: %v", err)
	}

	if runtime.GOOS == "windows" {
		return
	}

	// 2. Prefix itself is a symlink pointing to another directory inside local_dir.
	targetFile := filepath.Join(rootDir, "target", "clips", "c1", "audio.mp3")
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("other-tenant-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(rootDir, "alias")); err != nil {
		t.Fatal(err)
	}
	aliasBackend, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider:   biz.ObjectStorageProviderFilesystem,
		KeyPrefix:  "alias",
		PublicRead: true,
	}, LocalStorageOptions{
		LocalDir:   rootDir,
		SigningKey: sigKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := aliasBackend.Open(ctx, "clips/c1/audio.mp3"); !errors.Is(err, errLocalSymlink) {
		t.Fatalf("Open via symlink prefix = %v, want errLocalSymlink", err)
	}
	if _, err := aliasBackend.Stat(ctx, "clips/c1/audio.mp3"); !errors.Is(err, errLocalSymlink) {
		t.Fatalf("Stat via symlink prefix = %v, want errLocalSymlink", err)
	}
	if err := aliasBackend.Delete(ctx, "clips/c1/audio.mp3"); !errors.Is(err, errLocalSymlink) {
		t.Fatalf("Delete via symlink prefix = %v, want errLocalSymlink", err)
	}
	if _, err := aliasBackend.openMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/audio.mp3"}); !errors.Is(err, biz.ErrMediaForbidden) {
		t.Fatalf("openMedia via symlink prefix = %v, want ErrMediaForbidden", err)
	}
	if _, err := aliasBackend.Put(ctx, "clips/c1/audio.mp3", strings.NewReader("overwrite"), 9, "audio/mpeg"); !errors.Is(err, errLocalSymlink) {
		t.Fatalf("Put via symlink prefix = %v, want errLocalSymlink", err)
	}
	// Ensure target file was untouched and unchanged.
	if raw, err := os.ReadFile(targetFile); err != nil || string(raw) != "other-tenant-secret" {
		t.Fatalf("targetFile must remain intact after rejected Put/Delete: (%q, %v)", raw, err)
	}

	// 3. Intermediate segment inside multi-segment prefix is a root-internal symlink.
	if err := os.MkdirAll(filepath.Join(rootDir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../target", filepath.Join(rootDir, "nested", "link")); err != nil {
		t.Fatal(err)
	}
	nestedBackend, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider:   biz.ObjectStorageProviderFilesystem,
		KeyPrefix:  "nested/link",
		PublicRead: true,
	}, LocalStorageOptions{
		LocalDir:   rootDir,
		SigningKey: sigKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nestedBackend.Open(ctx, "clips/c1/audio.mp3"); !errors.Is(err, errLocalSymlink) {
		t.Fatalf("Open via nested symlink prefix = %v, want errLocalSymlink", err)
	}
	if _, err := nestedBackend.openMedia(ctx, biz.LocalMediaRequest{Key: "clips/c1/audio.mp3"}); !errors.Is(err, biz.ErrMediaForbidden) {
		t.Fatalf("openMedia via nested symlink prefix = %v, want ErrMediaForbidden", err)
	}
	if _, err := nestedBackend.Put(ctx, "clips/c1/audio.mp3", strings.NewReader("overwrite"), 9, "audio/mpeg"); !errors.Is(err, errLocalSymlink) {
		t.Fatalf("Put via nested symlink prefix = %v, want errLocalSymlink", err)
	}
	if raw, err := os.ReadFile(targetFile); err != nil || string(raw) != "other-tenant-secret" {
		t.Fatalf("targetFile must remain intact after rejected nested Put: (%q, %v)", raw, err)
	}

	// 4. Intermediate key directory and leaf file are root-internal symlinks.
	plainBackend, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider:   biz.ObjectStorageProviderFilesystem,
		PublicRead: true,
	}, LocalStorageOptions{
		LocalDir:   rootDir,
		SigningKey: sigKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rootDir, "clips", "realc"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../target/clips/c1", filepath.Join(rootDir, "clips", "symc")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../target/clips/c1/audio.mp3", filepath.Join(rootDir, "clips", "realc", "audio.mp3")); err != nil {
		t.Fatal(err)
	}
	for _, symKey := range []string{"clips/symc/audio.mp3", "clips/realc/audio.mp3"} {
		if _, err := plainBackend.Open(ctx, symKey); !errors.Is(err, errLocalSymlink) {
			t.Fatalf("Open(%s) = %v, want errLocalSymlink", symKey, err)
		}
		if _, err := plainBackend.Stat(ctx, symKey); !errors.Is(err, errLocalSymlink) {
			t.Fatalf("Stat(%s) = %v, want errLocalSymlink", symKey, err)
		}
		if _, err := plainBackend.openMedia(ctx, biz.LocalMediaRequest{Key: symKey}); !errors.Is(err, biz.ErrMediaForbidden) {
			t.Fatalf("openMedia(%s) = %v, want ErrMediaForbidden", symKey, err)
		}
		if _, err := plainBackend.Put(ctx, symKey, strings.NewReader("overwrite"), 9, "audio/mpeg"); !errors.Is(err, errLocalSymlink) {
			t.Fatalf("Put(%s) = %v, want errLocalSymlink", symKey, err)
		}
	}
	if raw, err := os.ReadFile(targetFile); err != nil || string(raw) != "other-tenant-secret" {
		t.Fatalf("targetFile must remain intact after rejected subdir/leaf Put: (%q, %v)", raw, err)
	}

	// 5. Commit rejects symlinked parent dir even when staging succeeds before rename.
	staged, err := openLocalStagedFile(rootDir, "put", os.O_WRONLY)
	if err != nil {
		t.Fatalf("openLocalStagedFile: %v", err)
	}
	defer staged.Cleanup()
	if _, err := staged.File.Write([]byte("sneaky-overwrite")); err != nil {
		t.Fatal(err)
	}
	if _, err := staged.Commit(rootDir, []string{"alias", "clips", "c1", "audio.mp3"}); !errors.Is(err, errLocalSymlink) {
		t.Fatalf("Commit through symlink dir = %v, want errLocalSymlink", err)
	}
	if raw, err := os.ReadFile(targetFile); err != nil || string(raw) != "other-tenant-secret" {
		t.Fatalf("targetFile modified through Commit: (%q, %v)", raw, err)
	}
}

func TestLocalBackendRejectsUnixDomainSocketAsForbidden(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix domain socket test is Unix-only")
	}
	ctx := context.Background()
	// Use short path under /tmp so macOS 104-byte sun_path limit is never exceeded.
	shortRoot, err := os.MkdirTemp("/tmp", "s2a-sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortRoot) })

	sockDir := filepath.Join(shortRoot, "clips", "s1")
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "audio.mp3")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen(unix): %v", err)
	}
	defer ln.Close()

	b, err := buildFilesystemBackend(biz.ObjectStorageConfig{
		Provider:   biz.ObjectStorageProviderFilesystem,
		PublicRead: true,
	}, LocalStorageOptions{
		LocalDir:   shortRoot,
		SigningKey: testMediaSigningKey(t),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := b.Open(ctx, "clips/s1/audio.mp3"); !errors.Is(err, errLocalNotRegularFile) {
		t.Fatalf("Open(unix socket) = %v, want errLocalNotRegularFile", err)
	}
	if _, err := b.Stat(ctx, "clips/s1/audio.mp3"); !errors.Is(err, errLocalNotRegularFile) {
		t.Fatalf("Stat(unix socket) = %v, want errLocalNotRegularFile", err)
	}
	if _, err := b.openMedia(ctx, biz.LocalMediaRequest{Key: "clips/s1/audio.mp3"}); !errors.Is(err, biz.ErrMediaForbidden) {
		t.Fatalf("openMedia(unix socket) = %v, want ErrMediaForbidden (403)", err)
	}
	if _, err := b.Put(ctx, "clips/s1/audio.mp3", strings.NewReader("x"), 1, "audio/mpeg"); !errors.Is(err, errLocalNotRegularFile) {
		t.Fatalf("Put(unix socket) = %v, want errLocalNotRegularFile", err)
	}
	if err := b.Delete(ctx, "clips/s1/audio.mp3"); !errors.Is(err, errLocalNotRegularFile) {
		t.Fatalf("Delete(unix socket) = %v, want errLocalNotRegularFile", err)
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

	// Priority 3: synchronous request context Origin (loopback allowed, arbitrary external host ignored).
	reqCtx := biz.WithRequestOrigin(ctx, "http://127.0.0.1:8000")
	u3, err := b.PresignGet(reqCtx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil || !strings.HasPrefix(u3, "http://127.0.0.1:8000/media/clips/c1/audio.mp3?") {
		t.Fatalf("priority 3 URL = %q (%v), want http://127.0.0.1:8000/media/...", u3, err)
	}
	evilCtx := biz.WithRequestOrigin(ctx, "https://evil.example.com")
	u3Evil, err := b.PresignGet(evilCtx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil || !strings.HasPrefix(u3Evil, "/media/clips/c1/audio.mp3?") {
		t.Fatalf("non-loopback request origin must fall back to relative path, got %q (%v)", u3Evil, err)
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
		KeyPrefix:      "p1",
	}, LocalStorageOptions{LocalDir: dir, SigningKey: sigKey, Settings: repo})
	if err != nil {
		t.Fatal(err)
	}
	u1, err := bPub.PresignGet(reqCtx, "clips/c1/a.mp3", time.Hour, "track.mp3")
	if err != nil || !strings.HasPrefix(u1, "https://cdn.example.com/media/clips/c1/a.mp3?") {
		t.Fatalf("priority 1 URL = %q (%v), want https://cdn.example.com/media/...", u1, err)
	}

	// Verify signed query structure & prefix binding.
	parsed, err := url.Parse(u1)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if q.Get("exp") == "" || q.Get("sig") == "" || q.Get("filename") != "track.mp3" {
		t.Fatalf("unexpected query params: %v", q)
	}
	// A signature minted under prefix "p1" must NOT verify under empty prefix.
	if _, err := b.openMedia(ctx, biz.LocalMediaRequest{
		Key:      "clips/c1/a.mp3",
		Exp:      q.Get("exp"),
		Sig:      q.Get("sig"),
		Filename: q.Get("filename"),
		HasExp:   true,
		HasSig:   true,
		HasName:  true,
	}); !errors.Is(err, biz.ErrMediaForbidden) {
		t.Fatalf("cross-prefix signature must fail with ErrMediaForbidden, got %v", err)
	}
}
