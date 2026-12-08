package hlcli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// dot report finds the run under the runtime's prefix and the agent's port by the variable the run names.
func TestDotReportSendsTheRunToTheAgent(t *testing.T) {
	var got map[string]string
	var token string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/automations/report" {
			http.NotFound(w, r)
			return
		}
		token = r.Header.Get("X-Result-Token")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	env := map[string]string{
		"ACME_DOT_RUNID":             "dr_1",
		"ACME_DOT_TOKEN":             "tok-1",
		"ACME_DOT_PORT_ENV":          "ACME_AUTOMATION_AGENT_PORT",
		"ACME_AUTOMATION_AGENT_PORT": u.Port(),
	}
	environ := func() []string {
		var out []string
		for k, v := range env {
			out = append(out, k+"="+v)
		}
		return out
	}
	var out, errOut bytes.Buffer
	code := Run([]string{"dot", "report", "--summary", "ABC-1386 уже закрыта", "--outcome", "quiet"}, Env{
		Getenv: func(k string) string { return env[k] }, Environ: environ, Stdout: &out, Stderr: &errOut,
	})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if token != "tok-1" || got["runId"] != "dr_1" || got["outcome"] != "quiet" || got["summary"] != "ABC-1386 уже закрыта" {
		t.Fatalf("agent got token %q body %v", token, got)
	}
	if !strings.Contains(out.String(), "reported") {
		t.Fatalf("out %q", out.String())
	}

	// Outside a run, or with an outcome it does not know, it refuses before sending anything.
	got = nil
	for _, args := range [][]string{{"dot", "report", "--summary", "x", "--outcome", "send"}, {"dot", "report", "--summary", "x"}} {
		e := Env{Getenv: func(k string) string { return env[k] }, Environ: environ, Stdout: &out, Stderr: &errOut}
		if len(args) == 4 {
			e.Getenv, e.Environ = func(string) string { return "" }, func() []string { return nil }
		}
		if code := Run(args, e); code == 0 || got != nil {
			t.Fatalf("%v: exit %d, agent got %v", args, code, got)
		}
	}
}

func TestDotReportPacksWatchAndDraftArtifacts(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &payload)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	env := map[string]string{
		"ACME_DOT_RUNID":             "dr_2",
		"ACME_DOT_TOKEN":             "tok-2",
		"ACME_DOT_PORT_ENV":          "ACME_AUTOMATION_AGENT_PORT",
		"ACME_AUTOMATION_AGENT_PORT": u.Port(),
	}
	environ := func() []string {
		var out []string
		for k, v := range env {
			out = append(out, k+"="+v)
		}
		return out
	}
	var out, errOut bytes.Buffer
	code := Run([]string{
		"dot", "report",
		"--summary", "Поставил будильник",
		"--watch-title", "Теннис",
		"--watch-wake", "+2d",
		"--draft", "Договорились!",
	}, Env{
		Getenv: func(k string) string { return env[k] }, Environ: environ, Stdout: &out, Stderr: &errOut,
	})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	arts, ok := payload["artifacts"].([]any)
	if !ok || len(arts) != 2 {
		t.Fatalf("expected 2 artifacts, got %#v", payload["artifacts"])
	}

	// Quiet outcome is valid even without --summary.
	payload = nil
	code = Run([]string{"dot", "report", "--outcome", "quiet"}, Env{
		Getenv: func(k string) string { return env[k] }, Environ: environ, Stdout: &out, Stderr: &errOut,
	})
	if code != 0 || payload["outcome"] != "quiet" {
		t.Fatalf("quiet without summary failed: code=%d payload=%#v err=%s", code, payload, errOut.String())
	}
}

func TestDotWidgetUsesTheChatSandboxAndReportsOnlyItsID(t *testing.T) {
	var widget, report map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/cli/apps/widgets":
			if err := json.NewDecoder(r.Body).Decode(&widget); err != nil {
				t.Error(err)
			}
			_, _ = w.Write([]byte(`{"id":"dot-0000000000000000","rev":1}`))
		case "/automations/report":
			if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
				t.Error(err)
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	env := map[string]string{
		"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "fixture",
		"HARNESS_DOT_RUNID": "dr_fixture", "HARNESS_DOT_TOKEN": "fixture-report", "AGENT_REPORT_PORT": u.Port(),
	}
	var errOut bytes.Buffer
	environ := []string{"HARNESS_DOT_RUNID=dr_fixture"}
	code := Run([]string{"dot", "report", "--summary", "Готово", "--result", `{"kind":"widget","title":"Посылка","html":"<p>Готово</p>","js":"document.body.dataset.ready='true'","data":{"count":1}}`}, Env{
		Getenv: func(k string) string { return env[k] }, Environ: func() []string { return environ },
		Session: func() string { return "test-worker" }, Stdout: io.Discard, Stderr: &errOut,
	})
	if code != 0 {
		t.Fatalf("report exit %d: %s", code, errOut.String())
	}
	if widget["session"] != "test-worker" || widget["kind"] != "html" || widget["html"] != "<p>Готово</p>" {
		t.Fatalf("widget did not go to normal chat renderer: %#v", widget)
	}
	arts := report["artifacts"].([]any)
	result := arts[0].(map[string]any)["result"].(map[string]any)
	if result["widgetId"] != "dot-0000000000000000" || result["html"] != nil || result["js"] != nil || result["data"] != nil {
		t.Fatalf("report leaked widget content: %#v", result)
	}
}

// A catalog block outside the schema is refused before anything is sent, with the W1xx code and the field path.
func TestDotReportRefusesBadCatalogBlock(t *testing.T) {
	sent := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = true
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	env := map[string]string{
		"ACME_DOT_RUNID": "dr_3", "ACME_DOT_TOKEN": "tok-3",
		"ACME_DOT_PORT_ENV": "ACME_AUTOMATION_AGENT_PORT", "ACME_AUTOMATION_AGENT_PORT": u.Port(),
	}
	run := func(result string) (int, string) {
		var out, errOut bytes.Buffer
		code := Run([]string{"dot", "report", "--summary", "x", "--result", result}, Env{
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
		return code, errOut.String()
	}
	code, msg := run(`{"type":"mr","version":1,"props":{"title":"x","url":"http://a.example.com"}}`)
	if code == 0 || sent || !strings.Contains(msg, "W108 props.url") {
		t.Fatalf("exit %d sent %v: %s", code, sent, msg)
	}
	if code, msg = run(`{"type":"mr","version":1,"props":{"title":"x","url":"https://a.example.com"}}`); code != 0 || !sent {
		t.Fatalf("valid block: exit %d sent %v: %s", code, sent, msg)
	}
}

func TestViaMetisMarksOnlyInsideARun(t *testing.T) {
	in := &cli{env: Env{Environ: func() []string { return []string{"PX_DOT_RUNID=run1"} }}}
	got := in.viaMetis("Итоги недели")
	if !strings.HasSuffix(got, MetisMark) || strings.Count(in.viaMetis(got), MetisMark) != 1 {
		t.Fatalf("in a run: %q", got)
	}
	out := &cli{env: Env{Environ: func() []string { return []string{"HOME=/x"} }}}
	if out.viaMetis("Итоги недели") != "Итоги недели" {
		t.Fatal("outside a run the text stays")
	}
}
