package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestV14BurstQuoteKeepsOriginalClockAndAuthor(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Meeting")
	earlier := BusDeltaContext{Type: "chat.message", EventID: "early", Thread: "tg:-2", Connection: "local", MachineID: "m1", Source: "telegram-account", At: "2026-12-03T20:59:55Z", Facts: map[string]string{"text": "Встреча завтра в 10:00"}}
	lead := BusDeltaContext{Type: "chat.message", EventID: "late", Thread: "tg:-2", Connection: "local", MachineID: "m1", Source: "telegram-account", Mine: true, At: "2026-12-03T21:00:02Z", Facts: map[string]string{"text": "Согласовано"}, Batch: []BusDeltaContext{earlier}}
	*now, _ = time.Parse(time.RFC3339, lead.At)
	raw, _ := json.Marshal(lead)
	r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceOwn, "burst", c.ID, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	quote := earlier.Facts["text"]
	f := dotreport.Item{Kind: "fact", Text: quote, Quote: quote, Case: c.ID, Scores: conf(.9)}
	m := dotreport.Item{Kind: "event", Text: quote, Quote: quote, Source: "person", When: "завтра 10:00", Case: c.ID, Scores: conf(.9)}
	rep := WorkerReport{RunID: r.ID, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Knowledge: []dotreport.Item{f}, Temporal: []dotreport.Item{m}})}}
	s.applyCaseReport(ctx, r, &rep, map[string]bool{})
	got := caseOf(t, s, c.ID)
	if len(got.Facts) != 1 || len(got.Marks) != 1 {
		t.Fatal(got.Log)
	}
	if got.Facts[0].SourceRef != "early" || got.Facts[0].SourceKind != "event" || got.Marks[0].SourceKind != "event" || got.Marks[0].SourceRef != "early" {
		t.Fatal("inherited the wrong author or reference")
	}
	if d := time.UnixMilli(got.Marks[0].At).In(markZone("")).Format("2006-01-02 15:04"); d != "2026-12-04 10:00" {
		t.Fatal(d)
	}
	for _, tt := range []struct {
		name, words string
		change      func(*BusDeltaContext)
	}{
		{"joined fragments", "Согласовано " + quote, func(*BusDeltaContext) {}},
		{"ambiguous", quote, func(e *BusDeltaContext) { e.Facts = map[string]string{"text": quote} }},
		{"another account", quote, func(e *BusDeltaContext) { e.Connection = "other" }},
		{"another room", quote, func(e *BusDeltaContext) { e.Thread = "tg:-3" }},
		{"another machine", quote, func(e *BusDeltaContext) { e.MachineID = "other" }},
		{"unusable time", quote, func(e *BusDeltaContext) { e.Batch[0].At = "unspecified" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var e BusDeltaContext
			if err := json.Unmarshal(raw, &e); err != nil {
				t.Fatal(err)
			}
			tt.change(&e)
			b, _ := json.Marshal(e)
			test := r
			test.PromptContext = string(b)
			item := dotreport.Item{Quote: tt.words, Text: tt.words}
			source := s.reportOrigins(ctx, test)(item)
			if _, why := checkCaseItem(source.run, item, source.words, nil, false); why == "" {
				t.Fatal("unconfirmed origin accepted")
			}
		})
	}
}

func TestV14MemorySourceAuditIsReadOnlyAndOwnerScoped(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	if err := s.d.DB.S().CreateUser(ctx, &store.User{ID: "u2", Email: "other@example.org"}); err != nil {
		t.Fatal(err)
	}
	s.d.Bus = eventbus.New(s.d.DB, nil, s.d.Now)
	s.d.Bus.SetContentKey([]byte("disposable-memory-source-check-only"))
	add := func(user string) string {
		e, _, err := s.d.Bus.Append(ctx, eventbus.Event{Owner: user, Source: "telegram-account", Type: "chat.message", Thread: "tg:7", Connection: "local", Ext: "7:4", At: *now, Via: []string{eventbus.ViaConnector}, Content: "private words in one event"})
		if err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	own, other := add("u1"), add("u2")
	c, c2 := newCase(t, s, "First"), newCase(t, s, "Second")
	for _, f := range []CaseFact{
		{Text: "one", Quote: "private words", SourceRef: own},
		{Text: "two", Quote: "missing quote", SourceRef: own},
		{Text: "third", Quote: "private words", SourceRef: other},
		{Text: "fourth", Quote: ""},
	} {
		if _, err := s.AddCaseFact(ctx, "u1", c.ID, f, ""); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "first-a", c.ID, `{"eventId":"first-a"}`)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "second-a", c2.ID, `{"eventId":"second-a"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='skipped',skip_reason='coalesced',report_outcome=? WHERE id=?`, "coalesced:"+second.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AddCaseFact(ctx, "u1", c2.ID, CaseFact{Text: "new fact"}, second.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, err := s.ReviewMemory(ctx, "u1", "audit", "")
		if err != nil || out.Sources == nil || out.Changed != 0 {
			t.Fatal(err, out)
		}
		a := out.Sources
		if a.ActiveFacts != 5 || a.Quoted != 3 || a.Linked != 2 || a.Readable != 2 || a.Literal != 1 || a.MixedMembers != 1 || a.MixedLeaders != 1 || a.WithWrites != 1 {
			t.Fatal(a)
		}
		b, _ := json.Marshal(out)
		if strings.Contains(string(b), "private") || strings.Contains(string(b), own) || strings.Contains(string(b), other) {
			t.Fatal("personal content escaped")
		}
	}
	foreign, err := s.ReviewMemory(ctx, "u2", "audit", "")
	if err != nil || foreign.Sources == nil || *foreign.Sources != (MemorySourceAudit{}) {
		t.Fatal(foreign, err)
	}
}
