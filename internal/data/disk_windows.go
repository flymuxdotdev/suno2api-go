//go:build windows

package data

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	kernel32DLL        = syscall.NewLazyDLL("kernel32.dll")
	procGetDiskFreeExW = kernel32DLL.NewProc("GetDiskFreeSpaceExW")
)

func availableDiskBytes(dir string) (uint64, error) {
	cur := filepath.Clean(dir)
	for {
		ptr, err := syscall.UTF16PtrFromString(cur)
		if err != nil {
			return 0, fmt.Errorf("data: encode path %q: %w", cur, err)
		}
		var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64
		r1, _, callErr := procGetDiskFreeExW.Call(
			uintptr(unsafe.Pointer(ptr)),
			uintptr(unsafe.Pointer(&freeBytesAvailable)),
			uintptr(unsafe.Pointer(&totalNumberOfBytes)),
			uintptr(unsafe.Pointer(&totalNumberOfFreeBytes)),
		)
		if r1 != 0 {
			return freeBytesAvailable, nil
		}
		if !errors.Is(callErr, os.ErrNotExist) {
			return 0, fmt.Errorf("data: GetDiskFreeSpaceExW %q: %w", cur, callErr)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return 0, fmt.Errorf("data: GetDiskFreeSpaceExW %q: %w", dir, callErr)
		}
		cur = parent
	}
}
