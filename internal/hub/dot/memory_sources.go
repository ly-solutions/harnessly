package dot

import (
	"context"
	"strings"
)

// These are diagnostic counts only. Unavailable content and nonliteral
// quotations are not, on their own, evidence that a fact is wrong.
type MemorySourceAudit struct {
	ActiveFacts    int `json:"activeFacts"`
	Quoted         int `json:"quoted"`
	Linked         int `json:"linked"`
	Readable       int `json:"readable"`
	Literal        int `json:"literal"`
	MixedMembers   int `json:"mixedMembers"`
	MixedLeaders   int `json:"mixedLeaders"`
	WithWrites     int `json:"withWrites"`
	WithDecisions  int `json:"withDecisions"`
	WithRejections int `json:"withRejections"`
	Forwarded      int `json:"forwarded"`
}

func (s *Service) auditSources(ctx context.Context, user string) (*MemorySourceAudit, error) {
	var out MemorySourceAudit
	rows, err := s.d.DB.Query(ctx, `SELECT f.quote,COALESCE(e.seq,0) FROM dot_case_facts f `+factOriginJoin+`
 LEFT JOIN bus_events e ON e.owner_id=f.user_id AND e.id=COALESCE(o.event_ref,f.source_ref)
 WHERE f.user_id=? AND f.replaced_by=''`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	words := map[int64][]string{}
	var ids []int64
	for rows.Next() {
		var quote string
		var seq int64
		if err := rows.Scan(&quote, &seq); err != nil {
			return nil, err
		}
		out.ActiveFacts++
		quote = normalizeEvidence(quote)
		if quote == "" {
			continue
		}
		out.Quoted++
		if seq == 0 {
			continue
		}
		out.Linked++
		if len(words[seq]) == 0 {
			ids = append(ids, seq)
		}
		words[seq] = append(words[seq], quote)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if s.d.Bus != nil {
		for len(ids) > 0 {
			n := min(100, len(ids))
			texts, err := s.d.Bus.Contents(ctx, user, ids[:n])
			if err != nil {
				return nil, err
			}
			for seq, text := range texts {
				text = normalizeEvidence(text)
				if text == "" {
					continue
				}
				for _, quote := range words[seq] {
					out.Readable++
					if strings.Contains(text, quote) {
						out.Literal++
					}
				}
			}
			ids = ids[n:]
		}
	}
	if err := s.mixedCaseEffects(ctx, user, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Count direct links with two different non-empty case assignments.
// Classify each distinct receiving run once per effect. Its log shows
// that something changed, not which member caused that change.
func (s *Service) mixedCaseEffects(ctx context.Context, user string, out *MemorySourceAudit) error {
	rows, err := s.d.DB.Query(ctx, `WITH links AS (
 SELECT lead.id,lead.skip_reason,COUNT(*) AS members
 FROM dot_worker_runs prev JOIN dot_worker_runs lead ON lead.user_id=prev.user_id AND lead.id=substr(prev.report_outcome,11)
 WHERE prev.user_id=? AND prev.status='skipped' AND prev.skip_reason='coalesced' AND substr(prev.report_outcome,1,10)='coalesced:'
 AND prev.watch_item_id<>'' AND lead.watch_item_id<>'' AND prev.watch_item_id<>lead.watch_item_id
 GROUP BY lead.id,lead.skip_reason)
 SELECT b.id,b.members,COALESCE(b.skip_reason,''),
 MAX(CASE WHEN l.kind IN ('fact','mark','question') THEN 1 ELSE 0 END),
 MAX(CASE WHEN l.kind IN ('decision','close','reopen','card') THEN 1 ELSE 0 END),
 MAX(CASE WHEN l.kind='rejected' THEN 1 ELSE 0 END)
 FROM links b LEFT JOIN dot_case_log l ON l.user_id=? AND l.run_id=b.id AND l.undone_at=0
 GROUP BY b.id,b.members,b.skip_reason`, user, user)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, skip string
		var members, writes, decisions, rejected int
		if err := rows.Scan(&id, &members, &skip, &writes, &decisions, &rejected); err != nil {
			return err
		}
		out.MixedMembers += members
		out.MixedLeaders++
		out.WithWrites += writes
		out.WithDecisions += decisions
		out.WithRejections += rejected
		if skip == "coalesced" {
			out.Forwarded++
		}
	}
	return rows.Err()
}
