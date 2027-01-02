package dot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAlertOf(t *testing.T) {
	for _, c := range []struct {
		text, key, state string
		resolved, ok     bool
	}{
		{"🔴 ArgoCD ingest-prod · crit · Degraded since 03:00, sync ok", "argo:ingest-prod", "Degraded", false, true},
		{"🔴 ArgoCD ingest-prod · crit · Degraded since 03:00, sync ok\nhttps://argo.example.com/applications/ingest-prod", "argo:ingest-prod", "Degraded", false, true},
		{"✅ ArgoCD ingest-prod · Healthy, sync ok", "argo:ingest-prod", "Healthy", true, true},
		{"ArgoCD: payments-api OutOfSync", "argo:payments-api", "OutOfSync", false, true},
		{"[FIRING:2] Disk almost full (db-1)", "grafana:disk almost full", "", false, true},
		{"[RESOLVED] Disk almost full (db-1)", "grafana:disk almost full", "resolved", true, true},
		{"Radar: pod restarting prod/checkout-7f9 CrashLoopBackOff", "radar:prod/checkout-7f9", "", false, true},
		{"PostHog alert: «Signups dropped» fired", "posthog:signups dropped", "", false, true},
		{"обсудили argo в среду, ничего не горит", "", "", false, false},
		{"привет, как дела", "", "", false, false},
	} {
		a, ok := alertOf(c.text)
		if ok != c.ok || a.Key != c.key || a.Resolved != c.resolved || (c.state != "" && !strings.EqualFold(a.State, c.state)) {
			t.Errorf("%q: %+v %v", c.text, a, ok)
		}
	}
}

