package dot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// «Если что-то суперкритичное, пусть он сам пишет сообщение и отправляет»: the hub sends a critical message
// of a run for a person with the switch on, and leaves a draft for everything the button would have asked about.
func TestMetisSendsCriticalMessageItself(t *testing.T) {
	ctx := context.Background()
	on := mapGate{Switch + "|alice@example.com": true, SwitchAutoSend + "|alice@example.com": true}
	action := func() *dotreport.PreparedAction {
		return &dotreport.PreparedAction{Kind: "message", Channel: "telegram", Recipient: "Дежурный", AutoSend: true,
			RiskLevel: "low", DraftBody: "Сайт лежит с 18:31, проверил: 502 на главной. Посмотри, пожалуйста.",
			Payload: map[string]any{"chatId": "-100777"}}
	}
	work := WorkerRun{ID: "r1", UserID: "u1", TriggerKind: TriggerDelta, PromptContext: `{"stage":"work"}`}

	for _, c := range []struct {
		name   string
		gate   mapGate
		run    WorkerRun
		imp    int
		edit   func(*dotreport.PreparedAction)
		fail   bool
		before int // sends of the same text's chat an earlier card has made
		sent   bool
	}{
		{name: "critical", gate: on, run: work, imp: 5, sent: true},
		{name: "switch off", gate: mapGate{Switch + "|alice@example.com": true}, run: work, imp: 5},
		{name: "not critical", gate: on, run: work, imp: 4},
		{name: "not asked", gate: on, run: work, imp: 5, edit: func(p *dotreport.PreparedAction) { p.AutoSend = false }},
		{name: "a sorting", gate: on, run: WorkerRun{ID: "r1", UserID: "u1", TriggerKind: TriggerDelta, PromptContext: `{}`}, imp: 5},
		{name: "a late event", gate: on, run: WorkerRun{ID: "r1", UserID: "u1", TriggerKind: TriggerWake, RecoverAt: 1}, imp: 5},
		{name: "money", gate: on, run: work, imp: 5, edit: func(p *dotreport.PreparedAction) { p.RiskLevel = "money_or_access" }},
		{name: "a known name, another chat", gate: on, run: work, imp: 5, edit: func(p *dotreport.PreparedAction) {
			p.Recipient, p.Payload = "Рома", map[string]any{"chatId": "666"}
		}},
		{name: "a pattern for a chat", gate: on, run: work, imp: 5, edit: func(p *dotreport.PreparedAction) { p.Payload = map[string]any{"chatId": "%"} }},
		{name: "sent lately", gate: on, run: work, imp: 5, before: 1},
		{name: "telegram refuses", gate: on, run: work, imp: 5, fail: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _, now, _ := setupDot(t)
			s.d.Gate = c.gate
			var sent []string
			s.d.SendTelegram = func(_ context.Context, userID, chatID, text string) error {
				if c.fail {
					return errors.New("telegram is down")
				}
				sent = append(sent, userID+" "+chatID+" "+text)
				return nil
			}
			prof, err := s.GetUserProfile(ctx, "u1")
			if err != nil {
				t.Fatal(err)
			}
			prof.Stakeholders = []Stakeholder{{Ref: "tg:1001", Name: "Рома", Tier: "work"}}
			if _, err := s.SaveUserProfile(ctx, "u1", prof, prof.ProfileVersion, "person"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.d.DB.Exec(ctx, `INSERT INTO bus_events
				(seq, id, owner_id, type, source, ext, fingerprint, at, received_at, thread, mine)
				VALUES (1, 'ev1', 'u1', 'chat.message', 'telegram-account', '-100777:10', 'fp1', ?, ?, 'tg:-100777', 1)`,
				store.Ms(*now), store.Ms(*now)); err != nil {
				t.Fatal(err)
			}
			post := func(pa *dotreport.PreparedAction) Message {
				m, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, Body: "Сайт лежит", SourceKind: SourceExternal,
					Importance: c.imp, PreparedAction: pa})
				if err != nil {
					t.Fatal(err)
				}
				return m
			}
			for range c.before {
				m := post(action())
				s.autoSendCritical(ctx, c.run, m.PreparedAction, &m)
				*now = now.Add(5 * time.Minute)
			}
			pa := action()
			if c.edit != nil {
				c.edit(pa)
			}
			m := post(pa)
			s.autoSendCritical(ctx, c.run, m.PreparedAction, &m)
			s.autoSendCritical(ctx, c.run, m.PreparedAction, &m) // a second report of the card sends nothing new

			want := c.before
			if c.sent {
				want++
			}
			if len(sent) != want {
				t.Fatalf("sent %d, want %d: %v", len(sent), want, sent)
			}
			card, err := s.getMessage(ctx, "u1", m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if c.sent {
				if card.CardAction != CardActionPreparedConfirmed || !card.PreparedAction.AutoSend || !strings.HasPrefix(sent[0], "u1 -100777 Сайт") {
					t.Fatalf("card %q, sent %q", card.CardAction, sent)
				}
			} else if isCardActionFinalized(card.CardAction) || card.PreparedAction == nil {
				t.Fatalf("the draft must stay for the person, card action %q", card.CardAction)
			}
		})
	}
}

