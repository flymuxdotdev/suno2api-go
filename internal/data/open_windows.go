//go:build windows

package data

import (
	"errors"
	"os"
	"strings"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/google/uuid"
)

func validateSinglePathSegs(segs []string) error {
	if len(segs) == 0 {
		return errors.New("data: empty path segments")
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\\x00") {
			return errors.New("data: invalid path segment")
		}
	}
	return nil
}

// walkWindowsDirNoFollow steps through each directory segment under rootDir
// one segment at a time: Lstat (reject symlink/reparse point) -> OpenRoot ->
// verify os.SameFile(lstatInfo, subRoot.Stat(".")) before advancing.
func walkWindowsDirNoFollow(rootDir string, dirSegs []string) (*os.Root, error) {
	cur, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	for _, seg := range dirSegs {
		lfi, err := cur.Lstat(seg)
		if err != nil {
			_ = cur.Close()
			return nil, err
		}
		if lfi.Mode()&os.ModeSymlink != 0 {
			_ = cur.Close()
			return nil, errLocalSymlink
		}
		if !lfi.IsDir() {
			_ = cur.Close()
			return nil, errLocalNotDir
		}
		sub, err := cur.OpenRoot(seg)
		if err != nil {
			_ = cur.Close()
			return nil, err
		}
		subStat, err := sub.Stat(".")
		if err != nil {
			_ = sub.Close()
			_ = cur.Close()
			return nil, err
		}
		if subStat.Mode()&os.ModeSymlink != 0 || !subStat.IsDir() || !os.SameFile(lfi, subStat) {
			_ = sub.Close()
			_ = cur.Close()
			return nil, errLocalSymlink
		}
		_ = cur.Close()
		cur = sub
	}
	return cur, nil
}

// ensureWindowsDirNoFollow creates missing segments one by one and verifies
// each segment with Lstat + OpenRoot + os.SameFile before advancing.
func ensureWindowsDirNoFollow(rootDir string, dirSegs []string) (*os.Root, error) {
	cur, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	for _, seg := range dirSegs {
		if err := cur.Mkdir(seg, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			_ = cur.Close()
			return nil, err
		}
		lfi, err := cur.Lstat(seg)
		if err != nil {
			_ = cur.Close()
			return nil, err
		}
		if lfi.Mode()&os.ModeSymlink != 0 {
			_ = cur.Close()
			return nil, errLocalSymlink
		}
		if !lfi.IsDir() {
			_ = cur.Close()
			return nil, errLocalNotDir
		}
		sub, err := cur.OpenRoot(seg)
		if err != nil {
			_ = cur.Close()
			return nil, err
		}
		subStat, err := sub.Stat(".")
		if err != nil {
			_ = sub.Close()
			_ = cur.Close()
			return nil, err
		}
		if subStat.Mode()&os.ModeSymlink != 0 || !subStat.IsDir() || !os.SameFile(lfi, subStat) {
			_ = sub.Close()
			_ = cur.Close()
			return nil, errLocalSymlink
		}
		_ = cur.Close()
		cur = sub
	}
	return cur, nil
}

func checkExistingLocalDirNoSymlinks(rootDir string, dirSegs []string) error {
	if err := validateSinglePathSegs(dirSegs); err != nil {
		return err
	}
	cur, err := os.OpenRoot(rootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() {
		if cur != nil {
			_ = cur.Close()
		}
	}()
	for _, seg := range dirSegs {
		lfi, err := cur.Lstat(seg)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if lfi.Mode()&os.ModeSymlink != 0 {
			return errLocalSymlink
		}
		if !lfi.IsDir() {
			return errLocalNotDir
		}
		sub, err := cur.OpenRoot(seg)
		if err != nil {
			return err
		}
		subStat, err := sub.Stat(".")
		if err != nil {
			_ = sub.Close()
			return err
		}
		if subStat.Mode()&os.ModeSymlink != 0 || !subStat.IsDir() || !os.SameFile(lfi, subStat) {
			_ = sub.Close()
			return errLocalSymlink
		}
		_ = cur.Close()
		cur = sub
	}
	return nil
}

func checkExistingLocalPathNoSymlinks(rootDir string, segs []string) error {
	if err := validateSinglePathSegs(segs); err != nil {
		return err
	}
	cur, err := os.OpenRoot(rootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() {
		if cur != nil {
			_ = cur.Close()
		}
	}()
	for _, seg := range segs[:len(segs)-1] {
		lfi, err := cur.Lstat(seg)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if lfi.Mode()&os.ModeSymlink != 0 {
			return errLocalSymlink
		}
		if !lfi.IsDir() {
			return errLocalNotDir
		}
		sub, err := cur.OpenRoot(seg)
		if err != nil {
			return err
		}
		subStat, err := sub.Stat(".")
		if err != nil {
			_ = sub.Close()
			return err
		}
		if subStat.Mode()&os.ModeSymlink != 0 || !subStat.IsDir() || !os.SameFile(lfi, subStat) {
			_ = sub.Close()
			return errLocalSymlink
		}
		_ = cur.Close()
		cur = sub
	}
	leaf := segs[len(segs)-1]
	lfi, err := cur.Lstat(leaf)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return errLocalSymlink
	}
	if !lfi.Mode().IsRegular() {
		return errLocalNotRegularFile
	}
	return nil
}

type localStagedFile struct {
	File      *os.File
	tmpRoot   *os.Root
	tmpName   string
	closed    bool
	committed bool
}

func openLocalStagedFile(rootDir, namePrefix string, flag int) (*localStagedFile, error) {
	tmpRoot, err := ensureWindowsDirNoFollow(rootDir, []string{biz.LocalStorageTempDir})
	if err != nil {
		return nil, err
	}
	tmpName := namePrefix + "-" + uuid.NewString()
	f, err := tmpRoot.OpenFile(tmpName, flag|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = tmpRoot.Close()
		return nil, err
	}
	return &localStagedFile{
		File:    f,
		tmpRoot: tmpRoot,
		tmpName: tmpName,
	}, nil
}

func (s *localStagedFile) CloseFile() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.File.Close()
}

