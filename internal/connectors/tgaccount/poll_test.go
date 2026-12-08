package tgaccount

import (
	"strconv"
	"strings"
	"testing"

	"github.com/gotd/td/tg"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

func TestParsePoll(t *testing.T) {
	p, err := parsePoll(map[string]string{"question": " Who plays? ", "options": "Mon | Tue | Wed ||"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Question != "Who plays?" || strings.Join(p.Options, ",") != "Mon,Tue,Wed" || !p.Multiple || p.Anonymous {
		t.Fatalf("defaults: %+v", p)
	}
	p, err = parsePoll(map[string]string{"question": "q", "options": "a\nb|still b", "multiple": "false", "anonymous": "true"})
	if err != nil || strings.Join(p.Options, ",") != "a,b|still b" || p.Multiple || !p.Anonymous {
		t.Fatalf("new lines win over |: %+v %v", p, err)
	}
	opts := make([]string, 13)
	for i := range opts {
		opts[i] = string(rune('a' + i))
	}
	bad := []map[string]string{
		{"options": "a|b"},
		{"question": "q"},
		{"question": "q", "options": "only"},
		{"question": "q", "options": "a|A"},
		{"question": "q", "options": strings.Join(opts, "|")},
		{"question": "q", "options": strings.Repeat("я", 101) + "|b"},
		{"question": strings.Repeat("я", 256), "options": "a|b"},
		{"question": "q", "options": "a|b", "multiple": "maybe"},
		{"question": "q", "options": "a|b", "anonymous": "2"},
	}
	for _, args := range bad {
		if _, err := parsePoll(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if _, err := parsePoll(map[string]string{"question": "q", "options": strings.Join(opts[:12], "|")}); err != nil {
		t.Fatalf("12 options: %v", err)
	}
}

func TestPollMedia(t *testing.T) {
	p := pollSpec{Question: "q", Options: []string{"a", "b"}, Multiple: true}
	m := p.media()
	if !m.Poll.MultipleChoice || !m.Poll.PublicVoters || len(m.Poll.Answers) != 2 {
		t.Fatalf("poll: %+v", m.Poll)
	}
	a0, a1 := m.Poll.Answers[0].(*tg.PollAnswer), m.Poll.Answers[1].(*tg.PollAnswer)
	if a0.Text.Text != "a" || string(a0.Option) == string(a1.Option) {
		t.Fatalf("answers: %+v %+v", a0, a1)
	}
	p.Anonymous = true
	if p.media().Poll.PublicVoters {
		t.Fatal("anonymous poll with public voters")
	}
}

func TestPollInLines(t *testing.T) {
	in := instance(t, nil, nil)
	b := bookOf(in)
	b.learn([]tg.UserClass{&tg.User{ID: 7, AccessHash: 1, FirstName: "Ann"}}, nil)
	m := &tg.Message{ID: 5, Date: 1700000000, PeerID: &tg.PeerUser{UserID: 7}}
	m.SetMedia(&tg.MessageMediaPoll{
		Poll: tg.Poll{Question: tg.TextWithEntities{Text: "Basketball?"}, MultipleChoice: true, PublicVoters: true,
			Answers: []tg.PollAnswerClass{
				&tg.PollAnswer{Text: tg.TextWithEntities{Text: "Yes"}, Option: []byte("0")},
				&tg.PollAnswer{Text: tg.TextWithEntities{Text: "No"}, Option: []byte("1")}}},
		Results: tg.PollResults{TotalVoters: 3, Results: []tg.PollAnswerVoters{{Option: []byte("0"), Voters: 2}, {Option: []byte("1"), Voters: 1}}},
	})
	got := lines(b, 1, []tg.NotEmptyMessage{m}, false)
	want := "[7:5] 2023-11-14T22:13:20Z Ann [poll]: Basketball? (multiple choice)\n      1. Yes — 2 votes\n      2. No — 1 vote\n      total voters: 3\n"
	if got != want {
		t.Fatalf("lines:\n%s\nwant\n%s", got, want)
	}
	// Nobody voted yet, or the results are hidden: the options only.
	m.Media = &tg.MessageMediaPoll{Poll: tg.Poll{Question: tg.TextWithEntities{Text: "Q"},
		Answers: []tg.PollAnswerClass{&tg.PollAnswer{Text: tg.TextWithEntities{Text: "A"}, Option: []byte("0")}}}}
	got = lines(b, 1, []tg.NotEmptyMessage{m}, false)
	want = "[7:5] 2023-11-14T22:13:20Z Ann [poll]: Q (anonymous)\n      1. A\n"
	if got != want {
		t.Fatalf("lines:\n%s\nwant\n%s", got, want)
	}
}

func TestParseDelete(t *testing.T) {
	ids, revoke, err := parseDelete(map[string]string{"id": "5"})
	if err != nil || len(ids) != 1 || ids[0] != 5 || !revoke {
		t.Fatalf("one: %v %v %v", ids, revoke, err)
	}
	ids, revoke, err = parseDelete(map[string]string{"ids": "3, 4,4 9", "id": "3", "revoke": "false"})
	if err != nil || len(ids) != 3 || ids[2] != 9 || revoke {
		t.Fatalf("many: %v %v %v", ids, revoke, err)
	}
	many := make([]string, 101)
	for i := range many {
		many[i] = strconv.Itoa(i + 1)
	}
	for _, args := range []map[string]string{{}, {"id": "x"}, {"ids": "1,-2"}, {"id": "0"}, {"id": "1", "revoke": "no way"},
		{"ids": strings.Join(many, ",")}} {
		if _, _, err := parseDelete(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestOwnIn(t *testing.T) {
	mine := &tg.Message{ID: 1, Out: true, PeerID: &tg.PeerUser{UserID: 7}}
	theirs := &tg.Message{ID: 2, PeerID: &tg.PeerUser{UserID: 7}}
	other := &tg.Message{ID: 3, Out: true, PeerID: &tg.PeerUser{UserID: 8}}
	svc := &tg.MessageService{ID: 5, Out: true, PeerID: &tg.PeerUser{UserID: 7}}
	ms := []tg.NotEmptyMessage{mine, theirs, other, svc}
	if err := ownIn(ms, []int{1}, 7); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]int{{2}, {3}, {4}, {5}, {1, 2}} {
		if err := ownIn(ms, ids, 7); err == nil {
			t.Fatalf("deleted %v", ids)
		}
	}
}

func TestPollAndDeleteWaitForTheCard(t *testing.T) {
	c, _ := connectors.Lookup(ID)
	seen := map[string]connectors.Action{}
	for _, a := range c.Spec().Actions {
		seen[a.Name] = a
	}
	for _, name := range []string{"poll", "delete"} {
		a, ok := seen[name]
		if !ok || a.Direct || len(a.Recipients) != 1 || a.Recipients[0] != "chat" {
			t.Fatalf("%s: %+v", name, a)
		}
	}
}
