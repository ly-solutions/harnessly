package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

// feedbackCard makes a sorted event's run with its verdict and the card it put in the feed.
func feedbackCard(t *testing.T, s *Service, n int, thread, arm string, p float64, importance int) string {
	t.Helper()
	ctx := context.Background()
	key := fmt.Sprintf("ev%d", n)
	e, _ := json.Marshal(BusDeltaContext{EventID: key, Type: "chat.message", Source: "telegram-account", Connection: "conn_tg", Thread: thread})
	r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:"+key, "", string(e))
	if err != nil {
		t.Fatal(err)
	}
	v, _ := json.Marshal(FilterVerdict{Arm: arm, P: p, Passed: true})
	chat := "tab-" + key
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET conversation_id = ?, filter_verdict = ?, status = ? WHERE id = ?`, chat, string(v), RunDone, r.ID); err != nil {
		t.Fatal(err)
	}
	id := "msg-" + key
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_messages (id, user_id, role, body, worker_chat_id, importance, created_at) VALUES (?, 'u1', 'dot', 'карточка', ?, ?, ?)`,
		id, chat, importance, s.d.Now().UnixMilli()+int64(n)); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFeedbackIsKeptAsLabellingAndNeverDeleted(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	id := feedbackCard(t, s, 1, "tg:-100", dotsignal.ArmChat, 0.42, 3)
	if _, err := s.SetFeedback(ctx, "u1", id, "bad", ""); err == nil {
		t.Fatal("an unknown reason was taken")
	}
	if _, err := s.SetFeedback(ctx, "u2", id, FeedbackNotMine, ""); err == nil {
		t.Fatal("another person marked the card")
	}
	fb, err := s.SetFeedback(ctx, "u1", id, FeedbackNotMine, "это чат соседей")
	if err != nil || fb == nil {
		t.Fatal(err)
	}
	if fb.EventID != "ev1" || fb.Thread != "tg:-100" || fb.Source != "conn_tg" || fb.Arm != dotsignal.ArmChat || fb.P == nil || *fb.P != 0.42 || fb.Importance != 3 || fb.RunID == "" {
		t.Fatalf("labelling %+v", fb)
	}
	if again, _ := s.SetFeedback(ctx, "u1", id, FeedbackNotMine, ""); again == nil || again.ID != fb.ID {
		t.Fatal("the same mark twice made a second row")
	}
	if _, err := s.SetFeedback(ctx, "u1", id, FeedbackLate, ""); err != nil {
		t.Fatal(err)
	}
	m, _ := s.getMessage(ctx, "u1", id)
	if m.Feedback != FeedbackLate {
		t.Fatalf("message mark %q", m.Feedback)
	}
	msgs, _ := s.ListMessages(ctx, "u1", 10)
	if len(msgs) != 1 || msgs[0].Feedback != FeedbackLate {
		t.Fatalf("listed %+v", msgs)
	}
	if _, err := s.SetFeedback(ctx, "u1", id, "", ""); err != nil {
		t.Fatal(err)
	}
	all, _ := s.listFeedback(ctx, `user_id = ?`, "u1")
	active, _ := s.listFeedback(ctx, `user_id = ? AND revoked_at = 0`, "u1")
	if len(all) != 2 || len(active) != 0 {
		t.Fatalf("history %d, active %d", len(all), len(active))
	}
}

// A work step's card is labelled by the sorting it rewrote: the event and the filter's verdict of the first step.
func TestFeedbackOfAWorkStepPointsAtItsSorting(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	feedbackCard(t, s, 1, "tg:-1", dotsignal.ArmA, 0.6, 4)
	w, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:ev1:work", "", `{"eventId":"ev1","stage":"work"}`)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET conversation_id = 'tab-work' WHERE id = ?`, w.ID)
	_, _ = s.d.DB.Exec(ctx, `INSERT INTO dot_messages (id, user_id, role, body, worker_chat_id, created_at) VALUES ('mw', 'u1', 'dot', 'x', 'tab-work', 1)`)
	fb, err := s.SetFeedback(ctx, "u1", "mw", FeedbackImportant, "")
	if err != nil || fb.Arm != dotsignal.ArmA || fb.P == nil || *fb.P != 0.6 || fb.EventID != "ev1" {
		t.Fatalf("%+v %v", fb, err)
	}
}

