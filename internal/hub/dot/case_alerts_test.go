package dot

import (
	"context"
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
