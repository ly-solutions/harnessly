package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func v14Delta(t *testing.T, body string) WorkerRun {
	t.Helper()
	e := BusDeltaContext{Type: "chat.message", EventID: "v14-event", Source: "telegram-account", Thread: "tg:8", Actor: "sender", At: "2026-12-03T17:49:00Z", Summary: body, Facts: map[string]string{"text": body, "chat": "private"}}
	raw, _ := json.Marshal(e)
	return WorkerRun{ID: "v14-run", UserID: "u1", TriggerKind: TriggerDelta, SourceKind: SourceExternal, SafetyMode: SafetyReadOnlyDraft, PromptContext: string(raw), DedupeKey: "v14-source"}
}

func TestV14RoomAndActorCannotOverrideAnObject(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	old := newCase(t, s, "Menu for an event")
	for _, thread := range []string{"tg:8", "tg:-123"} {
		if _, err := s.AddItemLink(ctx, "u1", old.ID, ItemLink{RefKind: RefThread, RefID: "telegram-account:" + thread}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AddItemLink(ctx, "u1", old.ID, ItemLink{RefKind: RefPerson, RefID: "telegram-account:sender"}); err != nil {
		t.Fatal(err)
	}
	exact := newCase(t, s, "Tickets")
	_, err := s.AddCaseKeys(ctx, "u1", exact.ID, []CaseKey{{Kind: KeyIssue, Value: "PRJ-404"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, thread := range []string{"tg:8", "tg:-123"} {
		r := v14Delta(t, "Train tickets")
		r.PromptContext = strings.ReplaceAll(r.PromptContext, "tg:8", thread)
		got, ok := s.routeToCase(ctx, r)
		if !ok || got.WatchItemID != "" || s.eventOfOpenCase(ctx, r) {
			t.Fatalf("conversation pinned: %+v", got)
		}
		var e BusDeltaContext
		_ = json.Unmarshal([]byte(r.PromptContext), &e)
		if ids := s.segmentCases(ctx, r.UserID, []BusDeltaContext{e}, old.ID); len(ids) != 0 {
			t.Fatalf("classification pinned unrelated %v", ids)
		}
		s.recordCaseEvidence(ctx, r, nil, "irrelevant")
		links, _ := s.ListItemLinks(ctx, "u1", old.ID)
		for _, ln := range links {
			if ln.RefKind == RefEvent {
				t.Fatal("after-report rebinding")
			}
		}
		e.EventID = "id" + thread
		e.Summary = "Train PRJ-404"
		rr := routedEvent(t, s, e)
		chosen, ok := s.routeToCase(ctx, rr)
		if !ok || chosen.WatchItemID != exact.ID {
			t.Fatalf("object lost: %+v", chosen)
		}
		if cases := s.casesOfRun(ctx, chosen); len(cases) != 1 || cases[0].ID != exact.ID {
			t.Fatal("cross-case contamination")
		}
	}
}

func TestV14FactsOnlyAfterVerification(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, source, text, quote string
		accept                    bool
	}{
		{"missing", "event", "Доставка 21.01", "", false},
		{"date", "event", "Доставка 21.01", "Оформлено 15.01", false},
		{"changed predicate", "event", "Доставка 15.01", "Оформлено 15.01", false},
		{"wrong number", "event", "Оформлено 5.01", "Оформлено 15.01", false},
		{"negation", "event", "Заказ доставлен", "Заказ не доставлен", false},
		{"self declared", "chat", "Доставка 21.01", "Доставка 21.01", false},
		{"actual", "event", "Оформлено 15.01", "Оформлено 15.01", true},
		{"cross source", "chat", "Доставка 21.01", "Доставка 21.01", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _, _ := setupDot(t)
			c := newCase(t, s, "Посылка")
			r := v14Delta(t, "Оформлено 15.01. Заказ не доставлен.")
			r.WatchItemID = c.ID
			if tc.name == "cross source" {
				payload, _ := json.Marshal(hubproto.Witness(r.ID, "Уточнили: Доставка 21.01."))
				if _, err := s.RecordRunEvidence(ctx, RunEvidence{RunID: r.ID, UserID: r.UserID, Status: "ok", ToolName: "connector.search", PayloadJSON: string(payload)}); err != nil {
					t.Fatal(err)
				}
			}
			item := dotreport.Item{Kind: "fact", Subject: "доставка", Case: c.ID, Text: tc.text, Quote: tc.quote, Source: tc.source, Scores: conf(.9)}
			rep := WorkerReport{RunID: r.ID, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Knowledge: []dotreport.Item{item}})}}
			for i := 0; i < 2; i++ {
				s.applyCaseReport(ctx, r, &rep, map[string]bool{})
			}
			after, err := s.GetCase(ctx, "u1", c.ID)
			if err != nil {
				t.Fatal(err)
			}
			if (len(after.Facts) == 1) != tc.accept || strings.Contains(after.Notes, tc.text) != tc.accept {
				t.Fatalf("accept=%v facts=%d notes=%q", tc.accept, len(after.Facts), after.Notes)
			}
			if !tc.accept && len(after.Facts) != 0 {
				t.Fatalf("unexpected %d", len(after.Facts))
			}
			if strings.Count(after.Notes, tc.text) > 1 {
				t.Fatal("repeated accepted line")
			}
		})
	}
}

