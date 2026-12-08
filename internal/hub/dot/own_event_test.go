package dot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

func chatBus(owner string, mine bool, facts map[string]string) eventbus.Event {
	return eventbus.Event{Owner: owner, Type: "chat.message", Source: "telegram-account", Connection: "c1", Actor: "me", Mine: mine,
		Thread: "tg:-5080026710", Ext: "-5080026710:1171094", Facts: facts, At: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
		ID: "ev1", Via: []string{eventbus.ViaConnector}}
}

func TestEventsAboutAMessageWakeNoWorker(t *testing.T) {
	for _, typ := range []string{"chat.edited", "chat.poll", "chat.reaction", "chat.deleted", "chat.pinned", "chat.read"} {
		e := chatBus("u1", true, map[string]string{"chat": "group"})
		e.Type = typ
		if allow, _, _, reason := ShouldIngestBusEvent(e); allow || reason != "skipped_message_event" {
			t.Fatalf("%s: %v %s", typ, allow, reason)
		}
	}
}

func TestMessageSentByMetisIsNotNews(t *testing.T) {
	e := chatBus("u1", true, map[string]string{"chat": "private", "sent_by": "metis"})
	if allow, _, _, reason := ShouldIngestBusEvent(e); allow || reason != "skipped_sent_by_metis" {
		t.Fatalf("%v %s", allow, reason)
	}
}

// Own messages in a group and Saved Messages reach the worker as the person's own.
func TestOwnGroupMessageIsIngestedOnItsOwn(t *testing.T) {
	for name, facts := range map[string]map[string]string{
		"group": {"chat": "group", "signals": "none"},
		"saved": {"chat": "saved", "signals": "none"},
		"bot":   {"chat": "private", "bot": "true", "signals": "none"},
	} {
		e := chatBus("u1", true, facts)
		allow, kind, key, reason := ShouldIngestBusEvent(e)
		if !allow || kind != SourceOwn || key != "bus:telegram-account:msg:-5080026710:1171094" {
			t.Fatalf("%s: %v %s %s %s", name, allow, kind, key, reason)
		}
	}
}

func TestAuthorshipLead(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	own := BusDeltaContext{EventID: "e", Type: "chat.message", Mine: true, At: "2026-12-05T10:00:00Z",
		Facts: map[string]string{"chat": "group", "chat_name": "Acme C-Level"}}
	got := authorshipLead(own, "Виктор", now)
	for _, want := range []string{"Это написал сам Виктор", "в чате «Acme C-Level»", "13:00 МСК", "«Виктор (сам)»", "на «ты»", "harnessly:metis"} {
		if !strings.Contains(got, want) {
			t.Fatalf("own lead lacks %q: %s", want, got)
		}
	}
	if !strings.HasPrefix(got, "Это написал сам Виктор") {
		t.Fatalf("the lead is the first line: %s", got)
	}
	saved := own
	saved.Facts = map[string]string{"chat": "saved"}
	if got := authorshipLead(saved, "Виктор", now); !strings.Contains(got, "«Избранном»") {
		t.Fatalf("saved: %s", got)
	}
	sent := own
	sent.Facts = map[string]string{"chat": "private", "chat_name": "Рома", "sent_by": "metis"}
	got = authorshipLead(sent, "Виктор", now)
	if !strings.Contains(got, "отправил ты сам (Метис) от имени владельца (Виктор)") || !strings.Contains(got, "не новое событие") || strings.Contains(got, "Это написал сам") {
		t.Fatalf("sent by Metis: %s", got)
	}
	other := BusDeltaContext{EventID: "e", Type: "chat.message", Actor: "Рома", At: "2026-12-05T10:00:00Z", Facts: map[string]string{"chat": "private", "chat_name": "Рома"}}
	if got := authorshipLead(other, "Виктор", now); !strings.Contains(got, "не Виктор, а Рома") {
		t.Fatalf("somebody else: %s", got)
	}
	if got := authorshipLead(BusDeltaContext{Type: "mail.received", Mine: true}, "Виктор", now); got != "" {
		t.Fatalf("no message: %q", got)
	}
	if got := authorshipLead(own, "", now); !strings.Contains(got, "сам человек") {
		t.Fatalf("no name: %s", got)
	}
}

