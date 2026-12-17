package dot

import "context"

// A case may have no URL in its visible title or notes. Its structured
// references are kept separately. A match suggests where to look, never
// what happened to the customer, and makes no change to the case.
func (s *Service) objectCaseHints(ctx context.Context, user string, target objectLink, until int64) ([]RecallHit, error) {
	if target.path == "" || user == "" {
		return nil, nil
	}
	path := target.path
	rows, err := s.d.DB.Query(ctx, `SELECT w.id, w.title
 FROM dot_watch_items w
 WHERE w.user_id=? AND w.kind=? AND w.status IN (?,?) AND w.updated_at<?
 AND NOT EXISTS (SELECT 1 FROM dot_case_state st WHERE st.case_id=w.id AND (st.merged_into<>'' OR st.phase IN (?,?)))
 AND (w.external_ref IN (?,?)
 OR EXISTS (SELECT 1 FROM dot_case_keys k WHERE k.user_id=w.user_id AND k.case_id=w.id AND k.kind=? AND k.value=? AND k.created_at<?)
 OR EXISTS (SELECT 1 FROM dot_item_links l WHERE l.user_id=w.user_id AND l.item_id=w.id AND l.ref_kind=? AND l.ref_id IN (?,?) AND l.updated_at<?))
 ORDER BY w.updated_at DESC, w.id LIMIT 12`, user, KindCase, StatusActive, StatusFired, until, PhaseResolved, PhaseCancelled,
		path, path+"/", KeyURL, path, until, RefURL, path, path+"/", until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RecallHit
	for rows.Next() {
		var id, title string
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		out = append(out, RecallHit{ObjectKey: true, Ref: "case:" + id, Kind: NodeCase, Title: clip(title, 160), Snippet: path,
			CaseID: id, Score: 1, Why: []string{"Совпала ссылка дела. Итог требует проверки."}})
	}
	return out, rows.Err()
}
