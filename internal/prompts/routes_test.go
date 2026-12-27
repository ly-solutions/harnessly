package prompts

import (
	"encoding/json"
	"strings"
	"testing"
)

func body(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}

// asJSON is a response body as plain JSON values.
func asJSON(t *testing.T, r Response) map[string]any {
	t.Helper()
	if r.Body == nil {
		return nil
	}
	raw, err := json.Marshal(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func expectError(t *testing.T, name string, r Response, status int, message string) {
	t.Helper()
	if got := asJSON(t, r); r.Status != status || got["error"] != message {
		t.Errorf("%s: %d %v, want %d %q", name, r.Status, got, status, message)
	}
}

func TestSwitchModelRoute(t *testing.T) {
	idle := tui(t, "claude-idle-placeholder.ansi.txt")
	r := newRig(t, idle, Tab{})
	expectError(t, "bad model", r.svc.SwitchModel(body(map[string]any{"session": testSession, "model": "x'; rm"})), 400, "Неизвестная модель")

	confirm := tui(t, "claude-switch-model-confirm.txt")
	applied := strings.Replace(tui(t, "claude-default-start.txt"), "Opus 5.5", "Opus 5.5\n  ⎿  Set model to Sonnet 5", 1)
	r.panes.onSend = func(call string) {
		switch call {
		case "line:/model sonnet":
			r.panes.setScreen(confirm)
		case "keys:Enter":
			r.panes.setScreen(applied)
		}
	}
	res := r.svc.SwitchModel(body(map[string]any{"session": testSession, "model": "sonnet"}))
	if got := asJSON(t, res); res.Status != 200 || got["ok"] != true || got["confirmed"] != true {
		t.Fatalf("confirmed: %d %v", res.Status, got)
	}
	if ev := r.events.events(); ev[0] != "launch:"+testSession+":model=sonnet" {
		t.Errorf("events %v", ev)
	}

	// Another menu goes to the page as needs-input.
	r.panes.onSend = nil
	r.panes.setScreen(idle)
	r.panes.onSend = func(call string) {
		if call == "line:/model opus" {
			r.panes.setScreen(strings.Replace(confirm, "Switch model?", "Pick one", 1))
		}
	}
	r.events.menuMoves = true
	expectError(t, "menu", r.svc.SwitchModel(body(map[string]any{"session": testSession, "model": "opus"})), 409, msgMenu.String())

	r.panes.current = "zsh"
	res = r.svc.SwitchModel(body(map[string]any{"session": testSession, "model": "opus"}))
	if got := asJSON(t, res); res.Status != 409 || got["code"] != RunNotRunning {
		t.Errorf("shell: %v", got)
	}
}
