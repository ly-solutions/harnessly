package convo

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents/codex"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestRenameCodexCommandUpsertDiskAndRestart(t *testing.T) {
	r := codexRig(t, nil)
	invalid := wire.ConversationRenameCmd{OpID: "blank", ID: r.id, Title: " \n\t "}
	before := len(r.events(wire.EvConversationUpsert))
	if res := r.do(invalid); res.Code != wire.RefuseBadRequest {
		t.Fatalf("blank rename: %+v", res)
	}
	body := fmt.Sprintf(`{"opId":"manual","id":%q,"title":"  Ручное имя 🧭  "}`, r.id)
	cmd, err := wire.DecodeCommand(wire.OpConversationRename, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	res := r.do(cmd)
	if res.R != wire.ResultAccepted || res.Ch != wire.ChannelConvs || res.Rev == nil {
		t.Fatalf("rename: %+v", res)
	}
	// The same operation retried by a different device returns the original marker.
	if again := r.rt.Do(context.Background(), "dev-2", cmd); again.Seq != res.Seq || again.R != res.R {
		t.Fatalf("replay: %+v", again)
	}
	const want = "Ручное имя 🧭"
	events := r.events(wire.EvConversationUpsert)[before:]
	if len(events) != 1 || events[0].seq != res.Seq {
		t.Fatalf("upserts=%d, marker=%d", len(events), res.Seq)
	}
	ev := events[0].e.(wire.ConversationUpsertEv).Conv
	if ev.TitleSource != wire.TitleFromUser || ev.Title != want || ev.Rev != *res.Rev {
		t.Fatalf("upsert %q %q rev %d", ev.Title, ev.TitleSource, ev.Rev)
	}
	file, err := r.rt.d.Store.loadConv(r.id)
	if err != nil || file.Conv.Title != want || file.Conv.TitleSource != wire.TitleFromUser {
		t.Fatalf("before next clock tick: %q, %v", file.Conv.Title, err)
	}
	// Older imports may happen to see exactly the name the person picked.
	r.rt.RetitleImported(ImportTab{ID: r.id, Name: want, Title: "Old summary"})
	r.rt.Stop()
	r.rt = r.runtime()
	if err := r.rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.rt.RetitleImported(ImportTab{ID: r.id, Name: want, Title: "Stale"})
	if rec := r.record(); rec.Title != want || rec.TitleSource != wire.TitleFromUser {
		t.Fatalf("after restart: %q %q", rec.Title, rec.TitleSource)
	}
}

