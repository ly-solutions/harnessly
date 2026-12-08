package tgaccount

import (
	"strings"
	"testing"
	"time"

	"github.com/gotd/td/tg"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

func TestEveryActionAndReadHasAHandler(t *testing.T) {
	sp := (accountConn{}).Spec()
	own := map[string]bool{"send": true, "note": true, "poll": true, "delete": true}
	for _, a := range sp.Actions {
		if _, ok := actions[a.Name]; !ok && !own[a.Name] {
			t.Errorf("action %s has no handler", a.Name)
		}
		if a.Direct && a.Name != "note" {
			t.Errorf("action %s must wait for the person's yes", a.Name)
		}
	}
	listed := map[string]bool{}
	for _, a := range sp.Actions {
		listed[a.Name] = true
	}
	for name := range actions {
		if !listed[name] {
			t.Errorf("handler %s is not in the spec", name)
		}
	}
	tools := map[string]bool{}
	for _, tl := range sp.Tools {
		tools[tl.Name] = true
	}
	for name := range extraReads {
		if !tools[name] {
			t.Errorf("read %s is not in the spec", name)
		}
	}
}

func TestParseAt(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	for in, want := range map[string]int{
		"":                          0,
		"+90m":                      int(now.Add(90 * time.Minute).Unix()),
		"+2h30m":                    int(now.Add(150 * time.Minute).Unix()),
		"+3d":                       int(now.Add(72 * time.Hour).Unix()),
		"2026-12-24T09:00:00+03:00": int(time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC).Unix()),
	} {
		got, err := parseAt(in, now)
		if err != nil || got != want {
			t.Errorf("%q: %d %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"+5s", "+0m", "+x", "tomorrow", "2026-12-24 09:00", "2026-12-01T09:00:00Z", "+400d", "+-2h"} {
		if _, err := parseAt(in, now); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestParseEditAndForward(t *testing.T) {
	e, err := parseEdit(map[string]string{"id": "7", "text": " new "})
	if err != nil || e.ID != 7 || e.Text != "new" {
		t.Fatalf("edit: %+v %v", e, err)
	}
	for _, a := range []map[string]string{{"text": "x"}, {"id": "x", "text": "x"}, {"id": "1"}, {"id": "1", "text": strings.Repeat("я", textMax+1)}} {
		if _, err := parseEdit(a); err == nil {
			t.Errorf("edit accepted %v", a)
		}
	}
	f, err := parseForward(map[string]string{"ids": "3,4", "id": "5", "to": "@x", "copy": "true"})
	if err != nil || len(f.IDs) != 3 || !f.Copy {
		t.Fatalf("forward: %+v %v", f, err)
	}
	for _, a := range []map[string]string{{"ids": "3"}, {"to": "@x"}, {"ids": "a", "to": "@x"}, {"ids": "3", "to": "@x", "copy": "?"}} {
		if _, err := parseForward(a); err == nil {
			t.Errorf("forward accepted %v", a)
		}
	}
}

func TestParseReaction(t *testing.T) {
	r, err := parseReaction(map[string]string{"emoji": "👍"})
	if err != nil || len(r) != 1 || r[0].(*tg.ReactionEmoji).Emoticon != "👍" {
		t.Fatalf("%v %v", r, err)
	}
	r, err = parseReaction(map[string]string{"emoji": "none"})
	if err != nil || r == nil || len(r) != 0 {
		t.Fatalf("remove: %#v %v", r, err)
	}
	for _, e := range []string{"", "👍 👎", "👍,👎", "thumbs-up-sign"} {
		if _, err := parseReaction(map[string]string{"emoji": e}); err == nil {
			t.Errorf("%q accepted", e)
		}
	}
}

func TestParsePin(t *testing.T) {
	p, err := parsePin(map[string]string{"id": "4"}, false)
	if err != nil || p.ID != 4 || !p.Silent || p.OnlyMe {
		t.Fatalf("%+v %v", p, err)
	}
	if p, err = parsePin(map[string]string{"all": "true"}, true); err != nil || !p.All {
		t.Fatalf("unpin all: %+v %v", p, err)
	}
	for _, c := range []struct {
		a     map[string]string
		unpin bool
	}{{map[string]string{}, false}, {map[string]string{"all": "true"}, false}, {map[string]string{"id": "x"}, true},
		{map[string]string{"id": "1", "silent": "maybe"}, false}} {
		if _, err := parsePin(c.a, c.unpin); err == nil {
			t.Errorf("accepted %v", c.a)
		}
	}
}

func TestParseVote(t *testing.T) {
	idx, err := parseVote(map[string]string{"options": "1, 3,3"})
	if err != nil || len(idx) != 2 || idx[0] != 0 || idx[1] != 2 {
		t.Fatalf("%v %v", idx, err)
	}
	idx, err = parseVote(map[string]string{"options": "none"})
	if err != nil || idx == nil || len(idx) != 0 {
		t.Fatalf("none: %#v %v", idx, err)
	}
	for _, o := range []string{"", "0", "13", "a", "-1"} {
		if _, err := parseVote(map[string]string{"options": o}); err == nil {
			t.Errorf("%q accepted", o)
		}
	}
}

func TestParseGroup(t *testing.T) {
	g, err := parseGroup(map[string]string{"title": " Team ", "members": "@a, @b,@a,+7999"})
	if err != nil || g.Title != "Team" || g.Kind != "group" || len(g.Members) != 3 {
		t.Fatalf("%+v %v", g, err)
	}
	if g, err = parseGroup(map[string]string{"title": "News", "kind": "Channel"}); err != nil || g.Kind != "channel" {
		t.Fatalf("channel: %+v %v", g, err)
	}
	for _, a := range []map[string]string{{"members": "@a"}, {"title": "x"}, {"title": "x", "members": "@a", "kind": "forum"},
		{"title": strings.Repeat("я", 129), "members": "@a"}, {"title": "x", "kind": "channel", "about": strings.Repeat("я", 256)}} {
		if _, err := parseGroup(a); err == nil {
			t.Errorf("accepted %v", a)
		}
	}
}

func TestParseTitleAbout(t *testing.T) {
	if s, err := parseTitle(map[string]string{"title": " A\nB "}); err != nil || s != "A B" {
		t.Fatalf("%q %v", s, err)
	}
	if _, err := parseTitle(map[string]string{}); err == nil {
		t.Error("empty title")
	}
	if s, err := parseAbout(map[string]string{"about": ""}); err != nil || s != "" {
		t.Fatalf("clear: %q %v", s, err)
	}
	if _, err := parseAbout(map[string]string{}); err == nil {
		t.Error("about missing")
	}
	if _, err := parseAbout(map[string]string{"about": strings.Repeat("я", 256)}); err == nil {
		t.Error("long about")
	}
}

func TestParseMute(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if n, err := parseMute(map[string]string{}, now); err != nil || n != muteForever {
		t.Fatalf("forever: %d %v", n, err)
	}
	if n, err := parseMute(map[string]string{"for": "8h"}, now); err != nil || n != int(now.Add(8*time.Hour).Unix()) {
		t.Fatalf("8h: %d %v", n, err)
	}
	if n, err := parseMute(map[string]string{"for": "7d"}, now); err != nil || n != int(now.Add(7*24*time.Hour).Unix()) {
		t.Fatalf("7d: %d %v", n, err)
	}
	for _, f := range []string{"x", "-1h", "0d"} {
		if _, err := parseMute(map[string]string{"for": f}, now); err == nil {
			t.Errorf("%q accepted", f)
		}
	}
}

func TestInviteHash(t *testing.T) {
	for in, want := range map[string]string{
		"https://t.me/+AbCd123":           "AbCd123",
		"t.me/joinchat/AbCd123":           "AbCd123",
		"http://telegram.me/+AbCd123?x=1": "AbCd123",
		"tg://join?invite=AbCd123":        "AbCd123",
		"@channel":                        "",
		"https://t.me/channel":            "",
		"https://t.me/+":                  "",
	} {
		if got := inviteHash(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestWhoList(t *testing.T) {
	got, err := whoList(" @a, +7999;@A\n12", 10)
	if err != nil || strings.Join(got, "|") != "@a|+7999|12" {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := whoList("@a,@b,@c", 2); err == nil {
		t.Error("too many")
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{"report.pdf": "report.pdf", "../../etc/passwd": "passwd", ".env": "env",
		"a\\b\\c.txt": "c.txt", "": "file", "..": "file"} {
		if got := safeName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestActionsNeedSignIn(t *testing.T) {
	in := instance(t, map[string]string{"apiId": "1"}, map[string]string{"apiHash": hash})
	for name := range actions {
		if err := (accountConn{}).CanAct(in, name); err == nil {
			t.Errorf("%s allowed before the sign-in", name)
		}
	}
	_ = connectors.Sayf
}
