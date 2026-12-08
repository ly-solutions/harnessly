package profilesync

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const cliMirrorManifest = "cli-mirror-managed.json"

type claudeInstalledPlugins struct {
	Plugins map[string][]struct {
		InstallPath string `json:"installPath"`
	} `json:"plugins"`
}

type claudeSettingsEnabled struct {
	EnabledPlugins map[string]bool `json:"enabledPlugins"`
}

// MirrorSkills projects personal Claude skills (~/.claude/skills/) and active installed Claude plugin skills
// (~/.claude/plugins/installed_plugins.json) into Codex (~/.codex/skills/claude-mirror/) and Antigravity
// (~/.gemini/config/skills/claude-mirror-*) via symlinks tracked in stateDir/cli-mirror-managed.json.
// Existing non-managed user skills are never overwritten; removed or disabled skills are pruned automatically.
func MirrorSkills(home, codexHome, stateDir string) error {
	if home == "" || home == "/" {
		return nil
	}
	if codexHome == "" {
		if v := os.Getenv("CODEX_HOME"); v != "" {
			codexHome = v
		} else {
			codexHome = filepath.Join(home, ".codex")
		}
	}
	sources := collectClaudeSkillDirs(home)
	manifestPath := filepath.Join(stateDir, cliMirrorManifest)
	var prev []string
	if raw, err := os.ReadFile(manifestPath); err == nil {
		_ = json.Unmarshal(raw, &prev)
	}
	prevSet := map[string]bool{}
	for _, p := range prev {
		prevSet[p] = true
	}
	want := map[string]bool{}
	var managed []string
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		src := sources[name]
		dsts := []string{
			filepath.Join(codexHome, "skills", "claude-mirror", name),
			filepath.Join(home, ".gemini", "config", "skills", "claude-mirror-"+name),
		}
		for _, dst := range dsts {
			if ensureSkillLink(src, dst, prevSet[dst]) {
				want[dst] = true
				managed = append(managed, dst)
			}
		}
	}
	// Mirror Claude's global instructions, rules, and memory indexes into Antigravity rules (~/.gemini/config/rules/).
	ruleSources := collectClaudeRuleFiles(home)
	ruleNames := make([]string, 0, len(ruleSources))
	for name := range ruleSources {
		ruleNames = append(ruleNames, name)
	}
	slices.Sort(ruleNames)
	for _, name := range ruleNames {
		dst := filepath.Join(home, ".gemini", "config", "rules", "claude-mirror-"+name)
		if ensureSkillLink(ruleSources[name], dst, prevSet[dst]) {
			want[dst] = true
			managed = append(managed, dst)
		}
	}
	// Mirror Claude's instructions, rules, and memory index into Codex's instructions.md managed block.
	syncCodexInstructions(codexHome, ruleSources)
	for _, old := range prev {
		if !want[old] {
			_ = os.RemoveAll(old)
		}
	}
	if len(managed) == 0 {
		_ = os.Remove(manifestPath)
		_ = os.Remove(filepath.Join(codexHome, "skills", "claude-mirror"))
		return nil
	}
	slices.Sort(managed)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(managed)
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath, append(raw, '\n'), 0o600)
}

func collectClaudeSkillDirs(home string) map[string]string {
	out := map[string]string{}
	addSkillsUnder := func(skillsDir string) {
		ents, err := os.ReadDir(skillsDir)
		if err != nil {
			return
		}
		for _, e := range ents {
			name := e.Name()
			if name == "" || strings.HasPrefix(name, ".") || name == "synced" {
				continue
			}
			full := filepath.Join(skillsDir, name)
			info, err := os.Stat(full)
			if err != nil || !info.IsDir() {
				continue
			}
			if _, err := os.Stat(filepath.Join(full, "SKILL.md")); err != nil {
				continue
			}
			if _, exists := out[name]; !exists {
				out[name] = full
			}
		}
	}
	// Personal Claude skills take precedence over plugin skills of the same name.
	addSkillsUnder(filepath.Join(home, ".claude", "skills"))
	enabled := map[string]bool{}
	if raw, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json")); err == nil {
		var cfg claudeSettingsEnabled
		if json.Unmarshal(raw, &cfg) == nil && cfg.EnabledPlugins != nil {
			enabled = cfg.EnabledPlugins
		}
	}
	if raw, err := os.ReadFile(filepath.Join(home, ".claude", "plugins", "installed_plugins.json")); err == nil {
		var inst claudeInstalledPlugins
		if json.Unmarshal(raw, &inst) == nil {
			keys := make([]string, 0, len(inst.Plugins))
			for k := range inst.Plugins {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				if on, ok := enabled[k]; ok && !on {
					continue
				}
				entries := inst.Plugins[k]
				if len(entries) == 0 || entries[0].InstallPath == "" {
					continue
				}
				addSkillsUnder(filepath.Join(entries[0].InstallPath, "skills"))
			}
		}
	}
	return out
}

