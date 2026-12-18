// Package filelock serializes local processes using kernel-managed file locks.
package filelock

import (
	"context"
	"os"
	"time"
)

// Acquire returns an exclusively locked file. Close it to release the lock.
// Never unlink the file: another process may already be waiting on its inode.
func Acquire(ctx context.Context, path string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for ctx.Err() == nil {
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if ok {
			return f, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
	f.Close()
	return nil, ctx.Err()
}
