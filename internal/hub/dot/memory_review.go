package dot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// MemoryReview is deliberately aggregate-only: rejected text is not an
// additional source of context. Restore removes only the named review markers.
type MemoryReview struct {
	SourceCandidates int `json:"sourceCandidates"`
	SourceChanges    int `json:"sourceChanges"`
	SourceActive     int `json:"sourceActive"`

	Mode       string             `json:"mode"`
	Batch      string             `json:"batch,omitempty"`
	Cases      int                `json:"cases"`
	Rejections int                `json:"rejections"`
	Confirmed  int                `json:"alsoInFacts"`
	Candidates int                `json:"candidates"`
	Changed    int                `json:"changed"`
	Active     int                `json:"active"`
	Sources    *MemorySourceAudit `json:"sources,omitempty"`
}

type memoryMask map[string]map[string]bool

func noteDigest(caseID, line string) string {
	sum := sha256.Sum256([]byte("generated-line-v14\x00" + caseID + "\x00" + strings.TrimSpace(line)))
	return hex.EncodeToString(sum[:])
}

func (m memoryMask) project(id, notes string) string {
	if len(m[id]) == 0 {
		return notes
	}
	lines := strings.Split(notes, "\n")
	keep := lines[:0]
	for _, line := range lines {
		if !m[id][noteDigest(id, line)] {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "\n")
}

func memoryMasks(ctx context.Context, q store.Q, user, caseID string) (memoryMask, error) {
	query := `SELECT case_id,line_hash FROM dot_memory_review WHERE user_id=?`
	args := []any{user}
	if caseID != "" {
		query += " AND case_id=?"
		args = append(args, caseID)
	}
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	masks := memoryMask{}
	for rows.Next() {
		var c, line string
		if err := rows.Scan(&c, &line); err != nil {
			return nil, err
		}
		if masks[c] == nil {
			masks[c] = map[string]bool{}
		}
		masks[c][line] = true
	}
	return masks, rows.Err()
}

func generatedText(line string, at int64) (string, bool) {
	// Require both the hub's dated format and the calendar day of the rejection.
	// Never infer a match from words, a sender, or a truncated prefix.
	day, rest, ok := strings.Cut(strings.TrimSpace(line), " · ")
	if !ok || day != time.UnixMilli(at).In(mskZone).Format("02.01") {
		return "", false
	}
	kind, txt, ok := strings.Cut(rest, ": ")
	if !ok || kind == "" || txt == "" || strings.HasSuffix(txt, "…") {
		return "", false
	}
	switch kind {
	case "решение", "изменение", "риск", "блокер", "факт", "сущность", "связь", "предпочтение", "состояние":
		return normalizeEvidence(txt), true
	}
	return "", false
}

func (s *Service) ReviewMemory(ctx context.Context, user, mode, batch string) (MemoryReview, error) {
	if mode == "" {
		mode = "audit"
	}
	if user == "" || (mode != "apply" && mode != "audit" && mode != "apply-sources" && mode != "restore") || (mode == "restore") != (batch != "") {
		return MemoryReview{}, httpx.Invalid("mode", "memory audit | apply | apply-sources | restore BATCH")
	}
	var sources []originChange
	if mode == "audit" || mode == "apply-sources" {
		plan, err := s.planFactOrigins(ctx, user)
		if err != nil {
			return MemoryReview{}, err
		}
		sources = plan
	}
	if mode == "apply" || (mode == "apply-sources" && len(sources) != 0) {
		batch = newID("review")
	}
	var result MemoryReview
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		result = MemoryReview{Mode: mode, Batch: batch, SourceCandidates: len(sources)}
		if mode == "apply-sources" {
			n, err := s.applyFactOrigins(ctx, q, user, batch, sources)
			if err != nil {
				return err
			}
			result.SourceChanges = n
		} else if mode == "restore" {
			d, err := q.Exec(ctx, `DELETE FROM dot_memory_review WHERE user_id=? AND batch_id=?`, user, batch)
			if err != nil {
				return err
			}
			n, err := d.RowsAffected()
			if err != nil {
				return err
			}
			result.Changed = int(n)
			d, err = q.Exec(ctx, `DELETE FROM dot_fact_origins WHERE user_id=? AND batch_id=?`, user, batch)
			if err != nil {
				return err
			}
			n, err = d.RowsAffected()
			if err != nil {
				return err
			}
			result.SourceChanges = int(n)
		} else {
			// Use all relevant rejection records, including those older than the 30
			// entries shown by the case API. Keep the whole operation transactional.
			rows, err := q.Query(ctx, `SELECT l.case_id,l.at,l.summary,w.notes FROM dot_case_log l
 JOIN dot_watch_items w ON w.id=l.case_id AND w.user_id=l.user_id
 WHERE l.user_id=? AND l.kind='rejected' AND l.actor='hub' AND l.run_id<>'' AND w.kind=? AND w.notes<>''`, user, KindCase)
			if err != nil {
				return err
			}
			candidates := map[string]map[string]string{}
			for rows.Next() {
				var id, summary, notes string
				var at int64
				if err := rows.Scan(&id, &at, &summary, &notes); err != nil {
					rows.Close()
					return err
				}
				result.Rejections++
				body, ok := strings.CutPrefix(summary, "правка не принята: ")
				if !ok || body == "" || strings.HasSuffix(body, "…") {
					continue
				}
				for _, ln := range strings.Split(notes, "\n") {
					txt, ok := generatedText(ln, at)
					if !ok || txt != normalizeEvidence(body) {
						continue
					}
					if candidates[id] == nil {
						candidates[id] = map[string]string{}
					}
					candidates[id][noteDigest(id, ln)] = txt
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			masks, err := memoryMasks(ctx, q, user, "")
			if err != nil {
				return err
			}
			for id, cands := range candidates {
				facts, err := s.caseFacts(ctx, q, id, false)
				if err != nil {
					return err
				}
				live := map[string]bool{}
				for _, f := range facts {
					live[normalizeEvidence(f.Text)] = true
				}
				affected := false
				for hash, txt := range cands {
					if live[txt] {
						result.Confirmed++
						continue
					}
					if masks[id][hash] {
						continue
					}
					affected = true
					result.Candidates++
					if mode != "apply" {
						continue
					}
					res, err := q.Exec(ctx, `INSERT INTO dot_memory_review(user_id,case_id,line_hash,batch_id,reason,created_at)
 VALUES(?,?,?,?,?,?) ON CONFLICT(user_id,case_id,line_hash) DO NOTHING`, user, id, hash, batch, "rejected_generated_line", store.Ms(s.d.Now()))
					if err != nil {
						return err
					}
					n, err := res.RowsAffected()
					if err != nil {
						return err
					}
					result.Changed += int(n)
				}
				if affected {
					result.Cases++
				}
			}
			if result.Changed == 0 {
				result.Batch = ""
			}
		}
		if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM dot_memory_review WHERE user_id=?`, user).Scan(&result.Active); err != nil {
			return fmt.Errorf("count memory reviews: %w", err)
		}
		if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM dot_fact_origins WHERE user_id=?`, user).Scan(&result.SourceActive); err != nil {
			return fmt.Errorf("count source reviews: %w", err)
		}
		return nil
	})
	if err == nil && mode == "audit" {
		result.Sources, err = s.auditSources(ctx, user)
	}
	return result, err
}
