package hlcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// reportRun runs `dot report` against an agent that answers with status and body, and gives what the agent got.
func reportRun(t *testing.T, checked bool, status int, body string, args ...string) (code int, stderr string, sent map[string]any) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	env := map[string]string{"ACME_DOT_RUNID": "dr_1", "ACME_DOT_TOKEN": "tok", "ACME_DOT_PORT_ENV": "ACME_PORT", "ACME_PORT": u.Port()}
	if checked {
		env["ACME_DOT_FEED_CHECK"] = "1"
	}
	var out, errOut bytes.Buffer
	code = Run(append([]string{"dot", "report"}, args...), Env{
		Getenv: func(k string) string { return env[k] },
		Environ: func() []string {
			var o []string
			for k, v := range env {
				o = append(o, k+"="+v)
			}
			return o
		},
		Stdout: &out, Stderr: &errOut,
	})
	return code, errOut.String(), sent
}

var badReport = []string{"--outcome", "send", "--area", "home", "--importance", "9", "--ask", "кто это?", "--layers", "[]", "--doc-title", "Итоги", "--watch-plan", "x"}

var badFields = []string{"--outcome", "--area", "--importance", "--ask", "--layers", "--doc-title", "--watch-plan"}

func TestDotReportTellsEveryBadFlagAtOnce(t *testing.T) {
	code, msg, sent := reportRun(t, false, 200, `{"ok":true}`, badReport...)
	if code == 0 || sent != nil {
		t.Fatalf("exit %d, sent %v", code, sent)
	}
	lines := strings.Split(msg, "\n- ")
	for _, f := range append([]string{"--summary"}, badFields...) {
		found := false
		for _, l := range lines[1:] {
			found = found || strings.HasPrefix(l, f+":") && strings.Contains(l, "Пример: ")
		}
		if !found {
			t.Errorf("%s has no line with its form and an example in:\n%s", f, msg)
		}
	}
}

// In a checked run the machine's agent has the policy: it is given the bad flags, to tell them with its own findings.
func TestDotReportPassesBadFlagsToTheAgentInACheckedRun(t *testing.T) {
	code, _, sent := reportRun(t, true, 200, `{"ok":true}`, append([]string{"--summary", "Олег ждёт итог."}, badReport...)...)
	form, _ := sent["formProblems"].([]any)
	if code != 0 || len(form) != len(badFields)-1 { // --area is the agent's to check there
		t.Fatalf("exit %d, form %v", code, form)
	}
}

// The refusal used to be cut at 4 KiB: broken JSON, and an agent that did not learn what to fix.
func TestDotReportShowsALongRefusalWhole(t *testing.T) {
	var problems []string
	for i := range 60 {
		problems = append(problems, fmt.Sprintf("state[%d]: %s", i, strings.Repeat("поле ", 20)))
	}
	raw, _ := json.Marshal(map[string]any{"problems": problems, "remaining": 2})
	code, msg, _ := reportRun(t, true, http.StatusUnprocessableEntity, string(raw), "--summary", "x")
	if code == 0 || !strings.Contains(msg, "Отчёт не принят") || !strings.Contains(msg, "state[59]") || !strings.Contains(msg, "Осталось исправлений: 2") {
		t.Fatalf("exit %d: %.300s", code, msg)
	}
}