// 06.12 03:09–03:14: a bot sent the same Argo alert three times in a private chat and Metis made three cards. The
// repeats go into the first one's case without a model and update its one card; the recovery closes the case.
func TestRepeatedAlertIsOneCaseOneCard(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	alertAt := func(id, at, text string) BusDeltaContext {
		return BusDeltaContext{EventID: id, Type: "chat.message", Source: "tgaccount", Thread: "500000001", Actor: "releaser_bot",
			At: at, Facts: map[string]string{"chat": "private", "text": text}}
	}
	text := "🔴 ArgoCD ingest-prod · crit · Degraded since 03:00, sync ok"
	*now = time.Date(2026, 12, 6, 0, 9, 30, 0, time.UTC)
	run, token := sortInCase(t, s, links, now, alertAt("tg:1171111", "2026-12-06T00:09:10Z", text))
	if run.WatchItemID == "" {
		t.Fatal("the first alert opens a case the sorting runs inside")
	}
	caseID := run.WatchItemID
	msg := reportInCase(t, s, links, run, token, WorkerReport{Body: "ingest-prod в Argo деградировал с 03:00.", Importance: 4,
		ImportanceWhy: "прод деградировал", RoutineArtifacts: checkedFeedArtifacts("Проверь ingest-prod в Argo")})
	if msg == nil || msg.WatchItemID != caseID {
		t.Fatalf("card %+v", msg)
	}
	for i, at := range []string{"2026-12-06T00:11:40Z", "2026-12-06T00:14:05Z"} {
		*now = time.Date(2026, 12, 6, 0, 12+3*i, 0, 0, time.UTC)
		r := routedEvent(t, s, alertAt([]string{"tg:1171115", "tg:1171119"}[i], at, text))
		if err := s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		var st, reason string
		_ = s.d.DB.QueryRow(ctx, `SELECT status, skip_reason FROM dot_worker_runs WHERE id = ?`, r.ID).Scan(&st, &reason)
		for j, op := range links.ops {
			if op != "agents.status" && links.calls[j]["runId"] == r.ID {
				t.Fatalf("a repeat started a sorting: %s", op)
			}
		}
		if st != RunSkipped || reason != "case_alert_repeat:"+caseID {
			t.Fatalf("repeat %d: %s %s", i, st, reason)
		}
	}
	// The single card shows the latest update, but both occurrences must
	// be present in the history. Check what the database actually stored.
	log, err := s.CaseLog(ctx, "u1", caseID, 100)
	if err != nil {
		t.Fatal(err)
	}
	var repeats []string
	for _, line := range log {
		if line.Kind == "repeat" {
			repeats = append(repeats, line.Summary)
		}
	}
	if len(repeats) != 2 || repeats[0] != "повторилось в 03:11, всё ещё Degraded." || repeats[1] != "повторилось в 03:14, всё ещё Degraded." {
		t.Fatalf("unexpected repeat history: %q", repeats)
	}
	cards := cardsOf(t, s, caseID)
	if len(cards) != 1 {
		t.Fatalf("cards %v", cards)
	}
	var body string
	_ = s.d.DB.QueryRow(ctx, `SELECT body FROM dot_messages WHERE id = ?`, cards[0]).Scan(&body)
	if !strings.Contains(body, "Повторилось в 03:14, всё ещё Degraded.") || strings.Contains(body, "03:11") {
		t.Fatalf("card body %q", body)
	}
	var n int
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_messages WHERE user_id = 'u1' AND role = ?`, RoleDot).Scan(&n)
	if n != 1 {
		t.Fatalf("feed messages %d", n)
	}
	// Recovery closes the case and says so on the same card.
	*now = time.Date(2026, 12, 6, 0, 31, 0, 0, time.UTC)
	r := routedEvent(t, s, alertAt("tg:1171140", "2026-12-06T00:30:00Z", "✅ ArgoCD ingest-prod · Healthy, sync ok"))
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var reason string
	_ = s.d.DB.QueryRow(ctx, `SELECT skip_reason FROM dot_worker_runs WHERE id = ?`, r.ID).Scan(&reason)
	c := caseOf(t, s, caseID)
	if reason != "case_alert_resolved:"+caseID || c.State.Phase != PhaseResolved {
		t.Fatalf("recovery: %s %+v", reason, c.State)
	}
	_ = s.d.DB.QueryRow(ctx, `SELECT body FROM dot_messages WHERE id = ?`, cards[0]).Scan(&body)
	if !strings.Contains(body, "Восстановилось в 03:30.") || strings.Contains(body, "Повторилось") {
		t.Fatalf("card after recovery %q", body)
	}
	// The next fire of the same app is a new case: the old one is closed.
	*now = time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)
	r2, _ := sortInCase(t, s, links, now, alertAt("tg:1172000", "2026-12-06T05:00:00Z", text))
	if r2.WatchItemID == "" || r2.WatchItemID == caseID {
		t.Fatalf("a new fire after the recovery: %q", r2.WatchItemID)
	}
}

func grafanaChange(id, at, state, name string) BusDeltaContext {
	summary := "annotation.new · " + name
	return BusDeltaContext{EventID: id, Type: "feed.item", Source: "mcp:conn_g", Connection: "conn_g", Ext: "annotation.new:" + id, At: at,
		Summary: summary, Facts: map[string]string{"mode": "digest", "newState": state, "summary": summary, "trigger": "annotation.new"}}
}

func skipOf(t *testing.T, s *Service, run WorkerRun) string {
	t.Helper()
	if err := s.DispatchQueued(context.Background()); err != nil {
		t.Fatal(err)
	}
	var st, reason string
	_ = s.d.DB.QueryRow(context.Background(), `SELECT status, skip_reason FROM dot_worker_runs WHERE id = ?`, run.ID).Scan(&st, &reason)
	if st != RunSkipped {
		return st
	}
	return reason
}

// 10.12 14:03–14:17: one Grafana alert flapped and Metis made two cards about it in a quarter of an hour.
func TestFlappingMonitoringAlertIsOneCaseOneCard(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	name := "Systemd unit failed design-backup.service runner-2"
	at := func(min int) string {
		*now = time.Date(2026, 12, 10, 11, min, 30, 0, time.UTC)
		return now.Add(-20 * time.Second).Format(time.RFC3339)
	}
	if got := skipOf(t, s, routedEvent(t, s, grafanaChange("g0", at(1), "Pending", name))); got != "alert_pending" {
		t.Fatalf("pending: %s", got)
	}
	if got := skipOf(t, s, routedEvent(t, s, grafanaChange("g1", at(2), "Normal (MissingSeries)", name))); got != "alert_normal" {
		t.Fatalf("a recovery of nothing known: %s", got)
	}
	run, token := sortInCase(t, s, links, now, grafanaChange("g2", at(3), "Alerting", name))
	caseID := run.WatchItemID
	if caseID == "" {
		t.Fatal("no case")
	}
	if msg := reportInCase(t, s, links, run, token, WorkerReport{Body: "Grafana: бэкап дизайна не прошёл.", Importance: 4,
		ImportanceWhy: "копии не идут", RoutineArtifacts: checkedFeedArtifacts("Выбери день починки")}); msg == nil {
		t.Fatal("no card")
	}
	for i, state := range []string{"Normal (MissingSeries)", "Alerting", "Normal", "Alerting"} {
		got := skipOf(t, s, routedEvent(t, s, grafanaChange(fmt.Sprint("g", 10+i), at(13+2*i), state, name)))
		want := "case_alert_repeat:" + caseID
		if strings.HasPrefix(state, "Normal") {
			want = "case_alert_resolved:" + caseID
		}
		if got != want {
			t.Fatalf("%d %s: %s, want %s", i, state, got, want)
		}
		if cards := cardsOf(t, s, caseID); len(cards) != 1 {
			t.Fatalf("%d %s: cards %v", i, state, cards)
		}
	}
	if c := caseOf(t, s, caseID); c.State.Phase != PhaseOpen || c.State.Attention == AttnClosed {
		t.Fatalf("a burning alert's case is closed: %s %s", c.State.Phase, c.State.Attention)
	}
	// Another machine is another alert.
	if got := skipOf(t, s, routedEvent(t, s, grafanaChange("g20", at(25), "Normal", "Systemd unit failed design-backup.service runner-4"))); got != "alert_normal" {
		t.Fatalf("another host: %s", got)
	}
	// What the person dismissed does not come back.
	if err := s.SetCasePhase(ctx, "u1", caseID, PhaseCancelled, "", "человек: неактуально", "person", 0); err != nil {
		t.Fatal(err)
	}
	if got := skipOf(t, s, routedEvent(t, s, grafanaChange("g21", at(40), "Alerting", name))); got != "case_alert_dismissed:"+caseID {
		t.Fatalf("dismissed: %s", got)
	}
}

// A repeat is skipped only when somebody looked at the alert: a first sorting that failed must not swallow it.
func TestRepeatOfAnUnreadAlertIsSorted(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	*now = time.Date(2026, 12, 10, 11, 3, 30, 0, time.UTC)
	first, _ := sortInCase(t, s, links, now, grafanaChange("f1", now.Add(-20*time.Second).Format(time.RFC3339), "Alerting", "Disk full web-1"))
	_, _ = s.d.DB.Exec(context.Background(), `UPDATE dot_worker_runs SET status = 'attention' WHERE id = ?`, first.ID)
	*now = now.Add(10 * time.Minute)
	again, _ := sortInCase(t, s, links, now, grafanaChange("f2", now.Add(-20*time.Second).Format(time.RFC3339), "Alerting", "Disk full web-1"))
	if again.WatchItemID != first.WatchItemID {
		t.Fatalf("case %q, want %q", again.WatchItemID, first.WatchItemID)
	}
}

func TestMonitoringAlertNames(t *testing.T) {
	key := func(name string) (string, string) {
		a, _, ok := alertOfEvent(grafanaChange("x", "", "Alerting", name))
		if !ok {
			t.Fatalf("not an alert: %s", name)
		}
		return a.Key, a.Label
	}
	a, label := key("Money runs out alertname Money runs out server web-1 severity critical - A 131.5 C 1")
	b, _ := key("Money runs out alertname Money runs out server web-1 severity critical - A 12 C 1")
	c, _ := key("Money runs out alertname Money runs out server web-2 severity critical - A 12 C 1")
	if a != b || a == c || label != "Money runs out" {
		t.Fatalf("%q %q %q label %q", a, b, c, label)
	}
	e := grafanaChange("x", "", "Alerting", "")
	e.Summary, e.Facts["summary"] = "annotation.new", "annotation.new"
	if _, _, ok := alertOfEvent(e); ok {
		t.Fatal("a nameless mark is no alert")
	}
}

// 10.12: the card told the person to check a failed backup themselves. Metis takes it up, and no key or address of a
// tracker is needed for that.
func TestBreakageWithoutTaskStartsAChat(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	*now = time.Date(2026, 12, 10, 11, 3, 30, 0, time.UTC)
	run, token := sortInCase(t, s, links, now, grafanaChange("b1", now.Add(-20*time.Second).Format(time.RFC3339), "Alerting", "Backup failed web-1"))
	arts := checkedFeedArtifacts("")
	arts[0] = map[string]any{"kind": "dot_feed", "source": "https://chat.example.com/source", "at": "2026-12-10T11:03:00Z"}
	msg := reportInCase(t, s, links, run, token, WorkerReport{Body: "Бэкап web-1 не идёт. Взялся чинить: копии отвергает сервер.", Importance: 5,
		ImportanceWhy: "копий нет", AutoStartTask: true, RoutineArtifacts: arts})
	if msg == nil || len(msg.Actions) != 1 || msg.Actions[0].Kind != "start_task" || !msg.Actions[0].Done {
		t.Fatalf("message %+v", msg)
	}
	if strings.Contains(msg.Body, "Нужно починить") {
		t.Fatalf("the claim of a started chat was dropped: %s", msg.Body)
	}
}
