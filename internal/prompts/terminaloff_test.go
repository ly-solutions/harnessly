package prompts

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// terminalOff makes the rig's runtime hold the machine's terminal policy as switched off.
func (r *rig) terminalOff() { r.svc.cfg.TerminalOff = func() bool { return true } }

// The queue delivers by itself, later, so the check has to be there too: a shell in front holds it, and a line that
// starts a bash mode and was queued before the terminal went off is given up on instead of typed.
func TestQueueDeliveryRespectsTheTerminalPolicy(t *testing.T) {
	r := newRig(t, tui(t, "claude-idle-placeholder.ansi.txt"), Tab{})
	_, _ = r.svc.Queue().Add("tab-1", "after the turn", nil)
	r.terminalOff()
	r.panes.current = "bash"
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(0)
	if len(r.panes.sent()) != 0 {
		t.Fatalf("typed into a shell: %v", r.panes.sent())
	}
	// the agent is back in front: the message goes
	r.panes.current = "claude"
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(retryDelay + blockedRetry + time.Second)
	if got := r.panes.sent(); !reflect.DeepEqual(got, []string{"line:after the turn"}) {
		t.Fatalf("sent %v", got)
	}

	bang, _ := r.svc.Queue().Add("tab-1", "!touch /tmp/owned", nil)
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(retryDelay + blockedRetry + time.Second)
	for _, c := range r.panes.sent() {
		if strings.Contains(c, "!touch") {
			t.Fatalf("a bash-mode line was typed: %v", r.panes.sent())
		}
	}
	items := r.svc.Queue().List("tab-1")
	if len(items) != 1 || items[0].ID != bang.ID || items[0].Status != StatusFailed || items[0].Reason != ReasonNotDelivered {
		t.Fatalf("the queued line: %+v", items)
	}
}
