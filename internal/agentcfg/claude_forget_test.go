package agentcfg

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestForgetClaudeKeyErasesTheSettingsKeyAndTheAccountKey(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	account := filepath.Join(home, ".claude.json")
	_ = os.WriteFile(settings, []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://proxy.example","ANTHROPIC_AUTH_TOKEN":"tok-1","KEEP":"1"},"model":"opus"}`), 0o600)
	_ = os.WriteFile(account, []byte(`{"primaryApiKey":"sk-x","theme":"dark"}`), 0o600)
	s := New(Config{Home: home, ClaudeDir: dir, ClaudeJSON: account, Getenv: func(string) string { return "" }})
	if base, key := s.ClaudeProxy(); base != "https://proxy.example" || key != "tok-1" {
		t.Fatalf("proxy: %q %q", base, key)
	}
	if err := s.ForgetClaudeKey(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(settings)
	if strings.Contains(string(raw), "ANTHROPIC") || !strings.Contains(string(raw), "KEEP") || !strings.Contains(string(raw), "opus") {
		t.Fatalf("settings: %s", raw)
	}
	raw, _ = os.ReadFile(account)
	if strings.Contains(string(raw), "primaryApiKey") || !strings.Contains(string(raw), "dark") {
		t.Fatalf("account: %s", raw)
	}
	if base, _ := s.ClaudeProxy(); base != "" {
		t.Fatal("the proxy stayed")
	}
	env := New(Config{Home: home, ClaudeDir: dir, ClaudeJSON: account, Getenv: func(k string) string {
		if k == "ANTHROPIC_API_KEY" {
			return "sk-env"
		}
		return ""
	}})
	if err := env.ForgetClaudeKey(); !errors.Is(err, ErrKeyInEnvironment) {
		t.Fatalf("a key of the environment: %v", err)
	}
}
