package dot

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// A personal answer may be about an existing promise without repeating its
// key. Only the exact parent of an owner's own reply, backed by a verbatim
// active fact in one open case, can provide this route. Old thread links or
// historic event assignments alone are insufficient.
func (s *Service) ownReplyTarget(ctx context.Context, run WorkerRun, e BusDeltaContext) string {
	if s.d.Bus == nil || !e.Mine || e.EventID == "" || e.Type != "chat.message" || e.Facts["reply_to"] == "" || sentByAgent(e.Facts) || len(e.Batch) > 0 || e.Thread == "" || e.Connection == "" {
		return ""
	}
	if e.Source != "telegram-account" && e.Source != "telegram" {
		return ""
	}
	q := eventbus.Query{Owner: run.UserID, ExactThreads: []string{e.Thread}, Before: -1, Limit: recentEvidenceLimit}
	q.Sources = []string{e.Source}
	events, err := s.d.Bus.List(ctx, q)
	if err != nil {
		return ""
	}
	var child, parent eventbus.Event
	for _, item := range events {
		if item.ID == e.EventID && item.Owner == run.UserID && item.Mine && item.Ext == e.Ext && item.Machine == e.MachineID && item.Connection == e.Connection && item.Facts["reply_to"] == e.Facts["reply_to"] && !sentByAgent(item.Facts) {
			child = item
			break
		}
	}
	key, ok := parentMessageKey(child)
	if !ok {
		return ""
	}
	for _, item := range events {
		k, valid := messageKey(item)
		if !valid || k != key {
			continue
		}
		if parent.ID != "" || item.Seq >= child.Seq || item.At.After(child.At) {
			return ""
		}
		parent = item
	}
	if parent.ID == "" {
		return ""
	}
	body := normalizeEvidence(s.eventText(ctx, run.UserID, parent.ID))
	if body == "" {
		return ""
	}
	rows, err := s.d.DB.Query(ctx, `SELECT f.case_id,f.quote FROM dot_case_facts f `+factOriginJoin+`
 JOIN dot_watch_items w ON w.id=f.case_id AND w.user_id=f.user_id
 JOIN dot_case_state st ON st.case_id=f.case_id
 WHERE f.user_id=? AND (COALESCE(o.event_ref,f.source_ref)=? OR (?<>'' AND COALESCE(o.event_ref,f.source_ref)=? AND EXISTS (
 SELECT 1 FROM dot_case_events l WHERE l.user_id=f.user_id AND l.case_id=f.case_id AND l.event_ref=? AND l.removed_at=0)))
 AND f.source_kind IN ('message','event') AND f.replaced_by='' AND f.disputed_with='' AND f.quote<>'' AND f.confidence>=0.6
 AND w.kind=? AND w.status IN (?,?) AND st.merged_into='' AND st.phase NOT IN (?,?)
 AND NOT EXISTS (SELECT 1 FROM dot_case_events ce WHERE ce.user_id=f.user_id AND ce.case_id=f.case_id AND ce.event_ref=? AND ce.removed_at<>0)`,
		run.UserID, parent.ID, parent.URL, parent.URL, parent.ID, KindCase, StatusActive, StatusFired, PhaseResolved, PhaseCancelled, parent.ID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var target string
	for rows.Next() {
		var id, text string
		if rows.Scan(&id, &text) != nil {
			return ""
		}
		quote := normalizeEvidence(text)
		if utf8.RuneCountInString(quote) < 8 || !strings.Contains(body, quote) {
			continue
		}
		if target != "" && target != id {
			return ""
		}
		target = id
	}
	if rows.Err() != nil {
		return ""
	}
	return target
}
