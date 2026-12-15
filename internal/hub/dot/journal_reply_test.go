package dot

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

func TestV14UnnumberedCustomerReplyDiscoveredAsCandidate(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	b := eventbus.New(s.d.DB, nil, s.d.Now)
	b.SetContentKey([]byte("disposable-journal-key-123456789012345"))
	s.d.Bus = b
	add := func(ext, parent, actor, body string, at time.Time) {
		if _, _, err := b.Append(ctx, eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "local", Thread: "tg:8", Actor: actor, Type: "chat.message", Ext: ext, Via: []string{eventbus.ViaConnector}, At: at, Facts: map[string]string{"reply_to": parent}, Content: body}); err != nil {
			t.Fatal(err)
		}
	}
	add("8:3", "", "Support", "CS-781. Try signing in again.", now.Add(-time.Minute))
	add("8:4", "3", "Customer", "I can now sign in.", *now)
	add("8:5", "4", "Third party", "Second hop", *now)
	add("8:6", "", "Customer", "Unrelated", *now)
	add("8:7", "3", "Customer", "CS-99. Different ticket.", *now)
	r, err := s.FederatedSearch(ctx, "u1", SearchRequest{Scope: ScopeWide, Query: "CS-781", Need: []string{"status"}})
	if err != nil || len(r.Hits) != 2 || len(r.Missing) == 0 {
		t.Fatalf("search %+v %v", r, err)
	}
	var parent, answer SearchHit
	for _, h := range r.Hits {
		if !h.Candidate || h.Source != "journal" {
			t.Fatal("reply promoted to a fact")
		}
		if h.Actor == "Support" {
			parent = h
		} else {
			answer = h
		}
	}
	if answer.Actor != "Customer" || answer.Snippet != "I can now sign in." || answer.ReplyToRef == "" || answer.ReplyToRef != parent.Ref {
		t.Fatalf("unrelated link %+v", r.Hits)
	}
}

func TestV14ExplicitReplyScope(t *testing.T) {
	base := eventbus.Event{Type: "chat.message", Owner: "u1", Machine: "machine", Connection: "local", Source: "telegram-account", Thread: "tg:8", Ext: "8:3", Seq: 1, ID: "orig", At: time.Unix(5, 0)}
	answer := base
	answer.Seq, answer.ID, answer.Ext = 2, "answer", "8:4"
	answer.Facts = map[string]string{"msg": "4", "reply_to": "3"}
	for name, change := range map[string]func(*eventbus.Event){
		"different owner":   func(e *eventbus.Event) { e.Owner = "u2" },
		"different account": func(e *eventbus.Event) { e.Connection = "other" },
		"different machine": func(e *eventbus.Event) { e.Machine = "another" },
		"different source":  func(e *eventbus.Event) { e.Source = "telegram" },
		"different thread":  func(e *eventbus.Event) { e.Thread = "tg:9"; e.Ext = "9:4" },
		"other topic":       func(e *eventbus.Event) { e.Thread = "tg:8:42" },
		"another local id":  func(e *eventbus.Event) { e.Ext = "8:12" },
		"forward":           func(e *eventbus.Event) { e.Facts = map[string]string{"reply_to": "3", "forwarded": "true"} },
		"future parent":     func(e *eventbus.Event) { e.At = time.Unix(3, 0) },
		"no id":             func(e *eventbus.Event) { e.Facts = map[string]string{"reply": "true"} },
		"other event":       func(e *eventbus.Event) { e.Type = "chat.edited" },
	} {
		t.Run(name, func(t *testing.T) {
			c := answer
			change(&c)
			got := journalMatches([]eventbus.Event{c, base}, map[int64]string{1: "CS-1", 2: "OK"}, nil, []string{"CS-1"})
			if len(got) != 1 || got[0].event.ID != "orig" {
				t.Fatal("crossed a boundary")
			}
		})
	}
	dup := base
	dup.Seq, dup.ID = 3, "duplicate"
	for name, bodies := range map[string]map[int64]string{"unread parent": {2: "OK"}, "unread reply": {1: "CS-1"}, "two subjects": {1: "CS-1 CS-2", 2: "OK"}, "duplicate": {1: "CS-1", 2: "OK", 3: "CS-1"}} {
		for _, h := range journalMatches([]eventbus.Event{dup, answer, base}, bodies, nil, []string{"CS-1"}) {
			if h.parent != "" {
				t.Errorf("%s matched", name)
			}
		}
	}
}

