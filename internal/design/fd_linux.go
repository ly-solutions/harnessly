//go:build linux

package design

import (
	"fmt"
	"os"
)

func viaFd(f *os.File, name string) string {
	if name == "" {
		return fmt.Sprintf("/proc/self/fd/%d", f.Fd())
	}
	return fmt.Sprintf("/proc/self/fd/%d/%s", f.Fd(), name)
}

func fdRealPath(f *os.File) (string, error) {
	return os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
}
