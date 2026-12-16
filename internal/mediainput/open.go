// Package mediainput opens authorized media on a stable file descriptor.
package mediainput

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Open the same authorized regular file that was checked, including after a job waits for a slot.
func Open(path string, allowed func(string) bool, limit int64) (*os.File, error) {
	refused := os.ErrPermission
	if !filepath.IsAbs(path) || allowed == nil {
		return nil, refused
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !allowed(real) {
		return nil, refused
	}
	// Walk the authorized canonical path from the filesystem root. Each lookup
	// uses the already-open parent and refuses symlinks, including at the leaf.
	const flags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	dir, err := unix.Open("/", flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, refused
	}
	parts := strings.Split(strings.TrimPrefix(real, "/"), "/")
	for _, component := range parts[:len(parts)-1] {
		next, openErr := unix.Openat(dir, component, flags|unix.O_DIRECTORY, 0)
		unix.Close(dir)
		if openErr != nil {
			return nil, refused
		}
		dir = next
	}
	fd, err := unix.Openat(dir, parts[len(parts)-1], flags|unix.O_NONBLOCK, 0)
	unix.Close(dir)
	if err != nil {
		return nil, refused
	}
	// Avoid including a private local path in downstream read errors.
	f := os.NewFile(uintptr(fd), "media input")
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit || !allowed(real) {
		f.Close()
		return nil, refused
	}
	return f, nil
}
