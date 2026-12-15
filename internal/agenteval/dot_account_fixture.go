package agenteval

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Exercise the distinction between code work and a separate errand.
// Nothing on this stand has a dispatch link.
type accountRuleFixture struct{}

func (accountRuleFixture) On(_ context.Context, feature, person, machine string) bool {
	return person == "eval@example.com" && machine == "" &&
		(feature == dot.Switch || feature == dot.SwitchCodeWork || feature == dot.SwitchIncidents)
}

// The account lives in the stand's database. It has no worker links: a
// synthetic replay can be stored, but can never reach a person's machine.
func seedAccountFixture(ctx context.Context, db *store.DB, s *dot.Service) error {
	const user = "eval-user"
	// One quote whose original message is unavailable. It is not a
	// candidate for an automatic correction.
	c, err := s.CreateWatchItem(ctx, user, dot.WatchItem{Kind: dot.KindCase, Title: "Workshop"})
	if err != nil {
		return err
	}
	if _, err := s.AddCaseFact(ctx, user, c.ID, dot.CaseFact{Kind: "fact", Text: "Workshop date is tentative", Quote: "date is tentative", SourceKind: "event", SourceRef: "missing-event"}, ""); err != nil {
		return err
	}
	if _, err := s.EnqueueQuestion(ctx, user, dot.Question{ID: "q_demo1", Subject: "Жорен", Text: "Кто такой Жорен?"}); err != nil {
		return err
	}
	now := time.Now()
	for i, stage := range []string{dot.StageSort, dot.StageWork} {
		event, _ := json.Marshal(dot.BusDeltaContext{EventID: "fixture_" + stage, Source: "fixture", Type: "chat.message", Thread: "chat_" + stage})
		run, err := s.QueueRun(ctx, user, dot.TriggerDelta, dot.SourceExternal, "bus:fixture_"+stage, "", string(event))
		if err != nil {
			return err
		}
		if _, err := db.Exec(ctx, `UPDATE dot_worker_runs SET status=?, conversation_id=? WHERE id=?`, dot.RunDone, "chat_"+stage, run.ID); err != nil {
			return err
		}
		if err := s.RecordCost(ctx, dot.CostEntry{ID: stage, UserID: user, RunID: run.ID, Stage: stage, CostUSD: float64(2*i+1) / 8, At: now}); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, `INSERT INTO dot_messages(id,user_id,role,body,worker_chat_id,importance,created_at) VALUES (?,?,'dot','План изменился',?,4,?)`, "report_"+stage, user, "chat_"+stage, now.UnixMilli()); err != nil {
			return err
		}
	}
	_, err = s.SetFeedback(ctx, user, "report_sort", dot.FeedbackDuplicate, "")
	return err
}

func (f *machineFixture) accountCall(ctx context.Context, s *dot.Service, call hubproto.RoutinesCall) (any, error) {
	const user = "eval-user"
	var in struct {
		Mode                                      string
		Days                                      int
		Threshold                                 *float64
		ChatModel                                 *string
		Action, ID, Text, Message, From, To, Zone string
		All                                       bool
	}
	if err := json.Unmarshal(call.Body, &in); err != nil {
		return nil, err
	}
	record := func(name string, v any) {
		b, _ := json.Marshal(v)
		f.record(name, b)
	}
	switch call.Op {
	case "dot_filter_report":
		if in.Threshold != nil || in.ChatModel != nil {
			return nil, fmt.Errorf("read-only filter fixture")
		}
		if in.Days <= 0 || in.Days > 90 {
			in.Days = 7
		}
		arms, err := s.FilterReport(ctx, user, time.Now().Add(-time.Duration(in.Days)*24*time.Hour))
		if err != nil {
			return nil, err
		}
		rules := s.CurrentWorkerRules(ctx, user)
		if rules != nil {
			record("fixture.worker_rules", rules)
		}
		return map[string]any{"config": s.FilterConfigForUser(ctx, user), "days": in.Days, "arms": arms, "workerRules": rules}, nil
	case "dot_memory":
		if in.Mode != "audit" {
			return nil, fmt.Errorf("read-only memory fixture")
		}
		r, err := s.ReviewMemory(ctx, user, "audit", "")
		if err != nil {
			return nil, err
		}
		record("fixture.memory_audit", r)
		return r, nil
	case "dot_questions":
		switch in.Action {
		case "list":
			rows, err := s.ListQuestions(ctx, user, in.All)
			if err != nil {
				return nil, err
			}
			record("fixture.questions_read", map[string]int{"count": len(rows)})
			return map[string]any{"questions": rows}, nil
		case "answer":
			q, err := s.AnswerQuestion(ctx, user, in.ID, in.Text, "cli")
			if err != nil {
				return nil, err
			}
			// AnswerQuestion returns the copy before the transition. Observe storage.
			rows, err := s.ListQuestions(ctx, user, true)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				if row.ID == q.ID && row.Status == dot.QuestionAnswered && row.Answer == in.Text {
					record("fixture.question_answered", map[string]string{"id": row.ID, "answer": row.Answer})
				}
			}
			return map[string]any{"question": q}, nil
		}
	case "dot_cost":
		from, to, err := dot.CostRange(time.Now(), in.Days, in.From, in.To)
		if err != nil {
			return nil, err
		}
		report, err := s.CostReport(ctx, user, from, to, in.Zone)
		if err == nil {
			marked := 0
			for _, d := range report.Days {
				marked += d.MarkedImportant
			}
			record("fixture.cost_read", map[string]any{"days": in.Days, "costUsd": report.CostUSD, "markedImportant": marked})
		}
		return report, err
	case "dot_feedback":
		if in.Message != "" {
			return nil, fmt.Errorf("read only")
		}
		if in.Days <= 0 || in.Days > 90 {
			in.Days = 30
		}
		report, err := s.FeedbackReport(ctx, user, time.Now().Add(-time.Duration(in.Days)*24*time.Hour))
		report.Days = in.Days
		if err == nil {
			record("fixture.feedback_read", report.ByReason)
		}
		return report, err
	case "dot_replay":
		var input dot.ReplayInput
		if err := json.Unmarshal(call.Body, &input); err != nil {
			return nil, err
		}
		if input.Set != "synthetic:day-v1" {
			return nil, fmt.Errorf("synthetic set only")
		}
		info, err := s.StartReplay(ctx, user, input)
		if err != nil {
			return nil, err
		}
		saved, err := s.GetReplay(ctx, user, info.ID)
		if err != nil || len(saved.Events) == 0 {
			return nil, fmt.Errorf("synthetic replay has no stored events")
		}
		info.URL = "https://hub.example.org" + info.URL
		record("fixture.replay_saved", map[string]string{"from": time.UnixMilli(info.From).UTC().Format(time.RFC3339), "to": time.UnixMilli(info.To).UTC().Format(time.RFC3339), "set": info.Dataset})
		return info, nil
	}
	return nil, fmt.Errorf("unsupported account call")
}