func TestOwnTyped(t *testing.T) {
	if !ownTyped(BusDeltaContext{Type: "chat.message", Mine: true}) {
		t.Fatal("typed")
	}
	if ownTyped(BusDeltaContext{Type: "chat.message", Mine: true, Facts: map[string]string{"sent_by": "metis"}}) {
		t.Fatal("sent by Metis")
	}
	if ownTyped(BusDeltaContext{Type: "chat.message"}) || ownTyped(BusDeltaContext{Type: "mail.sent", Mine: true}) {
		t.Fatal("others'")
	}
}

// The worker's prompt starts its event with who wrote it and carries the text from the sealed journal.
func TestWorkerPromptTellsAnOwnMessage(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	if _, err := s.d.DB.Exec(ctx, `UPDATE users SET name = ? WHERE id = ?`, "Виктор Иванов", "u1"); err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New(s.d.DB, nil, s.d.Now)
	bus.SetContentKey([]byte("master-key-of-the-hub-for-tests-0123456789"))
	s.d.Bus = bus
	e := chatBus("u1", true, map[string]string{"chat": "group", "chat_name": "Acme C-Level"})
	e.Content = "План: Бали с 27.12, 9 или 10.01 в Сингапур на 4–5 дней, потом Москва"
	got, _, err := bus.Append(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	ev := busDeltaOf(got)
	run, _ := caseRun(t, s, ev, SourceOwn)
	prompt := s.buildWorkerPrompt(run)
	lead := "Это написал сам Виктор"
	i, j := strings.Index(prompt, lead), strings.Index(prompt, "(delta):")
	if i < 0 || j < 0 || i < j || !strings.Contains(prompt, "Сингапур на 4–5 дней") || !strings.Contains(prompt, "Текст события") {
		t.Fatalf("prompt: %s", prompt)
	}
	// The sent-by-Metis message is told apart.
	e2 := chatBus("u1", true, map[string]string{"chat": "private", "sent_by": "metis", "chat_name": "Рома"})
	e2.Ext = "7:9"
	e2.Content = "Скинул отчёт"
	got2, _, err := bus.Append(ctx, e2)
	if err != nil {
		t.Fatal(err)
	}
	run2, _ := caseRun(t, s, busDeltaOf(got2), SourceOwn)
	if p := s.buildWorkerPrompt(run2); !strings.Contains(p, "отправил ты сам (Метис) от имени владельца (Виктор)") {
		t.Fatalf("sent by Metis: %s", p)
	}
	// The text of the events that are not messages is not read.
	if s.eventText(ctx, "u1", "no-such-event") != "" {
		t.Fatal("unknown event")
	}
}

func TestFeedPolicyOfAnOwnMessageRefusesThirdPerson(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	if _, err := s.d.DB.Exec(ctx, `UPDATE users SET name = ? WHERE id = ?`, "Виктор Иванов", "u1"); err != nil {
		t.Fatal(err)
	}
	run, _ := caseRun(t, s, BusDeltaContext{EventID: "e9", Type: "chat.message", Source: "telegram-account", Mine: true, Thread: "tg:1",
		Facts: map[string]string{"chat": "group"}}, SourceOwn)
	policy, ok := feedPolicy(run, s.d.Now())
	if !ok {
		t.Fatal("policy")
	}
	s.markOwnPolicy(ctx, run, policy)
	if !policy.Own || policy.Person != "Виктор" {
		t.Fatalf("%+v", policy)
	}
	_, problems := dotreport.Inspect(*policy, dotreport.Report{Summary: "Виктор пообещал Роме отчёт"})
	if len(problems) == 0 || !strings.Contains(strings.Join(problems, " "), "третьем лице") {
		t.Fatalf("%v", problems)
	}
	// A typed message by somebody else, and the message Metis sent, do not get the check.
	for _, ev := range []BusDeltaContext{
		{EventID: "e1", Type: "chat.message", Source: "telegram-account", Actor: "Рома", Thread: "tg:1"},
		{EventID: "e2", Type: "chat.message", Source: "telegram-account", Mine: true, Thread: "tg:2", Facts: map[string]string{"sent_by": "metis"}},
	} {
		run, _ := caseRun(t, s, ev, SourceExternal)
		p, _ := feedPolicy(run, s.d.Now())
		s.markOwnPolicy(ctx, run, p)
		if p.Own {
			t.Fatalf("%+v", ev)
		}
	}
}
