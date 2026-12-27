package memlimit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOOMKillsReadsOnlyProfileKillCount(t *testing.T) {
	dir := t.TempDir()
	oldRoot, oldSelf := cgroupRoot, selfCgroup
	cgroupRoot, selfCgroup = dir, filepath.Join(dir, "membership")
	t.Cleanup(func() { cgroupRoot, selfCgroup = oldRoot, oldSelf })
	profile := filepath.Join(dir, "system.slice", "profile.service")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(selfCgroup, "4:cpu:/old\n0::/system.slice/profile.service\n")
	write(filepath.Join(dir, "memory.events"), "oom_kill 52\n")
	if _, ok := OOMKills(); ok {
		t.Fatal("reading a different group's events")
	}
	for _, tc := range []struct {
		body  string
		count uint64
		ok    bool
	}{
		{"low 1\nhigh 8\nmax 9\noom 2\noom_kill 0\noom_group_kill 4\n", 0, true},
		{"oom_kill\t42\noom_group_kill 1\n", 42, true},
		{"oom 8\noom_group_kill 1\n", 0, false},
		{"oom_kill -1\n", 0, false},
		{"oom_kill invalid\n", 0, false},
	} {
		write(filepath.Join(profile, "memory.events"), tc.body)
		if got, ok := OOMKills(); got != tc.count || ok != tc.ok {
			t.Fatalf("%q: got %d,%t", tc.body, got, ok)
		}
	}
	write(selfCgroup, "4:memory:/old\n")
	if _, ok := OOMKills(); ok {
		t.Fatal("cgroup v1 is unknown")
	}
}
