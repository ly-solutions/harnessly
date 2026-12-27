package sessions

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
)

// Thousands of stopped chats can ask where their missing transcript went
// in the same sweep. Share only the names used to rule out misses. A hit,
// an incomplete listing, or any explicit request goes through Find, which
// validates the file, the session and its metadata as usual.
const (
	pollNamesFor = 3 * time.Second
	maxPollNames = 32 * 1024
)

type claudePollIndex struct {
	mu    sync.Mutex
	root  string
	until time.Time
	names map[string]struct{} // nil means the listing was incomplete
}

// FindForPoll is Find for a stopped chat's periodic relocation check only.
// Hooks, launches and opening a turn must see a just-created file at once.
func (l *ClaudeLister) FindForPoll(id string) (Recent, bool) {
	if !agents.IsUUID(id) || !l.poll.possible(l.ProjectsDir, id, time.Now()) {
		return Recent{}, false
	}
	return l.Find(id)
}

func (p *claudePollIndex) possible(root, id string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.root != root || !now.Before(p.until) {
		p.names = transcriptNames(root)
		p.root, p.until = root, now.Add(pollNamesFor)
	}
	_, found := p.names[id]
	return found || p.names == nil
}

func transcriptNames(root string) map[string]struct{} {
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	names := make(map[string]struct{})
	for _, d := range dirs {
		if !d.IsDir() {
			// Find also checks exact paths through project symlinks. Do not
			// enumerate their targets or treat them as proven misses.
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			continue
		}
		f, err := os.Open(filepath.Join(root, d.Name()))
		if err != nil {
			return nil
		}
		ok := addTranscriptNames(f, names)
		_ = f.Close()
		if !ok {
			return nil
		}
	}
	return names
}

func addTranscriptNames(f *os.File, names map[string]struct{}) bool {
	for {
		batch, err := f.Readdirnames(256)
		for _, name := range batch {
			if id, ok := strings.CutSuffix(name, ".jsonl"); ok && len(id) == 36 {
				names[id] = struct{}{}
				if len(names) > maxPollNames {
					return false
				}
			}
		}
		if err != nil {
			return err == io.EOF
		}
	}
}
