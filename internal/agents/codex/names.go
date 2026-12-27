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
// (/rename in the TUI, thread/name/set of the app-server), {id, thread_name, updated_at}. A restored index can
// contain older lines after newer ones. Equal timestamps and legacy undated rows keep their file order.

// namesTail is how much of the index is read from its end: some thousands of names.
const namesTail = 1 << 20

// Names reads those names; an index that did not change since the last read is not read again.
type Names struct {
	mu     sync.Mutex
	byFile map[string]namesFile
}

type namesFile struct {
	info  os.FileInfo
	names map[string]indexedName
}

type indexedName struct {
	text string
	at   time.Time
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
	text, _ := n.Lookup(home, session)
	return text
}

// Lookup includes the timestamp of this session's name. The index file's
// modification time can change because a completely different chat was renamed.
func (n *Names) Lookup(home, session string) (string, time.Time) {
	if home == "" || session == "" {
		return "", time.Time{}
	}
	path := filepath.Join(home, "session_index.jsonl")
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", time.Time{}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	f, ok := n.byFile[path]
	if !ok || !os.SameFile(f.info, st) || f.info.Size() != st.Size() || !f.info.ModTime().Equal(st.ModTime()) {
		names, err := readNames(path, st.Size())
		if err != nil {
			return "", time.Time{}
		}
		if n.byFile == nil {
			n.byFile = map[string]namesFile{}
		}
		f = namesFile{info: st, names: names}
		n.byFile[path] = f
	}
	entry := f.names[session]
	return entry.text, entry.at
}

func readNames(path string, size int64) (map[string]indexedName, error) {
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
	out := map[string]indexedName{}
	for i, line := range bytes.Split(raw, []byte("\n")) {
		if i == 0 && from > 0 {
			continue // cut in the middle
		}
		var e struct {
			ID        string          `json:"id"`
			Name      *string         `json:"thread_name"`
			UpdatedAt json.RawMessage `json:"updated_at"`
		}
		if json.Unmarshal(line, &e) != nil || e.ID == "" || e.Name == nil {
			continue
		}
		var at time.Time
		if len(e.UpdatedAt) != 0 && json.Unmarshal(e.UpdatedAt, &at) != nil {
			at = time.Time{}
		}
		if !at.Before(out[e.ID].at) {
			out[e.ID] = indexedName{text: strings.TrimSpace(*e.Name), at: at}
		}
	}
	return out, nil
}
