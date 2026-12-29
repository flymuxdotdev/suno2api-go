package data

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
	"github.com/google/uuid"
)

const (
	// Presigned URLs are capped at seven days across providers.
	maxPresignTTL = 7 * 24 * time.Hour

	// Short in-memory TTL for active storage backend and PublicBaseURL snapshots.
	// Local saves invalidate immediately; multi-replica nodes converge within this TTL.
	objectStoreCacheTTL = 5 * time.Second

	// 8 MiB multipart chunk size for S3: above the 5 MiB S3/R2/MinIO minimum,
	// matches S3-compatible providers with fixed 8 MiB UploadPart limits (e.g.
	// UCloud US3 S3 gateway), and prevents minio-go from allocating a ~537 MiB
	// buffer on unknown-length streaming uploads (such as transcoded WAVs).
	multipartPartSize = 8 << 20
)

// storageBackend is the provider-specific implementation behind objectStore.
// Every backend receives relative keys and applies its configured prefix via
// joinObjectKey.
type storageBackend interface {
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error)
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Stat(ctx context.Context, key string) (*biz.ObjectInfo, error)
	Delete(ctx context.Context, key string) error
	PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error)
	isPublicReadKey(key string) bool
	Test(ctx context.Context) (bucketExists bool, err error)
}

var (
	_ biz.ObjectStore            = (*objectStore)(nil)
	_ biz.DownloadURLSigner      = (*objectStore)(nil)
	_ biz.LocalMediaReader       = (*objectStore)(nil)
	_ biz.ObjectStoreTempCleaner = (*objectStore)(nil)
)

type objectStore struct {
	// staticBackend is only used by unit/integration tests that construct
	// &objectStore{staticBackend: ...} without SettingRepo.
	staticBackend storageBackend
	settings      biz.SettingRepo
	box           *secure.Box
	local         LocalStorageOptions
	now           func() time.Time

	mu              sync.RWMutex
	backendCacheExp time.Time
	cachedProvider  string
	cachedKey       string
	cachedBackend   storageBackend

	localCacheExp  time.Time
	cachedLocalKey string
	cachedLocal    *localBackend

	pubBaseMu  sync.RWMutex
	pubBaseExp time.Time
	pubBaseVal string
}

type objectStorageTester struct {
	local LocalStorageOptions
}

// NewObjectStorageTester constructs a connectivity tester for admin settings.
func NewObjectStorageTester(local LocalStorageOptions) biz.ObjectStorageTester {
	return &objectStorageTester{local: local}
}

func (t *objectStorageTester) Test(ctx context.Context, cfg biz.ObjectStorageConfig) (bool, error) {
	b, err := buildStorageBackend(ctx, cfg, false, t.local)
	if err != nil {
		return false, fmt.Errorf("%w: %v", biz.ErrObjectStorageInvalidConfig, err)
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return b.Test(checkCtx)
}

// ErrObjectStorageNotConfigured is returned when no cloud object storage is
// configured in System Settings and data.storage.local_dir is empty.
var ErrObjectStorageNotConfigured = errors.New("object storage is not configured in system settings")

// NewObjectStore returns an ObjectStore that resolves its active provider from
// SettingRepo (defaulting to first-class local filesystem when local.LocalDir
// is non-empty) with a short TTL in-memory cache.
func NewObjectStore(settings biz.SettingRepo, box *secure.Box, local LocalStorageOptions) biz.ObjectStore {
	if local.Settings == nil {
		local.Settings = settings
	}
	return &objectStore{
		settings: settings,
		box:      box,
		local:    local,
		now:      time.Now,
	}
}

// InvalidateObjectStoreCache drops the local TTL caches on store (when backed
// by *objectStore) so setting updates take effect immediately on this replica.
func InvalidateObjectStoreCache(store biz.ObjectStore) {
	if s, ok := store.(*objectStore); ok {
		s.InvalidateCache()
	}
}

// InvalidateCache clears the cached storage backend snapshot, local media
// backend snapshot, and PublicBaseURL.
func (s *objectStore) InvalidateCache() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.backendCacheExp = time.Time{}
	s.cachedProvider = ""
	s.cachedKey = ""
	s.cachedBackend = nil
	s.localCacheExp = time.Time{}
	s.cachedLocalKey = ""
	s.cachedLocal = nil
	s.mu.Unlock()

	s.pubBaseMu.Lock()
	s.pubBaseExp = time.Time{}
	s.pubBaseVal = ""
	s.pubBaseMu.Unlock()
}

