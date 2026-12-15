package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The hub, not the reporter, owns scope, principal, event and revision. A
// cross-event publication needs both a grounded subject and a distinct attempt.
// In particular two payments on different orders never coalesce by customer.
type publication struct {
	mirror          bool
	id, fingerprint string
	at              int64
	suppressRing    bool
}

func publicationFor(r WorkerRun, rep *WorkerReport) *publication {
	var e BusDeltaContext
	switch {
	case r.TriggerKind == TriggerDelta:
		if json.Unmarshal([]byte(r.PromptContext), &e) != nil || e.Joined != "" || e.Stage == "work" {
			return nil
		}
	case r.TriggerKind == TriggerWake && strings.HasPrefix(r.DedupeKey, "watcher:"):
		var w struct {
			Event BusDeltaContext `json:"event"`
		}
		if json.Unmarshal([]byte(r.PromptContext), &w) != nil {
			return nil
		}
		e = w.Event
	default:
		return nil
	}
	if e.EventID == "" || rep.Error != "" || rep.Quiet || rep.Urgent || rep.AutoStartTask || r.RecoverAt > 0 {
		return nil
	}
	// Respect the original urgent delivery and the explicit watcher action.
	p := reviewOf(rep)
	if p == nil || p.Operation == "" || p.SubjectRef == "" || p.Status == "" {
		return nil
	}
	subject := normalizeEvidence(p.SubjectRef)
	attempt := normalizeEvidence(p.Attempt)
	if len(subject) > 180 || len(attempt) > 180 || len(p.Operation) > 80 {
		return nil
	}
	event := normalizeEvidence(strings.Join([]string{e.Ext, e.Summary, e.Facts["text"], e.Facts["title"], e.Facts["message"], e.URL}, " "))
	exact := false
	for _, field := range []string{"order_id", "orderId", "entity_id", "entityId", "issue", "issue_key", "ticket_id"} {
		if v := normalizeEvidence(e.Facts[field]); v != "" && v == subject {
			exact = true
		}
	}
	for _, ref := range ExtractRefs(event + " " + e.Summary + " " + e.Ext + " " + e.URL + " " + e.Facts["text"]) {
		if strings.EqualFold(ref, subject) {
			exact = true
		}
	}
	if e.Ext != "" && normalizeEvidence(e.Ext) == subject {
		exact = true
	}
	if !exact {
		return nil
	}
	if attempt == "" {
		attempt = e.EventID
	} else if attempt != subject && !exactWord(event, attempt) {
		return nil
	}
	scope := []string{r.UserID, e.Source, e.Connection, subject, normalizeEvidence(p.Operation), attempt}
	if e.Connection == "" {
		scope = append(scope, e.MachineID, e.Thread)
	}
	kb, _ := json.Marshal(scope)
	// A restatement or an extra citation never creates a new revision. Amounts,
	// owner, deadlines, proposed action, outcome and urgency are material.
	m, _ := json.Marshal([]any{normalizeEvidence(p.Status), normalizeEvidence(p.Value), normalizeEvidence(p.NextOwner), normalizeEvidence(p.Due), p.Card, rep.Actions, rep.Attachment, rep.Result, rep.Urgent})
	at := r.CreatedAt
	if t, err := time.Parse(time.RFC3339, e.At); err == nil {
		at = t.UnixMilli()
	}
	return &publication{id: hashToken(string(kb)), fingerprint: hashToken(string(m)), at: at, suppressRing: p.Notify == "none"}
}

func exactWord(s, w string) bool {
	for _, v := range strings.Fields(s) {
		if strings.Trim(v, ".,;:!?()[]\"«»") == w {
			return true
		}
	}
	return false
}

