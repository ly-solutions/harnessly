package checkpoints

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func asChanges(d *Diff) []Change {
	var out []Change
	for _, f := range d.Files {
		status := f.String("status")
		if status == "T" {
			status = "M"
		}
		out = append(out, Change{f.String("path"), status})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// sameAsDiff compares Changes with the files of DiffTo, which takes a snapshot of the folder to compare: Changes goes
// first, on the index as it stands.
func sameAsDiff(t *testing.T, sc *Scope, id, when string) []Change {
	t.Helper()
	got, err := sc.Changes(context.Background(), id)
	if err != nil {
		t.Fatalf("%s: %v", when, err)
	}
	d, err := sc.DiffTo(id)
	if err != nil || d == nil {
		t.Fatalf("%s: diff %v %v", when, d, err)
	}
	if want := asChanges(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\nchanges %v\ndiff    %v", when, got, want)
	}
	return got
}

func TestChangesAreTheFilesOfTheDiff(t *testing.T) {
	s, root, _ := poolStore(t, false)
	write(t, root, ".gitignore", "out/\n*.log\n")
	write(t, root, "run.sh", "echo\n")
	write(t, root, "later.txt", "tracked now, ignored later\n")
	write(t, root, "same.txt", "back and forth\n")
	write(t, root, "имя файла.txt", "x\n")
	if err := os.Symlink("a.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	sc, c := take(t, s, "tab-a", root)
	if got := sameAsDiff(t, sc, c.ID, "nothing changed"); len(got) != 0 {
		t.Fatalf("an untouched folder has changes: %v", got)
	}
	write(t, root, "a.txt", "changed\n")
	_ = os.Remove(filepath.Join(root, "b.txt"))
	write(t, root, "new/file.txt", "new\n")
	write(t, root, "out/built.js", "ignored\n")
	write(t, root, "node_modules/p/index.js", "ignored\n")
	write(t, root, "big.bin", strings.Repeat("0123456789abcdef", 6*1024*1024/16))
	write(t, root, "src/c.txt", strings.Repeat("0123456789abcdef", 6*1024*1024/16)) // too big to be in a snapshot now
	write(t, root, ".gitignore", "out/\n*.log\nlater.txt\n")
	write(t, root, "имя файла.txt", "y\n")
	_ = os.Chmod(filepath.Join(root, "run.sh"), 0o755)
	_ = os.Remove(filepath.Join(root, "link"))
	_ = os.Symlink("b.txt", filepath.Join(root, "link"))
	want := []Change{{".gitignore", "M"}, {"a.txt", "M"}, {"b.txt", "A"}, {"later.txt", "A"}, {"link", "M"},
		{"new/file.txt", "D"}, {"run.sh", "M"}, {"src/c.txt", "A"}, {"имя файла.txt", "M"}}
	if got := sameAsDiff(t, sc, c.ID, "changed"); !reflect.DeepEqual(got, want) {
		t.Fatalf("changes %v, want %v", got, want)
	}
	// Written again with what the snapshot holds: the time is new, the content is not.
	write(t, root, "a.txt", strings.Repeat("a.txt\n", 50))
	sameAsDiff(t, sc, c.ID, "back again")
}

func TestChangesOnRandomFolders(t *testing.T) {
	for seed := int64(1); seed <= 12; seed++ {
		s, root, now := poolStore(t, seed%2 == 0)
		r := rand.New(rand.NewSource(seed)) //nolint:gosec // a repeatable shuffle, not a secret
		names := []string{"a", "b", "d/a", "d/b", "d/e/c", "k.log", "x y", "z"}
		var ids []string
		var sc *Scope
		for step := range 14 {
			for range 3 {
				n := names[r.Intn(len(names))]
				full := filepath.Join(root, n)
				switch r.Intn(6) {
				case 0:
					_ = os.Remove(full)
				case 1:
					_ = os.Remove(full)
					_ = os.MkdirAll(filepath.Dir(full), 0o755)
					_ = os.Symlink("a", full)
				case 2:
					_ = os.Chmod(full, []os.FileMode{0o644, 0o755}[r.Intn(2)])
				default:
					_ = os.Remove(full)
					write(t, root, n, fmt.Sprintf("text %d\n", r.Intn(3)))
				}
			}
			write(t, root, ".gitignore", []string{"", "*.log\n", "d/e\n"}[r.Intn(3)])
			if len(ids) > 0 {
				sameAsDiff(t, sc, ids[r.Intn(len(ids))], fmt.Sprintf("seed %d step %d", seed, step))
			}
			if step%3 == 0 {
				*now += 5000
				var c Checkpoint
				sc, c = take(t, s, "tab-a", root)
				ids = append(ids, c.ID)
			}
		}
	}
}

// A turn's snapshot holds the repository's lock for as long as it takes; the person asking what a rewind changes does
// not wait for it.
func TestReadsDoNotWaitForASnapshotUnderWay(t *testing.T) {
	s, root, _ := poolStore(t, false)
	sc, c := take(t, s, "tab-a", root)
	write(t, root, "a.txt", "changed\n")
	unlock := sc.lock()
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type answer struct {
		n   int
		err error
	}
	got := make(chan answer, 3)
	go func() { l, err := sc.List(); got <- answer{len(l), err} }()
	go func() { l, err := sc.Changes(ctx, c.ID); got <- answer{len(l), err} }()
	go func() {
		_, ok, err := sc.Find(ctx, func(x Checkpoint) bool { return x.ID == c.ID })
		if !ok && err == nil {
			err = errors.New("not found")
		}
		got <- answer{1, err}
	}()
	for range 3 {
		select {
		case a := <-got:
			if a.err != nil || a.n != 1 {
				t.Errorf("answered %d, %v", a.n, a.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a read waits for the lock")
		}
	}
}

func TestFindWaitsForTheSnapshotBeingTaken(t *testing.T) {
	s, root, _ := poolStore(t, false)
	sc, err := s.Scope("tab-a", root)
	if err != nil {
		t.Fatal(err)
	}
	unlock := sc.lock()
	found := make(chan bool, 1)
	go func() {
		_, ok, _ := sc.Find(context.Background(), func(Checkpoint) bool { return true })
		found <- ok
	}()
	time.Sleep(3 * takePoll)
	if _, reason := sc.createLocked(KindTurn, s.now()); reason != "" {
		t.Fatal(reason)
	}
	unlock()
	if !<-found {
		t.Fatal("the snapshot taken meanwhile was not found")
	}
	if _, ok, err := sc.Find(context.Background(), func(Checkpoint) bool { return false }); ok || err != nil {
		t.Fatalf("a snapshot that is not there: %v %v", ok, err)
	}
}

// slowGit puts a git before the real one that waits while the file at gate is there.
func slowGit(t *testing.T) (gate string) {
	t.Helper()
	dir := t.TempDir()
	gate = filepath.Join(dir, "gate")
	write(t, dir, "gate", "")
	write(t, dir, "git", "#!/bin/sh\nPATH=\"${PATH#*:}\"\ncase \"$*\" in *diff-index*) while [ -e '"+gate+"' ]; do sleep 0.02; done;; esac\nexec git \"$@\"\n")
	if err := os.Chmod(filepath.Join(dir, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return gate
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

func waiting(sc *Scope, id string) int {
	flightsMu.Lock()
	defer flightsMu.Unlock()
	if f := flights[sc.Dir+"\x00"+id]; f != nil {
		return f.waiters
	}
	return 0
}

func TestChangesAreSharedAndStopWithTheLastWhoWaits(t *testing.T) {
	s, root, _ := poolStore(t, false)
	sc, c := take(t, s, "tab-a", root)
	write(t, root, "a.txt", "changed\n")
	gate := slowGit(t)
	before := comparing.Load()

	first, leave := context.WithCancel(context.Background())
	gone, got := make(chan error, 1), make(chan int, 1)
	go func() { _, err := sc.Changes(first, c.ID); gone <- err }()
	go func() { l, _ := sc.Changes(context.Background(), c.ID); got <- len(l) }()
	eventually(t, "the second did not join", func() bool { return waiting(sc, c.ID) == 2 })
	leave()
	if err := <-gone; !errors.Is(err, context.Canceled) {
		t.Fatalf("the one who left: %v", err)
	}
	_ = os.Remove(gate)
	if n := <-got; n != 1 {
		t.Fatalf("the one who stayed got %d files", n)
	}
	if n := comparing.Load() - before; n != 1 {
		t.Fatalf("the folder was compared %d times for two who asked", n)
	}

	// The last one leaves: the work ends though git would go on, and nothing is left of it.
	write(t, filepath.Dir(gate), "gate", "")
	alone, stop := context.WithCancel(context.Background())
	go func() { _, err := sc.Changes(alone, c.ID); gone <- err }()
	pins := func() int { l, _ := filepath.Glob(filepath.Join(sc.Dir, "index"+pinMark+"*")); return len(l) }
	eventually(t, "the comparison did not begin", func() bool { return pins() == 1 })
	stop()
	<-gone
	eventually(t, "the comparison goes on with nobody waiting", func() bool { return pins() == 0 })
}

func TestChangesOfAFolderTooBigForASnapshot(t *testing.T) {
	s, root, _ := poolStore(t, false)
	limits := DefaultLimits
	limits.MaxFiles = 5
	s.Limits = &limits
	sc, c := take(t, s, "tab-a", root)
	write(t, root, "n1", "1")
	write(t, root, "n2", "2")
	if err := os.Mkdir(filepath.Join(root, "gone"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := sc.Changes(context.Background(), c.ID); err != nil || len(got) != 2 {
		t.Fatalf("at the limit: %v %v", got, err)
	}
	write(t, root, "n3", "3")
	if _, err := sc.Changes(context.Background(), c.ID); !errors.Is(err, ErrTooManyFiles) {
		t.Fatalf("over the limit: %v", err)
	}
	if _, err := sc.Changes(context.Background(), "1-turn"); !errors.Is(err, ErrNoCheckpoint) {
		t.Fatalf("no such snapshot: %v", err)
	}
}
