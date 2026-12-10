package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents/agentstest"
	"github.com/ly-solutions/harnessly/internal/dotexec"
)

// A read-only exec goes to the runtime, which may write where the CLI keeps its state; only a runtime that cannot run it
// leaves it to the agent.
func TestReadOnlyExecRunsInTheRuntimeFirst(t *testing.T) {
	a := testAgent(t)
	status, body, seen := 200, `{"answer":"{\"outcome\":\"quiet\"}","exit":0}`, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Path
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	a.cfg.RuntimePort, _ = strconv.Atoi(u.Port())
	a.cfg.RuntimePlatformAPI, a.cfg.RuntimeCookie = "/api/platform", "session-token"
	a.secret, a.client = []byte(strings.Repeat("s", 32)), srv.Client()
	rig := agentstest.New(t)
	rig.Script("codex", `echo ran >> "$HOME/codex-ran"; exit 3`)
	h := &hub{a: a, shell: rig.Checker}
	req := dotexec.Request{Provider: "codex", Prompt: "p", TimeoutSec: 30}

	res, err := h.execReadOnly(t.Context(), "r1", req)
	if err != nil || res.Failed || res.Answer != `{"outcome":"quiet"}` || seen != "/api/platform/dot/exec" {
		t.Fatalf("%+v %v, asked %q", res, err, seen)
	}
	if _, err := os.Stat(rig.Home + "/codex-ran"); err == nil {
		t.Fatal("the agent ran it too")
	}

	status, body = 404, `{"error":"no such route"}`
	res, err = h.execReadOnly(t.Context(), "r1", req)
	if err != nil || !res.Failed || res.Exit != 3 {
		t.Fatalf("an older runtime: %+v %v", res, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if res, err = h.execReadOnly(ctx, "r1", req); err != nil || !res.TimedOut {
		t.Fatalf("out of time: %+v %v", res, err)
	}
}
