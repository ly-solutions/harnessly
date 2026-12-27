// Package machine answers what the runtime reads from the machine itself: processes, the Claude Code session files,
// a tab's working folder.
package machine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
)

// Peer is a live Claude Code session on this machine, under the name agents message each other by.
type Peer struct {
	Name      string   `json:"name"`
	PID       int64    `json:"pid"`
	SessionID *string  `json:"sessionId"`
	TabID     *string  `json:"tabId"`
	Status    *string  `json:"status"`
	UpdatedAt *float64 `json:"updatedAt"`
}

var (
	sessionFile = regexp.MustCompile(`^\d+\.json$`)
	tabOfTmux   = regexp.MustCompile(`-(tab-[\w-]+?)(?::|$)`)
)

// ClaudeDir is where Claude Code keeps its state for this account.
func ClaudeDir(home string) string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(home, ".claude")
}

func str(m map[string]any, k string) *string {
	if s, ok := m[k].(string); ok {
		return &s
	}
	return nil
}

// Peers lists sessions/<pid>.json of every live Claude Code session, in name order.
func Peers(home string) []Peer {
	dir := filepath.Join(ClaudeDir(home), "sessions")
	entries, _ := os.ReadDir(dir)
	peers := []Peer{}
	for _, e := range entries {
		if !sessionFile.MatchString(e.Name()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var rec map[string]any
		if json.Unmarshal(raw, &rec) != nil {
			continue
		}
		name, ok := rec["name"].(string)
		pid, okPid := rec["pid"].(float64)
		if !ok || !okPid {
			continue
		}
		p := Peer{Name: name, PID: int64(pid), SessionID: str(rec, "sessionId"), Status: str(rec, "status")}
		if t, ok := rec["tmux"].(string); ok {
			if m := tabOfTmux.FindStringSubmatch(t); m != nil {
				p.TabID = &m[1]
			}
		}
		if u, ok := rec["updatedAt"].(float64); ok {
			p.UpdatedAt = &u
		}
		peers = append(peers, p)
	}
	return peers
}
