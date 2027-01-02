package agenteval

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/delegation"
	"github.com/ly-solutions/harnessly/internal/feed"
	"github.com/ly-solutions/harnessly/internal/wire"
)

const pastScenario = `id: past
prompt: "%PROMPT%"
setup:
  past_chat:
    title: Move
    turns:
      - {person: "the code is KX-4817", work_kb: 60, agent: "looked"}
      - {person: "write it down"}
expect:
  - {text: done}
`

// What a scenario's past chat is worth: Claude Code's transcript as the runtime reads it, longer than one page of
// read_conversation, cut in its last turn.
func TestAPastChatIsAChatOfSeveralPages(t *testing.T) {
	sc, err := ParseScenario("past.yaml", []byte(strings.ReplaceAll(pastScenario, "%PROMPT%", "{{chat link}} / {{chat}}")))
	if err != nil {
		t.Fatal(err)
	}
	past := sc.Setup.PastChat
	raw := past.transcript("3f1d2a9e-7c41-4b8e-9a51-0d6c2b7e8f10", "/work", time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	if len(raw) < 60<<10 || len(raw) <= delegation.PageMax {
		t.Fatalf("the chat is %d bytes, a page is %d", len(raw), delegation.PageMax)
	}
	file := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var said []string
	f := feed.Everything("tab-a1", wire.ProviderClaude, &feed.ClaudeSource{Path: file}, int64(len(raw)))
	f.Load()
	es, more, ok := f.EntriesBefore("", 1000)
	if !ok || more {
		t.Fatalf("the feed holds %d entries, more %v, known %v", len(es), more, ok)
	}
	for _, e := range es {
		if e.T == wire.EntryUser {
			said = append(said, e.Text)
		}
	}
	if len(said) != 2 || said[0] != "the code is KX-4817" || said[1] != "write it down" {
		t.Fatalf("the person said %q", said)
	}
	words := past.words(sc.Prompt, "tab-a1")
	if strings.Contains(words, "{{") || !strings.HasSuffix(words, " / tab-a1") ||
		!strings.Contains(words, `read_conversation tool: id "tab-a1"`) || !strings.Contains(words, "cut short") {
		t.Fatalf("the prompt is %q", words)
	}
}

func TestAPromptNamesAChatOnlyWhereThereIsOne(t *testing.T) {
	raw := strings.ReplaceAll(pastScenario, "%PROMPT%", "read {{chat}}")
	if _, err := ParseScenario("past.yaml", []byte(raw)); err != nil {
		t.Fatal(err)
	}
	start, end := strings.Index(raw, "setup:"), strings.Index(raw, "expect:")
	if _, err := ParseScenario("past.yaml", []byte(raw[:start]+raw[end:])); err == nil {
		t.Fatal("a prompt that names a chat was taken without the chat")
	}
	if _, err := ParseScenario("past.yaml", []byte(strings.Replace(raw, "work_kb: 60", "work_kb: 900", 1))); err == nil {
		t.Fatal("a past chat larger than a model's window was taken")
	}
}

// The runtime takes a command only from a device that says its name, with a body its own decoder reads.
func TestAPastChatIsOpenedByACommandTheRuntimeTakes(t *testing.T) {
	var got wire.Command
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		cmd, err := wire.DecodeCommand(wire.Op(filepath.Base(r.URL.Path)), body)
		if err != nil || r.Header.Get(wire.DeviceHeader) == "" {
			_, _ = w.Write([]byte(`{"r":"refused","code":"bad-request"}`))
			return
		}
		got = cmd
		_, _ = w.Write([]byte(`{"r":"created","id":"tab-a1"}`))
	}))
	defer srv.Close()
	home := t.TempDir()
	s := &Stand{name: "w0", Home: home, Data: t.TempDir(), Work: filepath.Join(home, "work"), Port: srv.Listener.Addr().(*net.TCPAddr).Port}
	if err := os.WriteFile(filepath.Join(s.Data, "config.json"), []byte(`{"authSecret":"`+strings.Repeat("s3cret-", 6)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := s.openPastChat(&PastChat{Title: "Move", Turns: []PastTurn{{Person: "hi", Agent: "hello"}}})
	if err != nil || id != "tab-a1" {
		t.Fatalf("the chat is %q: %v", id, err)
	}
	cmd, ok := got.(wire.ConversationResumeCmd)
	if !ok || cmd.Cwd != s.Work || cmd.SessionID+".jsonl" != filepath.Base(s.past) {
		t.Fatalf("the runtime got %#v, the transcript is %s", got, s.past)
	}
	if _, err := os.Stat(s.past); err != nil {
		t.Fatal(err)
	}
}
