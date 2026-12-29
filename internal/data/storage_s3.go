package data

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/s3utils"
)

type s3Backend struct {
	client             *minio.Client
	presigner          *minio.Client
	endpointURL        *url.URL
	publicURL          *url.URL
	hasCustomPublicURL bool
	isCloudflareR2     bool
	bucketLookup       string
	publicRead         bool
	bucket             string
	prefix             string
}

func isR2APIEndpointURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	return strings.HasSuffix(strings.ToLower(u.Hostname()), ".r2.cloudflarestorage.com")
}

func isR2DevPublicURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	return strings.HasSuffix(strings.ToLower(u.Hostname()), ".r2.dev")
}

func buildCloudflareR2Backend(ctx context.Context, cfg biz.ObjectStorageConfig) (*s3Backend, error) {
	cfg.Provider = biz.ObjectStorageProviderCloudflareR2
	if ep := strings.TrimSpace(cfg.Endpoint); ep != "" && !strings.Contains(ep, "://") {
		norm, err := biz.NormalizeCloudflareR2Endpoint(ep)
		if err != nil {
			return nil, err
		}
		cfg.Endpoint = norm
	}
	cfg.Region = "auto"
	cfg.BucketLookup = "path"
	cfg.CreateBucket = false
	if cfg.PublicRead && strings.TrimSpace(cfg.PublicEndpoint) == "" {
		return nil, errors.New("data: cloudflare_r2 public_endpoint is required when public_read is enabled")
	}
	return buildS3Backend(ctx, cfg, false)
}

