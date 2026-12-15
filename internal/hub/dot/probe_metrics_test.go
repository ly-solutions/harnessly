package dot

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

func TestV14CostAndFeedbackOfAProbe(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	id := feedbackCard(t, s, 1, "tg:-44", dotsignal.ArmA, .62, 3)
	var parent string
	if err := s.d.DB.QueryRow(ctx, `SELECT id FROM dot_worker_runs WHERE user_id='u1' AND dedupe_key='bus:ev1'`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(BusDeltaContext{EventID: "ev1", Type: "chat.message", Source: "telegram-account", Connection: "conn_tg", Thread: "tg:-44", Stage: probeStage, Probe: &probeContext{Parent: parent, Mode: "probe", Need: "delivery"}})
	probe, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:ev1:probe", "", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET conversation_id='proof-only',status=? WHERE id=?`, RunDone, probe.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.d.DB.Exec(ctx, `UPDATE dot_messages SET worker_chat_id='proof-only' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordCost(ctx, CostEntry{UserID: "u1", RunID: probe.ID, Stage: StageProbe, CostUSD: .007, At: *now}); err != nil {
		t.Fatal(err)
	}
	get := func() CostDay {
		report, err := s.CostReport(ctx, "u1", *now, *now, "")
		if err != nil || len(report.Days) != 1 {
			t.Fatal(report, err)
		}
		return report.Days[0]
	}
	d := get()
	if d.Funnel.Events != 1 || d.Funnel.Sorted != 1 || d.Funnel.Probes != 1 || d.Funnel.ProbeCards != 1 || d.Funnel.Cards != 1 || len(d.Arms) != 1 || d.Arms[0].ProbeUSD != .007 || d.MarkedImportant != 0 || d.CostPerMarkedImportant != nil {
		t.Fatal(d)
	}
	fb, err := s.SetFeedback(ctx, "u1", id, FeedbackImportant, "")
	if err != nil || fb.RunID != parent || fb.P == nil || *fb.P != .62 || fb.Arm != dotsignal.ArmA {
		t.Fatal(fb, err)
	}
	d = get()
	if d.MarkedImportant != 1 || d.CostPerMarkedImportant == nil || *d.CostPerMarkedImportant != .007 {
		t.Fatal(d)
	}
	if _, err = s.SetFeedback(ctx, "u1", id, FeedbackDuplicate, ""); err != nil {
		t.Fatal(err)
	}
	d = get()
	if d.MarkedImportant != 0 || d.CostPerMarkedImportant != nil || d.Disliked != 1 {
		t.Fatal(d)
	}
}

func TestV14NoThresholdTrainingOnFallback(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	marks := []FilterVerdict{
		{Arm: dotsignal.ArmA, Error: "offline", Passed: true, P: 1},
		{Rule: "batch", Arm: dotsignal.ArmChat, Fallback: dotsignal.InvalidProbability, Passed: true, P: 1},
		{Rule: "batch", Arm: dotsignal.ArmChat, Why: dotsignal.OmittedReason, Route: dotsignal.RouteNew, Passed: true, P: 1},
	}
	for i, v := range marks {
		id := feedbackCard(t, s, i+1, "tg:-44", v.Arm, 1, 3)
		b, _ := json.Marshal(v)
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict=? WHERE conversation_id=(SELECT worker_chat_id FROM dot_messages WHERE id=?)`, string(b), id); err != nil {
			t.Fatal(err)
		}
		f, err := s.SetFeedback(ctx, "u1", id, FeedbackImportant, "")
		if err != nil || f.P != nil {
			t.Fatal(f, err)
		}
	}
	r, err := s.FeedbackReport(ctx, "u1", now.Add(-time24h()))
	if err != nil || r.ByReason[FeedbackImportant] != len(marks) || len(r.Arms) > 0 {
		t.Fatal(r, err)
	}
}
