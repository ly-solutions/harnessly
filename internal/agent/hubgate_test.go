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
