package layoutapi

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/ly-solutions/harnessly/internal/dotexec"
)

// A read-only run of a CLI is the machine agent's own call; nobody else starts one.
func TestDotExec(t *testing.T) {
	r := newRig(t)
	var got dotexec.Request
	var fail error
	l := &Launch{
		MachineAgent: func(req *http.Request) bool { return req.Header.Get("X-Agent") == "yes" },
		DotExec: func(_ context.Context, req dotexec.Request) (dotexec.Result, error) {
			got = req
			return dotexec.Result{Answer: "{}"}, fail
		},
	}
	main, _ := LaunchRoutes(r.deps, l)
	r.h = main.Handler
	path := "/api/platform" + dotexec.Route
	body := `{"provider":"codex","model":"gpt-6.1-terra","effort":"high","prompt":"sort","timeoutSec":600}`

	r.want(r.do("s", "POST", path, body), 403, "*")
	if got.Prompt != "" {
		t.Fatal("a stranger's run started")
	}
	r.want(r.do("s", "POST", path, body, "X-Agent", "yes"), 200, "*")
	if got.Provider != "codex" || got.Model != "gpt-6.1-terra" || got.Effort != "high" || got.Prompt != "sort" || got.TimeoutSec != 600 {
		t.Fatalf("asked %+v", got)
	}
	fail = errors.New("no such provider")
	r.want(r.do("s", "POST", path, body, "X-Agent", "yes"), 400, "*")
	l.DotExec = nil
	r.want(r.do("s", "POST", path, body, "X-Agent", "yes"), 404, "*")
}
