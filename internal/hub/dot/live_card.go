package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const quietCaseResolution = "resolved_quiet"

func retiredCardError() error {
	return httpx.New(http.StatusConflict, "case_card_retired", "Карточка обновлена. Откройте актуальную версию.")
}

// The case row serializes even two first publications. Lock the message as well:
// a send reservation and its completion belong to that physical button forever.
func (s *Service) publishCaseCard(ctx context.Context, r WorkerRun, c Case, in Message, outcome string, primary, receipt bool) (*Message, error) {
	var event BusDeltaContext
	_ = json.Unmarshal([]byte(r.PromptContext), &event)
	floor := s.WorkStepFloorForUser(ctx, r.UserID)
	var published *Message
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		published = nil
		q := tx.Q()
		lock := ""
		if s.d.DB.Driver() == store.Postgres {
			lock = " FOR UPDATE"
		}
		var id string
		if err := q.QueryRow(ctx, `SELECT card_message_id FROM dot_case_state WHERE case_id=? AND user_id=?`+lock, c.ID, r.UserID).Scan(&id); err != nil {
			return err
		}
		var old Message
		if id != "" {
			var err error
			old, err = scanMessage(q.QueryRow(ctx, `SELECT `+messageColumns+` FROM dot_messages WHERE id=? AND user_id=? AND watch_item_id=? AND role='dot' AND thread_id IS NULL AND COALESCE(case_retired,0)=0`+lock, id, r.UserID, c.ID))
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		// The work step may discover the case for the first time. Adopt only its
		// own top-level sorting card, never a reply or another case's message.
		if primary && id == "" && event.Stage == "work" && event.Sorted != "" && event.SortedVersion == 0 {
			var err error
			old, err = scanMessage(q.QueryRow(ctx, `SELECT `+messageColumns+` FROM dot_messages WHERE id=? AND user_id=? AND role='dot' AND thread_id IS NULL AND COALESCE(watch_item_id,'')='' AND COALESCE(reply_to,'')='' AND COALESCE(case_retired,0)=0`+lock, event.Sorted, r.UserID))
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		finish := func() error {
			if !receipt {
				return nil
			}
			result := "quiet"
			if published != nil {
				result = "card:" + published.ID
			}
			return s.finishCardReceipt(ctx, q, r, result)
		}
		if !primary && old.ID == "" {
			return nil
		}
		if event.Stage == "work" && event.Sorted != "" && (event.Sorted != old.ID || event.SortedVersion != old.CaseVersion) {
			// The card moved on. A newer work step brings the newer answer; with none, this answer is the only one and
			// the same card takes it.
			newer := event.Sorted != old.ID
			if !newer {
				if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM dot_worker_runs WHERE user_id=? AND watch_item_id=? AND id<>? AND dedupe_key LIKE '%:work' AND status<>? AND created_at>=(SELECT created_at FROM dot_worker_runs WHERE id=?))`, r.UserID, c.ID, r.ID, RunFailed, r.ID).Scan(&newer); err != nil {
					return err
				}
			}
			if newer {
				return finish()
			}
		}
		ref := ""
		if event.EventID != "" {
			ref = hashToken(event.Stage + "\x00" + event.EventID)
			var n int
			if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM dot_case_log WHERE case_id=? AND user_id=? AND kind IN ('card','card_seen') AND ref=?`, c.ID, r.UserID, ref).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				return finish()
			}
		}
		if outcome == quietCaseResolution && old.ID != "" {
			// Close the waiting card without advancing the feed cursor. Keep the
			// physical message (including send receipts) and the case history.
			if _, err := q.Exec(ctx, `UPDATE dot_messages SET case_retired=1 WHERE id=? AND user_id=?`, old.ID, r.UserID); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `UPDATE dot_case_state SET card_message_id='',version=version+1,updated_at=? WHERE case_id=? AND user_id=?`, s.d.Now().UnixMilli(), c.ID, r.UserID); err != nil {
				return err
			}
			_, err := s.appendCaseLog(ctx, q, r.UserID, c.ID, CaseLogEntry{Kind: "card_seen", Ref: ref, RunID: r.ID, Summary: c.State.Resolution}, nil)
			return err
		}
		if primary && in.episode != nil && outcome != alertRepeat {
			_, skip, err := s.beginPublication(ctx, q, r, in.episode, c.ID)
			if err != nil {
				return err
			}
			if skip {
				return finish()
			}
		}
		m := s.caseCardContent(ctx, c, r, event, in, old, outcome, primary)
		if outcome == alertRepeat {
			_, err := q.Exec(ctx, `UPDATE dot_messages SET body=? WHERE id=? AND user_id=?`, m.Body, old.ID, r.UserID)
			return err
		}
		freshButtons := protectCaseActions(old, &m)
		kind := "card_seen"
		if old.ID == "" || id == "" || !sameCardContent(old, m) {
			kind = "card"
			var cursor, latest int64
			if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(read_created_at),0) FROM dot_settings WHERE user_id=?`, r.UserID).Scan(&cursor); err != nil {
				return err
			}
			if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(created_at),0) FROM dot_messages WHERE user_id=? AND thread_id IS NULL`, r.UserID).Scan(&latest); err != nil {
				return err
			}
			m.CreatedAt = max(s.d.Now().UnixMilli(), latest+1, cursor+1)
			m.CaseVersion = old.CaseVersion + 1
			// verifiedScopedResult checks the original machine/chat tuple, not just
			// the message ID. Preserve that row even if its receipt is still being recorded.
			preserveReceipt := false
			if old.WorkerChatID != "" && (old.WorkerChatID != m.WorkerChatID || old.WorkerMachineID != m.WorkerMachineID) {
				if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM dot_worker_runs WHERE user_id=? AND trigger_kind=? AND watch_item_id=? AND recover_at>0 AND dedupe_key LIKE 'watcher:%' AND machine_id=? AND conversation_id=?)`, r.UserID, TriggerWake, c.ID, old.WorkerMachineID, old.WorkerChatID).Scan(&preserveReceipt); err != nil {
					return err
				}
			}
			if old.ID == "" || freshButtons || preserveReceipt {
				m.ID = ""
				if receipt {
					m.ID = "dm_" + r.ID
				}
				if old.ID != "" {
					if _, err := q.Exec(ctx, `UPDATE dot_messages SET case_retired=1 WHERE id=? AND user_id=?`, old.ID, r.UserID); err != nil {
						return err
					}
				}
				var err error
				m, err = s.appendMessage(ctx, q, m)
				if err != nil {
					return err
				}
			} else {
				m.ID = old.ID
				if err := rewriteSorted(ctx, q, m); err != nil {
					return err
				}
			}
			pinned := 0
			if old.Pinned {
				pinned = 1
			}
			m.Pinned = old.Pinned
			if _, err := q.Exec(ctx, `UPDATE dot_messages SET case_version=?,created_at=?,pinned=? WHERE id=? AND user_id=?`, m.CaseVersion, m.CreatedAt, pinned, m.ID, r.UserID); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `UPDATE dot_case_state SET card_message_id=?,version=version+1,updated_at=? WHERE case_id=? AND user_id=?`, m.ID, s.d.Now().UnixMilli(), c.ID, r.UserID); err != nil {
				return err
			}
		} else {
			m = old
		}
		if kind == "card" || ref != "" {
			if _, err := s.appendCaseLog(ctx, q, r.UserID, c.ID, CaseLogEntry{Kind: kind, Ref: ref, RunID: r.ID, Summary: m.Body}, nil); err != nil {
				return err
			}
		}
		if primary {
			if err := s.finishPublication(ctx, q, r, in.episode, m); err != nil {
				return err
			}
			if in.episode != nil && kind != "card" {
				return finish()
			}
			published = &m
			sortRun := r
			sortRun.WatchItemID = c.ID
			if err := s.queueWorkStep(ctx, sortRun, q, m, floor); err != nil {
				return err
			}
		}
		return finish()
	})
	return published, err
}

func (s *Service) caseCardContent(ctx context.Context, c Case, r WorkerRun, event BusDeltaContext, in, old Message, outcome string, primary bool) Message {
	m := in
	m.WatchItemID = c.ID
	m.UserID = r.UserID
	m.Role = RoleDot
	if !primary {
		m = old
		// Never reset or overwrite a finalized (confirmed/executing/approved) prepared action card.
		if !isCardActionFinalized(old.CardAction) {
			if in.CardAction != "" {
				m.CardAction = in.CardAction
				if strings.EqualFold(in.CardAction, CardActionHide) {
					m.CardHidden = true
					m.PreparedAction = nil
				} else if strings.EqualFold(in.CardAction, CardActionReplaceWithOutcome) {
					m.Actions = nil
					m.PreparedAction = nil
				}
			}
			if in.PreparedAction != nil && !m.CardHidden {
				m.PreparedAction = s.normalizePreparedActionForUser(ctx, m.UserID, in.PreparedAction)
			}
		}
	}
	if primary {
		if m.PreparedAction != nil {
			m.PreparedAction = s.normalizePreparedActionForUser(ctx, m.UserID, m.PreparedAction)
		}
		if strings.EqualFold(m.CardAction, CardActionHide) {
			m.CardHidden = true
			m.PreparedAction = nil
		} else if strings.EqualFold(m.CardAction, CardActionReplaceWithOutcome) {
			m.Actions = nil
			m.PreparedAction = nil
		}
	}
	switch outcome {
	case alertRepeat, alertResolved:
		m.Body = strings.TrimRight(reAlertLine.ReplaceAllString(old.Body, ""), "\n") + "\n\n" + in.Body
		if outcome == alertRepeat {
			return m
		}
		m.Actions = nil
		m.Attachment = nil
		m.Result = nil
	case dotreport.CaseResolved:
		m.Body = "Решено: " + firstNonEmpty(c.State.Resolution, in.Body)
		m.Actions = nil
		m.Result = nil
		m.Attachment = nil
	case dotreport.CaseMoved, dotreport.CaseNudge:
		change := in.Body
		if !primary && r.WatchItemID != c.ID {
			change = firstNonEmpty(c.State.AttentionWhy, lastDecision(c))
		}
		m.Body = renderCaseCard(c, change, afterLabel(event, s.d.Now()), s.d.Now())
	}
	m.Result = cleanResult(m.Result)
	return m
}

func protectCaseActions(old Message, m *Message) bool {
	// Don't re-arm the same authorized operation, including an in-flight send.
	acted := false
	m.Actions = append([]ActionButton(nil), m.Actions...)
	for _, prev := range old.Actions {
		if !prev.Done && !prev.Sending {
			continue
		}
		acted = true
		for i, a := range m.Actions {
			if a.Kind == prev.Kind && a.ID == prev.ID && a.Payload == prev.Payload && (a.Kind != "send_tg" || reflect.DeepEqual(old.Attachment, m.Attachment)) {
				m.Actions[i] = prev
			}
		}
	}
	// An old in-flight send completes against its original row only. Never copy
	// its reservation to the replacement or present an unconfirmed success.
	if acted && !sameCardContent(old, *m) {
		actions := m.Actions[:0]
		for _, a := range m.Actions {
			if !a.Sending {
				actions = append(actions, a)
			}
		}
		m.Actions = actions
	}
	// A delayed click must not send a different draft or execute a different payload
	// under the same (message, button) identity.
	// The next step only opens a link: a new one never needs a new card.
	for _, a := range old.Actions {
		if a.Kind == KindNextStep {
			continue
		}
		for _, b := range m.Actions {
			if a.ID == b.ID && (a.Kind != b.Kind || a.Payload != b.Payload || a.Kind == "send_tg" && !reflect.DeepEqual(old.Attachment, m.Attachment)) {
				return true
			}
		}
	}
	return acted
}

func sameCardContent(a, b Message) bool {
	return a.Body == b.Body && a.StepNote == b.StepNote && a.Area == b.Area && a.Importance == b.Importance && a.ImportanceWhy == b.ImportanceWhy &&
		a.CardHidden == b.CardHidden && a.CardAction == b.CardAction && reflect.DeepEqual(a.PreparedAction, b.PreparedAction) &&
		reflect.DeepEqual(a.Attachment, b.Attachment) && reflect.DeepEqual(a.Result, b.Result) &&
		(len(a.Actions) == 0 && len(b.Actions) == 0 || reflect.DeepEqual(a.Actions, b.Actions))
}