func TestCodexTitleFromSessionIndexAndLegacySummary(t *testing.T) {
	const prompt = "Проверь 🧭 историю счёта и покажи начисления за каждый месяц до конца следующего года без персональных данных"
	tr := codex.ProcessHook(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": prompt})
	tab := jsvalue.NewObject("id", convID, "panelType", "codex-cli", "lastUserMessage", prompt,
		"agentState", jsvalue.NewObject("providerId", "codex", "summary", *tr.Meta.AgentSummary))
	if it, ok := TabFromLayout(tab, "/w", "meta"); !ok || it.Title != "" {
		t.Fatalf("legacy preview became a title: %q", it.Title)
	}
	if !codexPromptTitle(jscompat.Slice(prompt, 60), prompt) || codexPromptTitle("Проверь", prompt) {
		t.Fatal("only recognised previews should be discarded")
	}

	for _, mode := range []string{"new", "old-person-flag", "late-preview"} {
		t.Run(mode, func(t *testing.T) {
			r := codexRig(t, nil)
			c := r.rt.actor(r.id).c
			c.rec.AgentSessionID = "session-a"
			c.rec.Title, c.rec.TitleSource = "", wire.TitleFromFirstMessage
			index := filepath.Join(r.dir, "session_index.jsonl")
			name := cutRunes(prompt, 60)
			if err := writeFile(index, fmt.Sprintf(`{"id":"session-a","thread_name":%q}`, name)+"\n"); err != nil {
				t.Fatal(err)
			}
			names := &codex.Names{}
			read := func(rec wire.Conversation) (string, time.Time) { return names.Lookup(r.dir, rec.AgentSessionID) }
			calls := 0
			r.rt.d.Titler = func(ask TitleAsk) (string, error) {
				calls++
				if ask.Provider != wire.ProviderCodex || ask.First != prompt || ask.Answer != "Готово" {
					t.Errorf("bad first exchange: %+v", ask)
				}
				return "История начислений", nil
			}
			r.codexTurn(prompt)
			if c.rec.Title == "" || c.rec.TitleSource != wire.TitleFromFirstMessage {
				t.Fatalf("empty chat's first message: %q %q", c.rec.Title, c.rec.TitleSource)
			}
			if mode == "old-person-flag" {
				c.rec.Title, c.rec.TitleSource = name, wire.TitleFromAgent
				c.titles = titleMemo{Native: name, Person: true}
			}
			if mode != "late-preview" {
				r.rt.d.SessionName = read
				c.watchName(r.clock.Now())
				r.rt.drain()
			}
			r.codexEvent(`{"type":"agent_message","message":"Готово","phase":"final_answer"}`)
			r.codexEvent(`{"type":"task_complete","turn_id":"t1"}`)
			r.tick(time.Second)
			if calls != 1 || c.rec.Title != "История начислений" || c.rec.TitleSource != wire.TitleFromAgent || c.titles.Person {
				t.Fatalf("first answer: calls=%d title=%q source=%q memo=%+v", calls, c.rec.Title, c.rec.TitleSource, c.titles)
			}
			if mode == "late-preview" {
				if !c.fd.Release() {
					t.Fatal("expected a completed feed")
				}
				if c.nativeTitle(name, true) || c.titles.Person || !c.fd.Released() {
					t.Fatal("a late preview was treated as a rename or forced a reload")
				}
				c.fd.Snapshot(1 << 20)
			}
			r.rt.d.SessionName = read
			r.tick(nameEvery)
			if c.rec.Title != "История начислений" || c.titles.Person {
				t.Fatalf("late preview: %q %+v", c.rec.Title, c.titles)
			}
			if err := writeFile(index, `{"id":"session-a","thread_name":"Ручное" }`+"\n"); err != nil {
				t.Fatal(err)
			}
			r.tick(nameEvery)
			if c.rec.Title != "Ручное" || !c.titles.Person {
				t.Fatalf("actual /rename: %q %+v", c.rec.Title, c.titles)
			}
			if res := r.do(wire.ConversationRetitleCmd{OpID: "redo", ID: r.id}); res.R != wire.ResultAccepted {
				t.Fatalf("explicit retitle: %+v", res)
			}
			r.tick(nameEvery)
			if c.rec.Title != "История начислений" || c.titles.Person {
				t.Fatalf("old /rename returned after retitle: %q %+v", c.rec.Title, c.titles)
			}
		})
	}
}

func TestRetitleKeepsNewerEditsBeforeAndAfterTimeout(t *testing.T) {
	for _, mode := range []string{"normal", "manual", "manual-after-timeout", "deleted"} {
		t.Run(mode, func(t *testing.T) {
			r := newRig(t)
			r.named("start")
			r.settle(wire.StateReady)
			r.turn("question", "answer")
			r.rt.d.Titler = func(TitleAsk) (string, error) { return "  Generated  ", nil }
			c := r.rt.actor(r.id).c
			r.do(wire.ConversationRenameCmd{OpID: "before", ID: r.id, Title: "Mine"})
			var pending job
			c.spawn = func(work func() any, done func(any)) { pending = job{work, done} }
			var res wire.CmdResult
			before := len(r.events(wire.EvConversationUpsert))
			c.retitle(func(result wire.CmdResult) { res = result }, r.clock.Now())
			if mode == "manual-after-timeout" {
				pending.done(nil) // simulate the wait expiring, without sleeping
				if res.R != wire.ResultAccepted {
					t.Fatalf("slow result: %+v", res)
				}
			}
			if strings.HasPrefix(mode, "manual") {
				// Writing the same name is a new intent too.
				r.do(wire.ConversationRenameCmd{OpID: "after", ID: r.id, Title: "Mine"})
			} else if mode == "deleted" {
				c.deletedAt = ms(r.clock.Now())
			}
			last := len(r.events(wire.EvConversationUpsert))
			pending.done(pending.work())
			upserts := r.events(wire.EvConversationUpsert)
			if c.titling {
				t.Fatal("retitle stayed busy")
			}
			if mode == "normal" {
				if len(upserts) != before+1 || res.R != wire.ResultAccepted || res.Seq != upserts[before].seq ||
					res.Rev == nil || *res.Rev != c.rec.Rev || c.rec.Title != "Generated" || c.rec.TitleSource != wire.TitleFromAgent {
					t.Fatalf("retitle upserts=%d result=%+v title=%q", len(upserts)-before, res, c.rec.Title)
				}
				return
			}
			if len(upserts) != last || c.rec.Title != "Mine" || c.rec.TitleSource != wire.TitleFromUser ||
				mode == "manual" && res.Code != wire.RefuseConflict || mode == "deleted" && res.Code != wire.RefuseNotFound {
				t.Fatalf("late result=%+v title=%q", res, c.rec.Title)
			}
		})
	}
}

func TestAutomaticTitleRechecksManualNameAndSetting(t *testing.T) {
	for _, action := range []string{"manual", "disabled", "native"} {
		t.Run(action, func(t *testing.T) {
			r := newRig(t)
			r.named("start")
			r.settle(wire.StateReady)
			r.turn("question", "answer")
			c := r.rt.actor(r.id).c
			on := true
			r.rt.d.AutoTitles = func() bool { return on }
			r.rt.d.Titler = func(TitleAsk) (string, error) { return "Stale", nil }
			var pending job
			c.spawn = func(work func() any, done func(any)) { pending = job{work, done} }
			c.titleDueAt = r.clock.Now()
			c.watchTitle(r.clock.Now())
			if !c.titling || pending.work == nil {
				t.Fatal("automatic title did not start")
			}
			want := "Mine"
			switch action {
			case "manual":
				r.do(wire.ConversationRenameCmd{OpID: "rename", ID: r.id, Title: want})
			case "native":
				c.nativeTitle(want, true)
			case "disabled":
				on, want = false, "start"
			}
			before := len(r.events(wire.EvConversationUpsert))
			pending.done(pending.work())
			if c.rec.Title != want || c.titling || len(r.events(wire.EvConversationUpsert)) != before {
				t.Fatalf("unexpected late update %q", c.rec.Title)
			}
		})
	}
}

// A read can start while the transcript is still held and finish after release.
// The persisted /rename must survive the old copy of the index on the next boot.
func TestSessionIndexAcrossFeedReleaseAndRestart(t *testing.T) {
	r := codexRig(t, nil)
	c := r.rt.actor(r.id).c
	c.rec.AgentSessionID = "s1"
	r.codexTurn("Проверь отчёт за декабрь")
	r.codexEvent(`{"type":"agent_message","message":"Готово"}`)
	r.codexEvent(`{"type":"task_complete","turn_id":"t1"}`)
	r.tick(time.Second)
	index := filepath.Join(r.dir, "session_index.jsonl")
	write := func(name string, second int) {
		t.Helper()
		line := fmt.Sprintf(`{"id":"s1","thread_name":%q,"updated_at":"2026-12-25T10:00:%02dZ"}`, name, second)
		if err := writeFile(index, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	var calls int
	names := &codex.Names{}
	read := func(rec wire.Conversation) (string, time.Time) {
		calls++
		return names.Lookup(r.dir, rec.AgentSessionID)
	}
	poll := func(release bool) {
		t.Helper()
		r.clock.Sleep(nameEvery)
		if err := r.rt.call(t.Context(), r.id, func(c *conv, now time.Time) {
			c.watchName(now)
			if release && !c.fd.Release() {
				t.Fatal("expected a releasable feed")
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	r.rt.d.SessionName = read
	write("Мой отчёт", 20)
	poll(false)
	if c.rec.Title != "Мой отчёт" || !c.titles.Person || c.titles.IndexAt.Second() != 20 {
		t.Fatalf("native rename: %q %+v", c.rec.Title, c.titles)
	}
	write("Проверь отчёт за декабрь", 30)
	poll(true)
	poll(false)
	if !c.fd.Released() || calls != 2 || c.titles.IndexAt.Second() != 20 || c.rec.Title != "Мой отчёт" {
		t.Fatalf("released: calls=%d title=%q %+v", calls, c.rec.Title, c.titles)
	}
	r.rt.Stop()
	write("Устаревший заголовок", 10)
	names = &codex.Names{}
	r.restart()
	r.rt.d.SessionName = read
	r.snap()
	poll(false)
	c = r.rt.actor(r.id).c
	if calls != 3 || c.rec.Title != "Мой отчёт" || !c.titles.Person || c.titles.IndexAt.Second() != 20 {
		t.Fatalf("old index after restart: calls=%d title=%q %+v", calls, c.rec.Title, c.titles)
	}
	write("Ещё одно имя", 40)
	poll(false)
	if c.rec.Title != "Ещё одно имя" || c.titles.IndexAt.Second() != 40 {
		t.Fatalf("a newer native rename was blocked: %q %+v", c.rec.Title, c.titles)
	}
}

func TestPageNameWhileHistoryIsParked(t *testing.T) {
	r := codexRig(t, nil)
	c := r.rt.actor(r.id).c
	c.rec.AgentSessionID = "s1"
	r.codexTurn("История переводов")
	r.codexEvent(`{"type":"agent_message","message":"Отчёт готов"}`)
	r.codexEvent(`{"type":"task_complete","turn_id":"t1"}`)
	r.tick(time.Second)
	r.stopAgent()
	r.tick(FeedKept + time.Second)
	if !c.fd.Released() && !c.fd.Release() {
		t.Fatal("expected a completed Codex turn before parking")
	}
	r.clock.Sleep(UnloadAfter + time.Second)
	if parked := r.rt.Unload(); len(parked) != 1 || parked[0] != r.id {
		t.Fatalf("did not park: %s", c.notAtRest(r.clock.Now()))
	}
	const want = "Моё название"
	res := r.do(wire.ConversationRenameCmd{OpID: "page-name", ID: r.id, Title: want})
	if res.R != wire.ResultAccepted || res.Rev == nil {
		t.Fatalf("edit on parked conversation: %+v", res)
	}
	file, err := r.rt.d.Store.loadConv(r.id)
	if err != nil || file.Conv.Title != want || file.Conv.TitleSource != wire.TitleFromUser || file.Conv.Rev != *res.Rev {
		t.Fatalf("edit not persisted: %q %v", file.Conv.Title, err)
	}
	r.rt.Stop()
	r.restart()
	r.rt.RetitleImported(ImportTab{ID: r.id, Name: want, Title: "Earlier"})
	if len(r.snap().Entries) < 2 {
		t.Fatal("history did not return")
	}
	calls := 0
	r.rt.d.SessionName = func(wire.Conversation) (string, time.Time) {
		calls++
		return "Unrelated old index", time.Time{}
	}
	r.tick(nameEvery)
	c = r.rt.actor(r.id).c
	if calls != 1 || c.rec.Title != want || c.rec.TitleSource != wire.TitleFromUser || c.titles.Person {
		t.Fatalf("after loading history: polls=%d title=%q source=%q memo=%+v", calls, c.rec.Title, c.rec.TitleSource, c.titles)
	}
}

func TestCodexIndexPreviewWhenOnlyTailIsHeld(t *testing.T) {
	r := codexRig(t, nil)
	c := r.rt.actor(r.id).c
	const prompt = "Review the results and explain the discrepancy at the end of the month"
	var log strings.Builder
	for i := 0; i < 2010; i++ {
		text := fmt.Sprintf("Later message %d", i)
		if i == 0 {
			text = prompt
		}
		fmt.Fprintf(&log, "{\"timestamp\":\"2026-01-01T10:00:00Z\",\"type\":\"event_msg\",\"payload\":{\"type\":\"user_message\",\"message\":%q}}\n", text)
	}
	if err := writeFile(r.path, log.String()); err != nil {
		t.Fatal(err)
	}
	c.fd.Load()
	if !c.fd.HasOlderEntries() {
		t.Fatal("expected a truncated feed window")
	}
	c.rec.AgentSessionID = "long-session"
	c.rec.Title, c.rec.TitleSource = "Reconciliation", wire.TitleFromAgent
	name := cutRunes(prompt, 60)
	r.rt.d.SessionName = func(wire.Conversation) (string, time.Time) { return name, r.clock.Now() }
	c.watchName(r.clock.Now())
	r.rt.drain()
	if c.rec.Title != "Reconciliation" || c.titles.Person || !c.titles.Ignored || !c.fd.HasOlderEntries() {
		t.Fatalf("preview won or the full feed was paged in: %q, %+v", c.rec.Title, c.titles)
	}
	name = "Manually named"
	r.clock.Sleep(nameEvery)
	c.watchName(r.clock.Now())
	r.rt.drain()
	if c.rec.Title != name || !c.titles.Person {
		t.Fatalf("real rename lost: %q", c.rec.Title)
	}
}