func TestV14WrongReadReferenceRejectsOnlyItsOwnFact(t *testing.T) {
	ctx := context.Background()
	s, _, _, _ := setupDot(t)
	c := newCase(t, s, "Поставка")
	run := v14Delta(t, "Склад открыт. Курьер в пути.")
	run.WatchItemID = c.ID
	good := dotreport.Item{Kind: "fact", Case: c.ID, Text: "Склад открыт", Quote: "Склад открыт", Source: "event", Scores: conf(.9)}
	bad := dotreport.Item{Kind: "fact", Case: c.ID, Text: "Курьер в пути", Quote: "Курьер в пути", EvidenceRef: "[-10001:42]", Source: "chat", Scores: conf(.9)}
	if _, why := checkCaseItem(run, bad, bad.Quote, nil, false); !strings.Contains(why, "evidenceRef") {
		t.Fatal("a message number was silently accepted as a read")
	}
	report := WorkerReport{RunID: run.ID, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Knowledge: []dotreport.Item{bad, good}})}}
	s.applyCaseReport(ctx, run, &report, map[string]bool{})
	after, err := s.GetCase(ctx, run.UserID, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Facts) != 1 || after.Facts[0].Text != good.Text || !strings.Contains(after.Notes, good.Text) || strings.Contains(after.Notes, bad.Text) {
		t.Fatal("invalid reference either reached memory or suppressed an unrelated verified fact")
	}
}

func TestV14WitnessBoundaries(t *testing.T) {
	r := v14Delta(t, "from the support queue")
	item := dotreport.Item{Quote: "получили доступ"}
	raw, _ := json.Marshal(hubproto.Witness(r.ID, "доступ выдан", "всё ещё не получили"))
	good := RunEvidence{ID: "id", RunID: r.ID, UserID: r.UserID, Status: "ok", PayloadJSON: string(raw)}
	if verifiedReading(r, item, []RunEvidence{good}) != "" {
		t.Fatal("joined two hits")
	}
	raw, _ = json.Marshal(hubproto.Witness(r.ID, "получили доступ"))
	good.PayloadJSON = string(raw)
	if verifiedReading(r, item, []RunEvidence{good}) != "id" {
		t.Fatal("real receipt refused")
	}
	for _, bad := range []string{"other user", "other run", "failed", "wrong ref"} {
		e := good
		q := item
		switch bad {
		case "other user":
			e.UserID = "other"
		case "other run":
			e.RunID = "other"
		case "failed":
			e.Status = "error"
		case "wrong ref":
			q.EvidenceRef = "another"
		}
		if verifiedReading(r, q, []RunEvidence{e}) != "" {
			t.Fatal(bad)
		}
	}
}

