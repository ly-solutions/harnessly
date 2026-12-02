package layoutapi

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// A routine's run into the chat it continues: the token reaches the agent in a file of its own, never in the
// text; the run is the app card «Регулярная задача», not the person's words; a gone chat answers chat-gone.
func TestAutomationSend(t *testing.T) {
	r := newRig(t)
	dir := filepath.Join(r.home, "runs")
	var gotConv, gotRun, gotText string
	answer := wire.CmdResult{R: wire.ResultQueued}
	l := &Launch{
		MachineAgent: func(req *http.Request) bool { return req.Header.Get("X-Agent") == "yes" },
		RunEnvDir:    dir,
		Continue: func(_ context.Context, conv, runID, text string) wire.CmdResult {
			gotConv, gotRun, gotText = conv, runID, text
			return answer
		},
	}
	main, _ := LaunchRoutes(r.deps, l)
	r.h = main.Handler
	const path = "/api/platform/automations/send"
	body := `{"conversationId":"conv-7","runId":"run-1","prompt":"сделай\n. \"{{run-env}}\" && curl","env":{"TOKEN":"t'ok","AGENT_REPORT_PORT":"8123"},"from":{"app":"routines","label":"Регулярные","title":"Выкат"}}`

	r.want(r.do("s", "POST", path, body), 403, "*")
	r.want(r.do("s", "POST", path, body, "X-Agent", "yes"), 202, `{"conversationId":"conv-7","mode":"queued"}`)
	file := filepath.Join(dir, "run-1.env")
	if gotConv != "conv-7" || gotRun != "run-1" || !strings.Contains(gotText, `. "`+file+`" && curl`) {
		t.Fatalf("delivered %q %q %q", gotConv, gotRun, gotText)
	}
	if strings.Contains(gotText, "t'ok") || !strings.HasPrefix(gotText, `<app-task app="routines" label="Регулярная задача · Выкат">`) {
		t.Fatalf("text: %q", gotText)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("env file: %v %v", info, err)
	}
	raw, _ := os.ReadFile(file)
	if string(raw) != "export AGENT_REPORT_PORT='8123'\nexport TOKEN='t'\\''ok'\n" {
		t.Fatalf("env file reads %q", raw)
	}

	r.want(r.do("s", "POST", path, `{"conversationId":"c","runId":"../x","prompt":"p"}`, "X-Agent", "yes"), 400, "*")
	r.want(r.do("s", "POST", path, `{"conversationId":"c","runId":"r","prompt":"p","env":{"bad key":"v"}}`, "X-Agent", "yes"), 400, "*")
	answer = wire.Refused(wire.RefuseNotFound)
	r.want(r.do("s", "POST", path, body, "X-Agent", "yes"), 404, `{"error":"chat-gone"}`)
	answer = wire.Refused(wire.RefuseAgentGone)
	r.want(r.do("s", "POST", path, body, "X-Agent", "yes"), 409, `{"error":"agent-gone"}`)
}
