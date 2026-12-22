package docshare

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
)

type fakeAgent struct {
	calls   []map[string]any
	status  int
	reply   string
	version int
	err     error
	// trashed: the hub has plan-x1 in the trash; next is the slug of a document made since.
	trashed bool
	next    string
}

func (f *fakeAgent) call(route string, body any) (int, []byte, error) {
	if f.err != nil {
		return 0, nil, f.err
	}
	raw, _ := json.Marshal(body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if slug, _ := m["slug"].(string); f.trashed && slug == "plan-x1" {
		return 200, []byte(`{"status":410,"body":{"error":"in the trash","code":"trashed"}}`), nil
	}
	if route == "/docs/acl" {
		return 200, []byte(`{"status":404,"body":{"error":"no such setting","code":"not_supported"}}`), nil
	}
	m["route"] = route
	f.calls = append(f.calls, m)
	if f.status != 0 && f.status != 200 {
		return f.status, []byte(f.reply), nil
	}
	f.version++
	slug := "plan-x1"
	if f.next != "" {
		slug = f.next
	}
	out, _ := json.Marshal(map[string]any{"status": 201, "body": map[string]any{"slug": slug, "version": f.version}})
	return 200, out, nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func setup(t *testing.T) (*Service, *fakeAgent, *clock, string) {
	t.Helper()
	dir := t.TempDir()
	real, _ := filepath.EvalSymlinks(dir)
	f := &fakeAgent{}
	c := &clock{t: time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)}
	s := New(Config{DataDir: real, Now: c.now, Call: f.call})
	return s, f, c, filepath.Join(real, "plan.md")
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPublishMakesAPrivateDocumentWithItsSource(t *testing.T) {
	s, f, _, path := setup(t)
	write(t, path, "intro\n\n# Backlog of features\n\ntext\n")
	st, fail := s.Publish(Request{Path: path, Conversation: "tab-7"})
	if fail != nil {
		t.Fatal(fail)
	}
	if !st.Shared || st.Slug != "plan-x1" || !st.Linked || st.Version != 1 {
		t.Errorf("state: %+v", st)
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls: %d", len(f.calls))
	}
	c := f.calls[0]
	src, _ := c["source"].(map[string]any)
	if c["route"] != "/docs/publish" || c["visibility"] != "private" || c["title"] != "Backlog of features" || c["format"] != "md" || src["path"] != path || src["conversation"] != "tab-7" {
		t.Errorf("call: %v", c)
	}
	if _, has := c["slug"]; has {
		t.Error("a first publish names no slug")
	}
	// The same file again is the same document, without a second version.
	if again, fail := s.Publish(Request{Path: path}); fail != nil || again.Slug != "plan-x1" || len(f.calls) != 1 {
		t.Errorf("again: %+v %v calls %d", again, fail, len(f.calls))
	}
}

func TestTitleFallsBackToTheFileName(t *testing.T) {
	if got := titleOf("/w/docs/features-backlog.md", "no heading", "md"); got != "Features backlog" {
		t.Errorf("title: %q", got)
	}
	if got := titleOf("/w/a.html", "<h1>x</h1>", "html"); got != "A" {
		t.Errorf("html title: %q", got)
	}
}

func TestOnlyMarkdownAndHTMLAreShared(t *testing.T) {
	s, f, _, path := setup(t)
	txt := filepath.Join(filepath.Dir(path), "notes.txt")
	write(t, txt, "x")
	if _, fail := s.Publish(Request{Path: txt}); fail == nil || fail.Status != 415 || len(f.calls) != 0 {
		t.Errorf("txt: %v", fail)
	}
	if _, fail := s.Publish(Request{Path: filepath.Join(filepath.Dir(path), "missing.md")}); fail == nil || fail.Status != 404 {
		t.Errorf("missing: %v", fail)
	}
	bin := filepath.Join(filepath.Dir(path), "bin.md")
	write(t, bin, "a\x00b")
	if _, fail := s.Publish(Request{Path: bin}); fail == nil || fail.Status != 415 {
		t.Errorf("binary: %v", fail)
	}
}

func TestSecretRefusalNamesTheLine(t *testing.T) {
	s, f, _, path := setup(t)
	write(t, path, "# Plan\n")
	f.status, f.reply = 422, `{"error":"secret","kind":"github","line":12}`
	_, fail := s.Publish(Request{Path: path})
	if fail == nil || fail.Status != 422 || fail.Line != 12 || fail.Kind != "github" {
		t.Fatalf("failure: %+v", fail)
	}
	if st := s.State(path); st.Shared {
		t.Errorf("a refused file must not become a source: %+v", st)
	}
}

func TestNoAgentIsA503(t *testing.T) {
	s, f, _, path := setup(t)
	write(t, path, "# Plan\n")
	f.err = agent.ErrNoAgent
	if _, fail := s.Publish(Request{Path: path}); fail == nil || fail.Status != 503 {
		t.Errorf("failure: %+v", fail)
	}
}

func TestASaveBecomesANewVersionNotMoreOftenThanTheDebounce(t *testing.T) {
	s, f, c, path := setup(t)
	write(t, path, "# Plan\n\nv1\n")
	if _, fail := s.Publish(Request{Path: path}); fail != nil {
		t.Fatal(fail)
	}
	// Edited at once: nothing goes out before the debounce, and the state says a version waits.
	write(t, path, "# Plan\n\nv2\n")
	c.t = c.t.Add(10 * time.Second)
	s.Tick()
	if len(f.calls) != 1 {
		t.Fatalf("published inside the debounce: %d calls", len(f.calls))
	}
	if st := s.State(path); !st.Pending || st.Version != 1 {
		t.Errorf("pending: %+v", st)
	}
	// Edited again, then the debounce passes: one version with the last text.
	write(t, path, "# Plan\n\nv3\n")
	c.t = c.t.Add(25 * time.Second)
	s.Tick()
	if len(f.calls) != 2 {
		t.Fatalf("calls: %d", len(f.calls))
	}
	second := f.calls[1]
	if second["slug"] != "plan-x1" || second["content"] != "# Plan\n\nv3\n" || second["note"] == nil {
		t.Errorf("second call: %v", second)
	}
	if st := s.State(path); st.Pending || st.Version != 2 {
		t.Errorf("after: %+v", st)
	}
	// Unchanged: no version, however long it has been.
	c.t = c.t.Add(10 * time.Minute)
	s.Tick()
	if len(f.calls) != 2 {
		t.Errorf("unchanged file published: %d", len(f.calls))
	}
}

func TestUnlinkFreezesTheDocumentAndSharingAgainContinuesIt(t *testing.T) {
	s, f, c, path := setup(t)
	write(t, path, "# Plan\n\nv1\n")
	if _, fail := s.Publish(Request{Path: path}); fail != nil {
		t.Fatal(fail)
	}
	if st, ok := s.Unlink(path); !ok || st.Linked {
		t.Fatalf("unlink: %+v %v", st, ok)
	}
	write(t, path, "# Plan\n\nv2\n")
	c.t = c.t.Add(time.Hour)
	s.Tick()
	if len(f.calls) != 1 {
		t.Errorf("an unlinked file was published: %d", len(f.calls))
	}
	if _, ok := s.Unlink(filepath.Join(filepath.Dir(path), "other.md")); ok {
		t.Error("unlink of an unknown file")
	}
	if st, fail := s.Publish(Request{Path: path}); fail != nil || st.Slug != "plan-x1" || !st.Linked {
		t.Fatalf("share again: %+v %v", st, fail)
	}
	if len(f.calls) != 2 || f.calls[1]["slug"] != "plan-x1" {
		t.Errorf("calls: %v", f.calls)
	}
}

func TestASecretInASavedFileIsNotRetriedUntilTheFileChanges(t *testing.T) {
	s, f, c, path := setup(t)
	write(t, path, "# Plan\n")
	if _, fail := s.Publish(Request{Path: path}); fail != nil {
		t.Fatal(fail)
	}
	write(t, path, "# Plan\n\nleak\n")
	f.status, f.reply = 422, `{"error":"secret","kind":"aws","line":3}`
	c.t = c.t.Add(time.Minute)
	s.Tick()
	s.Tick()
	if len(f.calls) != 2 {
		t.Fatalf("a refused content is tried once: %d calls", len(f.calls))
	}
	if st := s.State(path); st.RefusedLine != 3 || st.Version != 1 {
		t.Errorf("state: %+v", st)
	}
	f.status = 0
	write(t, path, "# Plan\n\nclean\n")
	s.Tick()
	if st := s.State(path); st.RefusedLine != 0 || st.Version != 2 {
		t.Errorf("after the fix: %+v", st)
	}
}

func TestGoingBackToThePublishedTextClearsTheRefusal(t *testing.T) {
	s, f, c, path := setup(t)
	write(t, path, "# Plan\n")
	if _, fail := s.Publish(Request{Path: path}); fail != nil {
		t.Fatal(fail)
	}
	write(t, path, "# Plan\n\nleak\n")
	f.status, f.reply = 422, `{"error":"secret","kind":"aws","line":3}`
	c.t = c.t.Add(time.Minute)
	s.Tick()
	if st := s.State(path); st.RefusedLine != 3 {
		t.Fatalf("refused: %+v", st)
	}
	write(t, path, "# Plan\n")
	s.Tick()
	if st := s.State(path); st.RefusedLine != 0 || st.Pending || st.Version != 1 || len(f.calls) != 2 {
		t.Errorf("after going back: %+v, calls %d", st, len(f.calls))
	}
}

// A document in the trash opens for nobody: the file's saves stop, the file is not shared, and sharing it makes a new
// document; a document taken out of the trash is continued.
func TestADocumentInTheTrash(t *testing.T) {
	share := func(t *testing.T) (*Service, *fakeAgent, *clock, string) {
		s, f, c, path := setup(t)
		write(t, path, "# Plan\n")
		if _, fail := s.Publish(Request{Path: path}); fail != nil {
			t.Fatal(fail)
		}
		f.trashed, f.next = true, "plan-x2"
		return s, f, c, path
	}
	save := func(t *testing.T, s *Service, c *clock, path string) {
		write(t, path, "# Plan\n\nv2\n")
		c.t = c.t.Add(time.Hour)
		s.Tick()
	}
	t.Run("a save", func(t *testing.T) {
		s, f, c, path := share(t)
		save(t, s, c, path)
		if st := s.State(path); st.Shared || st.Slug != "" || s.anyLinked() {
			t.Fatalf("still shared: %+v", st)
		}
		if st, fail := s.Publish(Request{Path: path}); fail != nil || st.Slug != "plan-x2" || !st.Linked {
			t.Fatalf("shared again: %+v %v", st, fail)
		}
		if last := f.calls[len(f.calls)-1]; last["slug"] != nil || last["visibility"] != "private" {
			t.Errorf("the new document: %v", last)
		}
	})
	t.Run("sharing a file not saved since", func(t *testing.T) {
		s, _, _, path := share(t)
		if st, fail := s.Publish(Request{Path: path}); fail != nil || st.Slug != "plan-x2" || !st.Linked {
			t.Fatalf("shared again: %+v %v", st, fail)
		}
	})
	t.Run("sharing an unlinked file", func(t *testing.T) {
		s, _, _, path := share(t)
		s.Unlink(path)
		if st, fail := s.Publish(Request{Path: path}); fail != nil || st.Slug != "plan-x2" {
			t.Fatalf("shared again: %+v %v", st, fail)
		}
	})
	t.Run("taken out", func(t *testing.T) {
		s, f, c, path := share(t)
		save(t, s, c, path)
		f.trashed, f.next = false, ""
		if st, fail := s.Publish(Request{Path: path}); fail != nil || st.Slug != "plan-x1" || !st.Linked {
			t.Fatalf("shared again: %+v %v", st, fail)
		}
		if last := f.calls[len(f.calls)-1]; last["slug"] != "plan-x1" {
			t.Errorf("not the same document: %v", last)
		}
	})
}

func TestSourcesSurviveARestart(t *testing.T) {
	s, f, c, path := setup(t)
	write(t, path, "# Plan\n")
	if _, fail := s.Publish(Request{Path: path}); fail != nil {
		t.Fatal(fail)
	}
	again := New(Config{DataDir: s.cfg.DataDir, Now: c.now, Call: f.call})
	if st := again.State(path); !st.Shared || !st.Linked || st.Slug != "plan-x1" {
		t.Errorf("after restart: %+v", st)
	}
	info, err := os.Stat(filepath.Join(s.cfg.DataDir, FileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("registry: %v %v", info, err)
	}
}

func TestAnUnchangedFileIsNotReadAgain(t *testing.T) {
	s, f, c, path := setup(t)
	write(t, path, "# Plan\n\nv1\n")
	if _, fail := s.Publish(Request{Path: path}); fail != nil {
		t.Fatal(fail)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(time.Minute)
	s.Tick()
	if _, ok := s.same[path]; !ok {
		t.Fatal("a settled file found published must be remembered by its size and time")
	}
	// The same size and time: the content is not looked at, whatever it is.
	write(t, path, "# Plan\n\nv2\n")
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	s.Tick()
	if len(f.calls) != 1 {
		t.Fatalf("a file with the remembered size and time was read: %d calls", len(f.calls))
	}
	// A save moves the time: the new text goes out.
	write(t, path, "# Plan\n\nv3\n")
	s.Tick()
	if len(f.calls) != 2 || f.calls[1]["content"] != "# Plan\n\nv3\n" {
		t.Fatalf("a saved file must be published: %d calls", len(f.calls))
	}
}

func TestAFailedVersionWaitsLongerEachTime(t *testing.T) {
	s, f, c, path := setup(t)
	write(t, path, "# Plan\n\nv1\n")
	if _, fail := s.Publish(Request{Path: path}); fail != nil {
		t.Fatal(fail)
	}
	write(t, path, "# Plan\n\nv2\n")
	f.status, f.reply = 502, `{}`
	c.t = c.t.Add(time.Minute)
	s.Tick()
	if len(f.calls) != 2 {
		t.Fatalf("first try: %d calls", len(f.calls))
	}
	// The next looks do not ask again until the wait is over.
	for i := 0; i < 5; i++ {
		c.t = c.t.Add(5 * time.Second)
		s.Tick()
	}
	if len(f.calls) != 2 {
		t.Fatalf("asked again inside the wait: %d calls", len(f.calls))
	}
	c.t = c.t.Add(defaultDebounce + defaultDebounce/4)
	s.Tick()
	if len(f.calls) != 3 {
		t.Fatalf("second try: %d calls", len(f.calls))
	}
	// The second failure doubles the wait.
	c.t = c.t.Add(defaultDebounce + defaultDebounce/4 + time.Second)
	s.Tick()
	if len(f.calls) != 3 {
		t.Fatalf("asked again inside the doubled wait: %d calls", len(f.calls))
	}
	f.status = 0
	c.t = c.t.Add(retryMost * 2)
	s.Tick()
	if len(f.calls) != 4 {
		t.Fatalf("after the wait: %d calls", len(f.calls))
	}
	if st := s.State(path); st.Pending || st.Version != 2 {
		t.Errorf("after: %+v", st)
	}
	if len(s.fails) != 0 || len(s.retryAt) != 0 {
		t.Errorf("a published version must clear the wait: %v %v", s.fails, s.retryAt)
	}
	if got := s.retryWait(20); got < retryMost || got > retryMost+retryMost/4 {
		t.Errorf("the longest wait: %v", got)
	}
}

func TestNothingLinkedIsNothingToWatch(t *testing.T) {
	s, _, _, path := setup(t)
	if s.anyLinked() {
		t.Fatal("an empty registry has no linked file")
	}
	write(t, path, "# Plan\n")
	if _, fail := s.Publish(Request{Path: path}); fail != nil {
		t.Fatal(fail)
	}
	select {
	case <-s.wake:
	default:
		t.Fatal("a first shared file must wake the watcher")
	}
	if !s.anyLinked() {
		t.Fatal("a shared file is linked")
	}
	s.Unlink(path)
	if s.anyLinked() {
		t.Fatal("an unlinked file is not watched")
	}
}
