package data

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3 caps presigned URLs at seven days.
const maxPresignTTL = 7 * 24 * time.Hour

type objectStore struct {
	client *minio.Client
	// presigner signs URLs for public_endpoint; the signature covers the
	// host, so it needs a client of its own when that differs.
	presigner *minio.Client
	bucket    string
	prefix    string
}

// NewObjectStore connects to the S3-compatible store and, when configured,
// creates the bucket.
func NewObjectStore(c *conf.Data) (biz.ObjectStore, error) {
	oc := c.GetObjectStorage()
	if oc.GetBucket() == "" {
		return nil, errors.New("data: object_storage.bucket is required")
	}
	client, err := newMinio(oc.GetEndpoint(), oc)
	if err != nil {
		return nil, err
	}
	presigner := client
	if pub := oc.GetPublicEndpoint(); pub != "" && pub != oc.GetEndpoint() {
		if presigner, err = newMinio(pub, oc); err != nil {
			return nil, err
		}
	}
	if oc.GetCreateBucket() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		exists, err := client.BucketExists(ctx, oc.GetBucket())
		if err != nil {
			return nil, fmt.Errorf("data: connect to object storage: %w", err)
		}
		if !exists {
			if err := client.MakeBucket(ctx, oc.GetBucket(), minio.MakeBucketOptions{Region: oc.GetRegion()}); err != nil {
				return nil, fmt.Errorf("data: create bucket %q: %w", oc.GetBucket(), err)
			}
		}
	}
	return &objectStore{client: client, presigner: presigner, bucket: oc.GetBucket(), prefix: oc.GetKeyPrefix()}, nil
}

func newMinio(endpoint string, oc *conf.Data_ObjectStorage) (*minio.Client, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("data: invalid object storage endpoint %q, want http(s)://host[:port]", endpoint)
	}
	lookup := minio.BucketLookupAuto
	switch oc.GetBucketLookup() {
	case "path":
		lookup = minio.BucketLookupPath
	case "dns":
		lookup = minio.BucketLookupDNS
	case "auto", "":
	default:
		return nil, fmt.Errorf("data: object_storage.bucket_lookup must be auto, path or dns, not %q", oc.GetBucketLookup())
	}
	// A fixed region keeps presigning offline: without it minio-go asks the
	// server for the bucket location first.
	return minio.New(u.Host, &minio.Options{
		Creds:        credentials.NewStaticV4(oc.GetAccessKey(), oc.GetSecretKey(), ""),
		Secure:       u.Scheme == "https",
		Region:       oc.GetRegion(),
		BucketLookup: lookup,
	})
}

func (s *objectStore) key(key string) string {
	return path.Join(s.prefix, key)
}

func (s *objectStore) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	info, err := s.client.PutObject(ctx, s.bucket, s.key(key), r, size, minio.PutObjectOptions{ContentType: contentType})
	if err != nil {
		return nil, err
	}
	return &biz.ObjectInfo{Key: key, Size: info.Size, ContentType: contentType, ETag: info.ETag, LastModified: info.LastModified}, nil
}

func (s *objectStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	obj, err := s.client.GetObject(ctx, s.bucket, s.key(key), minio.GetObjectOptions{})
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
	info, err := s.client.StatObject(ctx, s.bucket, s.key(key), minio.StatObjectOptions{})
	if err != nil {
		return nil, mapObjectErr(err)
	}
	return &biz.ObjectInfo{Key: key, Size: info.Size, ContentType: info.ContentType, ETag: info.ETag, LastModified: info.LastModified}, nil
}

func (s *objectStore) Delete(ctx context.Context, key string) error {
	return s.client.RemoveObject(ctx, s.bucket, s.key(key), minio.RemoveObjectOptions{})
}

func (s *objectStore) PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error) {
	if ttl <= 0 || ttl > maxPresignTTL {
		return "", fmt.Errorf("presign ttl must be in (0, %s]", maxPresignTTL)
	}
	params := url.Values{}
	if filename != "" {
		// FormatMediaType writes non-ASCII names as RFC 2231 filename*=.
		if d := mime.FormatMediaType("attachment", map[string]string{"filename": filename}); d != "" {
			params.Set("response-content-disposition", d)
		}
	}
	u, err := s.presigner.PresignedGetObject(ctx, s.bucket, s.key(key), ttl, params)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (s *objectStore) PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 || ttl > maxPresignTTL {
		return "", fmt.Errorf("presign ttl must be in (0, %s]", maxPresignTTL)
	}
	u, err := s.presigner.PresignedPutObject(ctx, s.bucket, s.key(key), ttl)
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
