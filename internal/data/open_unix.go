//go:build unix

package data

import (
	"errors"
	"os"
	"strings"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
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

func mapUnixOpenatErr(err error, isLeaf bool) error {
	switch {
	case errors.Is(err, unix.ENOENT):
		return os.ErrNotExist
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.EMLINK):
		return errLocalSymlink
	case errors.Is(err, unix.ENOTDIR):
		return errLocalNotDir
	case isLeaf && errors.Is(err, unix.EISDIR):
		return errLocalNotRegularFile
	default:
		return err
	}
}

func classifyUnixDirOpenErr(parentFD int, seg string, err error) error {
	// On Darwin, openat(..., O_DIRECTORY|O_NOFOLLOW) on a symlink returns ENOTDIR
	// instead of ELOOP; classify symlinks consistently via AT_SYMLINK_NOFOLLOW.
	if errors.Is(err, unix.ENOTDIR) {
		var st unix.Stat_t
		if serr := unix.Fstatat(parentFD, seg, &st, unix.AT_SYMLINK_NOFOLLOW); serr == nil && (st.Mode&unix.S_IFMT) == unix.S_IFLNK {
			return errLocalSymlink
		}
	}
	return mapUnixOpenatErr(err, false)
}

// walkUnixDirNoFollow opens rootDir and steps through every directory segment
// in dirSegs using kernel openat(..., O_RDONLY|O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC)
// so neither prefix nor intermediate segments can follow root-internal symlinks.
func walkUnixDirNoFollow(rootDir string, dirSegs []string) (int, error) {
	curFD, err := unix.Open(rootDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, mapUnixOpenatErr(err, false)
	}
	for _, seg := range dirSegs {
		nextFD, err := unix.Openat(curFD, seg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			mapped := classifyUnixDirOpenErr(curFD, seg, err)
			_ = unix.Close(curFD)
			return -1, mapped
		}
		_ = unix.Close(curFD)
		curFD = nextFD
	}
	return curFD, nil
}

// ensureUnixDirNoFollow opens rootDir and creates-if-missing + opens each
// directory segment in dirSegs using mkdirat + openat(..., O_DIRECTORY|O_NOFOLLOW),
// rejecting any symlink or non-directory without TOCTOU.
func ensureUnixDirNoFollow(rootDir string, dirSegs []string) (int, error) {
	curFD, err := unix.Open(rootDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, mapUnixOpenatErr(err, false)
	}
	for _, seg := range dirSegs {
		if err := unix.Mkdirat(curFD, seg, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
			_ = unix.Close(curFD)
			return -1, mapUnixOpenatErr(err, false)
		}
		nextFD, err := unix.Openat(curFD, seg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			mapped := classifyUnixDirOpenErr(curFD, seg, err)
			_ = unix.Close(curFD)
			return -1, mapped
		}
		_ = unix.Close(curFD)
		curFD = nextFD
	}
	return curFD, nil
}

// checkExistingLocalDirNoSymlinks verifies that any already-existing directory
// segments in dirSegs are real directories and not symlinks.
func checkExistingLocalDirNoSymlinks(rootDir string, dirSegs []string) error {
	if err := validateSinglePathSegs(dirSegs); err != nil {
		return err
	}
	curFD, err := unix.Open(rootDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return mapUnixOpenatErr(err, false)
	}
	defer func() {
		if curFD >= 0 {
			_ = unix.Close(curFD)
		}
	}()
	for _, seg := range dirSegs {
		nextFD, err := unix.Openat(curFD, seg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			if errors.Is(err, unix.ENOENT) {
				return nil
			}
			return classifyUnixDirOpenErr(curFD, seg, err)
		}
		_ = unix.Close(curFD)
		curFD = nextFD
	}
	return nil
}

// checkExistingLocalPathNoSymlinks verifies that any already-existing segments
// along segs (ancestors as dirs, leaf as regular file) are not symlinks before
// streaming a Put payload, without creating missing directories prematurely.
func checkExistingLocalPathNoSymlinks(rootDir string, segs []string) error {
	if err := validateSinglePathSegs(segs); err != nil {
		return err
	}
	curFD, err := unix.Open(rootDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return mapUnixOpenatErr(err, false)
	}
	defer func() {
		if curFD >= 0 {
			_ = unix.Close(curFD)
		}
	}()
	for _, seg := range segs[:len(segs)-1] {
		nextFD, err := unix.Openat(curFD, seg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			if errors.Is(err, unix.ENOENT) {
				return nil
			}
			return classifyUnixDirOpenErr(curFD, seg, err)
		}
		_ = unix.Close(curFD)
		curFD = nextFD
	}
	leaf := segs[len(segs)-1]
	var st unix.Stat_t
	if err := unix.Fstatat(curFD, leaf, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return errLocalSymlink
	case unix.S_IFREG:
		return nil
	default:
		return errLocalNotRegularFile
	}
}