func TestV14LinkedRepliesWithoutTicketNumbersAreContextOnly(t *testing.T) {
	for _, tc := range []struct {
		name, query, body string
		want              int
	}{
		{"words", "backup invoice", "Please send the backup invoice", 2},
		{"broad", "invoice", "Please send the backup invoice", 1},
		{"link", sampleCollection + "17", "Please check " + sampleCollection + "17", 2},
		{"digest", sampleCollection + "17", sampleCollection + "17 and " + sampleCollection + "18", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, now, _ := setupDot(t)
			ctx := context.Background()
			b := eventbus.New(s.d.DB, nil, s.d.Now)
			b.SetContentKey([]byte("disposable-journal-key-123456789012345"))
			s.d.Bus = b
			for i, item := range []struct{ parent, body string }{{"", tc.body}, {"", "other subject"}, {"1", "confirmed receipt"}, {"3", "second hop"}, {"1", sampleCollection + "9 different issue"}, {"1", "CS-13 other issue"}} {
				_, _, err := b.Append(ctx, eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "cx-test", Thread: "tg:8", Actor: "Test", Type: "chat.message", Ext: "8:" + strconv.Itoa(i+1), Via: []string{eventbus.ViaConnector}, At: now.Add(time.Duration(i-10) * time.Minute), Facts: map[string]string{"reply_to": item.parent}, Content: item.body})
				if err != nil {
					t.Fatal(err)
				}
			}
			r, err := s.FederatedSearch(ctx, "u1", SearchRequest{Scope: ScopeWide, Query: tc.query, RunID: "dr-private", Need: []string{"confirmation"}})
			if err != nil || len(r.Hits) != tc.want || len(r.Missing) != 1 {
				t.Fatalf("unexpected scope: %+v %v", r.Hits, err)
			}
			if len(r.Hits) > 1 {
				h := r.Hits[1]
				if h.ReplyToRef != r.Hits[0].Ref || !h.Candidate || h.Evidence != "" || h.Snippet != "confirmed receipt" {
					t.Fatalf("unverified reply promoted or lost: %+v", h)
				}
			}
		})
	}
}

func TestV14WorkerReadsTheQuestionBeforeDistantReply(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	b := eventbus.New(s.d.DB, nil, s.d.Now)
	b.SetContentKey([]byte("disposable-journal-key-123456789012345"))
	s.d.Bus = b
	add := func(i int, body, parent, conn string) eventbus.Event {
		e, _, err := b.Append(ctx, eventbus.Event{Owner: "u1", Machine: "machine", Connection: conn, Thread: "tg:8", Source: "telegram-account", Type: "chat.message", Ext: "8:" + strconv.Itoa(i), At: now.Add(time.Duration(i-80) * time.Minute), Via: []string{eventbus.ViaConnector}, Facts: map[string]string{"reply_to": parent}, Content: body})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	question := add(1, "original question", "", "cx-chat")
	add(1, "unrelated account", "", "cx-second")
	for i := 2; i <= 16; i++ {
		add(i, "other topic", "", "cx-chat")
	}
	answer := add(17, "clear answer", "1", "cx-chat")
	for i := 18; i <= 38; i++ {
		add(i, "another discussion", "", "cx-chat")
	}
	later := add(39, "later answer", "17", "cx-chat")
	add(40, "future content", "", "cx-chat")
	prompt := func(e eventbus.Event, runID string) string {
		raw, _ := json.Marshal(busDeltaOf(e))
		return s.eventLead(WorkerRun{ID: runID, UserID: "u1", TriggerKind: TriggerDelta, PromptContext: string(raw)}, *now)
	}
	got := prompt(answer, "live")
	if !strings.Contains(got, "ответ на №1") || strings.Contains(got, "unrelated account") || strings.Count(got, "original question") != 1 || strings.Index(got, "original question") > strings.Index(got, "other topic") || strings.Count(got, "other topic") != 9 || !strings.Contains(got, "ответ на №17 из серии") {
		t.Fatalf("wrong context %s", got)
	}
	if orig := prompt(question, "live"); !strings.Contains(orig, "clear answer") || !strings.Contains(orig, "ответ на №1 из серии") || strings.Contains(orig, "unrelated account") {
		t.Fatal("missed the specific reply", orig)
	}
	if replay := prompt(answer, replayWorkerPrefix+"test"); strings.Contains(replay, "later answer") || strings.Contains(replay, "future content") {
		t.Fatal("replay saw the future")
	}
	fwd := later
	fwd.Facts = map[string]string{"reply_to": "17", "forwarded": "true"}
	if len(directContextLabels([]eventbus.Event{answer, fwd}, map[string]bool{answer.ID: true})) > 0 {
		t.Fatal("a forward is not a direct reply")
	}
	if len(directContextLabels([]eventbus.Event{answer, later, later}, map[string]bool{answer.ID: true})) > 0 {
		t.Fatal("ambiguous response")
	}
}
