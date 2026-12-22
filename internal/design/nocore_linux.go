package design

import "golang.org/x/sys/unix"

// noCoreDump keeps the system from writing the memory of a crashed page of this browser to the disk. Where a collector
// of dumps is installed (systemd-coredump, apport), it holds a dead page of Chrome for over a minute, and the browser
// says that the page crashed only afterwards: an export waited all that time. The browser's own processes inherit the
// limit. Best effort: without it a crash is only noticed later. A limit of 1 makes the kernel itself skip the collector.
func noCoreDump(pid int) {
	_ = unix.Prlimit(pid, unix.RLIMIT_CORE, &unix.Rlimit{Cur: 1, Max: 1}, nil)
}