type localStagedFile struct {
	File      *os.File
	tmpDirFD  int
	tmpName   string
	closed    bool
	committed bool
}

func openLocalStagedFile(rootDir, namePrefix string, flag int) (*localStagedFile, error) {
	tmpDirFD, err := ensureUnixDirNoFollow(rootDir, []string{biz.LocalStorageTempDir})
	if err != nil {
		return nil, err
	}
	tmpName := namePrefix + "-" + uuid.NewString()
	openFlags := flag | unix.O_CREAT | unix.O_EXCL | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Openat(tmpDirFD, tmpName, openFlags, 0o600)
	if err != nil {
		_ = unix.Close(tmpDirFD)
		return nil, mapUnixOpenatErr(err, true)
	}
	f := os.NewFile(uintptr(fd), tmpName)
	if f == nil {
		_ = unix.Close(fd)
		_ = unix.Unlinkat(tmpDirFD, tmpName, 0)
		_ = unix.Close(tmpDirFD)
		return nil, errors.New("data: failed to wrap staged file descriptor")
	}
	return &localStagedFile{
		File:     f,
		tmpDirFD: tmpDirFD,
		tmpName:  tmpName,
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
	if s.tmpDirFD >= 0 {
		if !s.committed {
			_ = unix.Unlinkat(s.tmpDirFD, s.tmpName, 0)
		}
		_ = unix.Close(s.tmpDirFD)
		s.tmpDirFD = -1
	}
}

func (s *localStagedFile) Commit(rootDir string, destSegs []string) (os.FileInfo, error) {
	if err := validateSinglePathSegs(destSegs); err != nil {
		return nil, err
	}
	if err := s.CloseFile(); err != nil {
		return nil, err
	}
	targetParentFD, err := ensureUnixDirNoFollow(rootDir, destSegs[:len(destSegs)-1])
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(targetParentFD) }()

	leaf := destSegs[len(destSegs)-1]
	var st unix.Stat_t
	if err := unix.Fstatat(targetParentFD, leaf, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFLNK:
			return nil, errLocalSymlink
		case unix.S_IFREG:
		default:
			return nil, errLocalNotRegularFile
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return nil, err
	}

	if err := unix.Renameat(s.tmpDirFD, s.tmpName, targetParentFD, leaf); err != nil {
		return nil, mapUnixOpenatErr(err, true)
	}
	s.committed = true

	fd, err := unix.Openat(targetParentFD, leaf, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, mapUnixOpenatErr(err, true)
	}
	f := os.NewFile(uintptr(fd), leaf)
	if f == nil {
		_ = unix.Close(fd)
		return nil, errors.New("data: failed to wrap committed file descriptor")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return fi, nil
}

// openLocalRegularFile traverses every segment from rootDir without following
// symlinks (kernel-level O_NOFOLLOW on every directory and the leaf file) and
// validates that the opened descriptor is a regular file.
func openLocalRegularFile(rootDir string, segs []string) (*os.File, os.FileInfo, error) {
	if err := validateSinglePathSegs(segs); err != nil {
		return nil, nil, err
	}
	parentFD, err := walkUnixDirNoFollow(rootDir, segs[:len(segs)-1])
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = unix.Close(parentFD) }()

	leaf := segs[len(segs)-1]
	leafFD, err := unix.Openat(parentFD, leaf, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		if !errors.Is(err, unix.ENOENT) {
			var st unix.Stat_t
			if serr := unix.Fstatat(parentFD, leaf, &st, unix.AT_SYMLINK_NOFOLLOW); serr == nil {
				switch st.Mode & unix.S_IFMT {
				case unix.S_IFLNK:
					return nil, nil, errLocalSymlink
				case unix.S_IFREG:
				default:
					return nil, nil, errLocalNotRegularFile
				}
			}
		}
		return nil, nil, mapUnixOpenatErr(err, true)
	}
	f := os.NewFile(uintptr(leafFD), leaf)
	if f == nil {
		_ = unix.Close(leafFD)
		return nil, nil, errors.New("data: failed to wrap opened file descriptor")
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
	// Restore blocking mode now that the fd is proven to be a regular file.
	if err := unix.SetNonblock(leafFD, false); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}

// deleteLocalRegularFile traverses every directory segment without following
// symlinks and unlinks only a regular leaf file (never recursive, missing is nil).
func deleteLocalRegularFile(rootDir string, segs []string) error {
	if err := validateSinglePathSegs(segs); err != nil {
		return err
	}
	parentFD, err := walkUnixDirNoFollow(rootDir, segs[:len(segs)-1])
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() { _ = unix.Close(parentFD) }()

	leaf := segs[len(segs)-1]
	var st unix.Stat_t
	if err := unix.Fstatat(parentFD, leaf, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return errLocalSymlink
	case unix.S_IFREG:
	default:
		return errLocalNotRegularFile
	}
	if err := unix.Unlinkat(parentFD, leaf, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}
