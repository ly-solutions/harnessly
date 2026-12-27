package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestStoppedChatPollIsSharedButExplicitFindIsFresh(t *testing.T) {
	l := NewClaudeLister(t.TempDir())
	l.ProjectsDir = t.TempDir()
	const id = "00000001-0000-4000-8000-000000000000"
	now := time.Now()
	if l.poll.possible(l.ProjectsDir, id, now) {
		t.Fatal("an empty project list was not indexed")
	}
	path := filepath.Join(l.ProjectDir("/new"), id+".jsonl")
	write(t, path, `{"type":"user","cwd":"/new","timestamp":"2026-10-20T10:00:00Z","message":{"content":"hi"}}`+"\n")
	if l.poll.possible(l.ProjectsDir, id, now.Add(time.Second)) {
		t.Fatal("a second poll scanned the projects again")
	}
	if got, ok := l.Find(id); !ok || got.Path != path {
		t.Fatalf("the user did not see a freshly moved transcript: %v", got)
	}
	if !l.poll.possible(l.ProjectsDir, id, now.Add(pollNamesFor)) {
		t.Fatal("the poll missed the new path after expiry")
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got, ok := l.FindForPoll(id); !ok || got.Path != path {
				t.Error("shared lookup lost the transcript")
			}
		}()
	}
	wg.Wait()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.FindForPoll(id); ok {
		t.Fatal("a cached name was used as proof the file still exists")
	}
	if _, ok := l.FindForPoll("../" + id); ok {
		t.Fatal("a path was taken as a session ID")
	}
}

func TestIncompletePollFallsBackToExactLookup(t *testing.T) {
	var p claudePollIndex
	if !p.possible(filepath.Join(t.TempDir(), "missing"), "id", time.Now()) {
		t.Fatal("could not enumerate projects but reported a confirmed miss")
	}
}

// Each operation is a fresh sweep. The shared case includes building the
// directory index, not just hitting an index prepared by the benchmark.
func BenchmarkMissingClaudeTranscripts(b *testing.B) {
	l := NewClaudeLister(b.TempDir())
	l.ProjectsDir = b.TempDir()
	name := func(i int) string { return fmt.Sprintf("%08x-0000-4000-8000-000000000000", i) }
	for i := range 360 {
		dir := filepath.Join(l.ProjectsDir, fmt.Sprint(i))
		if err := os.Mkdir(dir, 0o700); err != nil {
			b.Fatal(err)
		}
		for n := range 5 {
			if err := os.WriteFile(filepath.Join(dir, name(5*i+n)+".jsonl"), nil, 0o600); err != nil {
				b.Fatal(err)
			}
		}
	}
	for _, mode := range []string{"direct", "shared"} {
		b.Run(mode, func(b *testing.B) {
			find := l.Find
			if mode == "shared" {
				find = l.FindForPoll
			}
			b.ReportAllocs()
			for b.Loop() {
				l.poll.until = time.Time{}
				for i := range 128 {
					if _, ok := find(name(i + 2000)); ok {
						b.Fatal("unexpected hit")
					}
				}
			}
		})
	}
}