func TestV14JournalFindsCustomerAcrossSources(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	b := eventbus.New(s.d.DB, nil, s.d.Now)
	b.SetContentKey([]byte("disposable-test-key-123456789012345"))
	s.d.Bus = b
	src, err := s.UpsertSource(ctx, "u1", SourceInput{Kind: "telegram", Title: "Customer", Locator: "tg:8"})
	if err != nil {
		t.Fatal(err)
	}
	add := func(ext, owner, thread, text string) {
		if _, _, err := b.Append(ctx, eventbus.Event{Owner: owner, Type: "chat.message", Source: "telegram-account", Connection: "local", Thread: thread, Ext: ext, Via: []string{eventbus.ViaConnector}, Content: text}); err != nil {
			t.Fatal(err)
		}
	}
	add("one", "u1", "tg:8", "По CS-781 снова могу войти")
	add("two", "u1", "tg:9", "По CS-781 unrelated conversation")
	add("three", "u2", "tg:8", "CS-781 private")
	for n := range recentEvidenceLimit + 1 {
		add(fmt.Sprintf("other-%d", n), "u1", "tg:4", "unrelated")
	}
	res, err := s.FederatedSearch(ctx, "u1", SearchRequest{Scope: ScopeKnown, About: "source:" + src.ID, Query: "CS-781", Need: []string{"ответ клиента"}, RunID: "search"})
	if err != nil || len(res.Hits) != 1 || !strings.Contains(res.Hits[0].Snippet, "снова могу войти") || res.Hits[0].Source != "journal" || !res.Partial || len(res.Missing) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	// Sensitive sources must be excluded from a wide search, too.
	sensitive := true
	_, err = s.UpsertSource(ctx, "u1", SourceInput{Kind: "telegram", Title: "Sensitive", Locator: "tg:3", Sensitive: &sensitive})
	if err != nil {
		t.Fatal(err)
	}
	add("hidden", "u1", "tg:3", "CS-781 hidden")
	add("final", "u1", "tg:5", "CS-781 вопрос клиента")
	res, err = s.FederatedSearch(ctx, "u1", SearchRequest{Scope: ScopeWide, Query: "CS-781"})
	if err != nil || len(res.Hits) != 1 || res.Hits[0].Thread != "tg:5" {
		t.Fatalf("scope %v %+v", err, res)
	}
}

func TestV14HistoricalNotesAreReversible(t *testing.T) {
	ctx := context.Background()
	s, _, now, _ := setupDot(t)
	c := newCase(t, s, "Тестовая заявка")
	notes := "Ручная запись о перелёте\n03.12 · факт: ошибочная дата\n03.12 · решение: оплатили\n02.12 · факт: ошибочная дата"
	if _, err := s.UpdateWatchItem(ctx, "u1", c.ID, WatchPatch{Notes: &notes}); err != nil {
		t.Fatal(err)
	}
	for _, txt := range []string{"ошибочная дата", "оплатили", "Ручная запись о перелёте"} {
		if _, err := s.appendCaseLog(ctx, s.d.DB, "u1", c.ID, CaseLogEntry{Kind: "rejected", Actor: "hub", Summary: "правка не принята: " + txt, RunID: "original", At: now.UnixMilli()}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Text: "оплатили", CreatedBy: "person"}, ""); err != nil {
		t.Fatal(err)
	}
	audit, err := s.ReviewMemory(ctx, "u1", "audit", "")
	if err != nil || audit.Candidates != 1 || audit.Active != 0 || audit.Confirmed != 1 {
		t.Fatal(err, audit)
	}
	applied, err := s.ReviewMemory(ctx, "u1", "apply", "")
	if err != nil || applied.Changed != 1 || applied.Batch == "" {
		t.Fatal(err, applied)
	}
	again, err := s.ReviewMemory(ctx, "u1", "apply", "")
	if err != nil || again.Changed != 0 || again.Active != 1 {
		t.Fatal(err, again)
	}
	if wrong, err := s.ReviewMemory(ctx, "u2", "restore", applied.Batch); err != nil || wrong.Changed != 0 {
		t.Fatal(err, wrong)
	}
	got := caseOf(t, s, c.ID)
	if got.Notes != strings.Replace(notes, "03.12 · факт: ошибочная дата\n", "", 1) {
		t.Fatalf("view: %s", got.Notes)
	}
	raw, err := s.GetWatchItem(ctx, "u1", c.ID)
	if err != nil || raw.Notes != notes {
		t.Fatal("original notes were changed")
	}
	restored, err := s.ReviewMemory(ctx, "u1", "restore", applied.Batch)
	if err != nil || restored.Changed != 1 || caseOf(t, s, c.ID).Notes != notes {
		t.Fatal(err, restored)
	}
}

