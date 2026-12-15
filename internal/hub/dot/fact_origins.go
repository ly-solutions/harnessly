package dot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Project a corrected event only onto the exact original agent fact.
// The stored record, undo history, text, author and all dates are unchanged.
const factOriginJoin = ` LEFT JOIN dot_fact_origins o ON o.user_id=f.user_id AND o.case_id=f.case_id
 AND o.fact_id=f.id AND o.old_ref=f.source_ref AND f.created_by='agent' AND f.disputed_with='' AND f.replaced_by='' `

type originChange struct {
	fact, item, quote, from, to, logID, runID string
}

type journalOrigin struct {
	id, machine, connection, thread, actor, body string
	mine                                         int
	seq, at                                      int64
}

// Check the journal, rather than taking names or dates from a model.
// Content is decrypted in bounded groups by the owner's existing reader.
func (s *Service) sourceEvents(ctx context.Context, user string, ids []string) (map[string]journalOrigin, error) {
	out := map[string]journalOrigin{}
	for len(ids) > 0 {
		chunk := ids[:min(100, len(ids))]
		ids = ids[len(chunk):]
		args := []any{user}
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.d.DB.Query(ctx, `SELECT e.id,e.seq,e.machine_id,e.connection,e.thread,e.actor,e.mine,e.at FROM bus_events e
 WHERE e.owner_id=? AND e.type='chat.message' AND e.source='telegram-account' AND e.id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)
 AND NOT EXISTS (SELECT 1 FROM bus_events x WHERE x.owner_id=e.owner_id AND x.type='chat.deleted' AND x.source=e.source
  AND x.connection=e.connection AND x.machine_id=e.machine_id AND x.ext=e.ext||':del' AND x.seq>e.seq)`, args...)
		if err != nil {
			return nil, err
		}
		var seqs []int64
		var events []journalOrigin
		for rows.Next() {
			var e journalOrigin
			if err := rows.Scan(&e.id, &e.seq, &e.machine, &e.connection, &e.thread, &e.actor, &e.mine, &e.at); err != nil {
				rows.Close()
				return nil, err
			}
			seqs = append(seqs, e.seq)
			events = append(events, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		bodies, err := s.d.Bus.Contents(ctx, user, seqs)
		if err != nil {
			return nil, err
		}
		for _, e := range events {
			e.body = normalizeEvidence(bodies[e.seq])
			if e.body != "" {
				out[e.id] = e
			}
		}
	}
	return out, nil
}

func verifiedOrigin(events map[string]journalOrigin, ids []string, quote string) string {
	q := normalizeEvidence(quote)
	n := utf8.RuneCountInString(q)
	if len(ids) < 2 || n < 12 || n >= 400 || strings.HasSuffix(q, "…") || strings.HasSuffix(q, "...") {
		return ""
	}
	head, ok := events[ids[0]]
	if !ok || head.machine == "" || head.connection == "" || head.thread == "" || head.at <= 0 || strings.Contains(head.body, q) {
		return ""
	}
	var matched string
	for _, id := range ids[1:] {
		e, ok := events[id]
		if !ok || e.machine != head.machine || e.connection != head.connection || e.thread != head.thread ||
			e.seq >= head.seq || e.at > head.at || e.at <= 0 {
			return ""
		}
		if !strings.Contains(e.body, q) {
			continue
		}
		if matched != "" || head.mine != e.mine || (head.mine == 0 && (e.actor == "" || e.actor != head.actor)) ||
			head.at-e.at > (45*time.Minute).Milliseconds() ||
			time.UnixMilli(head.at).In(mskZone).Format(time.DateOnly) != time.UnixMilli(e.at).In(mskZone).Format(time.DateOnly) {
			return ""
		}
		matched = id
	}
	return matched
}

// A nearby message is insufficient. Require the exact creating log and a
// complete, stored burst in that same run, with only one verbatim match.
func (s *Service) planFactOrigins(ctx context.Context, user string) ([]originChange, error) {
	if s.d.Bus == nil {
		return nil, nil
	}
	rows, err := s.d.DB.Query(ctx, `SELECT f.id,f.case_id,f.quote,f.source_ref,l.id,l.run_id,l.undo_json,r.prompt_context
 FROM dot_case_facts f `+factOriginJoin+`
 JOIN dot_case_log l ON l.user_id=f.user_id AND l.case_id=f.case_id AND l.ref=f.source_ref
 JOIN dot_worker_runs r ON r.user_id=l.user_id AND r.id=l.run_id
 WHERE f.user_id=? AND o.fact_id IS NULL AND f.created_by='agent' AND f.replaced_by='' AND f.disputed_with=''
 AND f.source_kind IN ('event','message','chat') AND f.quote<>'' AND f.source_ref<>''
 AND l.kind IN ('fact','question') AND l.undone_at=0 AND l.actor='agent'
 AND r.trigger_kind='delta' AND r.status='done' AND (r.watch_item_id='' OR r.watch_item_id=f.case_id)
 AND r.prompt_context LIKE '%"batch":[%'
 AND NOT EXISTS (SELECT 1 FROM dot_worker_runs prev WHERE prev.user_id=r.user_id AND prev.skip_reason='coalesced'
   AND prev.report_outcome='coalesced:'||r.id AND prev.watch_item_id<>'' AND prev.watch_item_id<>f.case_id)
 ORDER BY f.id,l.id`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var options []originChange
	bursts := map[string][]string{}
	unique := map[string]bool{}
	occurrences := map[string]int{}
	for rows.Next() {
		var c originChange
		var undo, prompt string
		if err := rows.Scan(&c.fact, &c.item, &c.quote, &c.from, &c.logID, &c.runID, &undo, &prompt); err != nil {
			return nil, err
		}
		var op undoOp
		var head BusDeltaContext
		if json.Unmarshal([]byte(undo), &op) != nil || json.Unmarshal([]byte(prompt), &head) != nil || head.EventID != c.from ||
			len(head.Batch) == 0 || len(head.Batch) > 40 || head.BatchTotal > len(head.Batch)+1 {
			continue
		}
		created := false
		for _, d := range op.Delete {
			if d.Table == "dot_case_facts" && d.ID == c.fact {
				created = true
			}
		}
		if !created {
			continue
		}
		group := []string{head.EventID}
		for _, e := range head.Batch {
			group = append(group, e.EventID)
		}
		for _, id := range group {
			unique[id] = true
		}
		bursts[c.runID] = group
		options = append(options, c)
		occurrences[c.fact]++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(unique))
	for id := range unique {
		ids = append(ids, id)
	}
	events, err := s.sourceEvents(ctx, user, ids)
	if err != nil {
		return nil, err
	}
	var plan []originChange
	for _, c := range options {
		if occurrences[c.fact] != 1 {
			continue
		}
		c.to = verifiedOrigin(events, bursts[c.runID], c.quote)
		if c.to == "" {
			continue
		}
		var excluded int
		err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_case_events
 WHERE user_id=? AND case_id=? AND event_ref IN (?,?) AND removed_at<>0`, user, c.item, c.from, c.to).Scan(&excluded)
		if err != nil {
			return nil, err
		}
		if excluded == 0 {
			plan = append(plan, c)
		}
	}
	return plan, nil
}

func (s *Service) applyFactOrigins(ctx context.Context, q store.Q, user, batch string, plan []originChange) (int, error) {
	var changed int
	for _, c := range plan {
		// Check the fact and its proof again inside the write transaction.
		res, err := q.Exec(ctx, `INSERT INTO dot_fact_origins(user_id,case_id,fact_id,old_ref,event_ref,batch_id,created_at)
 SELECT f.user_id,f.case_id,f.id,f.source_ref,?,?,? FROM dot_case_facts f
 JOIN dot_case_log l ON l.case_id=f.case_id AND l.user_id=f.user_id AND l.id=? AND l.run_id=? AND l.undone_at=0
 WHERE f.user_id=? AND f.case_id=? AND f.id=? AND f.source_ref=? AND f.quote=? AND f.created_by='agent'
 AND f.disputed_with='' AND f.replaced_by='' AND NOT EXISTS
 (SELECT 1 FROM dot_case_events ce WHERE ce.user_id=f.user_id AND ce.case_id=f.case_id AND ce.event_ref IN (?,?) AND ce.removed_at<>0)
 AND (SELECT COUNT(*) FROM bus_event_content b WHERE b.owner_id=f.user_id AND b.event_id IN (?,?) AND b.expires_at>?)=2
 ON CONFLICT(user_id,fact_id) DO NOTHING`, c.to, batch, store.Ms(s.d.Now()), c.logID, c.runID, user, c.item, c.fact, c.from, c.quote, c.from, c.to, c.from, c.to, store.Ms(s.d.Now()))
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n != 1 {
			return 0, errors.New("source evidence changed, repeat the audit")
		}
		changed++
	}
	return changed, nil
}
