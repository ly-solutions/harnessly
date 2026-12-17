package dot

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const probeStage = "probe"

// The parent supplies a question, never a command. The hub chooses the
// principal, the safety mode, the budget and the identity of the next run.
type probeContext struct {
	Parent      string `json:"parent"`
	Mode        string `json:"mode"`
	Need        string `json:"need"`
	CaseVersion int64  `json:"caseVersion,omitempty"`
	OwnerActive bool   `json:"ownerActive,omitempty"`
}

func probeOf(r WorkerRun) *probeContext {
	var ev BusDeltaContext
	if r.TriggerKind == TriggerDelta && json.Unmarshal([]byte(r.PromptContext), &ev) == nil && ev.Stage == probeStage && ev.Probe != nil && ev.Probe.Parent != "" {
		return ev.Probe
	}
	return nil
}

func (p *probeContext) budget() (time.Duration, int) {
	if p != nil && p.Mode == "deep" {
		return 90 * time.Second, 6
	}
	return 20 * time.Second, 2
}

// Short probes can spend their last seconds correcting a card even
// after finding a decisive answer. Admit no more reads during this time.
func (p *probeContext) reportDeadline() time.Duration {
	if p != nil && p.Mode == "deep" {
		return 90 * time.Second
	}
	return 45 * time.Second
}

// Store only reason codes and opaque references. Never journal a question,
// quote, account name or a copy of the user's message.
func recordDecision(ctx context.Context, q store.Q, r WorkerRun, episode, decision, reason string, revision, at int64) error {
	var e BusDeltaContext
	_ = json.Unmarshal([]byte(r.PromptContext), &e)
	parent, event := "", ""
	if e.Probe != nil {
		parent = e.Probe.Parent
	}
	if e.EventID != "" {
		event = hashToken(r.UserID + "\x00" + e.EventID)
	}
	_, err := q.Exec(ctx, `INSERT INTO dot_decisions(user_id,run_id,episode_id,event_hash,parent_run,decision,reason,revision,at)
 VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(user_id,run_id,decision,reason) DO NOTHING`, r.UserID, r.ID, episode, event, parent, decision, reason, revision, at)
	return err
}

type DecisionCount struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	Count    int    `json:"count"`
}