func (s *localStagedFile) Cleanup() {
	if !s.closed && s.File != nil {
		_ = s.File.Close()
		s.closed = true
	}
	if s.tmpRoot != nil {
		if !s.committed {
			_ = s.tmpRoot.Remove(s.tmpName)
		}
		_ = s.tmpRoot.Close()
		s.tmpRoot = nil
	}
}

func (s *localStagedFile) Commit(rootDir string, destSegs []string) (os.FileInfo, error) {
	if err := validateSinglePathSegs(destSegs); err != nil {
		return nil, err
	}
	if err := s.CloseFile(); err != nil {
		return nil, err
	}
	targetParent, err := ensureWindowsDirNoFollow(rootDir, destSegs[:len(destSegs)-1])
	if err != nil {
		return nil, err
	}
	defer targetParent.Close()

	leaf := destSegs[len(destSegs)-1]
	if lfi, err := targetParent.Lstat(leaf); err == nil {
		if lfi.Mode()&os.ModeSymlink != 0 {
			return nil, errLocalSymlink
		}
		if !lfi.Mode().IsRegular() {
			return nil, errLocalNotRegularFile
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	// Re-verify full ancestor chain against symlinks right before Rename.
	if err := checkExistingLocalPathNoSymlinks(rootDir, destSegs); err != nil {
		return nil, err
	}
	if err := root.Rename(biz.LocalStorageTempDir+"/"+s.tmpName, strings.Join(destSegs, "/")); err != nil {
		return nil, err
	}
	s.committed = true

	fi, err := targetParent.Lstat(leaf)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, errLocalNotRegularFile
	}
	return fi, nil
}

// openLocalRegularFile traverses every directory segment one by one without
// following symlinks, then opens and verifies the leaf regular file with
// Lstat + Open + Stat + os.SameFile.
func openLocalRegularFile(rootDir string, segs []string) (*os.File, os.FileInfo, error) {
	if err := validateSinglePathSegs(segs); err != nil {
		return nil, nil, err
	}
	parent, err := walkWindowsDirNoFollow(rootDir, segs[:len(segs)-1])
	if err != nil {
		return nil, nil, err
	}
	defer parent.Close()

	leaf := segs[len(segs)-1]
	lfi, err := parent.Lstat(leaf)
	if err != nil {
		return nil, nil, err
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return nil, nil, errLocalSymlink
	}
	if !lfi.Mode().IsRegular() {
		return nil, nil, errLocalNotRegularFile
	}
	f, err := parent.Open(leaf)
	if err != nil {
		return nil, nil, err
	}
	ffi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if ffi.Mode()&os.ModeSymlink != 0 || !ffi.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, errLocalNotRegularFile
	}
	if !os.SameFile(lfi, ffi) {
		_ = f.Close()
		return nil, nil, errLocalSymlink
	}
	return f, ffi, nil
}

// deleteLocalRegularFile walks directory segments without following symlinks
// and deletes only a regular leaf file (never recursive, missing is nil).
func deleteLocalRegularFile(rootDir string, segs []string) error {
	if err := validateSinglePathSegs(segs); err != nil {
		return err
	}
	parent, err := walkWindowsDirNoFollow(rootDir, segs[:len(segs)-1])
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer parent.Close()

	leaf := segs[len(segs)-1]
	lfi, err := parent.Lstat(leaf)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return errLocalSymlink
	}
	if !lfi.Mode().IsRegular() {
		return errLocalNotRegularFile
	}
	if err := parent.Remove(leaf); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