func (s *objectStore) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *objectStore) localOpts() LocalStorageOptions {
	opts := s.local
	opts.publicBaseURL = s.cachedPublicBaseURL
	return opts
}

func (s *objectStore) cachedPublicBaseURL(ctx context.Context) (string, error) {
	if s.settings == nil {
		return "", nil
	}
	now := s.currentTime()
	s.pubBaseMu.RLock()
	if !s.pubBaseExp.IsZero() && now.Before(s.pubBaseExp) {
		val := s.pubBaseVal
		s.pubBaseMu.RUnlock()
		return val, nil
	}
	s.pubBaseMu.RUnlock()

	base, err := biz.LoadExplicitPublicBaseURL(ctx, s.settings)
	if err != nil {
		return "", err
	}
	s.pubBaseMu.Lock()
	s.pubBaseVal = base
	s.pubBaseExp = now.Add(objectStoreCacheTTL)
	s.pubBaseMu.Unlock()
	return base, nil
}

func normalizeStorageProvider(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return biz.ObjectStorageProviderS3
	}
	return p
}

func buildStorageBackend(ctx context.Context, cfg biz.ObjectStorageConfig, ensureBucket bool, local LocalStorageOptions) (storageBackend, error) {
	switch normalizeStorageProvider(cfg.Provider) {
	case biz.ObjectStorageProviderFilesystem:
		return buildFilesystemBackend(cfg, local)
	case biz.ObjectStorageProviderS3:
		return buildS3Backend(ctx, cfg, ensureBucket)
	case biz.ObjectStorageProviderCloudflareR2:
		return buildCloudflareR2Backend(ctx, cfg)
	case biz.ObjectStorageProviderUCloudUS3:
		return buildUCloudUS3Backend(cfg)
	case biz.ObjectStorageProviderQiniuKodo:
		return buildQiniuKodoBackend(cfg)
	default:
		return nil, fmt.Errorf("data: unsupported object storage provider %q", cfg.Provider)
	}
}

func parseStorageEndpointURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("data: invalid object storage endpoint %q, want http(s)://host[:port]", raw)
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, fmt.Errorf("data: object storage endpoint %q must not contain path, credentials, query or fragment", raw)
	}
	return u, nil
}

func configFingerprintWithLocal(cfg biz.ObjectStorageConfig, localDir string) string {
	h := sha256.New()
	for _, part := range []string{
		normalizeStorageProvider(cfg.Provider),
		cfg.Endpoint, cfg.PublicEndpoint, cfg.Region, cfg.Bucket,
		cfg.AccessKey, cfg.SecretKey, cfg.BucketLookup, cfg.KeyPrefix,
		strings.TrimSpace(localDir),
	} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	if cfg.CreateBucket {
		_, _ = h.Write([]byte{1})
	} else {
		_, _ = h.Write([]byte{0})
	}
	if cfg.PublicRead {
		_, _ = h.Write([]byte{1})
	} else {
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *objectStore) active(ctx context.Context) (storageBackend, error) {
	if s.staticBackend != nil {
		return s.staticBackend, nil
	}
	now := s.currentTime()
	s.mu.RLock()
	if !s.backendCacheExp.IsZero() && now.Before(s.backendCacheExp) {
		if s.cachedBackend != nil {
			b := s.cachedBackend
			s.mu.RUnlock()
			return b, nil
		}
		if s.cachedProvider == "" {
			s.mu.RUnlock()
			return nil, ErrObjectStorageNotConfigured
		}
	}
	s.mu.RUnlock()

	cfg, err := biz.LoadObjectStorageConfig(ctx, s.settings, s.box, s.local.LocalDir)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		s.mu.Lock()
		s.cachedProvider = ""
		s.cachedKey = ""
		s.cachedBackend = nil
		s.backendCacheExp = now.Add(objectStoreCacheTTL)
		s.mu.Unlock()
		return nil, ErrObjectStorageNotConfigured
	}
	fp := configFingerprintWithLocal(*cfg, s.local.LocalDir)
	s.mu.RLock()
	if s.cachedBackend != nil && s.cachedKey == fp {
		b := s.cachedBackend
		s.mu.RUnlock()
		s.mu.Lock()
		if s.cachedKey == fp && s.cachedBackend == b {
			s.backendCacheExp = now.Add(objectStoreCacheTTL)
		}
		s.mu.Unlock()
		return b, nil
	}
	s.mu.RUnlock()

	b, err := buildStorageBackend(ctx, *cfg, cfg.CreateBucket, s.localOpts())
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cachedProvider = normalizeStorageProvider(cfg.Provider)
	s.cachedKey = fp
	s.cachedBackend = b
	s.backendCacheExp = now.Add(objectStoreCacheTTL)
	s.mu.Unlock()
	return b, nil
}

