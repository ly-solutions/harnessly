package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestNeedsAuthForgotten: the hub marked by Claude Code as needing a sign-in (after a refusal of the runtime's) leaves
// the cache at the next launch; a server of the person's own that signs in with OAuth stays.
func TestNeedsAuthForgotten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp-needs-auth-cache.json")
	if err := os.WriteFile(path, []byte(`{"harnessly-hub":{"timestamp":1},"mcp-crm":{"timestamp":1},"acme-preview":{"timestamp":1},"linear":{"timestamp":2}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	launched := 0
	path0, _ := withNeedsAuthForgotten(func() (string, []string) { launched++; return "cfg.json", nil })()
	if path0 != "cfg.json" || launched != 1 {
		t.Fatalf("the launch's config: %q %d", path0, launched)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["linear"] == nil {
		t.Fatalf("left: %v", got)
	}
	// No file, nothing to do.
	forgetNeedsAuth(t.TempDir(), runtimeMCPName)
}