func TestV14NoDataIsNotASuccessfulReplay(t *testing.T) {
	r := Replay{Events: []ReplayEvent{{Status: RunFailed, Filter: "passed"}, {Status: RunSkipped}}}
	stats := r.Stats()
	if stats["noData"] != 1 || stats["unverified"] != 1 || stats["verified"] != 0 {
		t.Fatal(stats)
	}
}

func TestV14ProbeIsSeparateAndBounded(t *testing.T) {
	for _, scenario := range []string{"answered", "no_new_source", "unverified", "changed", "urgent"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, _, rings := setupDot(t)
			ctx := context.Background()
			c := newCase(t, s, "Access")
			r := v14Delta(t, "CS-781 клиент спрашивает о доступе")
			r.WatchItemID = c.ID
			p := &dotreport.Review{Version: 14, Card: "hold", Mode: "probe", Need: "Есть ли ответ клиента?"}
			rep := WorkerReport{RunID: r.ID, Body: "проверка", Importance: 3, Quiet: scenario != "urgent", Urgent: scenario == "urgent", RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Review: p})}}
			done, err := s.holdForReading(ctx, r, &rep)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "urgent" {
				if done || rep.Quiet {
					t.Fatal("urgent was swallowed")
				}
				return
			}
			if !done || !rep.Quiet || *rings != 0 || len(cardsOf(t, s, c.ID)) != 0 {
				t.Fatal("hold must not publish")
			}
			if _, err = s.holdForReading(ctx, r, &rep); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE accepted_as='probe'`).Scan(&count); err != nil || count != 1 {
				t.Fatal(err, count)
			}
			var child WorkerRun
			child.UserID = "u1"
			child.TriggerKind = TriggerDelta
			if err := s.d.DB.QueryRow(ctx, `SELECT id,safety_mode,prompt_context,watch_item_id FROM dot_worker_runs WHERE accepted_as='probe'`).Scan(&child.ID, &child.SafetyMode, &child.PromptContext, &child.WatchItemID); err != nil {
				t.Fatal(err)
			}
			if child.SafetyMode != SafetyReadOnlyDraft || probeOf(child) == nil || s.goesToWork(ctx, child, 5) {
				t.Fatal("probe escalated")
			}
			if delay, reads := probeOf(child).budget(); delay != 20*time.Second || reads != 2 {
				t.Fatal(delay, reads)
			}
			if again, _ := s.holdForReading(ctx, child, &rep); again {
				t.Fatal("recursive probe")
			}
			if scenario == "changed" {
				if err := s.SetCasePhase(ctx, r.UserID, c.ID, PhaseResolved, "done", "", "person", 0); err != nil {
					t.Fatal(err)
				}
			}
			p.StopReason = "answered"
			p.Card = "upsert"
			p.Notify = "normal"
			p.Status = "verified"
			p.Quote = "теперь работает"
			if scenario == "no_new_source" {
				p.StopReason = scenario
			}
			if scenario != "unverified" {
				payload, _ := json.Marshal(hubproto.Witness(child.ID, p.Quote))
				_, err = s.RecordRunEvidence(ctx, RunEvidence{UserID: child.UserID, RunID: child.ID, ToolName: "connector.search", Status: "ok", PayloadJSON: string(payload)})
				if err != nil {
					t.Fatal(err)
				}
			}
			req := WorkerReport{Body: "Клиент подтвердил, что теперь работает", AutoStartTask: true, Urgent: true, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Review: p})}}
			stop, err := s.checkProbe(ctx, child, &req)
			if err != nil || stop != (scenario != "answered") || req.Urgent || req.AutoStartTask || req.Quiet != stop {
				t.Fatal(stop, req.Quiet, err)
			}
		})
	}
}

func TestV14PublicationOrderAndAttempt(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	makeMessage := func(id, amount, attempt string, at time.Time) (WorkerRun, Message) {
		e := BusDeltaContext{EventID: id, Source: "store", Connection: "owner-shop", Type: "order.changed", At: at.Format(time.RFC3339), Facts: map[string]string{"order_id": "order-1", "text": "order-1 " + attempt}}
		b, _ := json.Marshal(e)
		run := WorkerRun{ID: id, UserID: "u1", TriggerKind: TriggerDelta, SourceKind: SourceExternal, SafetyMode: SafetyReadOnlyDraft, PromptContext: string(b)}
		plan := dotreport.Review{Version: 14, Operation: "refund", SubjectRef: "order-1", Attempt: attempt, Status: "verified", Value: amount}
		rep := WorkerReport{Body: id + " " + amount, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Review: &plan})}}
		m := Message{UserID: "u1", Role: RoleDot, Importance: 3, Body: rep.Body, episode: publicationFor(run, &rep)}
		if m.episode == nil {
			t.Fatal("no episode")
		}
		return run, m
	}
	publish := func(id, amount, attempt string, at time.Time) *Message {
		r, m := makeMessage(id, amount, attempt, at)
		row, err := s.commitEpisode(ctx, r, m, false)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	initial := publish("a", "100", "attempt1", *now)
	if initial == nil {
		t.Fatal("no first publication")
	}
	if publish("b", "100", "attempt1", now.Add(time.Minute)) != nil {
		t.Fatal("duplicate shown")
	}
	changed := publish("c", "110", "attempt1", now.Add(2*time.Minute))
	if changed == nil || initial.ID != changed.ID {
		t.Fatal("different card for new amount")
	}
	if publish("d", "100", "attempt1", *now) != nil {
		t.Fatal("old result replaced a new one")
	}
	second := publish("e", "110", "attempt2", now.Add(3*time.Minute))
	if second == nil || second.ID == initial.ID {
		t.Fatal("different operation swallowed")
	}
	var episodes int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_episodes WHERE user_id='u1'`).Scan(&episodes); err != nil || episodes != 2 {
		t.Fatal(err, episodes)
	}
	var n int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_messages WHERE user_id='u1'`).Scan(&n); err != nil || n != 2 {
		t.Fatal(err, n)
	}
	r, m := makeMessage("retry", "99", "attempt3", *now)
	// A failed receipt rolls back the card and the publication claim.
	if _, err := s.commitEpisode(ctx, r, m, true); err == nil {
		t.Fatal("accepted a missing run lease")
	}
	if result, err := s.commitEpisode(ctx, r, m, false); err != nil || result == nil {
		t.Fatal(err)
	}
}

func TestV14EndToEndQuietBeforeCard(t *testing.T) {
	s, links, _, rings := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	r := v14Delta(t, "Проверить отправку CS-781")
	if _, err := s.QueueRun(ctx, r.UserID, TriggerDelta, SourceExternal, "v14-unseen", "", r.PromptContext); err != nil {
		t.Fatal(err)
	}
	reply := func(n int, plan *dotreport.Review) {
		if err := s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		if len(links.calls) != n+1 {
			t.Fatalf("dispatch %d calls %d", n, len(links.calls))
		}
		call := links.calls[n]
		rep := WorkerReport{RunID: call["runId"].(string), ResultToken: call["resultToken"].(string), Quiet: true, Body: "Нужна проверка", Importance: 2, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Review: plan, Attention: &dotreport.Attention{Importance: 2, Scores: conf(.9)}})}}
		msg, err := s.HandleReport(ctx, rep)
		if err != nil || msg != nil {
			t.Fatal(err, msg)
		}
	}
	reply(0, &dotreport.Review{Version: 14, Card: "hold", Mode: "probe", Need: "проверить предмет"})
	reply(1, &dotreport.Review{Version: 14, Card: "quiet", Status: "unknown", StopReason: "unavailable"})
	if *rings != 0 {
		t.Fatal("quiet rang")
	}
	var n int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_messages`).Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
	stats, err := s.DecisionStats(ctx, "u1")
	if err != nil || len(stats) < 3 {
		t.Fatal(stats, err)
	}
}

