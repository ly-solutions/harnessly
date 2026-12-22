package cliupdate

import (
	"os"
	"path/filepath"

	"github.com/ly-solutions/harnessly/internal/agents"
)

// Node is where npm and Node.js are when the person's login shell does not find them itself. The runtime may know them
// from a PATH of its own (a tools folder, the Node.js it brought), and the shell's profile builds another; what stands
// in the shell's PATH as npm may also be only harnessly's launcher, which has nothing to start there.
type Node struct {
	// NPM is npm's path; "" when the login shell has npm.
	NPM string
	// Dir holds node; "" when the login shell has node.
	Dir string
}

// FindNode looks npm and node up, shell being the login shell's PATH and runtime the runtime's (each finds a program and
// takes no launcher for it); false without npm or node.
func FindNode(shell, runtime func(string) (string, error)) (Node, bool) {
	var n Node
	npm, err := shell("npm")
	if err != nil {
		if npm, err = runtime("npm"); err != nil {
			return Node{}, false
		}
		n.NPM = npm
	}
	if _, err := shell("node"); err == nil {
		return n, true
	}
	if node, err := runtime("node"); err == nil {
		n.Dir = filepath.Dir(node)
		return n, true
	}
	n.Dir = besideOf(npm, "node")
	return n, n.Dir != ""
}

// besideOf is the folder with a program next to path or to what it links to: a tools folder may link npm alone out of
// the Node.js it holds.
func besideOf(path, name string) string {
	for range 8 {
		dir := filepath.Dir(path)
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return dir
		}
		to, err := os.Readlink(path)
		if err != nil {
			return ""
		}
		if !filepath.IsAbs(to) {
			to = filepath.Join(dir, to)
		}
		path = to
	}
	return ""
}

// Before are the sh lines a script that calls npm starts with.
func (n Node) Before() string {
	s := ""
	if n.NPM != "" {
		s += "npm() { " + agents.ShellQuote(n.NPM) + ` "$@"; }` + "\n"
	}
	if n.Dir != "" {
		s += `PATH="$PATH":` + agents.ShellQuote(n.Dir) + "; export PATH\n"
	}
	return s
}

// After are the sh lines that end the install of the command name in dir (an sh word): npm makes it a script for node,
// which a chat's shell would not find, so it is started by a file that adds node's folder.
func (n Node) After(dir, name string) string {
	if n.Dir == "" {
		return ""
	}
	return `
bin=` + dir + `/node_modules/.bin/` + name + `
if js=$(readlink "$bin"); then
  rm -f "$bin"
  { echo '#!/bin/sh'
    echo '# Node.js is not on the PATH of the login shell here (harnessly).'
    printf '%s\n' ` + agents.ShellQuote(`PATH="$PATH":`+agents.ShellQuote(n.Dir)+"; export PATH") + `
    printf 'exec "%s" "$@"\n' "$(dirname "$bin")/$js"
  } > "$bin"
  chmod 755 "$bin"
fi`
}
