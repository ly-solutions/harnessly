package agentcfg

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestAntigravityReadAndPatch(t *testing.T) {
	home := t.TempDir()
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "antigravity-oauth-token"), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "settings.json"), []byte(`{"trustedWorkspaces":["/tmp/w"],"model":"gemini-4-neon"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(Config{Home: home, ClaudeDir: filepath.Join(home, ".claude"), CodexDir: filepath.Join(home, ".codex")})

	got, err := store.AgentSettings(context.Background(), wire.ProviderAntigravity)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if !got.Account.SignedIn || got.Account.Method == nil || *got.Account.Method != wire.AccountSubscription {
		t.Fatalf("account = %+v, want signed-in subscription", got.Account)
	}
	if got.Path != "~/.gemini/antigravity-cli/settings.json" {
		t.Fatalf("path = %q", got.Path)
	}

	patched, err := store.PatchAgentSettings(context.Background(), wire.ProviderAntigravity, got.Rev, wire.AgentSettingsPatch{
		Options: []wire.AgentOption{
			{Key: wire.OptEffort, Value: "high"},
			{Key: wire.OptPermissionMode, Value: "auto"},
		},
	})
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if err := patched.Validate(); err != nil {
		t.Fatalf("validate patched: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(agyDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) == "" || !containsAll(string(raw), `"trustedWorkspaces"`, `"effort": "high"`, `"toolPermission": "auto"`) {
		t.Fatalf("settings.json lost keys or did not write patch:\n%s", string(raw))
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !contains(s, sub) {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexString(s, sub) >= 0)
}

func indexString(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
