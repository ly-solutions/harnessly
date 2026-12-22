package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/outputs"
	"github.com/ly-solutions/harnessly/internal/paneauto"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// noDocs is a machine whose environment names no documents service at all.
func noDocs(t *testing.T) {
	t.Helper()
	for _, k := range []string{"RUNTIME_HUB_URL", docsreader.EnvReader, docsreader.EnvOldHosts, docsreader.EnvLinked, "RUNTIME_ARTIFACTS_URL", "RUNTIME_BOARDS_URL",
		"RUNTIME_DOCS_HOST", "RUNTIME_PLATFORM_HOST", "RUNTIME_DOCS_READER_PATH"} {
		t.Setenv(k, "")
	}
}

// A machine of a hub, with no documents variable of its own: what `harnessly docs publish` prints makes the document's
// card in the chat, a quiet tab in the pane, and `harnessly open` of it opens the same tab, the document itself.
func TestAPublishedDocumentOfTheHubIsShown(t *testing.T) {
	noDocs(t)
	t.Setenv("RUNTIME_HUB_URL", "https://hub.example.com")
	t.Setenv("RUNTIME_APP_BASE_PATH", "/m/vm-1")
	const address = "https://hub.example.com/agents/docs/plan-k3x9"
	const printed = address + "\npublished plan-k3x9, version 1 (in the Documents app)\nshow it in the pane: harnessly open " + address + "\n"
	const command = `harnessly docs publish plan.md --title "Plan"`

	made := outputs.Of(outputs.FromEnv(), outputs.Call{Tool: "Bash", Command: command}, outputs.LinksIn(printed))
	if len(made) != 1 || made[0].Kind != wire.OutputArtifact || made[0].Ref != address {
		t.Errorf("the chat's card: %+v", made)
	}
	ok := true
	found := paneauto.Detect(wire.Entry{T: wire.EntryTool, Tool: "Bash", Summary: "$ " + command, OK: &ok, Output: &wire.ToolOutput{Text: printed}},
		paneauto.Env{Targets: panelTargets()})
	if len(found) != 1 || found[0].Tab != "artifacts" || found[0].Target != "/agents/docs/plan-k3x9" {
		t.Errorf("the quiet tab: %+v", found)
	}
	open := func(target string) (string, string) {
		cmd, refusal := panelTargets().Parse(jsvalue.NewObject("kind", "open", "tab", "artifacts", "target", target))
		return cmd.Target, refusal
	}
	if target, refusal := open(address); target != "/agents/docs/plan-k3x9" || refusal != "" {
		t.Errorf("open: %q %q", target, refusal)
	}
	if _, refusal := open("https://docs.example.net/agents/docs/plan-k3x9"); !strings.Contains(refusal, "https://hub.example.com/agents/docs/<slug>") {
		t.Errorf("another site's address: %q", refusal)
	}
	if url := pageConfigFromEnv().ReaderURL; url == nil || *url != "https://hub.example.com/agents/docs/{slug}" {
		t.Errorf("the page's readerUrl: %v", url)
	}
}

