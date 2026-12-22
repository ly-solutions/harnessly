package hlcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func publishCLI(t *testing.T, handler http.HandlerFunc) (*cli, *bytes.Buffer, string) {
	t.Helper()
	dir := t.TempDir()
	env := map[string]string{"HARNESSLY_DATA_DIR": dir, "ARTIFACTS_URL": "https://docs.example.test"}
	if handler != nil {
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		u, _ := url.Parse(srv.URL)
		agentJSON := `{"port":"` + u.Port() + `","token":"t"}`
		if err := os.WriteFile(filepath.Join(dir, "agent.json"), []byte(agentJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	c := &cli{env: Env{Getenv: func(k string) string { return env[k] }, Home: dir, Cwd: dir, Stdout: &out, Stderr: &out}}
	return c, &out, dir
}

func TestDocsPublishGoesThroughAgent(t *testing.T) {
	var got map[string]any
	c, out, dir := publishCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/docs/publish" {
			t.Errorf("path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"status":200,"body":{"slug":"plan-k3x9","version":1,"created":true}}`))
	})
	_ = os.WriteFile(filepath.Join(dir, "plan.md"), []byte("# Release plan\n\ntext\n"), 0o644)
	if err := c.run([]string{"docs", "publish", "plan.md"}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got["title"] != "Release plan" || got["format"] != "md" || got["visibility"] != "private" {
		t.Fatalf("body: %v", got)
	}
	if !strings.Contains(out.String(), "https://docs.example.test/a/plan-k3x9\n") || !strings.Contains(out.String(), "published plan-k3x9") {
		t.Fatalf("out: %q", out)
	}
}

func TestDocsPublishUpdateSlug(t *testing.T) {
	var got map[string]any
	c, out, dir := publishCLI(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"status":200,"body":{"slug":"plan-k3x9","version":2,"created":false}}`))
	})
	_ = os.WriteFile(filepath.Join(dir, "p.html"), []byte("<h1>x</h1>"), 0o644)
	if err := c.run([]string{"docs", "publish", "p.html", "--title", "Plan", "--slug", "plan-k3x9", "--note", "v2"}); err != nil {
		t.Fatal(err)
	}
	if got["slug"] != "plan-k3x9" || got["format"] != "html" || got["note"] != "v2" || !strings.Contains(out.String(), "updated plan-k3x9, version 2") {
		t.Fatalf("%v %q", got, out)
	}
}

func TestDocsPublishWithoutHubSaysSo(t *testing.T) {
	c, _, dir := publishCLI(t, nil)
	_ = os.WriteFile(filepath.Join(dir, "a.md"), []byte("# A\n"), 0o644)
	err := c.run([]string{"docs", "publish", "a.md"})
	if err == nil || !strings.Contains(err.Error(), "no hub") || !strings.Contains(err.Error(), "artifacts publish") {
		t.Fatalf("%v", err)
	}
	c2, _, dir2 := publishCLI(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":503,"body":{"error":"documents are not set up"}}`))
	})
	_ = os.WriteFile(filepath.Join(dir2, "a.md"), []byte("# A\n"), 0o644)
	err = c2.run([]string{"docs", "publish", "a.md"})
	if err == nil || !strings.Contains(err.Error(), "not set up") || !strings.Contains(err.Error(), "artifacts publish") {
		t.Fatalf("%v", err)
	}
}

func TestDocsPublishAddressFromTheDocsHost(t *testing.T) {
	for _, tc := range []struct{ artifacts, host, want string }{
		{"https://docs.example.test/", "", "https://docs.example.test"},
		{"", "a.example.test", "https://a.example.test"},
		{"", "", ""},
		{"", "a.example.test/x", ""},
	} {
		env := map[string]string{"ARTIFACTS_URL": tc.artifacts, "RUNTIME_DOCS_HOST": tc.host}
		c := &cli{env: Env{Getenv: func(k string) string { return env[k] }}}
		if got := c.docsBase(); got != tc.want {
			t.Errorf("%+v: %q", tc, got)
		}
	}
}

