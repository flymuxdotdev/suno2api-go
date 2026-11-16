package biz

import (
	"context"
	"errors"
	"io"
	"time"
)

// ErrObjectNotFound is returned by ObjectStore when a key does not exist.
// It is internal: usecases map it to their own API error.
var ErrObjectNotFound = errors.New("object not found")

// ObjectInfo describes a stored object.
type ObjectInfo struct {
	Key          string
	Size         int64
	ContentType  string
	ETag         string
	LastModified time.Time
}

// ObjectStore is S3-compatible object storage. Keys are relative to the
// configured prefix; the implementation in data adds it.
type ObjectStore interface {
	// Put uploads r. Pass size -1 when unknown (the upload is then buffered
	// in parts).
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*ObjectInfo, error)
	// Open streams an object; the caller closes it.
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Stat(ctx context.Context, key string) (*ObjectInfo, error)
	// Delete removes an object; a missing key is not an error.
	Delete(ctx context.Context, key string) error
	// PresignGet returns a URL browsers can download from until ttl passes.
	// A non-empty filename makes the browser save it under that name.
	PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error)
	// PresignPut returns a URL browsers can upload to with a PUT until ttl
	// passes.
	PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error)
}