func TestV14AWorkerCannotEditAnUnrelatedCaseByName(t *testing.T) {
	ctx := context.Background()
	s, _, _, _ := setupDot(t)
	c := newCase(t, s, "Другой проект")
	r := v14Delta(t, "CS-80 Доставка 20.05")
	for _, name := range []string{c.ID, c.Title} {
		layer := dotreport.Layers{Knowledge: []dotreport.Item{{Kind: "fact", Text: "Доставка 20.05", Case: name, Quote: "Доставка 20.05", Scores: conf(.9)}},
			Case: &dotreport.CaseOutcome{ID: c.ID, Outcome: dotreport.CaseResolved, Phase: PhaseResolved}}
		rep := WorkerReport{RunID: r.ID, RoutineArtifacts: []map[string]any{layersArtifact(layer)}}
		if out := s.applyCaseReport(ctx, r, &rep, map[string]bool{}); len(out) > 0 {
			t.Fatal("unconfirmed link was accepted")
		}
	}
	if _, err := s.upsertForTargets(ctx, "u1", WatchItem{Kind: KindCase, Title: c.Title, Notes: "CS-80 чужой текст"}, s.reportTargets(ctx, r)); err == nil {
		t.Fatal("title overwrite accepted")
	}
	z := caseOf(t, s, c.ID)
	if len(z.Facts) > 0 || z.State.Phase == PhaseResolved || z.Notes != "" {
		t.Fatalf("unrelated case changed: %+v", z)
	}
}

