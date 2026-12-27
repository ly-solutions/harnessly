package machine

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

func execed(pid int) bool {
	args, ok := ProcessArgs(pid)
	return ok && strings.HasPrefix(args, "sleep ")
}

func TestChildPIDs(t *testing.T) {
	sh := exec.Command("sh", "-c", "sleep 30 & sleep 31 & wait")
	if err := sh.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sh.Process.Kill(); _ = sh.Wait() }()
	// A child is listed as soon as it forks, still as a copy of the shell; wait until both have exec-ed sleep.
	var kids []int
	for i := 0; i < 250; i++ {
		time.Sleep(20 * time.Millisecond)
		kids = ChildPIDs(sh.Process.Pid)
		if len(kids) == 2 && execed(kids[0]) && execed(kids[1]) {
			break
		}
	}
	if len(kids) != 2 || kids[0] >= kids[1] {
		t.Fatalf("children %v", kids)
	}
	if args, ok := ProcessArgs(kids[0]); !ok || args != "sleep 30" && args != "sleep 31" {
		t.Fatalf("args %q", args)
	}
	if ProcessCwd(kids[0]) == "" {
		t.Fatal("cwd")
	}
	if got := ChildPIDs(1 << 30); got == nil || len(got) != 0 {
		t.Fatal("a missing process has no children")
	}
}
