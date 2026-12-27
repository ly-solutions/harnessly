package dot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// the header said «Слежу за 0 источниками» to a person whose messenger sends events by itself.
func TestWatchedSourcesCountsWhatSendsEvents(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := s.d.DB.Exec(ctx, q, a...); err != nil {
			t.Fatal(err)
		}
	}
	trigger := func(owner, source, conn, typ, mode string, last time.Time) {
		exec(`INSERT INTO bus_triggers (owner_id, source, connection, type, mode, seen, first_at, last_at, updated_at) VALUES (?,?,?,?,?,1,?,?,?)`,
			owner, source, conn, typ, mode, last.UnixMilli(), last.UnixMilli(), last.UnixMilli())
	}
	source := func(id, conn string, on int) {
		exec(`INSERT INTO sources (id, connection_id, owner_id, enabled, created_at, updated_at) VALUES (?,?,?,?,1,1)`, id, conn, "u1", on)
	}
	trigger("u1", "telegram-account", "cx1", "chat.message", eventbus.ModeAgent, *now)
	trigger("u1", "telegram-account", "cx1", "chat.edited", eventbus.ModeDigest, *now)
	trigger("u1", "gitlab", "", "mr.opened", eventbus.ModeNotify, *now)
	trigger("u1", "imap", "cx2", "mail.new", eventbus.ModeOff, *now)
	trigger("u1", "imap", "cx3", "mail.new", eventbus.ModeDigest, now.Add(-60*24*time.Hour)) // its connection is gone
	trigger("u1", "harnessly", "", "schedule.fired", eventbus.ModeDigest, *now)
	trigger("u2", "gitlab", "cx9", "mr.opened", eventbus.ModeDigest, *now)
	source("s1", "conn_a", 1)
	source("s2", "conn_a", 0)
	source("s3", "conn_b", 0)
	trigger("u1", "mcp:conn_b", "conn_b", "deal.new", eventbus.ModeDigest, *now) // its poll is switched off
	if n, err := s.watchedSources(ctx, "u1"); err != nil || n != 3 {
		t.Fatalf("%d sources, %v", n, err)
	}
}

// «Сейчас важно» listed what nobody touched since its deadline weeks ago, the same thing twice, and cut the rest
// without a word.
func TestFocusLeavesOutOutdatedAndDoubles(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	start := *now
	wait := func(title string, due time.Time) string {
		c := newCase(t, s, title)
		if err := s.setAttention(ctx, "u1", c.ID, AttnWaitsMe, "ждут: "+title, 0, "agent", ""); err != nil {
			t.Fatal(err)
		}
		if !due.IsZero() {
			if _, _, err := s.UpsertMark(ctx, "u1", c.ID, CaseMark{Kind: MarkDeadline, Label: "срок " + title, At: due.UnixMilli()}, "", ""); err != nil {
				t.Fatal(err)
			}
		}
		return c.ID
	}
	old := wait("Старый отчёт", start.Add(time.Hour))
	*now = start.Add(20 * 24 * time.Hour)
	first := wait("Оплата сервера", now.Add(2*time.Hour))
	double := wait("«Оплата  сервера»", now.Add(5*time.Hour))
	late := wait("Ответ Олегу", now.Add(-time.Hour))
	for _, title := range []string{"А", "Б", "В", "Г", "Д", "Е", "Ж"} {
		wait("Дело "+title, time.Time{})
	}
	f, err := s.CaseFocus(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Items) != FocusMax || f.More != 2 || f.Items[0].CaseID != late || f.Items[1].CaseID != first {
		t.Fatalf("%d lines, %d more, %+v", len(f.Items), f.More, f.Items)
	}
	for _, it := range f.Items {
		if it.CaseID == old || it.CaseID == double {
			t.Errorf("%q is in the list", it.Title)
		}
	}
	// It moved again: it matters again.
	if err := s.setAttention(ctx, "u1", old, AttnWaitsMe, "спросили ещё раз", 0, "agent", ""); err != nil {
		t.Fatal(err)
	}
	if f, _ = s.CaseFocus(ctx, "u1"); f.Items[0].CaseID != old {
		t.Fatalf("a moved case is still hidden: %+v", f.Items[0])
	}
}

func TestActionOfACardIsAButton(t *testing.T) {
	meta := dotreport.Metadata{Action: "Оплати сервер до 16 декабря", Source: "https://pay.example.com/1", At: "2026-12-07T10:00:00Z"}
	got := withNextStep(nil, meta)
	if len(got) != 1 || got[0].Kind != KindNextStep || got[0].Label != meta.Action || got[0].Payload != meta.Source || !got[0].Primary {
		t.Fatalf("%+v", got)
	}
	// The words stay in the body for Telegram and the digest.
	if body := formatFeedBodyWithFallback("Счёт выставлен.", meta, ""); !strings.Contains(body, "\n\n"+meta.Action+"\n\n_Откуда:") {
		t.Fatalf("body %q", body)
	}
	meta.Source = ""
	if got = withNextStep(nil, meta); got[0].Payload != "" {
		t.Fatalf("a link out of nowhere: %+v", got)
	}
	draft := []ActionButton{{ID: "send_tg", Kind: "send_tg", Primary: true}, {ID: "edit_draft", Kind: "edit"}}
	if got = withNextStep(draft, meta); len(got) != 2 {
		t.Fatalf("a draft has its own button: %+v", got)
	}
	if got = withNextStep(nil, dotreport.Metadata{}); len(got) != 0 {
		t.Fatalf("no action, no button: %+v", got)
	}
}

// A new event of a case brings a new link: the card is still edited in place.
func TestNextStepLinkDoesNotMakeANewCard(t *testing.T) {
	old := Message{Body: "а", Actions: []ActionButton{{ID: KindNextStep, Kind: KindNextStep, Payload: "https://a.example/1"}}}
	m := Message{Body: "б", Actions: []ActionButton{{ID: KindNextStep, Kind: KindNextStep, Payload: "https://a.example/2"}}}
	if protectCaseActions(old, &m) {
		t.Fatal("a new card for a new link")
	}
}
