package filestore

import "testing"

// the profile syncs what makes Claude the person's, never a secret.
func TestTheProfileSyncsNoSecret(t *testing.T) {
	p := PolicyFor("profile-sergey")
	if _, ok := p.(Profile); !ok {
		t.Fatalf("a profile room's policy is %T", p)
	}
	for _, rel := range []string{".claude/settings.json", ".claude/CLAUDE.md", ".claude/skills/a/SKILL.md", ".claude/hooks/x.sh",
		".claude/agents/r.md", ".claude/projects/acme/memory/MEMORY.md", ".claude/projects/acme/memory/note.md",
		".codex/instructions.md", ".codex/skills/my-skill/SKILL.md",
		".gemini/config/config.json", ".gemini/config/skills/my-skill/SKILL.md", ".gemini/config/rules/r.md"} {
		if !p.Synced(rel) {
			t.Errorf("%s does not sync", rel)
		}
	}
	for _, rel := range []string{".gitconfig", ".config/glab-cli/config.yml", ".config/acme/github.env",
		".config/acme/runtime.json", ".claude/.credentials.json", ".claude/skills/a/.env", ".claude/hooks/deploy.pem",
		".claude/skills/synced/x/SKILL.md", ".claude/projects/a.jsonl", ".claude/projects/acme/sess.jsonl",
		".bashrc", ".claude/skills/a/node_modules/x.js",
		".ssh/id_ed25519", ".codex/auth.json", ".codex/config.toml", ".codex/skills/harnessly/x/SKILL.md",
		".codex/skills/hub-env/a/SKILL.md", ".codex/skills/hub-pack-acme/a/SKILL.md", ".codex/skills/claude-mirror/a/SKILL.md",
		".gemini/config/mcp_config.json", ".gemini/config/skills/hub-env-a/SKILL.md",
		".gemini/config/skills/hub-pack-acme-a/SKILL.md", ".gemini/config/skills/claude-mirror-a/SKILL.md",
		".gemini/config/rules/claude-mirror-CLAUDE.md"} {
		if p.Synced(rel) {
			t.Errorf("%s syncs", rel)
		}
	}
	for _, dir := range []string{".config", ".config/acme", ".ssh", ".claude/projects/acme/subagents"} {
		if !p.SkippedDir(dir) {
			t.Errorf("%s is walked", dir)
		}
	}
	if p.SkippedDir(".claude") || p.SkippedDir(".claude/skills") {
		t.Error("the profile's folders are skipped")
	}
	if !KnownKind(KindProfile) {
		t.Error("the profile is no kind the hub serves")
	}
}
