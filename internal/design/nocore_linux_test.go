package design

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Every process of the browser is without core dumps, the pages' ones too, and the program that started it is as it was.
func TestTheBrowserLeavesNoCoreDump(t *testing.T) {
	var before, after unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_CORE, &before); err != nil {
		t.Fatal(err)
	}
	l := readyLibrary(t, map[string]string{"A.dc.html": "<h1>A</h1>"}, nil)
	b, err := l.launchBrowser(l.findChrome())
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	seen := 0
	for end := time.Now().Add(10 * time.Second); seen < 2 && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		seen = 0
		lines, _ := filepath.Glob("/proc/[0-9]*/cmdline")
		for _, f := range lines {
			raw, err := os.ReadFile(f)
			if err != nil || !bytes.Contains(raw, []byte("--user-data-dir="+b.profile)) {
				continue
			}
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(f)))
			var got unix.Rlimit
			if unix.Prlimit(pid, unix.RLIMIT_CORE, nil, &got) != nil {
				continue
			}
			if got.Max > 1 {
				t.Fatalf("a process of the browser may dump its memory: %+v", got)
			}
			if bytes.Contains(raw, []byte("--type=renderer")) {
				seen = 2
			}
		}
	}
	if seen < 2 {
		t.Fatal("no page of the browser was seen")
	}
	if err := unix.Getrlimit(unix.RLIMIT_CORE, &after); err != nil || after != before {
		t.Errorf("the program's own limit changed: %+v -> %+v %v", before, after, err)
	}
}
