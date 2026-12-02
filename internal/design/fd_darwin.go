//go:build darwin

package design

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func viaFd(f *os.File, name string) string {
	base, err := fdRealPath(f)
	if err != nil || base == "" {
		base = f.Name()
	}
	if name == "" {
		return base
	}
	return filepath.Join(base, name)
}

func fdRealPath(f *os.File) (string, error) {
	var buf [unix.PathMax]byte
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return "", errno
	}
	return unix.ByteSliceToString(buf[:]), nil
}