// With no documents host on the machine the address is the hub's own answer; an older hub gives none, and then it is the
// reader on the address this machine reaches its hub at. The one who reads --json gets it too.
func TestDocsPublishAlwaysHasTheHubsAddress(t *testing.T) {
	const address = "https://hub.example.com/agents/docs/plan-k3x9"
	for name, tc := range map[string]struct{ answer, link, artifacts, reader, want string }{
		"the hub's word":            {`"url":"` + address + `",`, "", "", "", address},
		"over the machine's host":   {`"url":"` + address + `",`, "", "https://docs.example.test", "", address},
		"an older hub":              {"", "agent-link.json", "", "", address},
		"an older hub, observed":    {"", "hub/agent-link.json", "", "", address},
		"an older hub and its host": {"", "agent-link.json", "https://docs.example.test", "", "https://docs.example.test/a/plan-k3x9"},
		"set by hand":               {"", "agent-link.json", "https://docs.example.test", "https://pub.example.com/agents/docs/", "https://pub.example.com/agents/docs/plan-k3x9"},
		"nothing known":             {"", "", "", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			c, out, dir := publishCLI(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"status":200,"body":{"slug":"plan-k3x9",` + tc.answer + `"version":1,"created":true}}`))
			})
			env := map[string]string{"HARNESSLY_DATA_DIR": dir, "ARTIFACTS_URL": tc.artifacts, "RUNTIME_HUB_DOCS_URL": tc.reader}
			c.env.Getenv = func(k string) string { return env[k] }
			_ = os.WriteFile(filepath.Join(dir, "plan.md"), []byte("# Plan\n"), 0o600)
			if tc.link != "" {
				_ = os.MkdirAll(filepath.Join(dir, "hub"), 0o700)
				_ = os.WriteFile(filepath.Join(dir, tc.link), []byte(`{"hubUrl":"https://hub.example.com/"}`), 0o600)
			}
			if err := c.run([]string{"docs", "publish", "plan.md"}); err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if strings.Contains(out.String(), "://") || !strings.Contains(out.String(), "does not know its hub's address") {
					t.Fatalf("out: %q", out)
				}
			} else if !strings.HasPrefix(out.String(), tc.want+"\n") || !strings.HasSuffix(out.String(), "harnessly open "+tc.want+"\n") {
				t.Fatalf("out: %q", out)
			}
			out.Reset()
			if err := c.run([]string{"docs", "publish", "plan.md", "--json"}); err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err, out)
			}
			if u, _ := got["url"].(string); u != tc.want || got["slug"] != "plan-k3x9" {
				t.Fatalf("--json: %v", got)
			}
		})
	}
}

// Without the documents service there is no `artifacts` command to send the agent to.
func TestDocsPublishNamesNoCommandTheMachineLacks(t *testing.T) {
	c, _, dir := publishCLI(t, nil)
	c.env.Getenv = func(k string) string { return map[string]string{"HARNESSLY_DATA_DIR": dir}[k] }
	_ = os.WriteFile(filepath.Join(dir, "a.md"), []byte("# A\n"), 0o600)
	if err := c.run([]string{"docs", "publish", "a.md"}); err == nil || strings.Contains(err.Error(), "artifacts") || !strings.Contains(err.Error(), "no hub") {
		t.Fatalf("%v", err)
	}
}

// A run of Metis hands a prepared document over with its report: only the person sees it, and the report carries its card.
func TestDotDocumentIsPrivate(t *testing.T) {
	var got map[string]any
	c, _, _ := publishCLI(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"status":200,"body":{"slug":"pitch-a1","version":1,"created":true}}`))
	})
	doc, problems := readDotDocument(map[string]string{"doc-title": "Питч", "doc-md": "# Слайд 1"}, "dr_1")
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	made, err := c.publishDotDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	if got["visibility"] != "private" || got["format"] != "md" || got["content"] != "# Слайд 1" {
		t.Fatalf("body: %v", got)
	}
	if made["kind"] != "doc" || made["title"] != "Питч" || made["url"] != "https://docs.example.test/a/pitch-a1" {
		t.Fatalf("card: %v", made)
	}
	if doc, problems := readDotDocument(map[string]string{}, "dr_1"); doc.content != "" || len(problems) != 0 {
		t.Fatalf("no document: %v %v", doc, problems)
	}
	for _, v := range []map[string]string{
		{"doc-md": "x"}, {"doc-title": "x"}, {"doc-title": "x", "doc-md": "a", "doc-html": "b"},
		{"doc-title": "x", "doc-md": "a", "result": "{}"}, {"doc-title": "x", "doc-md": "a", "outcome": "quiet"},
	} {
		if _, problems := readDotDocument(v, "dr_1"); len(problems) == 0 {
			t.Errorf("%v was taken", v)
		}
	}
	if _, problems := readDotDocument(map[string]string{"doc-title": "x", "doc-md": "a"}, "dr_replay_1"); len(problems) == 0 {
		t.Error("a replay published a document")
	}
}
