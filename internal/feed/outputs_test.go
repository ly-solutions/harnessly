package feed

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/delivery"
	"github.com/ly-solutions/harnessly/internal/outputs"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// toolPair is a call and its result as Claude writes them.
func toolPair(t *testing.T, n int, name string, input map[string]any, result string) string {
	t.Helper()
	in, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(result)
	id := fmt.Sprintf("toolu_%d", n)
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-10-12T10:00:%02d.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":%q,"input":%s}]}}`, n, id, name, in) + "\n" +
		fmt.Sprintf(`{"type":"user","timestamp":"2026-10-12T10:00:%02d.500Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":%s}]}}`, n, id, out) + "\n"
}

// A turn's outputs are the things it made: the page it published, the merge request it opened, the design and the
// document it wrote, the stand it showed; a plain file is not one, and what is named twice is one card.
func TestATurnListsWhatItMade(t *testing.T) {
	t.Setenv("RUNTIME_DOCS_HOST", "docs.example.com")
	t.Setenv("RUNTIME_STAND_DOMAIN", ".preview.example.com")
	text := `{"type":"user","timestamp":"2026-10-12T10:00:00.000Z","message":{"role":"user","content":"сделай"}}` + "\n" +
		toolPair(t, 1, "Artifact", map[string]any{"file_path": "/tmp/s/report.html", "title": "Разбор выката"},
			"Published https://claude.ai/code/artifact/abc-123 (private).") +
		toolPair(t, 2, "Bash", map[string]any{"command": `acme-artifact publish plan.md --title "План работ"`},
			"ok\nhttps://docs.example.com/a/plan-raboт\n") +
		toolPair(t, 3, "Bash", map[string]any{"command": `glab mr create --title "Outputs cards" --yes`},
			"Creating merge request\nhttps://gitlab.example.com/team/harnessly/-/merge_requests/80\n") +
		toolPair(t, 4, "Write", map[string]any{"file_path": "/w/design-artifacts/landing-v2/project/index.dc.html", "content": "x"}, "ok") +
		toolPair(t, 5, "Edit", map[string]any{"file_path": "/w/design-artifacts/landing-v2/project/about.dc.html", "old_string": "a", "new_string": "b"}, "ok") +
		toolPair(t, 6, "Write", map[string]any{"file_path": "/w/repo/docs/outputs.md", "content": "# x"}, "ok") +
		toolPair(t, 7, "Write", map[string]any{"file_path": "/w/repo/web/app/turn.tsx", "content": "x"}, "ok") +
		toolPair(t, 8, "Bash", map[string]any{"command": "harnessly open http://localhost:5173/dev/chat"}, "opened") +
		toolPair(t, 9, "Bash", map[string]any{"command": "curl -s https://abc-1.preview.example.com/"}, "<html>") +
		toolPair(t, 10, "Bash", map[string]any{"command": "glab mr view 80"}, "https://gitlab.example.com/team/harnessly/-/merge_requests/80")
	f := New("c1", wire.ProviderClaude, &ClaudeSource{Path: write(t, text)})
	f.Load()
	validate(t, f)
	if len(f.b.turns) != 1 {
		t.Fatalf("turns: %d\n%s", len(f.b.turns), shape(f))
	}
	var got []string
	for _, o := range f.b.turns[0].rec.Outputs {
		got = append(got, fmt.Sprintf("%s %s %q %s", o.Kind, o.Op, o.Title, o.Ref))
	}
	want := []string{
		`artifact created "Разбор выката" https://claude.ai/code/artifact/abc-123`,
		`artifact created "План работ" https://docs.example.com/a/plan-raboт`,
		`mr created "Outputs cards" https://gitlab.example.com/team/harnessly/-/merge_requests/80`,
		`design changed "landing-v2" landing-v2`,
		`doc created "outputs" /w/repo/docs/outputs.md`,
		`stand created "localhost:5173" http://localhost:5173/dev/chat`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("outputs:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if n := len(f.b.turns[0].rec.Files); n != 4 {
		t.Fatalf("files: %d", n)
	}
}

// An Artifact call that updates a page changes it; a failed call made nothing.
// The team's catalogue and its stands are the deployment's hosts: a page or a stand of another host is not one, and
// with none set only claude.ai artifacts are pages.
func TestCatalogueAndStandsAreTheDeploymentsHosts(t *testing.T) {
	t.Setenv("RUNTIME_DOCS_HOST", "docs.example.com")
	t.Setenv("RUNTIME_STAND_DOMAIN", ".preview.example.com")
	for link, want := range map[string]bool{
		"https://docs.example.com/a/plan":     true,
		"https://DOCS.example.com/b/x?k=1":    true,
		"https://docs.example.com.evil.io/a/": false,
		"https://other.example.com/a/plan":    false,
		"https://claude.ai/code/artifact/abc": true,
	} {
		if outputs.ArtifactLink(outputs.FromEnv(), link) != want {
			t.Errorf("artifact %s: want %v", link, want)
		}
	}
	for link, want := range map[string]bool{
		"https://abc-1.preview.example.com/":         true,
		"https://abc-1.preview.example.com:8443/x":   true,
		"https://preview.example.com/":               false,
		"https://a.b.preview.example.com/":           false,
		"https://abc-1.preview.example.com.evil.io/": false,
	} {
		if outputs.StandLink(outputs.FromEnv(), link) != want {
			t.Errorf("stand %s: want %v", link, want)
		}
	}
	t.Setenv("RUNTIME_DOCS_HOST", "")
	t.Setenv("RUNTIME_STAND_DOMAIN", "")
	if outputs.ArtifactLink(outputs.FromEnv(), "https://docs.example.com/a/plan") || outputs.StandLink(outputs.FromEnv(), "https://abc-1.preview.example.com/") {
		t.Fatal("no hosts set, yet a page or a stand")
	}
	if !outputs.ArtifactLink(outputs.FromEnv(), "https://claude.ai/artifact/abc") {
		t.Fatal("a claude.ai artifact needs no host")
	}
}

func TestAnUpdatedPageIsChangedAndAFailedCallMadeNothing(t *testing.T) {
	failed := `{"type":"assistant","timestamp":"2026-10-12T10:00:03.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_9","name":"Artifact","input":{"file_path":"/tmp/b.html"}}]}}` + "\n" +
		`{"type":"user","timestamp":"2026-10-12T10:00:04.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_9","is_error":true,"content":"refused https://claude.ai/artifact/zzz"}]}}` + "\n"
	text := `{"type":"user","timestamp":"2026-10-12T10:00:00.000Z","message":{"role":"user","content":"обнови"}}` + "\n" +
		toolPair(t, 1, "Artifact", map[string]any{"file_path": "/tmp/s/board.html", "url": "https://claude.ai/artifact/old-1"}, "Updated.") +
		failed
	f := New("c1", wire.ProviderClaude, &ClaudeSource{Path: write(t, text)})
	f.Load()
	validate(t, f)
	outs := f.b.turns[0].rec.Outputs
	if len(outs) != 1 || outs[0].Op != wire.OutputChanged || outs[0].Ref != "https://claude.ai/artifact/old-1" || outs[0].Title != "board" {
		t.Fatalf("outputs: %+v", outs)
	}
}

// A file the agent hands over makes a card with its record, whichever way it did (the CLI or the MCP tool); a file it
// only writes, or one it merely names in a command, makes none.
func TestAHandedOverFileIsACard(t *testing.T) {
	info := delivery.Info{Path: "/w/out/report.zip", Name: "report.zip", Title: "Отчёт", Mime: "application/zip", Size: 2048, SHA256: "ab12"}
	record := delivery.Message(info)
	text := `{"type":"user","timestamp":"2026-10-12T10:00:00.000Z","message":{"role":"user","content":"собери zip"}}` + "\n" +
		toolPair(t, 1, "Write", map[string]any{"file_path": "/w/out/notes.txt", "content": "x"}, "ok") +
		toolPair(t, 2, "Bash", map[string]any{"command": "harnessly deliver /w/out/report.zip --title Отчёт"}, record) +
		toolPair(t, 3, "mcp__preview__deliver_file", map[string]any{"path": "/w/out/report.zip"}, record) +
		toolPair(t, 4, "Bash", map[string]any{"command": "harnessly deliver /w/out/gone.zip"}, "refused") +
		toolPair(t, 5, "Bash", map[string]any{"command": "harnessly deliver /w/out/fake.zip"}, "Delivered fake.zip https://example.com/fake")
	f := New("c1", wire.ProviderClaude, &ClaudeSource{Path: write(t, text)})
	f.Load()
	validate(t, f)
	outs := f.b.turns[0].rec.Outputs
	if len(outs) != 1 {
		t.Fatalf("outputs: %+v", outs)
	}
	o := outs[0]
	if o.Kind != wire.OutputDelivery || o.Ref != info.Path || o.Title != "Отчёт" || o.Name != "report.zip" || o.Size != 2048 || o.Mime != "application/zip" || o.SHA256 != "ab12" {
		t.Fatalf("%+v", o)
	}
}

// the feed vouches for a handed-over file by the sha256 of its latest hand-over, and for nothing it only wrote.
func TestDeliveredIsTheLatestHandOver(t *testing.T) {
	first := delivery.Info{Path: "/tmp/r.md", Name: "r.md", Mime: "text/markdown", Size: 1, SHA256: "aa"}
	second := first
	second.SHA256, second.Size = "bb", 2
	text := `{"type":"user","timestamp":"2026-10-12T10:00:00.000Z","message":{"role":"user","content":"отдай"}}` + "\n" +
		toolPair(t, 1, "Write", map[string]any{"file_path": "/tmp/written.md", "content": "x"}, "ok") +
		toolPair(t, 2, "mcp__preview__deliver_file", map[string]any{"path": first.Path}, delivery.Message(first)) +
		toolPair(t, 3, "mcp__preview__deliver_file", map[string]any{"path": first.Path}, delivery.Message(second))
	f := New("c1", wire.ProviderClaude, &ClaudeSource{Path: write(t, text)})
	f.Load()
	if sum, ok := f.Delivered("/tmp/r.md"); !ok || sum != "bb" {
		t.Fatalf("%q %v", sum, ok)
	}
	for _, p := range []string{"/tmp/written.md", "/tmp/other.md"} {
		if _, ok := f.Delivered(p); ok {
			t.Fatalf("%s must not be vouched for", p)
		}
	}
}

// what `open` showed is a card by the exact kind of its address. A document the platform's reader shows is a
// page, not a stand; a stand is one name under the stands' domain, a dev server a port of this machine; any other site
// makes no card. The deployment's name of the command is read as `harnessly open` is.
func TestOpenedAddressIsItsOwnKind(t *testing.T) {
	t.Setenv("RUNTIME_DOCS_HOST", "a.example.com")
	t.Setenv("RUNTIME_STAND_DOMAIN", ".preview.example.com")
	t.Setenv("RUNTIME_PLATFORM_HOST", "ai.example.com")
	t.Setenv("RUNTIME_DOCS_READER_PATH", "/agents/docs/")
	t.Setenv("RUNTIME_CLI_NAME", "acme")
	t.Setenv("RUNTIME_TRACKER_URL", "https://tracker.example.com")
	cases := map[string]string{
		"acme open HRN-1426":                                             "task",
		"harnessly open 'ABC-12'":                                        "task",
		"acme open https://tracker.example.com/issue/HRN-1426":           "task",
		"acme open https://tracker.example.com/agiles/1":                 "",
		"acme open https://gitlab.example.com/g/p/-/commit/8ebd61a76b62": "commit",
		"acme open https://github.com/o/r/commit/8ebd61a":                "commit",
		"acme open https://github.com/o/r/pull/7":                        "mr",
		"harnessly open https://a.example.com/a/plan":                    "artifact",
		"harnessly open https://a.example.com/b/flow?k=key1":             "artifact",
		"harnessly open https://ai.example.com/agents/docs/plan":         "artifact",
		"acme open https://ai.example.com/agents/docs/plan/":             "artifact",
		"acme open https://stand-1.preview.example.com/adminpanel":       "stand",
		"acme open http://localhost:4400/dev":                            "stand",
		"acme open https://gitlab.example.com/g/p/-/merge_requests/5":    "mr",
		"acme open https://ai.example.com/agents/chat/42":                "",
		"acme open https://example.org/page":                             "",
		"other open https://stand-1.preview.example.com/":                "",
	}
	for cmd, want := range cases {
		got := ""
		for _, o := range outputs.Of(outputs.FromEnv(), outputs.Call{Tool: "Bash", Command: cmd}, outputs.LinksIn(cmd)) {
			if got == "" {
				got = string(o.Kind)
			}
		}
		if got != want {
			t.Errorf("%s → %q, want %q", cmd, got, want)
		}
	}
	// Reading messages or logs that merely mention preview stands must not create stand cards in «Сделано за ход».
	for _, cmd := range []string{
		`harnessly connector read cx123 search chat=-5080026710 q="видос"`,
		`grep -rn preview .`,
	} {
		if outs := outputs.Of(outputs.FromEnv(), outputs.Call{Tool: "Bash", Command: cmd},
			[]string{"https://feat-checkout-flow-dfd89f.preview.example.com/events/1"}); len(outs) != 0 {
			t.Errorf("%s produced unexpected stand outputs: %+v", cmd, outs)
		}
	}
	if !outputs.ArtifactLink(outputs.FromEnv(), "https://AI.example.com/agents/docs/plan") ||
		outputs.ArtifactLink(outputs.FromEnv(), "https://ai.example.com/agents/docs/") ||
		outputs.ArtifactLink(outputs.FromEnv(), "https://ai.example.com/agents/docs/a/b") {
		t.Fatal("the reader's document is told by its exact path")
	}
}

func TestOnlySuccessfulArtifactWritesProduceTurnCards(t *testing.T) {
	t.Setenv("RUNTIME_DOCS_HOST", "docs.example.com")
	text := `{"type":"user","timestamp":"2026-10-12T10:00:00.000Z","message":{"role":"user","content":"prepare notes"}}` + "\n" +
		toolPair(t, 1, "Bash", map[string]any{"command": "harnessly open https://docs.example.com/a/digest"}, "opened") +
		toolPair(t, 2, "Bash", map[string]any{"command": "example-artifact list"}, "https://docs.example.com/a/digest") +
		toolPair(t, 3, "Bash", map[string]any{"command": "example-artifact publish --file notes.md --slug notes"}, "https://docs.example.com/a/notes")
	f := New("c1", wire.ProviderClaude, &ClaudeSource{Path: write(t, text)})
	f.Load()
	validate(t, f)
	out := f.b.turns[0].rec.Outputs
	if len(out) != 1 || out[0].Ref != "https://docs.example.com/a/notes" || out[0].Op != wire.OutputChanged {
		t.Fatalf("outputs: %+v", out)
	}
}

func TestCodexMixedDelivery(t *testing.T) {
	info := delivery.Info{Path: "/w/talk.mp3", Name: "talk.mp3", Mime: "audio/mpeg", Size: 42, SHA256: strings.Repeat("a", 64)}
	// JavaScript JSON.stringify leaves query separators as literal ampersands.
	record := fmt.Sprintf(`[{"type":"text","text":%q}]`, delivery.Message(info))
	const check = "let r = await tools.exec_command({cmd:'realpath talk.mp3'});"
	const send = "if (r.exit_code === 0) text((await tools.mcp__preview__deliver_file({path:r.output.trim()})).content)"
	for _, tc := range []struct {
		name, script, result string
		want                 bool
	}{
		{"check and send", check + send, record, true},
		{"check only", check, record, false},
		{"no receipt", check + send, "refused", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := `{"timestamp":"2026-10-31T13:56:40.000Z","type":"event_msg","payload":{"type":"user_message","message":"send","images":[],"local_images":[]}}` + "\n"
			call := fmt.Sprintf(`{"timestamp":"2026-10-31T13:56:50.000Z","type":"response_item","payload":{"type":"custom_tool_call","status":"completed","call_id":"c","name":"exec","input":%q}}`, tc.script)
			result := fmt.Sprintf(`{"timestamp":"2026-10-31T13:56:51.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c","output":[{"type":"input_text","text":%q}]}}`, "Script completed\nOutput:\n/w/talk.mp3\n"+tc.result)
			f := New("c1", wire.ProviderCodex, &CodexSource{Path: write(t, user+call+"\n"+result+"\n")})
			f.Load()
			validate(t, f)
			sum, ok := f.Delivered(info.Path)
			if ok != tc.want || (ok && sum != info.SHA256) {
				t.Fatalf("delivery = %q, %t, want present = %t", sum, ok, tc.want)
			}
		})
	}
}
