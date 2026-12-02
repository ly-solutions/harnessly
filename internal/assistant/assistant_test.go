package assistant

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func say(t *testing.T, s *Service, role, text string) Line {
	t.Helper()
	l, _, err := s.Append([]NewLine{{Role: role, Text: text}})
	if err != nil {
		t.Fatal(err)
	}
	return l[0]
}

func TestKeptOnDiskAndRevGrows(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	if r := s.Get("").Rev; r != 0 {
		t.Fatalf("rev %d", r)
	}
	a := say(t, s, "user", "привет")
	b := say(t, s, "assistant", "здравствуйте")
	if a.ID == b.ID || a.ID == "" {
		t.Fatalf("ids %q %q", a.ID, b.ID)
	}
	if got := New(dir).Get(""); got.Rev != 2 || len(got.Lines) != 2 || got.Lines[1].Text != "здравствуйте" {
		t.Fatalf("reopened %+v", got)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != "talk.json" {
		t.Fatalf("leftovers %v", ents)
	}
}

func TestValidationAndClipping(t *testing.T) {
	s := New(t.TempDir())
	for _, l := range []NewLine{{Role: "robot", Text: "x"}, {Role: "user", Text: "  "}, {Role: "event", Text: "x", Kind: "nope"}} {
		if _, _, err := s.Append([]NewLine{l}); !IsBadInput(err) {
			t.Errorf("%+v: %v", l, err)
		}
	}
	if _, _, err := s.Append(nil); !IsBadInput(err) {
		t.Error("empty batch")
	}
	l := s.mustOne(t, NewLine{Role: "event", Kind: "sent", Chat: "c1", Text: strings.Repeat("я", MaxText+10), Detail: strings.Repeat("d", MaxDetail+5)})
	if len([]rune(l.Text)) != MaxText || len(l.Detail) != MaxDetail {
		t.Fatalf("not clipped: %d %d", len([]rune(l.Text)), len(l.Detail))
	}
}

func (s *Service) mustOne(t *testing.T, n NewLine) Line {
	t.Helper()
	l, _, err := s.Append([]NewLine{n})
	if err != nil {
		t.Fatal(err)
	}
	return l[0]
}

func TestCapAndBefore(t *testing.T) {
	s := New(t.TempDir())
	var batch []NewLine
	for i := 0; i < MaxLines+50; i++ {
		batch = append(batch, NewLine{Role: "user", Text: fmt.Sprint("m", i)})
		if len(batch) == MaxBatch {
			if _, _, err := s.Append(batch); err != nil {
				t.Fatal(err)
			}
			batch = nil
		}
	}
	all := s.talk.Lines
	if len(all) != MaxLines || all[0].Text != "m50" {
		t.Fatalf("cap: %d first %q", len(all), all[0].Text)
	}
	last := s.Get("")
	if len(last.Lines) != PageLines || last.Lines[PageLines-1].Text != fmt.Sprint("m", MaxLines+49) {
		t.Fatalf("last page %d", len(last.Lines))
	}
	older := s.Get(last.Lines[0].ID)
	if len(older.Lines) != PageLines || older.Lines[PageLines-1].ID != all[len(all)-PageLines-1].ID {
		t.Fatalf("before page wrong")
	}
	if got := s.Get(all[0].ID); len(got.Lines) != 0 {
		t.Fatalf("before the first: %d", len(got.Lines))
	}
	if got := s.Get("gone"); len(got.Lines) != 0 {
		t.Fatalf("unknown before: %d", len(got.Lines))
	}
}

func TestFocusTakesControlAndUnfollowClearsIt(t *testing.T) {
	s := New(t.TempDir())
	if _, err := s.Follow("c1", "Лендинг"); err != nil {
		t.Fatal(err)
	}
	rev, _ := s.Follow("c1", "Лендинг")
	if rev != 1 {
		t.Fatalf("idempotent follow changed rev: %d", rev)
	}
	if _, err := s.SetFocus("c2"); err != nil {
		t.Fatal(err)
	}
	g := s.Get("")
	if g.Focus == nil || *g.Focus != "c2" || len(g.Chats) != 2 || g.Chats[1].Conv != "c2" {
		t.Fatalf("%+v", g)
	}
	if _, err := s.Unfollow("c1"); err != nil || *s.Get("").Focus != "c2" {
		t.Fatal("unfollowing another chat moved the focus")
	}
	if _, err := s.Unfollow("c2"); err != nil {
		t.Fatal(err)
	}
	if g := s.Get(""); g.Focus != nil || len(g.Chats) != 0 {
		t.Fatalf("%+v", g)
	}
	if _, err := s.SetFocus(" "); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Follow("", "x"); !IsBadInput(err) {
		t.Fatal(err)
	}
}

func TestClearKeepsChats(t *testing.T) {
	s := New(t.TempDir())
	if _, err := s.Follow("c1", "A"); err != nil {
		t.Fatal(err)
	}
	say(t, s, "user", "x")
	if _, err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if g := s.Get(""); len(g.Lines) != 0 || len(g.Chats) != 1 {
		t.Fatalf("%+v", g)
	}
}

func TestSubscribe(t *testing.T) {
	s := New(t.TempDir())
	ch, stop := s.Subscribe()
	say(t, s, "user", "a")
	say(t, s, "user", "b") // the slow reader gets the newest only
	select {
	case rev := <-ch:
		if rev != 2 {
			t.Fatalf("rev %d", rev)
		}
	case <-time.After(time.Second):
		t.Fatal("no change")
	}
	stop()
	say(t, s, "user", "c")
	select {
	case rev := <-ch:
		t.Fatalf("after stop: %d", rev)
	default:
	}
}

func TestBrokenFileStartsEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "talk.json"), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(dir)
	say(t, s, "user", "ok")
	if g := New(dir).Get(""); len(g.Lines) != 1 {
		t.Fatal("not recovered")
	}
}
