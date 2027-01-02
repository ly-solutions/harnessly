package automations

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

// A projection of the owner's durable history. Never send a conversation command,
// return raw event data, worker prompts, arbitrary errors or action buttons.
type chatResult struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Title   string `json:"title"`
	At      string `json:"at"`
	Status  string `json:"status"`
	Outcome string `json:"outcome,omitempty"`
	Code    string `json:"errorCode,omitempty"`
	Summary string `json:"summary,omitempty"`
	Seq     int64  `json:"seq,omitempty"`
}

func (s *Service) chatResults(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	q := r.URL.Query()
	items, err := s.sourceResults(r.Context(), p.User.ID, q.Get("machine"), q.Get("chat"))
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}
func (s *Service) sourceResults(ctx context.Context, owner, machine, chat string) ([]chatResult, error) {
	out := []chatResult{}
	if machine == "" || chat == "" || len(machine) > 200 || len(chat) > 200 {
		return out, nil
	}
	var own int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM machines WHERE id=? AND created_by=? AND revoked_at IS NULL AND disabled_at IS NULL`, machine, owner).Scan(&own); err != nil || own != 1 {
		return out, err
	}
	rules, err := s.rules(ctx, owner, false)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		rt := r.Routine
		if rt == nil || rt.Workflow == nil || rt.ChatID != chat || rt.Machine != machine {
			continue
		}
		runs, err := s.routineHistory(ctx, owner, r.ID, 30)
		if err != nil {
			return nil, err
		}
		for _, run := range runs {
			status := run.Status
			if run.WorkerStatus == "retry_wait" || run.WorkerStatus == "wait_route" {
				status = run.WorkerStatus
			}
			out = append(out, chatResult{ID: run.ID, Source: r.ID, Title: r.Name, At: run.CreatedAt, Status: status, Outcome: run.Outcome, Code: run.ErrorCode, Summary: clip(resultSummary(run), 900)})
		}
	}
	// Match by bus identity, never by nearest timestamp. A fire alone is
	// not a worker receipt (e.g. historic budget skips).
	rows, err := s.db.Query(ctx, `SELECT f.id,f.item_id,i.title,f.seq,f.created_at,COALESCE(b.id,'')
 FROM dot_watcher_firings f JOIN dot_watchers w ON w.item_id=f.item_id JOIN dot_watch_items i ON i.id=w.item_id
 LEFT JOIN bus_events b ON b.seq=f.seq AND b.owner_id=i.user_id
 WHERE i.user_id=? AND w.origin_machine=? AND w.origin_chat=? AND f.outcome='fire' AND f.seq>0
 ORDER BY f.created_at DESC,f.id DESC LIMIT 50`, owner, machine, chat)
	if err != nil {
		return nil, err
	}
	type firing struct {
		chatResult
		event string
	}
	var fires []firing
	for rows.Next() {
		var f firing
		var at int64
		if err := rows.Scan(&f.ID, &f.Source, &f.Title, &f.Seq, &at, &f.event); err != nil {
			rows.Close()
			return nil, err
		}
		f.At = iso(at)
		f.Status = "fire_only"
		fires = append(fires, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(fires) > 0 {
		matches, err := s.watcherReceipts(ctx, owner, machine, chat)
		if err != nil {
			return nil, err
		}
		for _, f := range fires {
			if run, ok := matches[[2]string{f.Source, f.event}]; ok {
				f.ID, f.Status, f.Code, f.Summary, f.Outcome = run.ID, run.Status, run.Code, run.Summary, run.Outcome
			}
			out = append(out, f.chatResult)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out[:min(len(out), 50)], nil
}

func (s *Service) watcherReceipts(ctx context.Context, owner, machine, chat string) (map[[2]string]chatResult, error) {
	rows, err := s.db.Query(ctx, `SELECT w.item_id,d.id,d.status,COALESCE(d.error,''),d.prompt_context,COALESCE(d.report_outcome,''),COALESCE(m.body,'')
 FROM dot_watchers w JOIN dot_watch_items i ON i.id=w.item_id
 JOIN dot_worker_runs d ON d.user_id=i.user_id AND d.watch_item_id=COALESCE(NULLIF(i.parent_id,''),i.id)
 LEFT JOIN dot_messages m ON m.user_id=d.user_id AND d.report_outcome='card:'||m.id
 WHERE i.user_id=? AND w.origin_machine=? AND w.origin_chat=? AND d.trigger_kind='wake'
 AND substr(d.dedupe_key,1,length(w.item_id)+9)='watcher:'||w.item_id||':'
 ORDER BY d.created_at DESC,d.id DESC LIMIT 100`, owner, machine, chat)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := map[[2]string]chatResult{}
	for rows.Next() {
		var v chatResult
		var raw, reason, receipt, body string
		if err := rows.Scan(&v.Source, &v.ID, &v.Status, &reason, &raw, &receipt, &body); err != nil {
			return nil, err
		}
		var data struct {
			Event struct {
				ID string `json:"eventId"`
			} `json:"event"`
		}
		if json.Unmarshal([]byte(raw), &data) != nil || data.Event.ID == "" {
			continue
		}
		if v.Status == dot.RunDone {
			if receipt == "quiet" {
				v.Outcome = "quiet"
			}
			if strings.HasPrefix(receipt, "card:") {
				v.Summary = clip(body, 900)
			}
		} else if reason != "" {
			switch reason {
			case "watcher_limit", "watcher_inactive", "start_failed", "worker_failed":
				v.Code = reason
			default:
				v.Code, _ = dot.ClassifyRunError(reason)
			}
		}
		k := [2]string{v.Source, data.Event.ID}
		if _, ok := matches[k]; !ok {
			matches[k] = v
		}
	}
	return matches, rows.Err()
}
