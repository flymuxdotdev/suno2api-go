package data

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/google/uuid"
)

const defaultStaleLocalTempMaxAge = 2 * time.Hour

type localStagedFile struct {
	File      *os.File
	root      *os.Root
	tmpRel    string
	closed    bool
	committed bool
}

func openLocalStagedFile(rootDir, namePrefix string, flag int) (*localStagedFile, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	if err := root.MkdirAll(biz.LocalStorageTempDir, 0o750); err != nil {
		_ = root.Close()
		return nil, err
	}
	tmpRel := filepath.Join(biz.LocalStorageTempDir, namePrefix+"-"+uuid.NewString())
	f, err := root.OpenFile(tmpRel, flag|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	return &localStagedFile{File: f, root: root, tmpRel: tmpRel}, nil
}

func (s *localStagedFile) Cleanup() {
	if !s.closed && s.File != nil {
		_ = s.File.Close()
		s.closed = true
	}
	if s.root != nil {
		if !s.committed {
			_ = s.root.Remove(s.tmpRel)
		}
		_ = s.root.Close()
		s.root = nil
	}
}

func (s *localStagedFile) Commit(destSegs []string) (os.FileInfo, error) {
	if !s.closed && s.File != nil {
		s.closed = true
		if err := s.File.Close(); err != nil {
			return nil, err
		}
	}
	destRel := filepath.Join(destSegs...)
	if len(destSegs) > 1 {
		if err := s.root.MkdirAll(filepath.Join(destSegs[:len(destSegs)-1]...), 0o750); err != nil {
			return nil, err
		}
	}
	if fi, err := s.root.Lstat(destRel); err == nil {
		if !fi.Mode().IsRegular() {
			return nil, errLocalNotRegularFile
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := s.root.Rename(s.tmpRel, destRel); err != nil {
		return nil, err
	}
	s.committed = true
	return s.root.Stat(destRel)
}

func openLocalRegularFile(rootDir string, segs []string) (*os.File, os.FileInfo, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()

	rel := filepath.Join(segs...)
	f, err := root.Open(rel)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			if fi, serr := root.Lstat(rel); serr == nil && !fi.Mode().IsRegular() {
				return nil, nil, errLocalNotRegularFile
			}
		}
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, errLocalNotRegularFile
	}
	return f, fi, nil
}

func deleteLocalRegularFile(rootDir string, segs []string) error {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer root.Close()

	rel := filepath.Join(segs...)
	fi, err := root.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !fi.Mode().IsRegular() {
		return errLocalNotRegularFile
	}
	if err := root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Best-effort cleanup of up to 3 empty ancestor directories inside root.
	for depth := 0; depth < 3 && len(segs)-1-depth > 0; depth++ {
		parent := filepath.Join(segs[:len(segs)-1-depth]...)
		if err := root.Remove(parent); err != nil {
			break
		}
	}
	return nil
}

// CleanupStaleLocalTempFiles deletes regular files older than maxAge inside
// <localDir>/.suno2api-tmp left behind by crashed uploads or probes.
func CleanupStaleLocalTempFiles(localDir string, maxAge time.Duration) (int, error) {
	rawDir := strings.TrimSpace(localDir)
	if rawDir == "" {
		return 0, nil
	}
	if maxAge <= 0 {
		maxAge = defaultStaleLocalTempMaxAge
	}
	root, err := os.OpenRoot(rawDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	defer root.Close()

	tmpDir, err := root.Open(biz.LocalStorageTempDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	entries, err := tmpDir.ReadDir(-1)
	_ = tmpDir.Close()
	if err != nil {
		return 0, err
	}

	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		rel := filepath.Join(biz.LocalStorageTempDir, entry.Name())
		fi, err := root.Lstat(rel)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if fi.ModTime().Before(cutoff) {
			if err := root.Remove(rel); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}
