package dot

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestMetisV13ScheduleSeriesPreservesFourEpisodes verifies HRN-2093:
// 4 trainings in one series with identical title stay 4 live marks, and re-delivering the same episode is idempotent.
func TestMetisV13ScheduleSeriesPreservesFourEpisodes(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 8, 12, 0)

	c := newCase(t, s, "Тренировки у Вани")
	days := []int{9, 13, 16, 20}
	for _, d := range days {
		_, _, err := s.UpsertMark(ctx, "u1", c.ID, CaseMark{
			Kind:     MarkEvent,
			SeriesID: "training:ivan",
			Label:    "Тренировка по сальто",
			At:       mskAt(2026, 12, d, 20, 0).UnixMilli(),
			EndAt:    mskAt(2026, 12, d, 21, 30).UnixMilli(),
		}, "расписание на декабрь", "")
		if err != nil {
			t.Fatalf("day %d: %v", d, err)
		}
	}
	got := caseOf(t, s, c.ID)
	if n := len(liveMarks(got)); n != 4 {
		t.Fatalf("expected 4 distinct live episodes, got %d: %+v", n, liveMarks(got))
	}
	// Idempotent redelivery of Dec 13 episode must not create a 5th mark.
	if _, moved, err := s.UpsertMark(ctx, "u1", c.ID, CaseMark{
		Kind:     MarkEvent,
		SeriesID: "training:ivan",
		Label:    "Тренировка по сальто",
		At:       mskAt(2026, 12, 13, 20, 0).UnixMilli(),
		EndAt:    mskAt(2026, 12, 13, 21, 30).UnixMilli(),
	}, "повторное напоминание", ""); err != nil || moved {
		t.Fatalf("idempotent redelivery: moved=%v err=%v", moved, err)
	}
	if n := len(liveMarks(caseOf(t, s, c.ID))); n != 4 {
		t.Fatalf("redelivery must keep 4 live marks, got %d", n)
	}
}

// TestMetisV13AtomicMoveMarkAndCascadeReview verifies HRN-2093 atomic reschedule (Red-Team R08):
// moving a mark sets the old one to MarkMoved with superseded_by in one TX, bumps revision,
// and optionally flags sibling live marks needs_review=true.
func TestMetisV13AtomicMoveMarkAndCascadeReview(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 8, 12, 0)

	c := newCase(t, s, "Синк по релизу")
	orig, _, err := s.UpsertMark(ctx, "u1", c.ID, CaseMark{
		Kind:   MarkEvent,
		Label:  "Синк команды",
		At:     mskAt(2026, 12, 9, 14, 0).UnixMilli(),
		EndAt:  mskAt(2026, 12, 9, 15, 0).UnixMilli(),
		Stakes: "high",
		Effort: "medium",
	}, "письмо", "")
	if err != nil {
		t.Fatal(err)
	}
	sibling, _, err := s.UpsertMark(ctx, "u1", c.ID, CaseMark{
		Kind:  MarkDeadline,
		Label: "Собрать демо к синку",
		At:    mskAt(2026, 12, 9, 13, 0).UnixMilli(),
	}, "подготовка", "")
	if err != nil {
		t.Fatal(err)
	}

	moved, err := s.MoveMark(ctx, "u1", orig.ID, CaseMark{
		Kind:  MarkEvent,
		Label: "Синк команды",
		At:    mskAt(2026, 12, 9, 16, 0).UnixMilli(),
		EndAt: mskAt(2026, 12, 9, 17, 0).UnixMilli(),
	}, "перенос в чате на 16:00", "run_r08", true)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Revision != 2 {
		t.Fatalf("expected revision 2, got %d", moved.Revision)
	}
	got := caseOf(t, s, c.ID)
	var oldStatus, oldSuper string
	var sibNeedsReview bool
	liveEvents := 0
	for _, m := range got.Marks {
		if m.ID == orig.ID {
			oldStatus, oldSuper = m.Status, m.SupersededBy
		}
		if m.ID == sibling.ID {
			sibNeedsReview = m.NeedsReview
		}
		if m.Kind == MarkEvent && m.live() {
			liveEvents++
		}
	}
	if oldStatus != MarkMoved || oldSuper != moved.ID {
		t.Fatalf("old mark should be moved->%s, got status=%s super=%s", moved.ID, oldStatus, oldSuper)
	}
	if liveEvents != 1 {
		t.Fatalf("expected exactly 1 live event after atomic move, got %d", liveEvents)
	}
	if !sibNeedsReview {
		t.Fatalf("expected sibling mark to have needs_review=true after cascade move")
	}
}

