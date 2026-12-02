//go:build !linux && !darwin

package design

import (
	"os"
	"path/filepath"
)

func viaFd(f *os.File, name string) string {
	base := f.Name()
	if name == "" {
		return base
	}
	return filepath.Join(base, name)
}

func fdRealPath(f *os.File) (string, error) {
	return filepath.EvalSymlinks(f.Name())
}
