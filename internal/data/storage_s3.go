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

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type s3Backend struct {
	client    *minio.Client
	presigner *minio.Client
	bucket    string
	prefix    string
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

func (b *s3Backend) PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error) {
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

func (b *s3Backend) PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error) {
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

func (b *s3Backend) Test(ctx context.Context) (bool, error) {
	exists, err := b.client.BucketExists(ctx, b.bucket)
	if err != nil {
		return false, mapS3StorageTestErr(err)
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
