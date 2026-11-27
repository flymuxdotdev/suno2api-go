package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3 caps presigned URLs at seven days.
const maxPresignTTL = 7 * 24 * time.Hour

type s3Backend struct {
	client    *minio.Client
	presigner *minio.Client
	bucket    string
	prefix    string
}

type objectStore struct {
	fallback *s3Backend
	settings biz.SettingRepo
	box      *secure.Box

	mu     sync.RWMutex
	dynKey string
	dyn    *s3Backend
}

type objectStorageTester struct{}

// NewObjectStorageTester constructs an S3 connectivity tester for admin settings.
func NewObjectStorageTester() biz.ObjectStorageTester {
	return &objectStorageTester{}
}

func (t *objectStorageTester) Test(ctx context.Context, cfg biz.ObjectStorageConfig) (bool, error) {
	b, err := buildS3Backend(ctx, cfg, false)
	if err != nil {
		return false, fmt.Errorf("%w: %v", biz.ErrObjectStorageInvalidConfig, err)
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	exists, err := b.client.BucketExists(checkCtx, cfg.Bucket)
	if err != nil {
		return false, mapStorageTestErr(err)
	}
	return exists, nil
}

func mapStorageTestErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %v", biz.ErrObjectStorageTimeout, err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return fmt.Errorf("%w: %v", biz.ErrObjectStorageTimeout, err)
		}
		return fmt.Errorf("%w: %v", biz.ErrObjectStorageUnreachable, err)
	}
	resp := minio.ToErrorResponse(err)
	switch {
	case resp.Code == "InvalidAccessKeyId" || resp.Code == "SignatureDoesNotMatch" || resp.Code == "InvalidToken" || resp.Code == "ExpiredToken" || resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("%w: %v", biz.ErrObjectStorageAuthFailed, err)
	case resp.Code == "AccessDenied" || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w: %v", biz.ErrObjectStorageAccessDenied, err)
	case resp.Code == "InvalidBucketName":
		return fmt.Errorf("%w: %v", biz.ErrObjectStorageInvalidConfig, err)
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("%w: %v", biz.ErrObjectStorageUnreachable, err)
	}
	return err
}

// ErrObjectStorageNotConfigured is returned when object storage has not been
// configured and enabled in the admin console's System Settings.
var ErrObjectStorageNotConfigured = errors.New("object storage is not configured in system settings")

// NewObjectStore returns an S3-compatible ObjectStore that reads its live
// configuration from SettingRepo (configured in the admin console).
func NewObjectStore(settings biz.SettingRepo, box *secure.Box) biz.ObjectStore {
	return &objectStore{
		settings: settings,
		box:      box,
	}
}

func buildS3Backend(ctx context.Context, cfg biz.ObjectStorageConfig, ensureBucket bool) (*s3Backend, error) {
	client, err := newMinioFromConfig(cfg.Endpoint, cfg)
	if err != nil {
		return nil, err
	}
	presigner := client
	if pub := strings.TrimSpace(cfg.PublicEndpoint); pub != "" && pub != strings.TrimSpace(cfg.Endpoint) {
		if presigner, err = newMinioFromConfig(pub, cfg); err != nil {
			return nil, err
		}
	}
	if ensureBucket {
		bctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		exists, err := client.BucketExists(bctx, cfg.Bucket)
		if err != nil {
			return nil, fmt.Errorf("data: connect to object storage: %w", err)
		}
		if !exists {
			if err := client.MakeBucket(bctx, cfg.Bucket, minio.MakeBucketOptions{Region: cfg.Region}); err != nil {
				return nil, fmt.Errorf("data: create bucket %q: %w", cfg.Bucket, err)
			}
		}
	}
	return &s3Backend{client: client, presigner: presigner, bucket: cfg.Bucket, prefix: cfg.KeyPrefix}, nil
}

func newMinioFromConfig(endpoint string, cfg biz.ObjectStorageConfig) (*minio.Client, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("data: invalid object storage endpoint %q, want http(s)://host[:port]", endpoint)
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, fmt.Errorf("data: object storage endpoint %q must not contain path, credentials, query or fragment", endpoint)
	}
	lookup := minio.BucketLookupAuto
	switch cfg.BucketLookup {
	case "path":
		lookup = minio.BucketLookupPath
	case "dns":
		lookup = minio.BucketLookupDNS
	case "auto", "":
	default:
		return nil, fmt.Errorf("data: object_storage.bucket_lookup must be auto, path or dns, not %q", cfg.BucketLookup)
	}
	// A fixed region keeps presigning offline: without it minio-go asks the
	// server for the bucket location first.
	return minio.New(u.Host, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       u.Scheme == "https",
		Region:       cfg.Region,
		BucketLookup: lookup,
	})
}