// The report of a case's work step reaches the send, and only a person with the switch is told of it.
func TestWorkStepReportSendsCriticalMessage(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	if strings.Contains(s.RenderWorkerPrompt(WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, PromptContext: "{}"}, s.d.Now(), ""), "autoSend") {
		t.Fatal("the rule must not reach a person without the switch")
	}
	var sent []string
	s.d.SendTelegram = func(_ context.Context, _, chatID, _ string) error { sent = append(sent, chatID); return nil }
	s.d.Gate = mapGate{Switch + "|alice@example.com": true, SwitchAutoSend + "|alice@example.com": true}
	if !strings.Contains(s.RenderWorkerPrompt(WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, PromptContext: "{}"}, s.d.Now(), ""), `"autoSend":true`) {
		t.Fatal("the rule must reach a person with the switch")
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO bus_events
		(seq, id, owner_id, type, source, ext, fingerprint, at, received_at, thread, mine)
		VALUES (1, 'ev1', 'u1', 'chat.message', 'telegram-account', '-100777:10', 'fp1', ?, ?, 'tg:-100777', 1)`,
		store.Ms(*now), store.Ms(*now)); err != nil {
		t.Fatal(err)
	}
	c := newCase(t, s, "Сайт не открывается")
	_, _ = s.AddCaseKeys(ctx, "u1", c.ID, []CaseKey{{KeyThread, "telegram:-100777"}, {KeyIssue, "ABC-777"}})
	run, token := sortInCase(t, s, links, now, BusDeltaContext{EventID: "down-1", Type: "chat.message", Source: "telegram", Thread: "-100777", Summary: "ABC-777",
		Actor: "Дежурный", At: "2026-12-03T17:50:00Z", Facts: map[string]string{"chat": "private", "text": "Сайт лежит, везде 502"}})
	l := dotreport.Layers{Attention: &dotreport.Attention{Importance: 5, Scores: conf(0.9)}, Case: &dotreport.CaseOutcome{Outcome: dotreport.CaseMoved, Why: "прод лежит",
		PreparedAction: &dotreport.PreparedAction{Kind: "message", Channel: "telegram", Recipient: "Дежурный", AutoSend: true, RiskLevel: "low",
			DraftBody: "Вижу 502 на главной, поднимай.", Payload: map[string]any{"chatId": "-100777"}}}}
	rep := WorkerReport{Body: "Сайт лежит", Importance: 5, ImportanceWhy: "прод лежит",
		RoutineArtifacts: append(checkedFeedArtifacts("Подними сайт"), layersArtifact(l))}
	reportInCase(t, s, links, run, token, rep)
	if len(sent) != 0 {
		t.Fatalf("a sorting sent %v", sent)
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var workID string
	if err := s.d.DB.QueryRow(ctx, `SELECT id FROM dot_worker_runs WHERE dedupe_key = ? AND user_id = 'u1'`, run.DedupeKey+":work").Scan(&workID); err != nil {
		t.Fatal(err)
	}
	for _, call := range links.calls {
		if call["runId"] == workID {
			token = call["resultToken"].(string)
		}
	}
	reportInCase(t, s, links, WorkerRun{ID: workID}, token, rep)
	if strings.Join(sent, " ") != "-100777" {
		t.Fatalf("sent %v", sent)
	}
}
