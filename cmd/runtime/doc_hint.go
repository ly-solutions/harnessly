package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// A report the agent wrote into a .md and opened as a file is seen on this machine only: it has no address, nobody can
// comment on it, the Documents app does not list it. The file opens as it was asked, and the agent gets one line on how to
// publish it. Nothing is published by itself: a draft stays the person's.

// projectFileRe are files a project or an agent keeps under a name of its own, with a language or a variant after a dot
// (README.ru.md, CLAUDE.local.md); they are nobody's report. It is the whole name: security-review.md is a report.
var projectFileRe = regexp.MustCompile(`(?i)^(readme|changelog|contributing|licen[cs]e|agents|claude|gemini|skill|memory|security|code_of_conduct|index)([_-][a-z]{2})?(\.[a-z-]+)*\.(md|markdown|html?)$`)

// projectDirs are folders whose files belong to the work, not to the person's reading.
var projectDirs = map[string]bool{"docs": true, "doc": true, "node_modules": true, "dist": true, "build": true, "out": true,
	"public": true, "templates": true, ".knowledge": true, ".claude": true, ".codex": true, ".agents": true, "memory": true, "skills": true}

// docHint is the line for a file that reads like a document for the person, "" for any other and on a machine that
// publishes no documents through its hub.
func docHint(path string) string {
	if via := docsVia(); (via != docsHub && via != docsUnknown) || !looksLikeReport(path) {
		return ""
	}
	return locale.Pick("If this is a report for the person, publish it and open the printed address: harnessly docs publish "+shellWord(path)+" --title \"…\" (a draft or a project file stays a file)",
		"Если это отчёт для человека, опубликуй его и открой напечатанный адрес: harnessly docs publish "+shellWord(path)+" --title \"…\" (черновик или файл проекта остаётся файлом)")
}

func shellWord(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// looksLikeReport: a Markdown or HTML file outside a repository, or one a repository does not have and that is not in a
// place of the project's own documents.
func looksLikeReport(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".html", ".htm":
	default:
		return false
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() || projectFileRe.MatchString(filepath.Base(path)) {
		return false
	}
	root := repoOf(filepath.Dir(path))
	if root == "" {
		return true
	}
	rel, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil {
		return false
	}
	for _, dir := range strings.Split(filepath.ToSlash(rel), "/") {
		if projectDirs[strings.ToLower(dir)] {
			return false
		}
	}
	return untracked(root, path)
}

// repoOf is the repository a folder is in, "" for none. A worktree has a .git file, not a folder.
func repoOf(dir string) string {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}

// untracked: git says it does not have the file. A git that fails or takes long says nothing, and the file is let be.
func untracked(root, path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "--literal-pathspecs", "-C", root, "ls-files", "--error-unmatch", "--", path)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	var exit *exec.ExitError
	return errors.As(cmd.Run(), &exit) && exit.ExitCode() == 1
}
