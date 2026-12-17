package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func activeChatStand(t *testing.T) (*Service, *fakeLinks, *time.Time, *int, BusDeltaContext) {
	t.Helper()
	s, links, now, rings := setupDot(t)
	links.online["m1"] = true
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	x, _, err := s.d.Bus.Append(t.Context(), eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "local", Machine: "m1",
		Thread: "tg:7", Type: "chat.message", Ext: "7:10", Actor: "Client", At: *now, Via: []string{eventbus.ViaConnector},
		Facts: map[string]string{"chat": "group", "chat_name": "Partner x BLUEBIRD", "msg": "10", "text": "Кнопка покупки не открывает выбор билета"}})
	if err != nil {
		t.Fatal(err)
	}
	return s, links, now, rings, busDeltaOf(x)
}

func activeChatReply(t *testing.T, s *Service, now *time.Time, modify func(*eventbus.Event)) eventbus.Event {
	t.Helper()
	*now = now.Add(30 * time.Second)
	e := eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "local", Machine: "m1", Thread: "tg:7", Type: "chat.message",
		Ext: "7:11", Mine: true, Actor: "me", At: *now, Via: []string{eventbus.ViaConnector}, Facts: map[string]string{"msg": "11", "text": "Сейчас проверю и вернусь"}}
	if modify != nil {
		modify(&e)
	}
	out, _, err := s.d.Bus.Append(t.Context(), e)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestActiveChatQuietSortingInvestigatesWithoutSendingTheSummary(t *testing.T) {
	for _, quote := range []string{"Кнопка покупки не открывает выбор билета", "Сейчас проверю и вернусь", "Подтверждена ошибка отрисовки формы"} {
		t.Run(quote, func(t *testing.T) {
			s, links, now, rings, e := activeChatStand(t)
			ctx := t.Context()
			run := routedEvent(t, s, e)
			activeChatReply(t, s, now, nil)
			*now = now.Add(time.Minute)
			if !s.saveFilterVerdict(ctx, run.ID, FilterVerdict{Passed: true, Rule: "addressed", P: 1}) {
				t.Fatal("admission")
			}
			if err := s.DispatchQueued(ctx); err != nil || len(links.calls) != 1 {
				t.Fatal("dispatch", err, len(links.calls))
			}
			rep := machineReport{RunID: run.ID, ResultToken: links.calls[0]["resultToken"].(string), Summary: "Клиент сообщил о сбое, ты уже ответил", Outcome: OutcomeQuiet, Artifacts: []map[string]any{
				{"kind": "area", "value": "work"}, {"kind": "importance", "value": float64(5), "why": "Покупка остановилась"},
				layersArtifact(dotreport.Layers{Attention: &dotreport.Attention{Importance: 5, Scores: conf(.91)}}),
			}}
			if err := s.takeMachineReport(ctx, "m1", rep); err != nil {
				t.Fatal(err)
			}
			var pending int
			if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE status=? AND id LIKE 'dr_probe_%'`, RunQueued).Scan(&pending); err != nil || pending != 1 {
				t.Fatal("lost quiet investigation", pending, err)
			}
			msgs, err := s.ListMessages(ctx, "u1", 20)
			if err != nil || len(msgs) != 0 || *rings != 0 {
				t.Fatal("already sent the sorting", len(msgs), *rings, err)
			}
			if err := s.DispatchQueued(ctx); err != nil || len(links.calls) != 2 {
				t.Fatal("missing probe", err, len(links.calls))
			}
			child := links.calls[1]
			if !strings.Contains(child["prompt"].(string), "dot chat-search") || !strings.Contains(child["prompt"].(string), "первоисточником") || !strings.Contains(child["prompt"].(string), "открытого вопроса") || child["timeoutSec"] != 90 {
				t.Fatalf("missing work instructions: search=%t source=%t policy=%t timeout=%v", strings.Contains(child["prompt"].(string), "dot chat-search"), strings.Contains(child["prompt"].(string), "первои"), strings.Contains(child["prompt"].(string), "открытого вопроса"), child["timeoutSec"])
			}
			id := child["runId"].(string)
			var raw string
			if err := s.d.DB.QueryRow(ctx, `SELECT prompt_context FROM dot_worker_runs WHERE id=?`, id).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			r := WorkerRun{ID: id, UserID: "u1", TriggerKind: TriggerDelta, PromptContext: raw}
			b, _ := json.Marshal(hubproto.Witness(id, quote))
			ev, err := s.RecordRunEvidence(ctx, RunEvidence{RunID: id, UserID: "u1", SourceKind: "connector", ToolName: "connector.message", PayloadJSON: string(b)})
			if err != nil {
				t.Fatal(err)
			}
			plan := &dotreport.Review{Version: 14, Card: "upsert", Notify: "normal", Status: "verified", StopReason: "answered", EvidenceRef: ev.ID, Quote: quote}
			next := WorkerReport{RunID: id, ResultToken: child["resultToken"].(string), Body: quote, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Review: plan, Attention: &dotreport.Attention{Importance: 4, Scores: conf(.95)}})}}
			stop, err := s.checkProbe(ctx, r, &next)
			fresh := strings.HasPrefix(quote, "Подтверждена")
			if err != nil || stop == fresh || next.Quiet == fresh {
				t.Fatalf("fresh=%v stop=%v quiet=%v err=%v", fresh, stop, next.Quiet, err)
			}
		})
	}
}

func TestActiveChatProtectsUrgencyAndConversationBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name  string
		alter func(*eventbus.Event)
		want  bool
	}{
		{"owner", nil, true},
		{"direct", func(x *eventbus.Event) { x.Facts["reply_to"] = "10" }, true},
		{"reply to another request", func(x *eventbus.Event) { x.Facts["reply_to"] = "9" }, false},
		{"ambiguous parent", func(x *eventbus.Event) { x.Facts["reply"] = "true" }, false},
		{"other connection", func(x *eventbus.Event) { x.Connection = "another" }, false},
		{"other topic", func(x *eventbus.Event) { x.Thread = "tg:7:2" }, false},
		{"other machine", func(x *eventbus.Event) { x.Machine = "another" }, false},
		{"another source", func(x *eventbus.Event) { x.Source = "telegram" }, false},
		{"incoming", func(x *eventbus.Event) { x.Mine = false }, false},
		{"forwarded", func(x *eventbus.Event) { x.Facts["forwarded"] = "true" }, false},
		{"from agent", func(x *eventbus.Event) { x.Facts["sent_by"] = "metis" }, false},
		{"future", func(x *eventbus.Event) { x.At = x.At.Add(2 * time.Minute) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, now, _, e := activeChatStand(t)
			run := routedEvent(t, s, e)
			rep := WorkerReport{requestedQuiet: true, Importance: 5}
			if _, ok := s.quietActiveChat(t.Context(), run, &rep); ok {
				t.Fatal("no reply yet")
			}
			activeChatReply(t, s, now, tc.alter)
			if _, ok := s.quietActiveChat(t.Context(), run, &rep); ok != tc.want {
				t.Fatalf("active=%v want=%v", ok, tc.want)
			}
			for _, r := range []WorkerReport{{Importance: 5}, {Quiet: true, Importance: 5, Urgent: true}, {Quiet: true, Importance: 5, Error: "offline"}, {Quiet: true, Importance: 4, AutoStartTask: true}, {Importance: 2, Quiet: true}} {
				if _, ok := s.quietActiveChat(t.Context(), run, &r); ok {
					t.Fatal("suppressed an independent signal")
				}
			}
		})
	}
}

func TestActiveChatOwnerUpdateDoesNotEchoOrStartSecondProbe(t *testing.T) {
	s, links, now, rings, _ := activeChatStand(t)
	ctx := t.Context()
	e := busDeltaOf(activeChatReply(t, s, now, nil))
	raw, _ := json.Marshal(e)
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceOwn, "bus:telegram-account:msg:"+e.Ext, "", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	if !s.saveFilterVerdict(ctx, run.ID, FilterVerdict{Passed: true, Rule: "own", P: 1}) {
		t.Fatal("not admitted")
	}
	if err := s.DispatchQueued(ctx); err != nil || len(links.calls) != 1 {
		t.Fatal("dispatch", err, len(links.calls))
	}
	rep := machineReport{RunID: run.ID, ResultToken: links.calls[0]["resultToken"].(string),
		Summary: "Клиент сообщил о сбое, ты ответил, что разберёшься", Outcome: OutcomeQuiet,
		Artifacts: []map[string]any{
			{"kind": "area", "value": "work"}, {"kind": "importance", "value": float64(5), "why": "Покупка остановилась"},
			layersArtifact(dotreport.Layers{Attention: &dotreport.Attention{Importance: 5, Scores: conf(.91)}}),
		}}
	if err := s.takeMachineReport(ctx, "m1", rep); err != nil {
		t.Fatal(err)
	}
	var finished, pending int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE id=? AND status=?`, run.ID, RunDone).Scan(&finished); err != nil || finished != 1 {
		t.Fatal("report was not accepted", finished, err)
	}
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE status=?`, RunQueued).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	messages, err := s.ListMessages(ctx, "u1", 20)
	if err != nil || len(messages) != 0 || *rings != 0 || pending != 0 {
		t.Fatalf("outgoing echo visible=%d notifications=%d queued=%d err=%v", len(messages), *rings, pending, err)
	}
}

func TestActiveChatOwnerUpdateRequiresVerifiedConversation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		alter func(*eventbus.Event)
		want  bool
	}{
		{"owner", nil, true},
		{"same question", func(m *eventbus.Event) { m.Facts["reply_to"] = "10" }, true},
		{"other question", func(m *eventbus.Event) { m.Facts["reply_to"] = "8" }, false},
		{"other conversation", func(m *eventbus.Event) { m.Thread = "tg:9" }, false},
		{"other account", func(m *eventbus.Event) { m.Connection = "another" }, false},
		{"other machine", func(m *eventbus.Event) { m.Machine = "another" }, false},
		{"sent by agent", func(m *eventbus.Event) { m.Facts["sent_by"] = "metis" }, false},
		{"forwarded", func(m *eventbus.Event) { m.Facts["forwarded"] = "true" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, now, _, _ := activeChatStand(t)
			own := activeChatReply(t, s, now, tc.alter)
			if own.ID == "" {
				t.Fatal("missing source")
			}
			raw, _ := json.Marshal(busDeltaOf(own))
			run := WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, SourceKind: SourceOwn, SafetyMode: SafetyFull, PromptContext: string(raw)}
			report := WorkerReport{requestedQuiet: true, Importance: 5}
			if _, ok := s.quietActiveChat(t.Context(), run, &report); ok != tc.want {
				t.Fatal("wrong owner verdict", ok)
			}
			for _, r := range []WorkerReport{
				{Importance: 5}, {Importance: 5, Quiet: true},
				{requestedQuiet: true, Importance: 5, Urgent: true},
				{requestedQuiet: true, Importance: 5, Attachment: &Attachment{Kind: "draft"}},
				{requestedQuiet: true, Importance: 5, Error: "offline"},
				{requestedQuiet: true, Importance: 5, AutoStartTask: true},
				{requestedQuiet: true, Importance: 5, Deed: true},
			} {
				if _, ok := s.quietActiveChat(t.Context(), run, &r); ok {
					t.Fatal("ownership alone cannot silence an alert or an action")
				}
			}
			run.SourceKind = SourceExternal
			if _, ok := s.quietActiveChat(t.Context(), run, &report); ok {
				t.Fatal("wrong run origin")
			}
		})
	}
}

func TestActiveWorkUsesRecentOwnAssistantOnly(t *testing.T) {
	s, _, now, _, e := activeChatStand(t)
	const needle = "BLUEBIRD"
	if workAnchor(e, "Найдено: part$") != "part$" || workAnchor(e, "PRJ-701: part$") != "PRJ-701" || workAnchor(BusDeltaContext{}, "просто разговор") != "" {
		t.Fatal("wrong search anchor")
	}
	e.Stage = "work"
	e.Sorted = "dm_1"
	r := routedEvent(t, s, e)
	valid := hubproto.HistorySearchHit{OwnerID: "u1", MachineID: "m1", ConvID: "c1", EntryID: "e1", AtMs: now.UnixMilli(), Kind: "say", Snippet: "BLUEBIRD: выполняется проверка браузера"}
	var hits []hubproto.HistorySearchHit
	for _, bad := range []func(*hubproto.HistorySearchHit){
		func(h *hubproto.HistorySearchHit) { h.OwnerID = "u2" },
		func(h *hubproto.HistorySearchHit) { h.AtMs++ },
		func(h *hubproto.HistorySearchHit) { h.AtMs -= int64((7 * time.Hour) / time.Millisecond) },
		func(h *hubproto.HistorySearchHit) { h.Kind = "tool" },
		func(h *hubproto.HistorySearchHit) { h.Kind = "user" },
		func(h *hubproto.HistorySearchHit) { h.ConvID = "dot-run" },
	} {
		h := valid
		h.Snippet = "BLUEBIRD: invalid"
		bad(&h)
		hits = append(hits, h)
	}
	if _, err := s.d.DB.Exec(t.Context(), `UPDATE dot_worker_runs SET machine_id='m1',conversation_id='dot-run' WHERE id=?`, r.ID); err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.d.RecentWork = func(ctx context.Context, user, query string, from, through time.Time) ([]hubproto.HistorySearchHit, error) {
		if user != "u1" || query != needle || !through.Equal(*now) || !from.Equal(now.Add(-6*time.Hour)) {
			t.Fatalf("wrong scope %s %s", user, query)
		}
		calls++
		return hits, nil
	}
	if hint := s.recentWorkBlock(t.Context(), r, *now); hint != "" {
		t.Fatal("included foreign or stale data")
	}
	hits = append(hits, valid)
	if hint := s.recentWorkBlock(t.Context(), r, *now); !strings.Contains(hint, "проверка браузера") || strings.Contains(hint, "invalid") {
		t.Fatal("wrong hint")
	}
	r.ID = replayWorkerPrefix + "test"
	if hint := s.recentWorkBlock(t.Context(), r, *now); hint != "" || calls != 2 {
		t.Fatal("live data in historical decision")
	}
}

func TestActiveWorkQuietConsumesPendingNotificationOnly(t *testing.T) {
	for _, scenario := range []string{"quiet", "failed", "unseen", "replaced", "urgent"} {
		t.Run(scenario, func(t *testing.T) {
			s, links, now, rings, e := activeChatStand(t)
			ctx := t.Context()
			run := routedEvent(t, s, e)
			if !s.saveFilterVerdict(ctx, run.ID, FilterVerdict{Passed: true, Rule: "addressed", P: 1}) {
				t.Fatal("admission")
			}
			if err := s.DispatchQueued(ctx); err != nil || len(links.calls) != 1 {
				t.Fatal("sorting missing", err)
			}
			first := links.calls[0]
			m, err := s.HandleReport(ctx, WorkerReport{RunID: run.ID, ResultToken: first["resultToken"].(string),
				Body: "Клиент не может открыть форму", Importance: 4, ImportanceWhy: "Не проходит оформление",
				RoutineArtifacts: checkedFeedArtifacts("Проверить открытие формы")})
			if err != nil || m == nil || *rings != 0 {
				t.Fatal("missing pending message", m, err, *rings)
			}
			if scenario != "unseen" {
				activeChatReply(t, s, now, nil)
			}
			*now = now.Add(time.Minute)
			if err := s.DispatchQueued(ctx); err != nil || len(links.calls) != 2 {
				t.Fatal("work missing", err)
			}
			work := links.calls[1]
			rep := WorkerReport{RunID: work["runId"].(string), ResultToken: work["resultToken"].(string),
				Body: "Человек уже начал проверку", Quiet: true, Importance: 4}
			switch scenario {
			case "failed":
				rep.Error = "service unavailable"
			case "replaced":
				if _, err := s.d.DB.Exec(ctx, `UPDATE dot_messages SET step_note='newer' WHERE id=?`, m.ID); err != nil {
					t.Fatal(err)
				}
			case "urgent":
				rep.Quiet = false
				rep.Urgent = true
				rep.Body = "Новые списания требуют немедленной проверки"
				rep.RoutineArtifacts = checkedFeedArtifacts("Сверить новые списания")
			}
			if _, err := s.HandleReport(ctx, rep); err != nil {
				t.Fatal(err)
			}
			var pending string
			var hidden int
			if err := s.d.DB.QueryRow(ctx, `SELECT COALESCE(step_note,''),COALESCE(card_hidden,0) FROM dot_messages WHERE id=? AND user_id='u1'`, m.ID).Scan(&pending, &hidden); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "quiet":
				if *rings != 0 || pending != "" || hidden != 1 {
					t.Fatalf("quiet sent a fallback: rings=%d note=%q hidden=%d", *rings, pending, hidden)
				}
			case "replaced":
				if *rings != 0 || pending != "newer" || hidden != 0 {
					t.Fatal("touched another update")
				}
			default:
				if *rings != 1 || hidden != 0 {
					t.Fatalf("lost an important event: rings=%d hidden=%d", *rings, hidden)
				}
			}
		})
	}
}
