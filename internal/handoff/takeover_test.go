package handoff

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/feed"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func snapshotOf(t *testing.T, parts ...Part) string {
	t.Helper()
	store := newTestArtifactStore(t, t.TempDir())
	art, err := store.SnapshotParts(artifactSource, parts, artifactTarget)
	if err != nil {
		t.Fatal(err)
	}
	path, size, err := store.Claim(artifactSource, art.ID, artifactTarget)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || int64(len(raw)) != size || size != art.Bytes {
		t.Fatalf("read %d of %d (%d): %v", len(raw), size, art.Bytes, err)
	}
	return string(raw)
}

func TestSnapshotReadsEveryPartOfAChatInItsOrder(t *testing.T) {
	dir := t.TempDir()
	first := `{"type":"user","message":{"role":"user","content":"claude one"}}` + "\n"
	later := `{"type":"user","message":{"role":"user","content":"claude again"}}` + "\n"
	claude := filepath.Join(dir, "claude.jsonl")
	codex := filepath.Join(dir, "codex.jsonl")
	if err := os.WriteFile(claude, []byte(first+later), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codex, []byte(`{"type":"event_msg","payload":{"type":"user_message","message":"codex two"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := snapshotOf(t, Part{Path: claude, To: int64(len(first)), Provider: wire.ProviderClaude},
		Part{Path: codex, To: -1, Provider: wire.ProviderCodex},
		Part{Path: claude, From: int64(len(first)), To: -1, Provider: wire.ProviderClaude})
	at := -1
	for _, want := range []string{`"name":"Claude"`, "claude one", `"name":"Codex"`, "codex two", "claude again"} {
		i := strings.Index(got, want)
		if i <= at {
			t.Fatalf("%q is missing or out of order:\n%s", want, got)
		}
		at = i
	}
	if strings.Count(got, "claude one") != 1 || strings.Count(got, "claude again") != 1 {
		t.Fatalf("a part was read twice:\n%s", got)
	}
}

func TestSnapshotLeavesPicturesAndBrokenLinesOut(t *testing.T) {
	dir := t.TempDir()
	png := strings.Repeat("iVBORw0KGgoAAAANSUhEUg9z", 400)
	path := filepath.Join(dir, "s.jsonl")
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"look at this"}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + png + `"}},{"type":"text","text":"a screenshot"}]}]}}`,
		`{"type":"assistant","message":{"role":"assis{"type":"user"}`, // an agent killed in the middle of a write
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"data:image/png;base64,` + png + `"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c2","output":"` + png + `"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := snapshotOf(t, Part{Path: path, To: -1})
	if strings.Contains(got, png[:200]) || len(got) > 2000 {
		t.Fatalf("a picture's bytes are in the history (%d bytes)", len(got))
	}
	for _, want := range []string{"look at this", "a screenshot", "[picture omitted]", "omitted]", "done"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q is lost:\n%s", want, got)
		}
	}
}

func TestTakeoverSaysWhatToReadAndWhatToDoNext(t *testing.T) {
	from := From{ID: "tab-a", Provider: wire.ProviderCodex, Model: "gpt-5.6-sol"}
	const goOn, wait = "go on with the work", "wait for the person's next message"
	for _, tc := range []struct {
		name     string
		t        Takeover
		has, not []string
	}{
		{"whole history", Takeover{From: from, Mode: wire.HandoffHistory, File: "/p/h.jsonl"},
			[]string{`mode="history"`, `kind="switch"`, "Codex (gpt-5.6-sol)", "Private context file: /p/h.jsonl", wait}, []string{goOn, "read_conversation", "You are back"}},
		{"a link after a limit", Takeover{From: From{ID: "tab-a", Provider: wire.ProviderClaude, Cut: true}, Mode: wire.HandoffLink, File: "/p/h.jsonl"},
			[]string{`mode="link"`, "read_conversation", `id "tab-a"`, "until an answer says it is the start of the chat", "/p/h.jsonl", goOn}, []string{wait}},
		{"back to its own session", Takeover{From: from, Mode: wire.HandoffLink, Since: "c:1#0", Returns: true},
			[]string{"You are back in this chat", `since "c:1#0"`, "says it is everything after it", "since your last turn"}, []string{"Private context file"}},
		{"a part is gone", Takeover{From: from, Mode: wire.HandoffHistory, File: "/p/h.jsonl", Partial: true},
			[]string{"no longer on this machine"}, nil},
	} {
		msg := tc.t.Text()
		for _, want := range tc.has {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: no %q in\n%s", tc.name, want, msg)
			}
		}
		for _, no := range tc.not {
			if strings.Contains(msg, no) {
				t.Errorf("%s: %q in\n%s", tc.name, no, msg)
			}
		}
	}
}

func TestLinkHasTheAgentReadTheWholeChatItself(t *testing.T) {
	msg := Link(From{ID: "tab-src", Title: "Work", Provider: wire.ProviderAntigravity, Model: "gemini-3-pro", Cut: true})
	for _, want := range []string{`mode="link"`, "Antigravity (gemini-3-pro)", "read_conversation", "says it is the start of the chat", "Previous conversation: tab-src (Work)", "go on with the work"} {
		if !strings.Contains(msg, want) {
			t.Errorf("no %q in\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "only if needed") {
		t.Error("the agent may still skip reading the chat it takes over")
	}
}

// The words that hand a chat over are for the agent that takes it, whoever reads the history later: they are told apart
// from what the person says about such a message and from a chat that was forked.
func TestATakeoverIsToldApartFromThePersonsWords(t *testing.T) {
	from := From{ID: "tab-a", Provider: wire.ProviderCodex, Model: "gpt-5.6-sol"}
	for _, mode := range []Takeover{
		{From: from, Mode: wire.HandoffHistory, File: "/p/h.jsonl"},
		{From: from, Mode: wire.HandoffLink, Since: "c:1#0", Returns: true},
	} {
		if msg := mode.Text(); !IsTakeover(msg) || !IsTakeover("\n "+msg) {
			t.Errorf("not known as a takeover:\n%s", msg)
		}
	}
	for _, words := range []string{
		"", "go on", "why does it say <" + tagHandoff + attr("kind", "switch") + ">?",
		Link(from), Bootstrap(from, wire.HandoffHistory, false, "/p/h.jsonl"), Bootstrap(from, wire.HandoffHistory, true, "/p/h.jsonl"),
	} {
		if IsTakeover(words) {
			t.Errorf("taken for a takeover:\n%s", words)
		}
	}
}

func TestExcerptNamesEveryAgentTheChatHadAndLeavesTheirInstructionsOut(t *testing.T) {
	first, second := turn("c:1#0", "Build it", "Built."), turn("x:2#0", "Now test it", "Tested.")
	first.Turn.Author.Provider = wire.ProviderClaude
	second.Turn.Author.Provider = wire.ProviderCodex
	take := Takeover{From: From{ID: "tab-a", Provider: wire.ProviderClaude}, Mode: wire.HandoffHistory, File: "/p/h.jsonl"}.Text()
	second.Entries = append([]wire.Entry{{ID: "x:1#0", T: wire.EntryUser, Text: take}}, second.Entries...)
	text, _ := Excerpt([]feed.WholeTurn{first, second}, wire.ProviderCodex, DefaultBudget)
	for _, want := range []string{"### Claude\nBuilt.", "### Codex\nTested.", "_Codex took it over here._", "### The person\nNow test it"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "/p/h.jsonl") {
		t.Errorf("the words for the agent that took over got in:\n%s", text)
	}
}