func buildS3Backend(ctx context.Context, cfg biz.ObjectStorageConfig, ensureBucket bool) (*s3Backend, error) {
	epURL, err := parseStorageEndpointURL(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	client, err := newMinioFromConfig(cfg.Endpoint, cfg)
	if err != nil {
		return nil, err
	}
	isR2 := normalizeStorageProvider(cfg.Provider) == biz.ObjectStorageProviderCloudflareR2
	presigner := client
	pubURL := epURL
	hasCustomPublic := false
	if pub := strings.TrimSpace(cfg.PublicEndpoint); pub != "" && pub != strings.TrimSpace(cfg.Endpoint) {
		if pubURL, err = parseStorageEndpointURL(pub); err != nil {
			return nil, err
		}
		hasCustomPublic = true
		// Cloudflare R2 *.r2.dev and Custom Domains do not accept S3 SigV4
		// presigned URLs — only *.r2.cloudflarestorage.com does. Keep the
		// private presigner bound to the S3 API endpoint for cloudflare_r2 as
		// well as generic s3 configs pointing at R2 or an r2.dev domain.
		if !isR2 && !isR2APIEndpointURL(epURL) && !isR2DevPublicURL(pubURL) {
			if presigner, err = newMinioFromConfig(pub, cfg); err != nil {
				return nil, err
			}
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
	return &s3Backend{
		client:             client,
		presigner:          presigner,
		endpointURL:        epURL,
		publicURL:          pubURL,
		hasCustomPublicURL: hasCustomPublic,
		isCloudflareR2:     isR2,
		bucketLookup:       strings.ToLower(strings.TrimSpace(cfg.BucketLookup)),
		publicRead:         cfg.PublicRead,
		bucket:             cfg.Bucket,
		prefix:             cfg.KeyPrefix,
	}, nil
}

func newMinioFromConfig(endpoint string, cfg biz.ObjectStorageConfig) (*minio.Client, error) {
	u, err := parseStorageEndpointURL(endpoint)
	if err != nil {
		return nil, err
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

func (b *s3Backend) key(key string) (string, error) {
	return joinObjectKey(b.prefix, key)
}

func (b *s3Backend) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	fullKey, err := b.key(key)
	if err != nil {
		return nil, err
	}
	info, err := b.client.PutObject(ctx, b.bucket, fullKey, r, size, minio.PutObjectOptions{
		ContentType: contentType,
		PartSize:    multipartPartSize,
	})
	if err != nil {
		return nil, err
	}
	return &biz.ObjectInfo{
		Key:          key,
		Size:         info.Size,
		ContentType:  contentType,
		ETag:         info.ETag,
		LastModified: info.LastModified,
	}, nil
}

func (b *s3Backend) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	fullKey, err := b.key(key)
	if err != nil {
		return nil, err
	}
	obj, err := b.client.GetObject(ctx, b.bucket, fullKey, minio.GetObjectOptions{})
	if err != nil {
		return nil, mapS3ObjectErr(err)
	}
	// GetObject is lazy; Stat surfaces a missing key now rather than on the
	// caller's first Read.
	if _, err := obj.Stat(); err != nil {
		obj.Close()
		return nil, mapS3ObjectErr(err)
	}
	return obj, nil
}

func (b *s3Backend) Stat(ctx context.Context, key string) (*biz.ObjectInfo, error) {
	fullKey, err := b.key(key)
	if err != nil {
		return nil, err
	}
	info, err := b.client.StatObject(ctx, b.bucket, fullKey, minio.StatObjectOptions{})
	if err != nil {
		return nil, mapS3ObjectErr(err)
	}
	return &biz.ObjectInfo{
		Key:          key,
		Size:         info.Size,
		ContentType:  info.ContentType,
		ETag:         info.ETag,
		LastModified: info.LastModified,
	}, nil
}

func (b *s3Backend) Delete(ctx context.Context, key string) error {
	fullKey, err := b.key(key)
	if err != nil {
		return err
	}
	return b.client.RemoveObject(ctx, b.bucket, fullKey, minio.RemoveObjectOptions{})
}

func hasS3BucketHostPrefix(u *url.URL, bucket string) bool {
	return bucket != "" && strings.HasPrefix(strings.ToLower(u.Host), strings.ToLower(bucket)+".")
}

func applyS3VirtualHost(u *url.URL, bucket string) {
	if !hasS3BucketHostPrefix(u, bucket) {
		u.Host = bucket + "." + u.Host
	}
}

func (b *s3Backend) publicObjectURL(fullKey string) string {
	u := *b.publicURL
	// Cloudflare R2 public domains (*.r2.dev and Custom Domains) map straight
	// to the bucket root regardless of S3 API bucket_lookup ("path").
	if b.isCloudflareR2 || (b.hasCustomPublicURL && (isR2APIEndpointURL(b.endpointURL) || isR2DevPublicURL(b.publicURL))) {
		u.Path = "/" + fullKey
		return u.String()
	}
	useVirtualHost := func() bool {
		switch b.bucketLookup {
		case "dns":
			return true
		case "path":
			return false
		default:
			return hasS3BucketHostPrefix(&u, b.bucket) || s3utils.IsVirtualHostSupported(u, b.bucket)
		}
	}
	if b.hasCustomPublicURL {
		switch b.bucketLookup {
		case "path":
			u.Path = "/" + b.bucket + "/" + fullKey
		case "dns":
			applyS3VirtualHost(&u, b.bucket)
			u.Path = "/" + fullKey
		default:
			// Custom public/CDN domains (e.g. Cloudflare R2 *.r2.dev,
			// CloudFront, custom CDN domains) map straight to the bucket root,
			// while standard S3/GCS/OSS public endpoints use virtual-host style.
			if s3utils.IsVirtualHostSupported(u, b.bucket) {
				applyS3VirtualHost(&u, b.bucket)
			}
			u.Path = "/" + fullKey
		}
		return u.String()
	}
	if useVirtualHost() {
		applyS3VirtualHost(&u, b.bucket)
		u.Path = "/" + fullKey
		return u.String()
	}
	u.Path = "/" + b.bucket + "/" + fullKey
	return u.String()
}

func (b *s3Backend) PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error) {
	fullKey, err := b.key(key)
	if err != nil {
		return "", err
	}
	if b.publicRead {
		return b.publicObjectURL(fullKey), nil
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

func (b *s3Backend) isPublicReadKey(string) bool { return b.publicRead }

func (b *s3Backend) Test(ctx context.Context) (bool, error) {
	exists, err := b.client.BucketExists(ctx, b.bucket)
	if err != nil {
		return false, mapS3StorageTestErr(err)
	}
	if exists && b.publicRead {
		if perr := probePublicReadRoundTrip(ctx, b, nil); perr != nil {
			return false, mapS3StorageTestErr(perr)
		}
	}
	return exists, nil
}

func mapS3ObjectErr(err error) error {
	if minio.ToErrorResponse(err).Code == "NoSuchKey" {
		return biz.ErrObjectNotFound
	}
	return err
}

func mapS3StorageTestErr(err error) error {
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