func TestDocsVia(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"nothing":                         {nil, docsNone},
		"the hub says it keeps them":      {map[string]string{docsreader.EnvReader: "https://hub.example.com/agents/docs/"}, docsHub},
		"the hub says it does not":        {map[string]string{docsreader.EnvReader: docsreader.None}, docsNone},
		"… and there is a catalog":        {map[string]string{docsreader.EnvReader: docsreader.None, "RUNTIME_ARTIFACTS_URL": "https://docs.example.com"}, docsCatalog},
		"a catalog without a hub":         {map[string]string{"RUNTIME_ARTIFACTS_URL": "https://docs.example.com"}, docsCatalog},
		"an older hub":                    {map[string]string{"RUNTIME_HUB_URL": "https://hub.example.com"}, docsUnknown},
		"an older hub, by its link":       {map[string]string{docsreader.EnvLinked: "https://hub.example.com"}, docsUnknown},
		"a hub that only observes":        {map[string]string{docsreader.EnvLinked: docsreader.Elsewhere}, docsUnknown},
		"… and there is a catalog too":    {map[string]string{docsreader.EnvLinked: docsreader.Elsewhere, "RUNTIME_ARTIFACTS_URL": "https://docs.example.com"}, docsHub},
		"the hub's no over its link":      {map[string]string{docsreader.EnvReader: docsreader.None, docsreader.EnvLinked: "https://hub.example.com"}, docsNone},
		"an older hub and its documents":  {map[string]string{"RUNTIME_DOCS_HOST": "docs.example.com"}, docsHub},
		"the hub's word over the machine": {map[string]string{docsreader.EnvReader: docsreader.None, "RUNTIME_DOCS_HOST": "docs.example.com"}, docsNone},
	} {
		t.Run(name, func(t *testing.T) {
			noDocs(t)
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			if got := docsVia(); got != c.want {
				t.Errorf("%q, want %q", got, c.want)
			}
		})
	}
}

// The hub's word comes while the runtime runs: the links take it, and whoever told the agents is told again.
func TestHubLinksCarryTheHubsWordOnDocuments(t *testing.T) {
	noDocs(t)
	os.Unsetenv(docsreader.EnvReader)
	os.Unsetenv(docsreader.EnvOldHosts)
	dir := t.TempDir()
	h := newHubLinks([]string{dir})
	say := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "hub-docs.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	say(`{"reader":"https://hub.example.com/agents/docs/","oldHosts":["docs.example.net"]}`)
	if !h.apply() {
		t.Fatal("the hub's word is not applied")
	}
	if r := hubReader(); !r.Told() || r.Slug("https://docs.example.net/a/plan-x1") != "plan-x1" || docsVia() != docsHub {
		t.Errorf("the reader: %+v via %q", r, docsVia())
	}
	say(`{"reader":""}`)
	if !h.apply() || os.Getenv(docsreader.EnvReader) != docsreader.None {
		t.Errorf("a hub without documents: %q", os.Getenv(docsreader.EnvReader))
	}
	if err := os.Remove(filepath.Join(dir, "hub-docs.json")); err != nil {
		t.Fatal(err)
	}
	if !h.apply() {
		t.Error("the file went and nothing changed")
	}
	if _, set := os.LookupEnv(docsreader.EnvReader); set {
		t.Error("the word stays after its file went")
	}
}

// A hub too old to say where its documents are read: the runtime takes the hub of the machine's link, so it opens what the
// command prints; a hub that only observes the machine never got the document, and is named by neither.
func TestTheReaderOfAnOlderHubIsItsLink(t *testing.T) {
	noDocs(t)
	os.Unsetenv(docsreader.EnvLinked)
	dir := t.TempDir()
	h := newHubLinks([]string{dir, filepath.Join(dir, "hub")})
	link := func(at string, s agent.LinkState) {
		t.Helper()
		if err := agent.WriteLinkState(agent.LinkStatePath(at), s); err != nil {
			t.Fatal(err)
		}
		h.apply()
	}
	open := func() string {
		cmd, _ := panelTargets().Parse(jsvalue.NewObject("kind", "open", "tab", "artifacts", "target", "https://hub.example.com/agents/docs/plan-x1"))
		return cmd.Target
	}
	link(filepath.Join(dir, "hub"), agent.LinkState{HubURL: "https://hub.example.com"})
	if at := docsreader.SlugAddress(os.Getenv, "plan-x1"); at != "" || open() != "" {
		t.Errorf("an observer: %q %q", at, open())
	}
	link(filepath.Join(dir, "hub"), agent.LinkState{HubURL: "https://hub.example.com", Docs: true})
	if at := docsreader.SlugAddress(os.Getenv, "plan-x1"); at != "https://hub.example.com/agents/docs/plan-x1" || open() != "/agents/docs/plan-x1" {
		t.Errorf("an observer that keeps the documents: %q %q", at, open())
	}
}