func configFingerprint(cfg biz.ObjectStorageConfig) string {
	h := sha256.New()
	for _, part := range []string{
		cfg.Endpoint, cfg.PublicEndpoint, cfg.Region, cfg.Bucket,
		cfg.AccessKey, cfg.SecretKey, cfg.BucketLookup, cfg.KeyPrefix,
	} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	if cfg.CreateBucket {
		_, _ = h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *objectStore) active(ctx context.Context) (*s3Backend, error) {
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

	b, err := buildS3Backend(ctx, *cfg, cfg.CreateBucket)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.dyn = b
	s.dynKey = fp
	s.mu.Unlock()
	return b, nil
}

func (b *s3Backend) key(key string) (string, error) {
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
	prefix := strings.Trim(path.Clean("/"+strings.TrimSpace(b.prefix)), "/")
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
	fullKey, err := b.key(key)
	if err != nil {
		return nil, err
	}
	info, err := b.client.PutObject(ctx, b.bucket, fullKey, r, size, minio.PutObjectOptions{ContentType: contentType})
	if err != nil {
		return nil, err
	}
	return &biz.ObjectInfo{Key: key, Size: info.Size, ContentType: contentType, ETag: info.ETag, LastModified: info.LastModified}, nil
}

func (s *objectStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	b, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	fullKey, err := b.key(key)
	if err != nil {
		return nil, err
	}
	obj, err := b.client.GetObject(ctx, b.bucket, fullKey, minio.GetObjectOptions{})
	if err != nil {
		return nil, mapObjectErr(err)
	}
	// GetObject is lazy; Stat surfaces a missing key now rather than on the
	// caller's first Read.
	if _, err := obj.Stat(); err != nil {
		obj.Close()
		return nil, mapObjectErr(err)
	}
	return obj, nil
}

func (s *objectStore) Stat(ctx context.Context, key string) (*biz.ObjectInfo, error) {
	b, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	fullKey, err := b.key(key)
	if err != nil {
		return nil, err
	}
	info, err := b.client.StatObject(ctx, b.bucket, fullKey, minio.StatObjectOptions{})
	if err != nil {
		return nil, mapObjectErr(err)
	}
	return &biz.ObjectInfo{Key: key, Size: info.Size, ContentType: info.ContentType, ETag: info.ETag, LastModified: info.LastModified}, nil
}

func (s *objectStore) Delete(ctx context.Context, key string) error {
	b, err := s.active(ctx)
	if err != nil {
		return err
	}
	fullKey, err := b.key(key)
	if err != nil {
		return err
	}
	return b.client.RemoveObject(ctx, b.bucket, fullKey, minio.RemoveObjectOptions{})
}

func (s *objectStore) PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error) {
	if ttl <= 0 || ttl > maxPresignTTL {
		return "", fmt.Errorf("presign ttl must be in (0, %s]", maxPresignTTL)
	}
	b, err := s.active(ctx)
	if err != nil {
		return "", err
	}
	fullKey, err := b.key(key)
	if err != nil {
		return "", err
	}
	params := url.Values{}
	if filename != "" {
		// FormatMediaType writes non-ASCII names as RFC 2231 filename*=.
		if d := mime.FormatMediaType("attachment", map[string]string{"filename": filename}); d != "" {
			params.Set("response-content-disposition", d)
		}
	}
	u, err := b.presigner.PresignedGetObject(ctx, b.bucket, fullKey, ttl, params)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (s *objectStore) PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 || ttl > maxPresignTTL {
		return "", fmt.Errorf("presign ttl must be in (0, %s]", maxPresignTTL)
	}
	b, err := s.active(ctx)
	if err != nil {
		return "", err
	}
	fullKey, err := b.key(key)
	if err != nil {
		return "", err
	}
	u, err := b.presigner.PresignedPutObject(ctx, b.bucket, fullKey, ttl)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func mapObjectErr(err error) error {
	if minio.ToErrorResponse(err).Code == minio.NoSuchKey {
		return biz.ErrObjectNotFound
	}
	return err
}
