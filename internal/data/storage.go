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
	isPublicRead() bool
	Test(ctx context.Context) (bucketExists bool, err error)
}

type objectStore struct {
	fallback storageBackend
	settings biz.SettingRepo
	box      *secure.Box

	mu     sync.RWMutex
	dynKey string
	dyn    storageBackend
}

type objectStorageTester struct{}

// NewObjectStorageTester constructs a connectivity tester for admin settings.
func NewObjectStorageTester() biz.ObjectStorageTester {
	return &objectStorageTester{}
}

func (t *objectStorageTester) Test(ctx context.Context, cfg biz.ObjectStorageConfig) (bool, error) {
	b, err := buildStorageBackend(ctx, cfg, false)
	if err != nil {
		return false, fmt.Errorf("%w: %v", biz.ErrObjectStorageInvalidConfig, err)
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return b.Test(checkCtx)
}

// ErrObjectStorageNotConfigured is returned when object storage has not been
// configured and enabled in the admin console's System Settings.
var ErrObjectStorageNotConfigured = errors.New("object storage is not configured in system settings")

// NewObjectStore returns an ObjectStore that reads its live provider
// configuration from SettingRepo (configured in the admin console).
func NewObjectStore(settings biz.SettingRepo, box *secure.Box) biz.ObjectStore {
	return &objectStore{
		settings: settings,
		box:      box,
	}
}

func normalizeStorageProvider(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return biz.ObjectStorageProviderS3
	}
	return p
}

func buildStorageBackend(ctx context.Context, cfg biz.ObjectStorageConfig, ensureBucket bool) (storageBackend, error) {
	switch normalizeStorageProvider(cfg.Provider) {
	case biz.ObjectStorageProviderS3:
		return buildS3Backend(ctx, cfg, ensureBucket)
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

func configFingerprint(cfg biz.ObjectStorageConfig) string {
	h := sha256.New()
	for _, part := range []string{
		normalizeStorageProvider(cfg.Provider),
		cfg.Endpoint, cfg.PublicEndpoint, cfg.Region, cfg.Bucket,
		cfg.AccessKey, cfg.SecretKey, cfg.BucketLookup, cfg.KeyPrefix,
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
	if s.settings == nil || s.box == nil {
		if s.fallback != nil {
			return s.fallback, nil
		}
		return nil, ErrObjectStorageNotConfigured
	}
	cfg, err := biz.LoadObjectStorageConfig(ctx, s.settings, s.box)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		if s.fallback != nil {
			return s.fallback, nil
		}
		return nil, ErrObjectStorageNotConfigured
	}
	fp := configFingerprint(*cfg)
	s.mu.RLock()
	if s.dyn != nil && s.dynKey == fp {
		b := s.dyn
		s.mu.RUnlock()
		return b, nil
	}
	s.mu.RUnlock()

	b, err := buildStorageBackend(ctx, *cfg, cfg.CreateBucket)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.dyn = b
	s.dynKey = fp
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
	if b.isPublicRead() {
		return biz.ObjectDownloadURL{URL: u}, nil
	}
	exp := time.Now().UTC().Add(ttl)
	return biz.ObjectDownloadURL{URL: u, ExpiresAt: &exp}, nil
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
