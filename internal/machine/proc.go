package machine

import (
	"github.com/ly-solutions/harnessly/internal/proc"
	"github.com/ly-solutions/harnessly/internal/tmux"
)

// ProcessArgs is a process's command line as ps prints it (arguments joined by spaces); false when it cannot be read.
func ProcessArgs(pid int) (string, bool) { return proc.Cmdline(pid) }

// ProcessCwd is a process's working folder, or "" when it cannot be read.
func ProcessCwd(pid int) string { return proc.Cwd(pid) }

// ChildPIDs are a process's children in pid order, listed per thread (see proc.ChildPIDs).
func ChildPIDs(parent int) []int { return proc.ChildPIDs(parent) }

// SessionDir is a tab session's working folder: its shell's, else tmux's idea of the pane; "" when neither is known.
func SessionDir(t *tmux.Tmux, session string) string {
	if pid := t.PanePID(session); pid > 0 {
		if c := ProcessCwd(pid); c != "" {
			return c
		}
	}
	return t.PanePath(session)
}
