package hlcli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/routinetools"
)

// The watcher MCP tools and the CLI say the same: every tool's command is in `harnessly help dot`, and
// every subcommand of harnessly dot watch has a tool.
func TestWatcherToolsMatchCLIHelp(t *testing.T) {
	help := commandHelp["dot"]
	seen := map[string]bool{}
	for _, w := range routinetools.WatcherTools {
		if !strings.Contains(help, w.CLI) {
			t.Errorf("%s: %q is not in harnessly help dot", w.Name, w.CLI)
		}
		seen[w.Op] = true
	}
	for sub, op := range watchSubcommands {
		if !seen[op] {
			t.Errorf("harnessly dot watch %s (%s) has no MCP tool", sub, op)
		}
	}
}

func TestDotWatchHelpPrintsUsageWithoutCallingHub(t *testing.T) {
	for _, flag := range []string{"--help", "-h", "help"} {
		var out bytes.Buffer
		c := &cli{env: Env{Stdout: &out, Stderr: &out}}
		if err := c.dotWatch([]string{flag}); err != nil {
			t.Fatalf("dotWatch(%q) failed: %v", flag, err)
		}
		if !strings.Contains(out.String(), "harnessly dot watch") {
			t.Fatalf("dotWatch(%q) did not print help: %q", flag, out.String())
		}
	}
}