func joinObjectKey(rawPrefix, key string) (string, error) {
	if key == "" || strings.HasPrefix(key, "/") || strings.ContainsAny(key, "\\\x00") {
		return "", fmt.Errorf("data: invalid object key %q", key)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." {
			return "", fmt.Errorf("data: invalid object key %q", key)
		}
	}
	cleanKey := path.Clean(key)
	if cleanKey == "" || cleanKey == "." || cleanKey == ".." || strings.HasPrefix(cleanKey, "../") || strings.HasPrefix(cleanKey, "/") {
		return "", fmt.Errorf("data: invalid object key %q", key)
	}
	// The prefix is cleaned as path.Join cleans it, or one written as
	// "./suno" or "a//b" would never be what the joined key starts with.
	prefix := strings.Trim(path.Clean("/"+strings.TrimSpace(rawPrefix)), "/")
	if prefix == "" {
		return cleanKey, nil
	}
	joined := path.Join(prefix, cleanKey)
	if !strings.HasPrefix(joined, prefix+"/") {
		return "", fmt.Errorf("data: object key %q escapes configured prefix", key)
	}
	return joined, nil
}

func (s *objectStore) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	b, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	return b.Put(ctx, key, r, size, contentType)
}

func (s *objectStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	b, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	return b.Open(ctx, key)
}

func (s *objectStore) Stat(ctx context.Context, key string) (*biz.ObjectInfo, error) {
	b, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	return b.Stat(ctx, key)
}

func (s *objectStore) Delete(ctx context.Context, key string) error {
	b, err := s.active(ctx)
	if err != nil {
		return err
	}
	return b.Delete(ctx, key)
}

func (s *objectStore) PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error) {
	if ttl <= 0 || ttl > maxPresignTTL {
		return "", fmt.Errorf("presign ttl must be in (0, %s]", maxPresignTTL)
	}
	b, err := s.active(ctx)
	if err != nil {
		return "", err
	}
	return b.PresignGet(ctx, key, ttl, filename)
}

func (s *objectStore) DownloadURL(ctx context.Context, key string, ttl time.Duration, filename string) (biz.ObjectDownloadURL, error) {
	if ttl <= 0 || ttl > maxPresignTTL {
		return biz.ObjectDownloadURL{}, fmt.Errorf("presign ttl must be in (0, %s]", maxPresignTTL)
	}
	b, err := s.active(ctx)
	if err != nil {
		return biz.ObjectDownloadURL{}, err
	}
	u, err := b.PresignGet(ctx, key, ttl, filename)
	if err != nil {
		return biz.ObjectDownloadURL{}, err
	}
	if b.isPublicReadKey(key) {
		return biz.ObjectDownloadURL{URL: u}, nil
	}
	exp := time.Now().UTC().Add(ttl)
	return biz.ObjectDownloadURL{URL: u, ExpiresAt: &exp}, nil
}

// OpenLocalMedia verifies and opens a /media/* request strictly against the
// currently active local filesystem backend. When a cloud provider is active
// (or storage is unconfigured), it returns biz.ErrMediaUnavailable without
// decrypting cloud secrets or initializing any remote storage client/bucket.
func (s *objectStore) OpenLocalMedia(ctx context.Context, req biz.LocalMediaRequest) (*biz.LocalMediaFile, error) {
	lb, err := s.activeLocalBackend(ctx)
	if err != nil {
		return nil, err
	}
	return lb.openMedia(ctx, req)
}

// CleanupStaleTempFiles removes leftover staging files older than maxAge under
// local_dir/.suno2api-tmp.
func (s *objectStore) CleanupStaleTempFiles(_ context.Context, maxAge time.Duration) (int, error) {
	return CleanupStaleLocalTempFiles(s.local.LocalDir, maxAge)
}

