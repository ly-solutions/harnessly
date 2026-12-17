package dot

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/chatrole"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// A rule the person says to the agent of a chat reaches every later run of Metis.
func TestRuleSetReachesThePrompt(t *testing.T) {
	r := newWatcherRig(t)
	in := WatcherRequest{Title: "Возвраты", Instruction: "Возвраты в чатах партнёров не показывай"}
	if _, err := r.s.WatcherCall(r.ctx, "u1", "m1", "rule.set", in); err != nil {
		t.Fatal(err)
	}
	if got := r.s.formatActiveRules(r.ctx, "u1"); !strings.Contains(got, in.Instruction) {
		t.Fatalf("rules: %q", got)
	}
	if got := r.s.formatActiveRules(r.ctx, "u2"); got != "" {
		t.Fatalf("another person's rules: %q", got)
	}
	if _, err := r.s.WatcherCall(r.ctx, "u1", "m1", "rule.delete", WatcherRequest{ID: in.Title}); err != nil {
		t.Fatal(err)
	}
	if got := r.s.formatActiveRules(r.ctx, "u1"); got != "" {
		t.Fatalf("kept: %q", got)
	}
}

// A run that reads other people's words keeps no rule, by the tool or by the command.
func TestReadStepKeepsNoRule(t *testing.T) {
	was := chatrole.MCPRead
	chatrole.MCPRead = mcpconn.ReadOnlyNamedCall
	defer func() { chatrole.MCPRead = was }()
	for _, tool := range []string{"mcp__harnessly__rule_set", "mcp__harnessly__rule_delete"} {
		if chatrole.ReadAllowed(tool, "", json.RawMessage(`{"instruction":"x"}`)) {
			t.Errorf("%s allowed", tool)
		}
	}
	if chatrole.ReadAllowed("Bash", "harnessly dot rule set --instruction x", nil) {
		t.Error("the command is allowed")
	}
}