func collectClaudeRuleFiles(home string) map[string]string {
	out := map[string]string{}
	if claudeMD := filepath.Join(home, ".claude", "CLAUDE.md"); isRegularFile(claudeMD) {
		out["CLAUDE.md"] = claudeMD
	}
	if ents, err := os.ReadDir(filepath.Join(home, ".claude", "rules")); err == nil {
		for _, e := range ents {
			name := e.Name()
			if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.ToLower(name), ".md") {
				continue
			}
			full := filepath.Join(home, ".claude", "rules", name)
			if isRegularFile(full) {
				out["rule-"+name] = full
			}
		}
	}
	if projs, err := os.ReadDir(filepath.Join(home, ".claude", "projects")); err == nil {
		for _, p := range projs {
			if !p.IsDir() || strings.HasPrefix(p.Name(), ".") {
				continue
			}
			mem := filepath.Join(home, ".claude", "projects", p.Name(), "memory", "MEMORY.md")
			if isRegularFile(mem) {
				out["memory-"+p.Name()+".md"] = mem
			}
		}
	}
	return out
}

const (
	codexMirrorBegin = "<!-- HARNESSLY-CLAUDE-MIRROR:BEGIN -->"
	codexMirrorEnd   = "<!-- HARNESSLY-CLAUDE-MIRROR:END -->"
)

// syncCodexInstructions keeps a delimited mirror of Claude's instructions, rules, and memory index inside
// ~/.codex/instructions.md so Codex shares the same memory and rules without clobbering user-written instructions.
func syncCodexInstructions(codexHome string, ruleSources map[string]string) {
	if codexHome == "" {
		return
	}
	dst := filepath.Join(codexHome, "instructions.md")
	existing, err := os.ReadFile(dst)
	if err != nil && !os.IsNotExist(err) {
		return
	}
	base := stripDelimitedBlock(string(existing), codexMirrorBegin, codexMirrorEnd)
	if len(ruleSources) == 0 {
		if string(existing) != base && err == nil {
			_ = os.WriteFile(dst, []byte(base), 0o600)
		}
		return
	}
	names := make([]string, 0, len(ruleSources))
	for name := range ruleSources {
		names = append(names, name)
	}
	slices.Sort(names)
	var block strings.Builder
	block.WriteString(codexMirrorBegin + "\n")
	for _, name := range names {
		raw, err := os.ReadFile(ruleSources[name])
		if err != nil || strings.TrimSpace(string(raw)) == "" {
			continue
		}
		if strings.HasPrefix(name, "memory-") {
			block.WriteString("# Shared Memory (" + filepath.Dir(ruleSources[name]) + ")\n\n")
		}
		block.WriteString(strings.TrimSpace(string(raw)))
		block.WriteString("\n\n")
	}
	block.WriteString(codexMirrorEnd + "\n")
	var out strings.Builder
	if trimmed := strings.TrimRight(base, "\n"); trimmed != "" {
		out.WriteString(trimmed)
		out.WriteString("\n\n")
	}
	out.WriteString(block.String())
	if string(existing) == out.String() {
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err == nil {
		_ = os.WriteFile(dst, []byte(out.String()), 0o600)
	}
}

func stripDelimitedBlock(text, begin, end string) string {
	s := strings.Index(text, begin)
	if s < 0 {
		return text
	}
	e := strings.Index(text[s:], end)
	if e < 0 {
		return text
	}
	after := s + e + len(end)
	for after < len(text) && (text[after] == '\n' || text[after] == '\r') {
		after++
	}
	return strings.TrimRight(text[:s], "\n") + "\n" + text[after:]
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func ensureSkillLink(src, dst string, ours bool) bool {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false
	}
	if target, err := os.Readlink(dst); err == nil {
		if target == src {
			return true
		}
		if !ours {
			return false
		}
		_ = os.Remove(dst)
	} else if _, err := os.Lstat(dst); err == nil {
		// Non-symlink already exists: never overwrite a user's own folder.
		return false
	}
	return os.Symlink(src, dst) == nil
}
