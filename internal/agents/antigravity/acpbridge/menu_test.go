package acpbridge

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTerminalSettingsACP(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGY_ACP", "1")
	b := &Bridge{cfg: Config{Agy: exe, Cwd: t.TempDir(), Mode: ModeAsk}, term: newTerminal(nil, true), errs: &tail{max: 40}, exit: make(chan error, 1)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.start(ctx); err != nil {
		t.Fatal(err)
	}
	defer b.stopAgent()
	b.readKeys(strings.NewReader("/\r\x1b[B\r/effort\t\x1bOD\r/mode\r3\r"))
	if s := b.State(); s.Model != "claude-y" || s.Effort != "low" || s.Mode != ModePlan || len(s.Delivered) != 0 {
		t.Fatalf("settings: %+v", s)
	}
	b.readKeys(strings.NewReader("/mode\r2\x1b"))
	if b.State().Mode != ModePlan || b.term.menu != nil {
		t.Fatal("escape applied a setting")
	}
}

func TestTerminalPermissionKeys(t *testing.T) {
	for _, tc := range []struct{ keys, want, draft string }{
		{"\r", "deny", ""}, {"\x1b[B\r", "allow", ""}, {"2\r", "always", ""}, {"y", "allow", ""}, {"a", "always", ""}, {"N", "deny", ""},
		{"\x1b[200~y\x1b[201~\r", "", "y"}, {"draft\x1b[B\r", "allow", "draft"},
	} {
		var out bytes.Buffer
		a := &pendingAsk{p: Permission{ID: "id", Tool: "shell"}, options: []permOption{{Kind: "allow_once", OptionID: "once"}, {Kind: "allow_always", OptionID: "all"}}, answer: make(chan string, 1)}
		b := &Bridge{term: newTerminal(&out, true), asks: map[string]*pendingAsk{"id": a}, askOrder: []string{"id"}}
		b.redraw()
		b.readKeys(strings.NewReader(tc.keys))
		var got string
		select {
		case got = <-a.answer:
		default:
		}
		if got != tc.want || b.term.box() != tc.draft || !strings.Contains(out.String(), "Decline") {
			t.Errorf("keys %q gave %q with draft %q", tc.keys, got, b.term.box())
		}
	}
}

func TestToolUpdateRetainsTitle(t *testing.T) {
	var out bytes.Buffer
	b := &Bridge{term: newTerminal(&out, false)}
	b.update([]byte(`{"update":{"sessionUpdate":"tool_call","toolCallId":"x","name":"read","title":"main.go"}}`))
	b.update([]byte(`{"update":{"sessionUpdate":"tool_call","toolCallId":"y","name":"search"}}`))
	b.update([]byte(`{"update":{"sessionUpdate":"tool_call_update","toolCallId":"x","status":"completed"}}`))
	if !strings.Contains(out.String(), "✓ read: main.go") || len(b.tools) != 1 || b.tools["y"].Tool != "search" {
		t.Fatal(out.String(), b.tools)
	}
}

func TestSlashSuggestionsAndLayout(t *testing.T) {
	b := &Bridge{term: newTerminal(nil, true)}
	b.readKeys(strings.NewReader("/m\x1b[B"))
	b.term.complete("enter")
	if got := b.term.box(); got != "/mode" {
		t.Fatal(got)
	}
	b.readKeys(strings.NewReader("\x1b"))
	if b.term.box() != "" {
		t.Fatal("escape kept command")
	}
	if columns("日本語") != 6 || clip("中文你好", 5) != "中文…" {
		t.Fatal("wide character split")
	}
	if got := boxLines("а  б ", 12)[0]; got != "> а  б " {
		t.Fatal(got)
	}
	var out bytes.Buffer
	term := newTerminal(&out, true)
	term.frame("Gemini", "high", true, nil, nil)
	term.text("a\nb\n")
	term.text("c")
	term.flushText()
	if strings.Count(out.String(), "●") != 1 || !strings.Contains(out.String(), "esc to interrupt") {
		t.Fatal(out.String())
	}
}
