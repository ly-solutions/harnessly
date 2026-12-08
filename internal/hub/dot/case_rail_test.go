package dot

import (
	"context"
	"testing"
	"time"
)

func TestCaseRailAlertsSnoozeAndDismiss(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 8, 18, 42)

	al1 := newCase(t, s, "Не входят на acme.example")
	if _, err := s.AddCaseKeys(ctx, "u1", al1.ID, []CaseKey{{Kind: KeyAlert, Value: "grafana:login-5xx"}}); err != nil {
		t.Fatal(err)
	}
	al2 := newCase(t, s, "Админку shop-admin правят по кругу")
	if _, err := s.AddCaseKeys(ctx, "u1", al2.ID, []CaseKey{{Kind: KeyAlert, Value: "argo:shop-admin"}}); err != nil {
		t.Fatal(err)
	}

	rail, err := s.CaseRail(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rail.Alerts) != 2 {
		t.Fatalf("expected 2 alerts, got %d", len(rail.Alerts))
	}

	// Snooze al1 for 1 hour: it disappears until that time, then comes back.
	until := now.Add(time.Hour).UnixMilli()
	if err := s.SnoozeAttention(ctx, "u1", al1.ID, until); err != nil {
		t.Fatal(err)
	}
	rail, err = s.CaseRail(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rail.Alerts) != 1 || rail.Alerts[0].CaseID != al2.ID {
		t.Fatalf("expected only al2 while al1 is snoozed, got %+v", rail.Alerts)
	}

	// Advance past snooze: al1 burns again.
	*now = now.Add(65 * time.Minute)
	rail, err = s.CaseRail(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rail.Alerts) != 2 {
		t.Fatalf("expected snoozed alert to return after until, got %d", len(rail.Alerts))
	}

	// Dismiss al2 as «Не важно»: it stays hidden permanently.
	if err := s.DismissAttention(ctx, "u1", al2.ID, "not_alert"); err != nil {
		t.Fatal(err)
	}
	rail, err = s.CaseRail(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rail.Alerts) != 1 || rail.Alerts[0].CaseID != al1.ID {
		t.Fatalf("expected dismissed alert to stay gone, got %+v", rail.Alerts)
	}
}

func TestCaseRailTodayTimelineAndFocus(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 8, 18, 42)

	// Past meeting with member and join link.
	pastMeet := newCase(t, s, "Стендап")
	if _, _, err := s.UpsertMark(ctx, "u1", pastMeet.ID, CaseMark{
		Kind:  MarkEvent,
		Label: "Стендап",
		At:    mskAt(2026, 12, 8, 11, 30).UnixMilli(),
		EndAt: mskAt(2026, 12, 8, 11, 45).UnixMilli(),
	}, "встреча", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertCaseMember(ctx, "u1", pastMeet.ID, CaseMember{PersonRef: "@petr_k", Name: "Пётр", Role: RoleParticipant, Via: "бэкенд · Acme"}); err != nil {
		t.Fatal(err)
	}

	// Upcoming meeting with Google Meet link.
	nextMeet := newCase(t, s, "Встреча с JOHN")
	if _, _, err := s.UpsertMark(ctx, "u1", nextMeet.ID, CaseMark{
		Kind:  MarkEvent,
		Label: "Встреча с JOHN",
		At:    mskAt(2026, 12, 8, 19, 30).UnixMilli(),
		EndAt: mskAt(2026, 12, 8, 20, 0).UnixMilli(),
	}, "встреча", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddCaseKeys(ctx, "u1", nextMeet.ID, []CaseKey{{Kind: KeyURL, Value: "https://meet.google.com/abc-defg-hij"}}); err != nil {
		t.Fatal(err)
	}

	// Two focus cases without exact slots → one becomes `now`, the second `par`.
	f1 := newCase(t, s, "Возврат 0c7e9b29")
	if err := s.setAttention(ctx, "u1", f1.ID, AttnWaitsMe, "Проверить аннуляцию билета", 0, "agent", ""); err != nil {
		t.Fatal(err)
	}
	f2 := newCase(t, s, "Ответ партнёру ЛУЧ")
	if err := s.setAttention(ctx, "u1", f2.ID, AttnWaitsMe, "Черновик готов", 0, "agent", ""); err != nil {
		t.Fatal(err)
	}

	rail, err := s.CaseRail(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rail.Today) != 4 {
		t.Fatalf("expected 4 today items, got %d: %+v", len(rail.Today), rail.Today)
	}
	if rail.Today[0].Title != "Стендап" || !rail.Today[0].Past || len(rail.Today[0].People) != 1 {
		t.Fatalf("unexpected first item: %+v", rail.Today[0])
	}
	if rail.Today[1].Kind != "now" || rail.Today[2].Kind != "par" {
		t.Fatalf("expected now then par in the middle, got %s and %s", rail.Today[1].Kind, rail.Today[2].Kind)
	}
	if rail.Today[3].Title != "Встреча с JOHN" || rail.Today[3].Past || rail.Today[3].Link == nil || rail.Today[3].Link.Provider != "Google Meet" {
		t.Fatalf("unexpected upcoming meeting: %+v", rail.Today[3])
	}
}
