package catalog

import (
	"path/filepath"
)

func antigravityWatched(geminiDir, cwd, root string) []string {
	var paths []string
	if geminiDir != "" {
		paths = append(paths,
			filepath.Join(geminiDir, "antigravity-cli", "builtin", "skills"),
			filepath.Join(geminiDir, "config", "skills"),
		)
	}
	for _, dir := range projectDirs(cwd, root) {
		paths = append(paths, filepath.Join(dir, ".agents", "skills"))
	}
	return paths
}

// scanAntigravity: Antigravity CLI's slash commands — curated built-ins, user/builtin/project skills ("/<skill>"),
// and enabled single-word quick prompts.
func scanAntigravity(geminiDir, cwd, root string, quick []map[string]any) *builder {
	col := newCollator()
	b := newBuilder()
	for _, row := range antigravityBuiltins {
		b.add(builtinItem(row))
	}

	addSkills := func(skillsDir, source string) {
		if skillsDir == "" {
			return
		}
		for _, fc := range listSkillFiles(skillsDir, col) {
			meta, ok := readCommandMeta(fc.file, skillsDir)
			if !ok || !meta.userInvocable {
				continue
			}
			name := meta.name
			if name == "" {
				name = fc.name
			}
			b.add(promptItem(name, "/", source, nil, meta.description, meta.argumentHint))
		}
	}

	if geminiDir != "" {
		addSkills(filepath.Join(geminiDir, "config", "skills"), "skill")
		addSkills(filepath.Join(geminiDir, "antigravity-cli", "builtin", "skills"), "skill")
	}
	for _, dir := range projectDirs(cwd, root) {
		addSkills(filepath.Join(dir, ".agents", "skills"), "project")
	}
	addQuickPrompts(b, quick)
	return b
}
