//go:build unix

package data

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"syscall"
)

func availableDiskBytes(dir string) (uint64, error) {
	cur := filepath.Clean(dir)
	for {
		var st syscall.Statfs_t
		err := syscall.Statfs(cur, &st)
		if err == nil {
			if st.Bsize <= 0 {
				return 0, fmt.Errorf("data: statfs %q returned invalid block size %d", cur, st.Bsize)
			}
			bsize := uint64(st.Bsize)
			bavail := uint64(st.Bavail)
			if bavail > math.MaxUint64/bsize {
				return math.MaxUint64, nil
			}
			return bavail * bsize, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return 0, fmt.Errorf("data: statfs %q: %w", cur, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return 0, fmt.Errorf("data: statfs %q: %w", dir, err)
		}
		cur = parent
	}
}
