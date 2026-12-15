package design

import (
	"os"
	"path/filepath"
	"strings"
)

// BoardWrite is a board file a tool call writes: the project it is in and the file's name.
type BoardWrite struct{ Project, File string }

// BoardFiles are the board files a tool call may change, as full paths: those a writing tool names, or every board of
// the projects a shell command that mentions a board works in (its text does not say which one it writes).
func BoardFiles(in GuardInput) []string {
	var out []string
	if in.ToolName != "Bash" {
		for _, f := range append([]string{in.ToolInput.FilePath, in.ToolInput.Path}, patchTargets(in.ToolInput.Command)...) {
			if f != "" && !filepath.IsAbs(f) && in.Cwd != "" {
				f = filepath.Join(in.Cwd, f)
			}
			if _, _, ok := projectTop(f); ok && strings.HasSuffix(f, dcSuffix) {
				out = append(out, filepath.Clean(f))
			}
		}
		return out
	}
	if !strings.Contains(in.ToolInput.Command, dcSuffix) || !shellWrites.MatchString(in.ToolInput.Command) {
		return nil
	}
	seen := map[string]bool{}
	for _, w := range append([]string{in.Cwd}, shellTokens.FindAllString(in.ToolInput.Command, -1)...) {
		if w == "" {
			continue
		}
		if !filepath.IsAbs(w) {
			w = filepath.Join(in.Cwd, w)
		}
		root, id, ok := projectTop(w)
		dir := filepath.Join(root, id, ProjectDirname)
		if !ok || !filepath.IsAbs(w) || seen[dir] {
			continue
		}
		seen[dir] = true
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), dcSuffix) {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
	}
	return out
}

// BoardWrites are the boards (*.dc.html under a project's project/ folder) a writing tool call touches. The hook of
// an agent takes (or renews) the lease on each before the write goes on.
func BoardWrites(in GuardInput) []BoardWrite {
	if !writingTools[in.ToolName] {
		return nil
	}
	cwd := in.Cwd
	var out []BoardWrite
	for _, f := range append([]string{in.ToolInput.FilePath, in.ToolInput.NotebookPath, in.ToolInput.Path}, patchTargets(in.ToolInput.Command)...) {
		if f == "" {
			continue
		}
		if !filepath.IsAbs(f) && cwd != "" {
			f = filepath.Join(cwd, f)
		}
		f = filepath.Clean(f)
		if !strings.HasSuffix(f, dcSuffix) {
			continue
		}
		root, id, ok := projectTop(f)
		if !ok {
			continue
		}
		if rel, err := filepath.Rel(filepath.Join(root, id, ProjectDirname), f); err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		out = append(out, BoardWrite{Project: id, File: filepath.Base(f)})
	}
	return out
}
