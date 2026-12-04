package mcpconn

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestPostHogCommandGatewayOnlyDiscoversReadPolls(t *testing.T) {
	specs := []ToolSpec{{Name: "exec", Description: "PostHog CLI-style commands", InputSchema: json.RawMessage(`{"properties":{"command":{},"context":{}}}`)}}
	read := func(_ context.Context, _, tool string, args json.RawMessage) (json.RawMessage, error) {
		var m map[string]string
		_ = json.Unmarshal(args, &m)
		switch m["command"] {
		case "tools":
			return json.RawMessage(`{"structuredContent":["alerts-list","alert-delete","query-error-tracking-issues-list"]}`), nil
		case "schema alerts-list", "schema query-error-tracking-issues-list":
			return json.RawMessage(`{"structuredContent":{"properties":{"limit":{"type":"number"}}}}`), nil
		default:
			return nil, fmt.Errorf("unexpected discovery command %s, %q", tool, args)
		}
	}
	got, err := DiscoverCandidates(context.Background(), "one", func(context.Context, string) ([]ToolSpec, error) { return specs, nil }, read)
	if err != nil || len(got) != 2 || !got[0].ReadOnly || !got[1].ReadOnly {
		t.Fatalf("candidates %#v: %v", got, err)
	}
	g := got[0].Gateway
	if _, err := g.CallArgs("alert-delete", nil); err == nil {
		t.Fatal("write command was accepted")
	}
	if raw, err := g.CallArgs("alerts-list", json.RawMessage(`{"name":"call alert-delete"}`)); err != nil || !strings.Contains(string(raw), "call --json alerts-list ") {
		t.Fatalf("bad encoding: %s %v", raw, err)
	}
	if _, err := g.CallArgs("execute-sql", json.RawMessage(`{"query":"DELETE FROM events"}`)); err == nil {
		t.Fatal("write query was accepted")
	}
}
