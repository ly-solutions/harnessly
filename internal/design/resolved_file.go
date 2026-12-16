package design

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Callers resolve the project or kit boundary first. Reject a substituted
// final link or special file, and check the version on the open handle.
func resolvedInfo(file string) (os.FileInfo, error) {
	if file == "" {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(filepath.Dir(file))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	st, err := root.Lstat(filepath.Base(file))
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	return st, nil
}

func openResolvedAsset(file string, expected os.FileInfo) (*os.File, error) {
	if file == "" {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(filepath.Dir(file))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := filepath.Base(file)
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) || (expected != nil && (!os.SameFile(expected, st) || FileVersion(expected) != FileVersion(st))) {
		f.Close()
		if err != nil {
			return nil, err
		}
		return nil, os.ErrInvalid
	}
	return f, nil
}

func readResolvedAsset(file string, expected os.FileInfo) ([]byte, error) {
	f, err := openResolvedAsset(file, expected)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
