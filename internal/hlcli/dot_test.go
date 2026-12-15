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

func TestDotReadSearch(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Action, Query, Scope, About string
			Need                        []string
		}
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Query != "project status" {
			t.Errorf("request: %v", body)
		}
		switch r.URL.Path {
		case "/api/cli/chat/search":
			if body.Action != "" || body.Scope != "mine" {
				t.Errorf("chat: %v", body)
			}
		case "/api/cli/dot/graph":
			if body.Action != "search" || body.Scope != "known" || body.About != "source:x" || strings.Join(body.Need, "") != "date" {
				t.Errorf("graph: %v", body)
			}
		default:
			t.Errorf("path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"hits":[]}`))
	}))
	defer srv.Close()
	out := new(bytes.Buffer)
	c := cli{env: Env{Stdout: out, Stderr: out, Home: t.TempDir(), Environ: func() []string { return nil }, Getenv: func(k string) string {
		return map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "test"}[k]
	}}}
	for _, a := range [][]string{{"chat-search", "project", "status"}, {"search", "project status", "--need", "date", "--scope", "known", "--about", "source:x"}} {
		if err := c.dot(a); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range [][]string{{"chat-search", "q", "--scope", "typo"}, {"search", "q", "--action", "note"}, {"search"}} {
		if c.dot(a) == nil {
			t.Fatalf("accepted %v", a)
		}
	}
	if calls != 2 || strings.Count(out.String(), "hits") != 2 {
		t.Fatalf("%d: %s", calls, out.String())
	}
}

func TestDotFilterReportsCurrentRulesWithoutChangingSettings(t *testing.T) {
	for _, newer := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 || body["days"] != float64(1) {
				t.Error("filter report should request a single day with no settings", body, err)
			}
			if r.URL.Path != "/api/cli/dot/filter-report" || r.Method != "POST" {
				t.Error("unexpected request")
			}
			if newer {
				_, _ = w.Write([]byte(`{"days":1,"workerRules":{"codeWork":true,"promises":false,"incidents":true}}`))
			} else {
				_, _ = w.Write([]byte(`{"days":1}`))
			}
		}))
		out := new(bytes.Buffer)
		c := cli{env: Env{Stdout: out, Stderr: out, Home: t.TempDir(), Environ: func() []string { return nil }, Getenv: func(k string) string {
			return map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "test"}[k]
		}}}
		err := c.dotFilterReport([]string{"--days", "1"})
		srv.Close()
		if err != nil || strings.Contains(out.String(), "Правила профиля") != newer {
			t.Fatal("incorrect display for missing or current rules", err, out.String())
		}
		if newer && (!strings.Contains(out.String(), "работа с кодом — да") || !strings.Contains(out.String(), "поручения по договорённостям — нет") || !strings.Contains(out.String(), "разбор инцидентов в отдельном чате — да")) {
			t.Error("work modes were conflated", out.String())
		}
	}
}

func TestDotMemoryCommands(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Mode, Batch string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/api/cli/dot/memory" || r.Method != "POST" {
			t.Errorf("path %s", r.URL.Path)
		}
		got = append(got, in.Mode+in.Batch)
		_, _ = w.Write([]byte(`{"changed":0}`))
	}))
	defer srv.Close()
	out := new(bytes.Buffer)
	c := cli{env: Env{Stdout: out, Stderr: out, Home: t.TempDir(), Environ: func() []string { return nil }, Getenv: func(k string) string {
		return map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "test"}[k]
	}}}
	for _, a := range [][]string{{"memory", "audit"}, {"memory", "apply"}, {"memory", "apply-sources"}, {"memory", "restore", "batch1"}, {"memory", "stats"}} {
		if err := c.dot(a); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range [][]string{{"memory", "restore"}, {"memory", "apply", "x"}, {"memory", "delete"}, {"memory", "restore", ""}} {
		if c.dot(a) == nil {
			t.Fatalf("allowed %v", a)
		}
	}
	if strings.Join(got, ",") != "audit,apply,apply-sources,restorebatch1,stats" {
		t.Fatal(got)
	}
}

func TestDotCostMarksAndProbes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cli/dot/cost" || r.Method != "POST" {
			t.Errorf("path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"days":[{"day":"2026-12-01","funnel":{"events":1,"probes":1,"probeCards":1,"cards":1},"costPerUsefulCard":0.5,"costPerMarkedImportantCard":null},{"day":"2026-12-02","funnel":{"events":3,"cards":2},"markedImportant":1,"costPerMarkedImportantCard":0.07}]}`))
	}))
	defer srv.Close()
	out := new(bytes.Buffer)
	c := cli{env: Env{Stdout: out, Stderr: out, Home: t.TempDir(), Environ: func() []string { return nil }, Getenv: func(k string) string {
		return map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "test"}[k]
	}}}
	if err := c.dot([]string{"cost", "--days", "2"}); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"фоновых проверок 1", "нет данных о карточках", "отметок «Важно» 1", "$0.0700"} {
		if !strings.Contains(out.String(), part) {
			t.Fatal(out.String())
		}
	}
	if strings.Contains(out.String(), "$0.5000") {
		t.Fatal("unrated card counted as marked important")
	}
}

func TestMetisAliasSharesDotHelpAndRead(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/cli/dot/cost" || r.Method != "POST" {
			t.Errorf("path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"days":[],"costUsd":0.41}`))
	}))
	defer srv.Close()
	out := new(bytes.Buffer)
	env := Env{Stdout: out, Stderr: out, Home: t.TempDir(), Environ: func() []string { return nil }, Getenv: func(k string) string {
		return map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "test"}[k]
	}}
	for _, args := range [][]string{{"help", "metis"}, {"help", "metis", "cost"}, {"metis", "--help"}, {"metis"}, {"dot", "--help"}} {
		out.Reset()
		if Run(args, env) != 0 || out.String() != commandHelp["dot"] || !strings.Contains(out.String(), "dot feedback --days 7") || !strings.Contains(out.String(), "dot cost --days 7") {
			t.Fatalf("help %v", args)
		}
	}
	if calls != 0 {
		t.Fatal("help called the hub")
	}
	out.Reset()
	if Run([]string{"metis", "cost", "--days", "7", "--json"}, env) != 0 || calls != 1 || !strings.Contains(out.String(), "0.41") {
		t.Fatal("cost alias", out.String())
	}
}
