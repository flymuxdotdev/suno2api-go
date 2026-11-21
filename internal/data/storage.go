package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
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
		return false, err
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return b.client.BucketExists(checkCtx, cfg.Bucket)
}

// NewObjectStore connects to the S3-compatible store configured in config.yaml
// and supports hot-reloading admin-configured ObjectStorageSettings from
// SettingRepo when enabled.
func NewObjectStore(c *conf.Data, settings biz.SettingRepo, box *secure.Box) (biz.ObjectStore, error) {
	oc := c.GetObjectStorage()
	if oc.GetBucket() == "" {
		return nil, errors.New("data: object_storage.bucket is required")
	}
	fbCfg := biz.ObjectStorageConfig{
		Endpoint:       oc.GetEndpoint(),
		PublicEndpoint: oc.GetPublicEndpoint(),
		Region:         oc.GetRegion(),
		Bucket:         oc.GetBucket(),
		AccessKey:      oc.GetAccessKey(),
		SecretKey:      oc.GetSecretKey(),
		BucketLookup:   oc.GetBucketLookup(),
		KeyPrefix:      oc.GetKeyPrefix(),
		CreateBucket:   oc.GetCreateBucket(),
	}
	fb, err := buildS3Backend(context.Background(), fbCfg, fbCfg.CreateBucket)
	if err != nil {
		return nil, err
	}
	return &objectStore{
		fallback: fb,
		settings: settings,
		box:      box,
	}, nil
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
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("data: invalid object storage endpoint %q, want http(s)://host[:port]", endpoint)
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
		return s.fallback, nil
	}
	cfg, err := biz.LoadObjectStorageConfig(ctx, s.settings, s.box)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return s.fallback, nil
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

func (b *s3Backend) key(key string) string {
	return path.Join(b.prefix, key)
}

func (s *objectStore) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	b, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	info, err := b.client.PutObject(ctx, b.bucket, b.key(key), r, size, minio.PutObjectOptions{ContentType: contentType})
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
	obj, err := b.client.GetObject(ctx, b.bucket, b.key(key), minio.GetObjectOptions{})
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
	info, err := b.client.StatObject(ctx, b.bucket, b.key(key), minio.StatObjectOptions{})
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
	return b.client.RemoveObject(ctx, b.bucket, b.key(key), minio.RemoveObjectOptions{})
}

func (s *objectStore) PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error) {
	if ttl <= 0 || ttl > maxPresignTTL {
		return "", fmt.Errorf("presign ttl must be in (0, %s]", maxPresignTTL)
	}
	b, err := s.active(ctx)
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
	u, err := b.presigner.PresignedGetObject(ctx, b.bucket, b.key(key), ttl, params)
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
	u, err := b.presigner.PresignedPutObject(ctx, b.bucket, b.key(key), ttl)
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