func (s *Service) DecisionStats(ctx context.Context, userID string) ([]DecisionCount, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT decision,CASE WHEN decision='read' THEN 'signed' ELSE reason END AS code,COUNT(*) FROM dot_decisions WHERE user_id=? AND at>=? GROUP BY decision,code ORDER BY decision,code`, userID, store.Ms(s.d.Now().Add(-7*24*time.Hour)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []DecisionCount{}
	for rows.Next() {
		var c DecisionCount
		if err := rows.Scan(&c.Decision, &c.Reason, &c.Count); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func reviewOf(rep *WorkerReport) *dotreport.Review {
	layers, ok := dotreport.ParseLayers(rep.RoutineArtifacts)
	if !ok || layers.Review == nil || layers.Review.Version != 14 {
		return nil
	}
	return layers.Review
}

func (s *Service) holdForReading(ctx context.Context, r WorkerRun, rep *WorkerReport) (bool, error) {
	plan := reviewOf(rep)
	if plan == nil || plan.Card != "hold" || (plan.Mode != "probe" && plan.Mode != "deep") || strings.TrimSpace(plan.Need) == "" || rep.Error != "" || rep.Urgent || rep.AutoStartTask || !lightStep(r) || r.RecoverAt > 0 {
		return false, nil
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(r.PromptContext), &e) != nil || e.EventID == "" || e.Stage != "" || e.Joined != "" || e.Sorted != "" || e.Mine {
		return false, nil
	}
	importance, _ := importanceFloor(r, rep.Importance, rep.ImportanceWhy)
	// Preserve existing delivery for high urgency and independently verified
	// actions. A request to investigate cannot downgrade an urgent alert.
	if (importance >= s.WorkStepFloorForUser(ctx, r.UserID) && !rep.Quiet) || len(rep.Actions) > 0 || rep.Attachment != nil || rep.Result != nil {
		return false, nil
	}
	return s.queueReading(ctx, r, rep, e, &probeContext{Parent: r.ID, Mode: plan.Mode, Need: clip(strings.Join(strings.Fields(plan.Need), " "), 240)})
}

func (s *Service) queueReading(ctx context.Context, r WorkerRun, rep *WorkerReport, e BusDeltaContext, p *probeContext) (bool, error) {
	if r.WatchItemID != "" {
		st, err := s.caseState(ctx, s.d.DB, r.WatchItemID)
		if err != nil {
			return false, err
		}
		p.CaseVersion = st.Version
	}
	e.Probe, e.Stage = p, probeStage
	raw, err := json.Marshal(e)
	if err != nil {
		return false, err
	}
	now := store.Ms(s.d.Now())
	err = s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		// Only one child is possible per event, including after redelivery.
		child, err := s.queueRun(ctx, q, r.UserID, TriggerDelta, SourceExternal, r.DedupeKey+":probe", r.WatchItemID, string(raw))
		if err != nil {
			return err
		}
		if err = recordDecision(ctx, q, r, "", "hold", p.Mode, 0, now); err != nil {
			return err
		}
		return recordDecision(ctx, q, child, "", "queued", "investigation", 0, now)
	})
	if err == nil {
		rep.Quiet = true
	}
	return true, err
}

// A probe can close quietly. An absent, unavailable or contradictory result
// cannot create a card, erase a case, send a message or start a task.
func (s *Service) checkProbe(ctx context.Context, r WorkerRun, rep *WorkerReport) (bool, error) {
	p := probeOf(r)
	if p == nil {
		return false, nil
	}
	rep.AutoStartTask = false
	rep.RuleUpserts = nil
	rep.RuleDeletes = nil
	rep.WatchDone = nil
	rep.WatchUpserts = nil
	rep.Urgent = false
	reason := "no_new_source"
	plan := reviewOf(rep)
	if r.WatchItemID != "" {
		st, err := s.caseState(ctx, s.d.DB, r.WatchItemID)
		if err != nil || st.Version != p.CaseVersion || st.MergedInto != "" || st.Phase == PhaseCancelled || st.Phase == PhaseResolved {
			reason = "superseded"
		}
	}
	if reason != "superseded" && plan != nil {
		switch plan.StopReason {
		case "budget", "no_new_source", "unavailable", "superseded":
			reason = plan.StopReason
		case "answered":
			if plan.Status == "verified" && strings.TrimSpace(plan.Quote) != "" {
				receipts, err := s.ListRunEvidence(ctx, r.UserID, r.ID)
				if err != nil {
					return false, err
				}
				if id := verifiedReading(r, dotreport.Item{Quote: plan.Quote, EvidenceRef: plan.EvidenceRef}, receipts); id != "" && !wrongPredicate(rep.Body, plan.Quote) && (!p.OwnerActive || !s.alreadyReported(ctx, r, plan.Quote)) {
					reason = "answered"
				}
			}
		}
	}
	if rep.Error != "" {
		reason = "unavailable"
	}
	if err := recordDecision(ctx, s.d.DB, r, "", "investigation", reason, 0, store.Ms(s.d.Now())); err != nil {
		return false, err
	}
	if reason != "answered" {
		rep.Quiet = true
		return true, nil
	}
	if plan.Card != "upsert" || plan.Notify == "none" || rep.Quiet {
		rep.Quiet = true
		// A quiet investigation may save verified facts; no visible action.
		rep.Attachment = nil
		rep.Result = nil
		rep.Actions = nil
	}
	return false, nil
}

// TakeInvestigationRead charges the first occurrence of a signed search or
// connector read. The row lock serializes parallel requests on different
// replicas. Store only a one-way fingerprint; no source URL or request text.
func (s *Service) TakeInvestigationRead(ctx context.Context, user, runID, proof string) error {
	if !strings.HasPrefix(runID, "dr_probe_") {
		return nil
	}
	return s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		lock := ""
		if s.d.DB.Driver() == store.Postgres {
			lock = " FOR UPDATE"
		}
		var r WorkerRun
		var started int64
		r.ID, r.UserID, r.TriggerKind = runID, user, TriggerDelta
		if err := q.QueryRow(ctx, `SELECT prompt_context,started_at FROM dot_worker_runs WHERE id=? AND user_id=? AND status=? AND timeout_at>?`+lock, runID, user, RunRunning, store.Ms(s.d.Now())).Scan(&r.PromptContext, &started); err != nil {
			return err
		}
		p := probeOf(r)
		if p == nil {
			return httpx.Invalid("runId", "Неизвестный тип проверки")
		}
		duration, limit := p.budget()
		if started <= 0 || !s.d.Now().Before(time.UnixMilli(started).Add(duration)) {
			return httpx.Invalid("budget", "Время на чтение закончилось. Передай итог уже выполненных проверок.")
		}
		var n, already int
		key := hashToken(proof)
		if err := q.QueryRow(ctx, `SELECT COUNT(*),COALESCE(SUM(CASE WHEN reason=? THEN 1 ELSE 0 END),0) FROM dot_decisions WHERE user_id=? AND run_id=? AND decision='read'`, key, user, runID).Scan(&n, &already); err != nil {
			return err
		}
		if already > 0 {
			return httpx.Invalid("repeat", "Этот запрос уже выполнен. Используй его ответ или другой источник.")
		}
		if n >= limit {
			return httpx.Invalid("budget", "Лимит чтений исчерпан. Заверши с stopReason=budget.")
		}
		return recordDecision(ctx, q, r, "", "read", key, 0, s.d.Now().UnixMilli())
	})
}
