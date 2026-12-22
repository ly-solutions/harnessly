package codex

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Codex keeps the names of its sessions beside the rollouts, in session_index.jsonl of its home: a line per naming
// (/rename in the TUI, thread/name/set of the app-server), {id, thread_name, updated_at}, the last one of a session
// standing and an empty one taking the name back (codex-rs/rollout/src/session_index.rs).

// namesTail is how much of the index is read from its end: some thousands of names.
const namesTail = 1 << 20

// Names reads those names; an index that did not change since the last read is not read again.
type Names struct {
	mu     sync.Mutex
	byFile map[string]namesFile
}

type namesFile struct {
	size  int64
	mod   time.Time
	names map[string]string
}

// HomeOf is the Codex home a rollout lies in (<home>/sessions/…), "" when its path does not say.
func HomeOf(rollout string) string {
	sep := string(filepath.Separator)
	if i := strings.LastIndex(rollout, sep+"sessions"+sep); i > 0 {
		return rollout[:i]
	}
	return ""
}

// Name is the name of a session in a Codex home, "" when it has none.
func (n *Names) Name(home, session string) string {
	if home == "" || session == "" {
		return ""
	}
	path := filepath.Join(home, "session_index.jsonl")
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	f, ok := n.byFile[path]
	if !ok || f.size != st.Size() || !f.mod.Equal(st.ModTime()) {
		names, err := readNames(path, st.Size())
		if err != nil {
			return ""
		}
		if n.byFile == nil {
			n.byFile = map[string]namesFile{}
		}
		f = namesFile{size: st.Size(), mod: st.ModTime(), names: names}
		n.byFile[path] = f
	}
	return f.names[session]
}

func readNames(path string, size int64) (map[string]string, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	from := max(0, size-namesTail)
	raw, err := io.ReadAll(io.NewSectionReader(fh, from, namesTail))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for i, line := range bytes.Split(raw, []byte("\n")) {
		if i == 0 && from > 0 {
			continue // cut in the middle
		}
		var e struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(line, &e) == nil && e.ID != "" {
			out[e.ID] = strings.TrimSpace(e.Name)
		}
	}
	return out, nil
}
