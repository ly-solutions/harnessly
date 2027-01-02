package delegation

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/wire"
)

var (
	olderCursor = regexp.MustCompile(`(?m)^older: (\S+) `)
	nextCursor  = regexp.MustCompile(`(?m)^next: (\S+) `)
	saidLine    = regexp.MustCompile(`(?m)^\[(?:person|agent)\] (m\d+)\b`)
)

// readWhole reads a chat as an agent that took it over by a link is told to: from its end back, while a cursor is given.
func readWhole(t *testing.T, r *rig, caller, id string, args map[string]any) (said []string, last string, calls int) {
	t.Helper()
	args["id"] = id
	for calls = 1; calls < 100; calls++ {
		text, isErr := r.call(caller, "read_conversation", args)
		if isErr {
			t.Fatalf("call %d: %s", calls, text)
		}
		if len(text) > PageMax+1000 {
			t.Fatalf("call %d gave %d bytes, more than an agent's CLI takes whole", calls, len(text))
		}
		var part []string
		for _, m := range saidLine.FindAllStringSubmatch(text, -1) {
			part = append(part, m[1])
		}
		said = append(part, said...)
		m := olderCursor.FindStringSubmatch(text)
		if m == nil {
			return said, text, calls
		}
		args["before"] = m[1]
	}
	t.Fatal("the reading never came to the start of the chat")
	return nil, "", 0
}

func (r *rig) longChat(id string, n int, pad func(i int) string) (all []string) {
	r.convs.add(wire.Conversation{ID: id, Title: "Long", Provider: wire.ProviderCodex})
	for i := range n {
		word := fmt.Sprintf("m%d", i)
		all = append(all, word)
		if i%2 == 0 {
			r.convs.entry(id, wire.Entry{T: wire.EntryUser, Text: word + " " + pad(i)})
		} else {
			r.convs.entry(id, wire.Entry{T: wire.EntrySay, MD: word + " " + pad(i)})
		}
	}
	return all
}

// A chat taken over by a link is read by its new agent itself, whole: every message once, in order, whatever their size,
// in answers its CLI does not cut.
func TestAChatIsReadWholePageByPage(t *testing.T) {
	r := newTestRig(t)
	for _, tc := range []struct {
		name  string
		n     int
		limit any
		pad   func(i int) string
	}{
		{"empty", 0, nil, func(int) string { return "" }},
		{"one page", 7, nil, func(int) string { return "" }},
		{"exactly a page", ReadDefault, nil, func(int) string { return "" }},
		{"many short", 433, 200.0, func(int) string { return "" }},
		{"by one", 5, 1.0, func(int) string { return "" }},
		{"long ones", 61, 200.0, func(i int) string { return strings.Repeat("слово ", 300*(i%7)) }},
		{"every one longer than a page takes with another", 9, 200.0, func(int) string { return strings.Repeat("щ", textMax-10) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "tab-" + strings.ReplaceAll(tc.name, " ", "-")
			all := r.longChat(id, tc.n, tc.pad)
			args := map[string]any{}
			if tc.limit != nil {
				args["limit"] = tc.limit
			}
			said, last, calls := readWhole(t, r, id, id, args)
			if !slices.Equal(said, all) {
				t.Fatalf("read in %d calls: %v", calls, said)
			}
			if !strings.Contains(last, "this is the start of the chat") {
				t.Fatalf("the last answer does not say it is the start:\n%s", last)
			}
		})
	}
}

// An agent that comes back to a chat reads what it was not there for, however long, and nothing it has already.
func TestAnAgentThatComesBackReadsOnlyWhatIsNew(t *testing.T) {
	r := newTestRig(t)
	all := r.longChat("tab-long", 300, func(int) string { return "" })
	seen := r.convs.feeds["tab-long"][99].ID
	said, last, calls := readWhole(t, r, "tab-long", "tab-long", map[string]any{"since": seen, "limit": 60.0})
	if !slices.Equal(said, all[100:]) || calls != 4 || !strings.Contains(last, "this is everything after "+seen) {
		t.Fatalf("read in %d calls: %v\n%s", calls, said, last)
	}

	// Nothing new: the cursor stays where it was.
	newest := r.convs.feeds["tab-long"][299].ID
	text, isErr := r.call("tab-long", "read_conversation", map[string]any{"id": "tab-long", "since": newest})
	if m := nextCursor.FindStringSubmatch(text); isErr || m == nil || m[1] != newest || saidLine.MatchString(text) || olderCursor.MatchString(text) {
		t.Fatalf("nothing new: %s", text)
	}

	// An entry that is no longer in the chat (its turn was taken back) ends in the whole chat, and says so.
	said, last, _ = readWhole(t, r, "tab-long", "tab-long", map[string]any{"since": "gone", "limit": 200.0})
	if !slices.Equal(said, all) || !strings.Contains(last, "it has no entry gone") {
		t.Fatalf("since an entry that is gone: %d read\n%s", len(said), last)
	}
	if text, isErr := r.call("tab-root", "read_conversation", map[string]any{"id": "tab-long", "before": "gone"}); !isErr || !strings.Contains(text, "bad-request") || !strings.Contains(text, "no entry gone") {
		t.Fatalf("before an entry that is not there: %s", text)
	}
}

// The word that hands a chat to its next agent is for that agent: who reads the chat later must not take it for theirs.
func TestAReadDoesNotRepeatTheWordsOfATakeover(t *testing.T) {
	r := newTestRig(t)
	told := handoff.Takeover{From: handoff.From{ID: "tab-a", Provider: wire.ProviderCodex, Cut: true}, Mode: wire.HandoffLink}.Text()
	r.convs.add(wire.Conversation{ID: "tab-a", Title: "Taken over", Provider: wire.ProviderClaude})
	r.convs.entry("tab-a", wire.Entry{T: wire.EntryUser, Text: "fix it"})
	r.convs.entry("tab-a", wire.Entry{T: wire.EntryUser, Text: told})
	text, isErr := r.call("tab-a", "read_conversation", map[string]any{"id": "tab-a"})
	if isErr || !strings.Contains(text, "[person] fix it") || !strings.Contains(text, "[the chat went to another agent here]") || strings.Contains(text, "go on with the work") {
		t.Fatalf("read: %s", text)
	}
}

// What waits in the line belongs to the end of the chat, not to the parts before it.
func TestTheQueueIsReadWithTheNewestPartOnly(t *testing.T) {
	r := newTestRig(t)
	r.longChat("tab-q", 50, func(int) string { return "" })
	q := &queuedConvs{fakeConvs: r.convs}
	r.svc.Convs = q
	newest, err := r.svc.ReadPage(context.Background(), "", "tab-q", "", "", 10)
	if err != nil || !strings.Contains(newest, "[queued] [person] and then this") {
		t.Fatalf("newest: %v %s", err, newest)
	}
	older, err := r.svc.ReadPage(context.Background(), "", "tab-q", "", olderCursor.FindStringSubmatch(newest)[1], 10)
	if err != nil || strings.Contains(older, "[queued]") {
		t.Fatalf("older: %v %s", err, older)
	}
}

type queuedConvs struct{ *fakeConvs }

func (q *queuedConvs) Conversation(ctx context.Context, id string) (wire.ConvSnapshot, error) {
	snap, err := q.fakeConvs.Conversation(ctx, id)
	snap.Messages = []wire.Message{{ClientID: "c1", Text: "and then this"}, {ClientID: "c2", Text: "taken already"}}
	snap.Queue.Items = []string{"c1"}
	return snap, err
}