func TestV14CombinedReadBudget(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	e := BusDeltaContext{Stage: probeStage, EventID: "x1", Probe: &probeContext{Mode: "probe", Need: "delivery", Parent: "original"}}
	raw, _ := json.Marshal(e)
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "probe-x1", "", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?,started_at=?,timeout_at=? WHERE id=?`, RunRunning, now.UnixMilli(), now.Add(time.Minute).UnixMilli(), run.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.TakeInvestigationRead(ctx, "other", run.ID, "z"); err == nil {
		t.Fatal("wrong owner")
	}
	if err = s.TakeInvestigationRead(ctx, "u1", run.ID, "first"); err != nil {
		t.Fatal(err)
	}
	if err = s.TakeInvestigationRead(ctx, "u1", run.ID, "first"); err == nil {
		t.Fatal("repeat")
	}
	if err = s.TakeInvestigationRead(ctx, "u1", run.ID, "second"); err != nil {
		t.Fatal(err)
	}
	if err = s.TakeInvestigationRead(ctx, "u1", run.ID, "third"); err == nil {
		t.Fatal("budget")
	}
	stats, err := s.DecisionStats(ctx, "u1")
	if err != nil || len(stats) != 1 || stats[0].Count != 2 || stats[0].Reason != "signed" {
		t.Fatal(stats, err)
	}
	if RunStage(run) != StageProbe {
		t.Fatal(RunStage(run))
	}
}

func TestV14TemporalStatementDoesNotMoveOtherDate(t *testing.T) {
	r := v14Delta(t, "Оформлено 15.01, доставка неизвестна")
	for _, date := range []string{"15.01", "21.01"} {
		item := dotreport.Item{Text: "Доставка", When: date, Quote: "Оформлено 15.01"}
		if _, why := checkCaseItem(r, item, item.Quote, nil, true); why == "" {
			t.Fatal("wrong date accepted", date)
		}
	}
}

func TestV14CaseAlarmUsesWakePolicy(t *testing.T) {
	now := time.Date(2026, 1, 7, 9, 0, 0, 0, time.UTC)
	event := `{"type":"chat.message","actor":"supplier","facts":{"text":"other-topic"},"at":"2026-01-06T15:00:00Z","url":"https://example.org/message"}`
	cases := `{"wake":true,"cases":[{"id":"dw_alarm","kind":"case","title":"Estimate","externalRef":"https://example.org/case","facts":[{"subject":"terms","text":"contract","disputedWith":"cf_3"}]}]}`
	prompt, p, err := RenderCasePrompt(cases, event, now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Layers || p.AllowImplicitQuiet || p.At != now.Format(time.RFC3339) || p.Source != "https://example.org/case" || strings.Contains(prompt, "Шаг сортировки ОДНОГО") {
		t.Fatalf("wrong wake policy %+v", p)
	}
	for _, s := range []string{"case.outcome=nudge", "draftBody", "other-topic", "есть противоречие", "terms"} {
		if !strings.Contains(prompt, s) {
			t.Fatalf("alarm missing %q", s)
		}
	}
	delta, d, err := RenderCasePrompt(strings.Replace(cases, `"wake":true`, `"wake":false`, 1), event, now)
	if err != nil || !d.Layers || d.At != "2026-01-06T15:00:00Z" || d.Source != "https://example.org/message" || !strings.Contains(delta, "Шаг сортировки ОДНОГО") {
		t.Fatalf("wrong delta policy %+v %v", d, err)
	}
	if _, _, err := RenderCasePrompt(`{"wake":true}`, event, now); err == nil {
		t.Fatal("accepted missing watch")
	}
	unrelated, _ := feedPolicy(WorkerRun{TriggerKind: TriggerWake, WatchItemID: "dw_other", PromptContext: `{"id":"dw_alarm","wakeAt":1400000000000,"externalRef":"https://example.org/other"}`}, now)
	if unrelated.At != "" || unrelated.Source != "" {
		t.Fatal("copied unrelated alarm metadata")
	}
}

func TestV14ShortProbeCanFinishWithoutReadingAgain(t *testing.T) {
	ctx := context.Background()
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	e := BusDeltaContext{Stage: probeStage, EventID: "early", Type: "chat.message", At: now.Format(time.RFC3339), Probe: &probeContext{Mode: "probe", Parent: "original", Need: "delivery"}}
	raw, _ := json.Marshal(e)
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "probe-time", "", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DispatchQueued(ctx); err != nil || len(links.calls) != 1 {
		t.Fatalf("dispatch %v %d", err, len(links.calls))
	}
	call := links.calls[0]
	if call["timeoutSec"] != 45 {
		t.Fatalf("report window %+v", call["timeoutSec"])
	}
	*now = now.Add(19 * time.Second)
	if err = s.TakeInvestigationRead(ctx, "u1", run.ID, "valid"); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	if err = s.TakeInvestigationRead(ctx, "u1", run.ID, "late"); err == nil {
		t.Fatal("the second read was admitted after 20s")
	}
	*now = now.Add(13 * time.Second)
	plan := &dotreport.Review{Version: 14, Card: "quiet", Notify: "none", StopReason: "budget", Status: "unknown"}
	rep := WorkerReport{RunID: run.ID, ResultToken: call["resultToken"].(string), Quiet: true, Body: "Не подтверждено", RoutineArtifacts: []map[string]any{{"kind": dotreport.LayersKind, "layers": map[string]any{"review": plan, "attention": map[string]any{"importance": 1, "confidence": 0.7, "novelty": 0.1, "relevance": 0.7}}}}}
	if msg, er := s.HandleReport(ctx, rep); er != nil || msg != nil {
		t.Fatal(msg, er)
	}
	var state string
	if err = s.d.DB.QueryRow(ctx, `SELECT status FROM dot_worker_runs WHERE id=?`, run.ID).Scan(&state); err != nil || state != RunDone {
		t.Fatal(state, err)
	}
	deep := probeContext{Mode: "deep"}
	if window, n := deep.budget(); window != 90*time.Second || n != 6 || deep.reportDeadline() != window {
		t.Fatal("deep deadline changed")
	}
}
