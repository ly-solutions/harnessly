package main

// Claude Code keeps the MCP servers that once asked for a sign-in (a 401 or 403) in one file of the profile,
// mcp-needs-auth-cache.json, and skips connecting them in every session for a while, offering an `authenticate` tool
// instead. The runtime's own servers (the hub, the person's servers through its proxy) never sign in with OAuth: a
// refusal of theirs is the runtime's, gone once it is fixed, so each launch takes them out of that file.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// claudeConfigDir is where Claude Code keeps its files: CLAUDE_CONFIG_DIR, else ~/.claude.
func claudeConfigDir() string {
	if d := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// forgetNeedsAuth takes the runtime's own MCP servers out of Claude Code's cache of servers that need a sign-in.
func forgetNeedsAuth(dir string, own func(name string) bool) {
	if dir == "" {
		return
	}
	path := filepath.Join(dir, "mcp-needs-auth-cache.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cache map[string]json.RawMessage
	if json.Unmarshal(raw, &cache) != nil {
		return
	}
	changed := false
	for name := range cache {
		if own(name) {
			delete(cache, name)
			changed = true
		}
	}
	if !changed {
		return
	}
	out, err := json.Marshal(cache)
	if err != nil {
		return
	}
	tmp := path + ".harnessly"
	if os.WriteFile(tmp, out, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

// runtimeMCPName says whether an MCP server of a session is one of the runtime's: the hub, a connection through the
// proxy (mcp-<slug>), the preview's (<product>-preview).
func runtimeMCPName(name string) bool {
	return slices.Contains(ownMCPNames, name) || strings.HasPrefix(name, "mcp-") || strings.HasSuffix(name, "-preview")
}

// withNeedsAuthForgotten wraps the launch's MCP config: before each launch the runtime's servers leave the cache.
func withNeedsAuthForgotten(next func() (string, []string)) func() (string, []string) {
	return func() (string, []string) {
		forgetNeedsAuth(claudeConfigDir(), runtimeMCPName)
		return next()
	}
}