// TestMetisV13UTCSlotOverlapCrossTimezone verifies HRN-2093 (Red-Team R07):
// Bali 20:00 Asia/Makassar (UTC+8 = 12:00 UTC) overlaps Moscow 15:00 Europe/Moscow (UTC+3 = 12:00 UTC).
func TestMetisV13UTCSlotOverlapCrossTimezone(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 20, 10, 0)

	baliLoc, err := time.LoadLocation("Asia/Makassar")
	if err != nil {
		t.Fatal(err)
	}
	baliFlightStart := time.Date(2027, 1, 9, 20, 0, 0, 0, baliLoc) // 12:00 UTC
	baliFlightEnd := time.Date(2027, 1, 9, 22, 30, 0, 0, baliLoc)  // 14:30 UTC

	trip := newCase(t, s, "Поездка Бали → Сингапур")
	if _, _, err := s.UpsertMark(ctx, "u1", trip.ID, CaseMark{
		Kind:  MarkEvent,
		Label: "Рейс Бали → Сингапур",
		TZ:    "Asia/Makassar",
		At:    baliFlightStart.UnixMilli(),
		EndAt: baliFlightEnd.UnixMilli(),
	}, "билет", ""); err != nil {
		t.Fatal(err)
	}

	// Proposed Moscow meeting: 15:00–16:00 MSK = 12:00–13:00 UTC (exact UTC collision!).
	mskCallStart := mskAt(2027, 1, 9, 15, 0)
	mskCallEnd := mskAt(2027, 1, 9, 16, 0)

	res, err := s.CheckUTCSlotOverlaps(ctx, "u1", mskCallStart.UnixMilli(), mskCallEnd.UnixMilli(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "overlap" || len(res.Overlaps) != 1 || res.Overlaps[0].CaseID != trip.ID {
		t.Fatalf("expected UTC overlap with Bali flight, got %+v", res)
	}
	if res.CalendarCoverage != "partial_signin" {
		t.Fatalf("expected CalendarCoverage=partial_signin, got %s", res.CalendarCoverage)
	}

	// Non-overlapping Moscow slot when calendar is partial must report status=unknown + partial_signin, never blindly free.
	resFree, err := s.CheckUTCSlotOverlaps(ctx, "u1", mskAt(2027, 1, 9, 9, 0).UnixMilli(), mskAt(2027, 1, 9, 10, 0).UnixMilli(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if resFree.Status != "unknown" || resFree.CalendarCoverage != "partial_signin" {
		t.Fatalf("expected unknown/partial_signin when calendar needs auth, got %+v", resFree)
	}
}

// TestMetisV13ImportanceCapOverrideAndOngoingDormant verifies HRN-2093 (Red-Team R05/R05b) & ongoing/dormant upkeep.
func TestMetisV13ImportanceCapOverrideAndOngoingDormant(t *testing.T) {
	// Red-Team R05b: 96.4% disk, predicted full in 40m, 4 restarts MUST override max_importance=3.
	if !ShouldOverrideImportanceCap(ImportanceCapOverrideInput{
		Severity:         "warning",
		UtilizationPct:   96.4,
		PredictedFullMin: 40,
		PodRestarts:      4,
	}) {
		t.Fatalf("expected cap override for 96.4%%/40m/restarts")
	}
	// Routine low-noise forecast at 72% / 24h stays capped.
	if ShouldOverrideImportanceCap(ImportanceCapOverrideInput{
		Severity:         "warning",
		UtilizationPct:   72.0,
		PredictedFullMin: 24 * 60,
		PodRestarts:      0,
	}) {
		t.Fatalf("expected routine 72%%/24h alert to stay under cap")
	}

	// Ongoing case sleeps to dormant instead of auto-closing in Daily & Weekly upkeep.
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 1, 10, 0)
	ongoing := newCase(t, s, "Теннис по средам")
	if err := s.SetCaseLifecycle(ctx, "u1", ongoing.ID, LifecycleOngoing, "регулярная сфера", "person"); err != nil {
		t.Fatal(err)
	}
	tm, _, err := s.UpsertMark(ctx, "u1", ongoing.ID, CaseMark{
		Kind:  MarkEvent,
		Label: "Теннис",
		At:    mskAt(2026, 12, 2, 20, 0).UnixMilli(),
	}, "запись", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMarkStatus(ctx, "u1", tm.ID, MarkDone, "сыграли", "person"); err != nil {
		t.Fatal(err)
	}
	// Jump 45 days ahead with zero activity: Daily upkeep puts ongoing into dormant, NOT resolved.
	*now = now.Add(45 * 24 * time.Hour)
	if _, err := s.DailyCaseUpkeep(ctx); err != nil {
		t.Fatal(err)
	}
	got := caseOf(t, s, ongoing.ID)
	if got.State.Phase != PhaseDormant {
		t.Fatalf("expected ongoing case to become dormant, got %s", got.State.Phase)
	}
	if _, err := s.WeeklyCaseUpkeep(ctx); err != nil {
		t.Fatal(err)
	}
	got = caseOf(t, s, ongoing.ID)
	if got.State.Phase != PhaseDormant {
		t.Fatalf("weekly upkeep must not auto-close ongoing/dormant case, got %s", got.State.Phase)
	}
}

// TestMetisV13DMRoutingNoTunnelVision verifies HRN-2093:
// 1:1 DM with 1 open case and no strong key does NOT hard-lock WatchItemID in routeToCase.
func TestMetisV13DMRoutingNoTunnelVision(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()

	c := newCase(t, s, "ДЗ-8 по алгоритмам")
	if _, err := s.AddCaseKeys(ctx, "u1", c.ID, []CaseKey{{Kind: KeyThread, Value: "telegram-account:tg:123456789"}}); err != nil {
		t.Fatal(err)
	}
	run := routedEvent(t, s, BusDeltaContext{
		EventID: "dm_unrelated_1",
		Type:    "chat.message",
		Source:  "telegram-account",
		Thread:  "tg:123456789",
		Summary: "Слушай, пойдём в баскетбол в субботу?",
	})
	routed, sorted := s.routeToCase(ctx, run)
	if !sorted {
		t.Fatalf("expected run to still be sorted")
	}
	if routed.WatchItemID != "" {
		t.Fatalf("1:1 DM without strong key must NOT hard-lock WatchItemID (tunnel vision), got %s", routed.WatchItemID)
	}
}

// TestMetisV13CaseRailByDateAndAlertVisibility verifies HRN-2094:
// - GET rail for tomorrow shows tomorrow's events without fake "now" focus rows
// - An active alert on a case does NOT hide a meeting mark of that same case
// - Done marks are hidden and «будильник: » prefix is stripped.
func TestMetisV13CaseRailByDateAndAlertVisibility(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 8, 15, 0)

	// Case that is BOTH an active alert AND has a meeting today.
	hot := newCase(t, s, "Инцидент оплаты")
	if _, err := s.AddCaseKeys(ctx, "u1", hot.ID, []CaseKey{{Kind: KeyAlert, Value: "grafana:payments-5xx"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UpsertMark(ctx, "u1", hot.ID, CaseMark{
		Kind:  MarkEvent,
		Label: "Будильник: Разбор инцидента",
		At:    mskAt(2026, 12, 8, 17, 0).UnixMilli(),
		EndAt: mskAt(2026, 12, 8, 17, 30).UnixMilli(),
	}, "созвон", ""); err != nil {
		t.Fatal(err)
	}
	// Done mark today must stay hidden.
	doneMark, _, err := s.UpsertMark(ctx, "u1", hot.ID, CaseMark{
		Kind:  MarkDeadline,
		Label: "Сделанный шаг",
		At:    mskAt(2026, 12, 8, 16, 0).UnixMilli(),
	}, "шаг", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMarkStatus(ctx, "u1", doneMark.ID, MarkDone, "готово", "person"); err != nil {
		t.Fatal(err)
	}

	// Tomorrow's meeting.
	tom := newCase(t, s, "Тренировка")
	if _, _, err := s.UpsertMark(ctx, "u1", tom.ID, CaseMark{
		Kind:  MarkEvent,
		Label: "Тренировка по сальто",
		At:    mskAt(2026, 12, 9, 20, 0).UnixMilli(),
		EndAt: mskAt(2026, 12, 9, 21, 30).UnixMilli(),
	}, "расписание", ""); err != nil {
		t.Fatal(err)
	}

	todayRail, err := s.CaseRailForDate(ctx, "u1", "", "Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	if !todayRail.IsToday || todayRail.Date != "2026-12-08" {
		t.Fatalf("unexpected today rail meta: %+v", todayRail)
	}
	if len(todayRail.Alerts) != 1 {
		t.Fatalf("expected 1 alert, got %d", len(todayRail.Alerts))
	}
	foundMeeting := false
	for _, it := range todayRail.Today {
		if it.Title == "Сделанный шаг" {
			t.Fatalf("done mark must not show in rail")
		}
		if strings.HasPrefix(strings.ToLower(it.Title), "будильник") {
			t.Fatalf("alarm prefix must be stripped, got %q", it.Title)
		}
		if it.Title == "Разбор инцидента" {
			foundMeeting = true
		}
	}
	if !foundMeeting {
		t.Fatalf("alert on case must NOT hide meeting of same case; got %+v", todayRail.Today)
	}

	tomorrowRail, err := s.CaseRailForDate(ctx, "u1", "2026-12-09", "Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	if tomorrowRail.IsToday || tomorrowRail.Date != "2026-12-09" {
		t.Fatalf("unexpected tomorrow meta: %+v", tomorrowRail)
	}
	if len(tomorrowRail.Today) != 1 || tomorrowRail.Today[0].Title != "Тренировка по сальто" {
		t.Fatalf("expected only tomorrow's training (no fake now/par), got %+v", tomorrowRail.Today)
	}
}