func (s *objectStore) activeLocalBackend(ctx context.Context) (*localBackend, error) {
	if s.staticBackend != nil {
		if lb, ok := s.staticBackend.(*localBackend); ok {
			return lb, nil
		}
		return nil, biz.ErrMediaUnavailable
	}
	now := s.currentTime()
	s.mu.RLock()
	if !s.localCacheExp.IsZero() && now.Before(s.localCacheExp) {
		lb := s.cachedLocal
		s.mu.RUnlock()
		if lb != nil {
			return lb, nil
		}
		return nil, biz.ErrMediaUnavailable
	}
	s.mu.RUnlock()

	_, cfg, err := biz.LoadLocalObjectStorageConfig(ctx, s.settings, s.local.LocalDir)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		// Unconfigured or a cloud provider is active: cache local-unavailable
		// strictly on localCacheExp without touching backendCacheExp/cachedBackend
		// or decrypting cloud secrets.
		s.mu.Lock()
		s.cachedLocal = nil
		s.cachedLocalKey = ""
		s.localCacheExp = now.Add(objectStoreCacheTTL)
		s.mu.Unlock()
		return nil, biz.ErrMediaUnavailable
	}
	fp := configFingerprintWithLocal(*cfg, s.local.LocalDir)
	s.mu.RLock()
	if s.cachedLocal != nil && s.cachedLocalKey == fp {
		lb := s.cachedLocal
		s.mu.RUnlock()
		s.mu.Lock()
		if s.cachedLocalKey == fp && s.cachedLocal == lb {
			s.localCacheExp = now.Add(objectStoreCacheTTL)
		}
		s.mu.Unlock()
		return lb, nil
	}
	s.mu.RUnlock()

	lb, err := buildFilesystemBackend(*cfg, s.localOpts())
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cachedLocal = lb
	s.cachedLocalKey = fp
	s.localCacheExp = now.Add(objectStoreCacheTTL)
	s.mu.Unlock()
	return lb, nil
}

const publicReadProbePayload = "suno2api-public-read-probe"

// probePublicReadRoundTrip uploads a tiny probe object, verifies that the
// unsigned URL returned by PresignGet is anonymously readable with matching
// bytes, and removes the probe object afterwards.
func probePublicReadRoundTrip(ctx context.Context, b storageBackend, client *http.Client) error {
	probeKey := "_suno2api_probe/" + uuid.NewString()
	bodyBytes := []byte(publicReadProbePayload)
	if _, err := b.Put(ctx, probeKey, bytes.NewReader(bodyBytes), int64(len(bodyBytes)), "text/plain"); err != nil {
		return fmt.Errorf("public read probe put failed: %w", err)
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = b.Delete(dctx, probeKey)
	}()

	probeURL, err := b.PresignGet(ctx, probeKey, time.Minute, "")
	if err != nil {
		return fmt.Errorf("public read probe build URL failed: %w", err)
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return fmt.Errorf("%w: public read probe URL invalid: %v", biz.ErrObjectStorageInvalidConfig, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: public read probe: %v", biz.ErrObjectStorageTimeout, err)
		}
		var netErr net.Error
		if errors.As(err, &netErr) {
			if netErr.Timeout() {
				return fmt.Errorf("%w: public read probe: %v", biz.ErrObjectStorageTimeout, err)
			}
			return fmt.Errorf("%w: public read probe: %v", biz.ErrObjectStorageUnreachable, err)
		}
		return fmt.Errorf("%w: public read probe: %v", biz.ErrObjectStorageUnreachable, err)
	}
	defer resp.Body.Close()
	got, rerr := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if rerr != nil {
		return fmt.Errorf("public read probe read failed: %w", rerr)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w: public read probe HTTP %d", biz.ErrObjectStorageAccessDenied, resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%w: public read probe HTTP 404 (check bucket_lookup or public_endpoint)", biz.ErrObjectStorageInvalidConfig)
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return fmt.Errorf("public read probe HTTP %d", resp.StatusCode)
	case string(got) != publicReadProbePayload:
		return fmt.Errorf("%w: public read probe returned unexpected body", biz.ErrObjectStorageInvalidConfig)
	}
	return nil
}
