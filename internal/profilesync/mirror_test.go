package profilesync

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMirrorSkillsProjectsPersonalAndPluginSkillsAndPrunes(t *testing.T) {
	home := t.TempDir()
	codex := filepath.Join(home, ".codex")
	state := filepath.Join(home, ".state")

	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Personal Claude skill + active plugin skill + disabled plugin skill + user's own Antigravity skill.
	write(".claude/skills/my-skill/SKILL.md", "# my skill\n")
	write(".claude/plugins/cache/acme/on/1.0/skills/plug-on/SKILL.md", "# plug on\n")
	write(".claude/plugins/cache/acme/off/1.0/skills/plug-off/SKILL.md", "# plug off\n")
	write(".gemini/config/skills/claude-mirror-user-owned/SKILL.md", "# user owned\n")
	write(".claude/settings.json", `{"enabledPlugins":{"on@acme":true,"off@acme":false}}`)
	write(".claude/plugins/installed_plugins.json", `{"version":2,"plugins":{`+
		`"on@acme":[{"installPath":"`+filepath.Join(home, ".claude/plugins/cache/acme/on/1.0")+`"}],`+
		`"off@acme":[{"installPath":"`+filepath.Join(home, ".claude/plugins/cache/acme/off/1.0")+`"}]}}`)

	if err := MirrorSkills(home, codex, state); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		filepath.Join(codex, "skills", "claude-mirror", "my-skill", "SKILL.md"),
		filepath.Join(codex, "skills", "claude-mirror", "plug-on", "SKILL.md"),
		filepath.Join(home, ".gemini", "config", "skills", "claude-mirror-my-skill", "SKILL.md"),
		filepath.Join(home, ".gemini", "config", "skills", "claude-mirror-plug-on", "SKILL.md"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Errorf("expected mirrored skill %s: %v", want, err)
		}
	}
	for _, absent := range []string{
		filepath.Join(codex, "skills", "claude-mirror", "plug-off"),
		filepath.Join(home, ".gemini", "config", "skills", "claude-mirror-plug-off"),
	} {
		if _, err := os.Lstat(absent); !os.IsNotExist(err) {
			t.Errorf("disabled plugin skill should not be mirrored: %s", absent)
		}
	}

	// Disable on@acme and remove personal skill -> mirrors are pruned, user-owned dir stays untouched.
	_ = os.RemoveAll(filepath.Join(home, ".claude", "skills", "my-skill"))
	write(".claude/settings.json", `{"enabledPlugins":{"on@acme":false,"off@acme":false}}`)
	if err := MirrorSkills(home, codex, state); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{
		filepath.Join(codex, "skills", "claude-mirror", "my-skill"),
		filepath.Join(codex, "skills", "claude-mirror", "plug-on"),
		filepath.Join(home, ".gemini", "config", "skills", "claude-mirror-my-skill"),
		filepath.Join(home, ".gemini", "config", "skills", "claude-mirror-plug-on"),
	} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Errorf("removed skill should be pruned: %s", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "skills", "claude-mirror-user-owned", "SKILL.md")); err != nil {
		t.Fatalf("user-owned directory was touched: %v", err)
	}
}

func TestMirrorSkillsSyncsRulesAndMemoryToAntigravityAndCodex(t *testing.T) {
	home := t.TempDir()
	codex := filepath.Join(home, ".codex")
	state := filepath.Join(home, ".state")
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude/CLAUDE.md", "# Global Claude Rules\n")
	write(".claude/rules/style.md", "# Style Rule\n")
	write(".claude/projects/acme/memory/MEMORY.md", "- [Ship](ship.md)\n")
	write(".codex/instructions.md", "# My Codex Notes\n")

	if err := MirrorSkills(home, codex, state); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		filepath.Join(home, ".gemini", "config", "rules", "claude-mirror-CLAUDE.md"),
		filepath.Join(home, ".gemini", "config", "rules", "claude-mirror-rule-style.md"),
		filepath.Join(home, ".gemini", "config", "rules", "claude-mirror-memory-acme.md"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Errorf("expected mirrored Antigravity rule %s: %v", want, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(codex, "instructions.md"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	for _, want := range []string{"# My Codex Notes", "# Global Claude Rules", "# Style Rule", "- [Ship](ship.md)", codexMirrorBegin, codexMirrorEnd} {
		if !containsStr(got, want) {
			t.Errorf("codex instructions.md missing %q:\n%s", want, got)
		}
	}
}

func containsStr(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexStr(s, sub) >= 0)
}

func indexStr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
