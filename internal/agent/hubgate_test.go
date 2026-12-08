package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestRunGate(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	ans := runGate(ctx, hubproto.GateCall{RunID: "r1", Command: `echo "{\"wake\": false, \"state\": \"$HARNESS_ROUTINE_STATE+1\"}"`, State: "s"}, dir, dir)
	if ans.ExitCode != 0 || !strings.Contains(ans.Stdout, `"state": "s+1"`) {
		t.Fatalf("state not given or output lost: %+v", ans)
	}
	if ans := runGate(ctx, hubproto.GateCall{RunID: "r1", Command: "echo nope >&2; exit 1"}, dir, dir); ans.ExitCode != 1 || !strings.Contains(ans.Stderr, "nope") {
		t.Fatalf("exit code: %+v", ans)
	}
	if ans := runGate(ctx, hubproto.GateCall{RunID: "r1", Command: "sleep 5", TimeoutSec: 1}, dir, dir); !ans.TimedOut || ans.ExitCode != -1 {
		t.Fatalf("timeout: %+v", ans)
	}
	if ans := runGate(ctx, hubproto.GateCall{RunID: "r1", Command: "yes | head -c 200000"}, dir, dir); len(ans.Stdout) != hubproto.GateMaxOutput {
		t.Fatalf("output not clipped: %d", len(ans.Stdout))
	}
}

func TestGateEnvPrependsExecutableDirAndReplacesPath(t *testing.T) {
	base := []string{"FOO=bar", "PATH=/usr/bin:/bin", "HARNESS_ROUTINE_STATE=old"}
	got := gateEnv(base, "/opt/release/machine-agent/agent", "/home/u", hubproto.GateCall{RunID: "r2", State: "new"})
	var paths, states int
	var pathVal, stateVal string
	for _, e := range got {
		if strings.HasPrefix(e, "PATH=") {
			paths++
			pathVal = strings.TrimPrefix(e, "PATH=")
		}
		if strings.HasPrefix(e, "HARNESS_ROUTINE_STATE=") {
			states++
			stateVal = strings.TrimPrefix(e, "HARNESS_ROUTINE_STATE=")
		}
	}
	if paths != 1 {
		t.Fatalf("expected single PATH entry, got %d (%v)", paths, got)
	}
	wantPrefix := "/opt/release/machine-agent:/home/u/.local/bin:/usr/bin:/bin"
	if pathVal != wantPrefix {
		t.Fatalf("PATH = %q, want %q", pathVal, wantPrefix)
	}
	if states != 1 || stateVal != "new" {
		t.Fatalf("HARNESS_ROUTINE_STATE = %q (count %d)", stateVal, states)
	}
}