// An episode is claimed and its message is written in ONE transaction. No
// pending lease can survive a failed insert. A later event cannot be rolled
// back by an earlier worker that returned late.
func (s *Service) beginPublication(ctx context.Context, q store.Q, r WorkerRun, p *publication, caseID string) (oldID string, skip bool, err error) {
	if p == nil {
		return "", false, nil
	}
	now := store.Ms(s.d.Now())
	if _, err = q.Exec(ctx, `INSERT INTO dot_episodes (user_id,episode_id,updated_at) VALUES(?,?,?) ON CONFLICT(user_id,episode_id) DO NOTHING`, r.UserID, p.id, now); err != nil {
		return "", false, err
	}
	lock := ""
	if s.d.DB.Driver() == store.Postgres {
		lock = " FOR UPDATE"
	}
	var oldHash, oldCase string
	var previous, revision int64
	err = q.QueryRow(ctx, `SELECT message_id,fingerprint,case_id,event_at,revision FROM dot_episodes WHERE user_id=? AND episode_id=?`+lock, r.UserID, p.id).Scan(&oldID, &oldHash, &oldCase, &previous, &revision)
	if err != nil {
		return "", false, err
	}
	reason := ""
	if p.mirror && oldID != "" && oldCase == caseID {
		switch outcome := p.mirrorDecision(previous, oldHash); outcome {
		case "new":
			return "", false, nil
		case "escalate":
			return oldID, false, nil
		default:
			return oldID, true, recordDecision(ctx, q, r, p.id, "suppressed", outcome, revision, now)
		}
	}
	switch {
	case oldID != "" && p.at < previous:
		reason = "superseded"
	case oldID != "" && oldHash == p.fingerprint:
		reason = "same_state"
	case oldID != "" && oldCase != caseID:
		reason = "scope_changed"
	}
	if reason != "" {
		if reason == "same_state" && p.at > previous {
			if _, err = q.Exec(ctx, `UPDATE dot_episodes SET event_at=?,updated_at=? WHERE user_id=? AND episode_id=?`, p.at, now, r.UserID, p.id); err != nil {
				return "", false, err
			}
		}
		return oldID, true, recordDecision(ctx, q, r, p.id, "suppressed", reason, revision, now)
	}
	return oldID, false, nil
}

func (s *Service) finishPublication(ctx context.Context, q store.Q, r WorkerRun, p *publication, msg Message) error {
	if p == nil {
		return nil
	}
	now := store.Ms(s.d.Now())
	var rev int64
	err := q.QueryRow(ctx, `UPDATE dot_episodes SET message_id=?,case_id=?,run_id=?,fingerprint=?,state='published',event_at=?,revision=revision+1,updated_at=?
 WHERE user_id=? AND episode_id=? RETURNING revision`, msg.ID, msg.WatchItemID, r.ID, p.fingerprint, p.at, now, r.UserID, p.id).Scan(&rev)
	if err != nil {
		return err
	}
	return recordDecision(ctx, q, r, p.id, "published", "episode", rev, now)
}

// commitEpisode is used for top-level events that do not yet have a case.
// Existing case cards retain their own clicked-button and stale-work rules.
func (s *Service) commitEpisode(ctx context.Context, r WorkerRun, m Message, receipt bool) (*Message, error) {
	floor := s.WorkStepFloorForUser(ctx, r.UserID)
	var result *Message
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		result = nil
		q := tx.Q()
		next := m
		oldID, skip, err := s.beginPublication(ctx, q, r, m.episode, m.WatchItemID)
		if err != nil {
			return err
		}
		if skip {
			if receipt {
				return s.finishCardReceipt(ctx, q, r, "quiet")
			}
			return nil
		}
		var old Message
		if oldID != "" {
			old, err = scanMessage(q.QueryRow(ctx, `SELECT `+messageColumns+` FROM dot_messages WHERE id=? AND user_id=? AND role='dot' AND thread_id IS NULL AND COALESCE(case_retired,0)=0`, oldID, r.UserID))
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if old.ID != "" {
			if protectCaseActions(old, &next) {
				// Keep the receipt on a completed action and retire the old row.
				if _, err = q.Exec(ctx, `UPDATE dot_messages SET case_retired=1 WHERE user_id=? AND id=?`, r.UserID, old.ID); err != nil {
					return err
				}
				old.ID = ""
			} else {
				next.ID = old.ID
				if m.episode != nil && m.episode.mirror {
					next.Importance = max(next.Importance, old.Importance)
				}
				if err = rewriteSorted(ctx, q, next); err != nil {
					return err
				}
				next.CreatedAt = max(s.d.Now().UnixMilli(), old.CreatedAt+1)
				if _, err = q.Exec(ctx, `UPDATE dot_messages SET created_at=? WHERE user_id=? AND id=?`, next.CreatedAt, r.UserID, next.ID); err != nil {
					return err
				}
			}
		}
		if old.ID == "" {
			next.ID = "dm_" + r.ID
			next, err = s.appendMessage(ctx, q, next)
			if err != nil {
				return err
			}
		}
		if err = s.finishPublication(ctx, q, r, m.episode, next); err != nil {
			return err
		}
		if err = s.queueWorkStep(ctx, r, q, next, floor); err != nil {
			return err
		}
		result = &next
		if receipt {
			return s.finishCardReceipt(ctx, q, r, "card:"+next.ID)
		}
		return nil
	})
	return result, err
}