func TestThirdNotMineDemotesTheSourceAndImportantLiftsIt(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	var ids []string
	for i := 1; i <= 4; i++ {
		ids = append(ids, feedbackCard(t, s, i, "tg:-555", dotsignal.ArmChat, 0.5, 2))
	}
	other := feedbackCard(t, s, 9, "tg:-777", dotsignal.ArmChat, 0.5, 2)
	_, _ = s.SetFeedback(ctx, "u1", ids[0], FeedbackNotMine, "")
	_, _ = s.SetFeedback(ctx, "u1", ids[0], FeedbackNotMine, "") // the same card again counts once
	_, _ = s.SetFeedback(ctx, "u1", other, FeedbackNotMine, "")
	_, _ = s.SetFeedback(ctx, "u1", ids[1], FeedbackNotMine, "")
	if s.demoteRuleOn(ctx, "u1", "tg:-555") {
		t.Fatal("demoted after two")
	}
	_, _ = s.SetFeedback(ctx, "u1", ids[2], FeedbackNotMine, "")
	if !s.demoteRuleOn(ctx, "u1", "tg:-555") || s.demoteRuleOn(ctx, "u1", "tg:-777") {
		t.Fatal("the third «not mine» did not demote its source alone")
	}
	rules, _ := s.ListRules(ctx, "u1")
	if len(rules) != 1 || rules[0].Scope != RuleScopeTriage {
		t.Fatalf("rules %+v", rules)
	}
	_, _ = s.SetFeedback(ctx, "u1", ids[3], FeedbackImportant, "")
	if s.demoteRuleOn(ctx, "u1", "tg:-555") {
		t.Fatal("«important» did not lift the demotion")
	}
	if rules, _ := s.ListRules(ctx, "u1"); len(rules) != 1 {
		t.Fatal("the rule was deleted instead of turned off")
	}
	rep, err := s.FeedbackReport(ctx, "u1", s.d.Now().Add(-time24h()))
	if err != nil || rep.ByReason[FeedbackNotMine] != 4 || len(rep.Arms) != 1 || rep.Arms[0].Labelled != 5 {
		t.Fatalf("%+v %v", rep, err)
	}
	if len(rep.Missed) != 1 { // «important» on an importance-2 card: needed but shown quietly
		t.Fatalf("missed %+v", rep.Missed)
	}
}

func TestCostReportCountsDislikes(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	a := feedbackCard(t, s, 1, "tg:-1", dotsignal.ArmChat, 0.5, 3)
	feedbackCard(t, s, 2, "tg:-1", dotsignal.ArmChat, 0.5, 3)
	c := feedbackCard(t, s, 3, "tg:-1", dotsignal.ArmChat, 0.5, 3)
	_, _ = s.SetFeedback(ctx, "u1", a, FeedbackNotInteresting, "")
	_, _ = s.SetFeedback(ctx, "u1", c, FeedbackImportant, "")
	_ = s.RecordCost(ctx, CostEntry{UserID: "u1", Stage: StageSort, CostUSD: 0.2})
	rep, err := s.CostReport(ctx, "u1", *now, *now, "")
	if err != nil || len(rep.Days) != 1 {
		t.Fatal(err)
	}
	d := rep.Days[0]
	if d.Funnel.Cards != 3 || d.Disliked != 1 || d.DislikeShare != 0.333 || d.CostPerUseful != 0.1 {
		t.Fatalf("%+v", d)
	}
	if len(d.Arms) != 1 || d.Arms[0].Feedback[FeedbackNotInteresting] != 1 || d.Arms[0].Feedback[FeedbackImportant] != 1 {
		t.Fatalf("arms %+v", d.Arms)
	}
}

func time24h() time.Duration { return 24 * time.Hour }

// demoteRuleOn says whether the demote rule of a source is on.
func (s *Service) demoteRuleOn(ctx context.Context, userID, key string) bool {
	var en int
	return s.d.DB.QueryRow(ctx, `SELECT enabled FROM dot_rules WHERE user_id = ? AND preset_key = ?`, userID, demotePresetPref+clip(key, 60)).Scan(&en) == nil && en == 1
}
