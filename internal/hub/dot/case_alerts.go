package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// KeyAlert is the key of a monitoring alert: the system and what it is about (argo:ingest-prod,
// grafana:disk full on db-1). The same alert again is the same case (06.12: an Argo alert repeated three times in a
// private chat made three cards).
const KeyAlert = "alert"

func init() { keyKinds[KeyAlert] = true }

// alert is what the hub reads from an alert's text without a model.
type alert struct {
	Key      string // argo:app
	Label    string // «ArgoCD ingest-prod»
	State    string // Degraded, FIRING, …
	Resolved bool
	// Flaps is an alert a connected monitoring reports by its state: it goes off and on many times a day, so a new fire
	// soon after a recovery is the same trouble, not a new one.
	Flaps bool
}

// flapWindow is how long a recovered alert of a connected monitoring keeps its case; flapQuiet is how soon a fire after
// the recovery is mere flapping that needs no new look.
const (
	flapWindow = 24 * time.Hour
	flapQuiet  = 2 * time.Hour
)

var (
	reAlertValues = regexp.MustCompile(`\s+-\s+[A-Z]\s+-?\d.*$`)
	reAlertLabels = regexp.MustCompile(`\s+alertname\s`)
)

// alertOfEvent reads an alert from the facts of a connected monitoring (a Grafana state change): its state is a field
// and its name is the summary. The text rules below never saw these, so each change of one alert opened its own case
// (10.12: two cards about one backup in fifteen minutes).
func alertOfEvent(e BusDeltaContext) (a alert, pending, ok bool) {
	state := strings.ToLower(strings.TrimSpace(e.Facts["newState"]))
	if state == "" || !strings.HasPrefix(e.Source, "mcp:") || len(e.Batch) != 0 {
		return alert{}, false, false
	}
	name := strings.TrimSpace(firstNonEmpty(e.Facts["summary"], e.Summary))
	trigger := e.Facts["trigger"]
	name = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(name, trigger), " · "))
	// The measured values change on every fire; the labels (server, peer) tell one alert from another.
	name = strings.Join(strings.Fields(reAlertValues.ReplaceAllString(name, "")), " ")
	if name == "" {
		return alert{}, false, false
	}
	label := name
	if at := reAlertLabels.FindStringIndex(name); at != nil {
		label = name[:at[0]]
	}
	return alert{Key: e.Source + ":" + strings.ToLower(name), Label: label, Resolved: strings.HasPrefix(state, "normal"), Flaps: true},
		state == "pending", true
}

var (
	reArgo     = regexp.MustCompile(`(?i)\bargo\s*cd\b[\s:·—-]*([a-z0-9][a-z0-9._-]{1,120})`)
	reGrafana  = regexp.MustCompile(`(?i)\[(firing|resolved)(?::\d+)?\]\s*([^\n\[(]{2,160})`)
	reRadar    = regexp.MustCompile(`(?i)\bradar\b[^\n]*?\b([a-z0-9][a-z0-9-]*/[a-z0-9][a-z0-9.-]*)`)
	rePostHog  = regexp.MustCompile(`(?i)\bposthog\b[^\n]*?(?:alert|алерт)[\s:«"]+([^\n»"]{2,120})`)
	reState    = regexp.MustCompile(`(?i)\b(degraded|missing|outofsync|out of sync|progressing|suspended|unknown|healthy|firing|resolved)\b`)
	reSeverity = regexp.MustCompile(`(?i)\b(critical|crit|warning|error)\b`)
	reResolved = regexp.MustCompile(`(?i)(\bresolved\b|\bhealthy\b|\brecovered\b|\bback to normal\b|восстановил|починил|снова (?:в норме|работает)|✅|🟢)`)
	reFiring   = regexp.MustCompile(`(?i)(\bdegraded\b|\bmissing\b|\bfiring\b|\bdown\b|\bfailed\b|\bcrit|🔴|❌|упал)`)
)

// alertOf reads an alert of Argo, Grafana, Radar or PostHog from a text; false when the text is no such alert.
func alertOf(text string) (alert, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return alert{}, false
	}
	first := strings.SplitN(text, "\n", 2)[0]
	var a alert
	switch {
	case reArgo.MatchString(text):
		m := reArgo.FindStringSubmatch(text)
		app := strings.TrimRight(strings.ToLower(m[1]), ".-_")
		a = alert{Key: "argo:" + app, Label: "ArgoCD " + app}
	case reGrafana.MatchString(text):
		m := reGrafana.FindStringSubmatch(text)
		name := strings.Join(strings.Fields(strings.ToLower(m[2])), " ")
		a = alert{Key: "grafana:" + name, Label: "Grafana: " + strings.TrimSpace(m[2])}
		if strings.EqualFold(m[1], "resolved") {
			a.Resolved, a.State = true, "resolved"
		}
	case reRadar.MatchString(text):
		m := reRadar.FindStringSubmatch(text)
		a = alert{Key: "radar:" + strings.ToLower(m[1]), Label: "Radar " + m[1]}
	case rePostHog.MatchString(text):
		m := rePostHog.FindStringSubmatch(text)
		name := strings.Join(strings.Fields(strings.ToLower(m[1])), " ")
		a = alert{Key: "posthog:" + name, Label: "PostHog: " + strings.TrimSpace(m[1])}
	default:
		return alert{}, false
	}
	if a.State == "" {
		if m := reState.FindStringSubmatch(first); m != nil {
			a.State = m[1]
		} else if m := reState.FindStringSubmatch(text); m != nil {
			a.State = m[1]
		} else if m := reSeverity.FindStringSubmatch(first); m != nil {
			a.State = m[1]
		}
	}
	if !a.Resolved {
		a.Resolved = reResolved.MatchString(first) && !reFiring.MatchString(first)
	}
	return a, true
}

// runText is what an event says: the text the bus sealed for its owner, else the facts and the summary; of a batch too.
func (s *Service) runText(ctx context.Context, run WorkerRun) string {
	var e BusDeltaContext
	if json.Unmarshal([]byte(run.PromptContext), &e) != nil {
		return ""
	}
	var parts []string
	for _, b := range append([]BusDeltaContext{e}, e.Batch...) {
		if t := s.eventText(ctx, run.UserID, b.EventID); t != "" {
			parts = append(parts, t)
			continue
		}
		for _, k := range []string{"text", "body", "title", "message", "subject", "transcript", "summary"} {
			if t := strings.TrimSpace(b.Facts[k]); t != "" {
				parts = append(parts, t)
			}
		}
		if b.Summary != "" {
			parts = append(parts, b.Summary)
		}
	}
	return strings.Join(parts, "\n")
}

// openAlertCase is the open case of an alert key, "" when none.
func (s *Service) openAlertCase(ctx context.Context, userID, key string) string {
	var id string
	err := s.d.DB.QueryRow(ctx, `SELECT k.case_id FROM dot_case_keys k JOIN dot_case_state st ON st.case_id = k.case_id
		JOIN dot_watch_items w ON w.id = k.case_id
		WHERE k.user_id = ? AND k.kind = ? AND k.value = ? AND st.merged_into = '' AND st.phase NOT IN (?, ?) AND w.status IN (?, ?)
		ORDER BY st.updated_at DESC LIMIT 1`, userID, KeyAlert, key, PhaseResolved, PhaseCancelled, StatusActive, StatusFired).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	return id
}

// routeAlert puts an alert into its case without a model: a repeat updates the case's card («повторилось в 03:14, всё
// ещё Degraded») and needs no sorting; a recovery closes the case; the first alert opens a case the sorting runs inside.
// It says whether the run still needs its sorting.
func (s *Service) routeAlert(ctx context.Context, run WorkerRun) (WorkerRun, bool) {
	if run.TriggerKind != TriggerDelta || run.WatchItemID != "" {
		return run, true
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(run.PromptContext), &e) != nil || e.Stage != "" || e.Joined != "" || e.Mine {
		return run, true
	}
	a, pending, ok := alertOfEvent(e)
	if !ok {
		a, ok = alertOf(s.runText(ctx, run))
	}
	if !ok {
		return run, true
	}
	if pending {
		return s.skipAlert(ctx, run, "alert_pending")
	}
	ev, _ := caseEventOf(run)
	at := runAnchor(run, s.d.Now()).In(markZone(""))
	caseID := s.openAlertCase(ctx, run.UserID, a.Key)
	again := false
	if caseID == "" && a.Flaps {
		if a.Resolved {
			return s.skipAlert(ctx, run, "alert_normal")
		}
		id, closed, dismissed := s.recentAlertCase(ctx, run.UserID, a.Key)
		if dismissed {
			return s.skipAlert(ctx, run, "case_alert_dismissed:"+id)
		}
		if id != "" {
			if err := s.reopenAlertCase(ctx, run, id); err != nil {
				s.d.Log.Warn("alert case reopen failed", "case", id, "error", err)
				return run, true
			}
			caseID, again = id, s.d.Now().Sub(closed) > flapQuiet
		}
	}
	if caseID == "" {
		if a.Resolved {
			return run, true // a recovery of nothing we hold: the sorting decides (usually quiet)
		}
		it, err := s.CreateWatchItem(ctx, run.UserID, WatchItem{Kind: KindCase, Title: a.Label, SourceKind: run.SourceKind,
			Notes: "Алерт: " + a.Label + stateSuffix(a.State)})
		if err != nil {
			return run, true
		}
		if err := s.ensureCaseState(ctx, s.d.DB, it); err != nil {
			return run, true
		}
		keys := []CaseKey{{Kind: KeyAlert, Value: a.Key}}
		if th := strings.TrimSpace(e.Thread); th != "" {
			keys = append(keys, CaseKey{Kind: KeyThread, Value: firstNonEmpty(e.Source, "chat") + ":" + th})
		}
		s.noted(s.AddCaseKeys(ctx, run.UserID, it.ID, keys))
		s.noted(s.appendCaseLog(ctx, s.d.DB, run.UserID, it.ID, CaseLogEntry{Actor: "hub", Kind: "created",
			Summary: fmt.Sprintf("алерт %s в %s%s", a.Label, at.Format("15:04"), stateSuffix(a.State)), Ref: ev.eventID, RunID: run.ID}, nil))
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET watch_item_id = ? WHERE id = ? AND watch_item_id = ''`, it.ID, run.ID); err != nil {
			return run, true
		}
		run.WatchItemID = it.ID
		s.linkCaseEvent(ctx, run, it.ID, ev, "алерт "+a.Key, 1)
		return run, true
	}
	s.linkCaseEvent(ctx, run, caseID, ev, "тот же алерт "+a.Key, 1)
	// Back after hours of calm, or nobody has looked at it yet (its sorting failed): the same case, a new look.
	if !a.Resolved && (again || !s.alertLookedAt(ctx, caseID, run.ID)) {
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET watch_item_id = ? WHERE id = ? AND watch_item_id = ''`, caseID, run.ID); err == nil {
			run.WatchItemID = caseID
		}
		return run, true
	}
	var line, reason string
	if a.Resolved {
		line = fmt.Sprintf("Восстановилось в %s.", at.Format("15:04"))
		reason = "case_alert_resolved:" + caseID
		s.noted(s.SetCasePhase(ctx, run.UserID, caseID, PhaseResolved, line, "алерт закрылся", "hub", 0))
		s.noted(s.setAttention(ctx, run.UserID, caseID, AttnClosed, line, 0, "hub", run.ID))
	} else {
		// Keep the status in its original case. Slicing off the first byte
		// of the Cyrillic prefix produced invalid UTF-8 for the log.
		when := fmt.Sprintf("в %s%s.", at.Format("15:04"), stillSuffix(a.State))
		line = "Повторилось " + when
		reason = "case_alert_repeat:" + caseID
		s.noted(s.appendCaseLog(ctx, s.d.DB, run.UserID, caseID, CaseLogEntry{Actor: "hub", Kind: "repeat", Summary: "повторилось " + when,
			Ref: ev.eventID, RunID: run.ID}, nil))
	}
	if c, err := s.GetCase(ctx, run.UserID, caseID); err == nil {
		kind := alertRepeat
		// An alert that flaps changes its card in place: the feed must not bring the same card up on every swing.
		if a.Resolved && !a.Flaps {
			kind = alertResolved
		}
		if _, err = s.publishCaseCard(ctx, run, c, Message{Body: line}, kind, false, false); err != nil {
			s.d.Log.Warn("alert card update failed", "case", caseID, "error", err)
		}
	}
	return s.skipAlert(ctx, run, reason)
}

// skipAlert ends a run of an alert that needs no model.
func (s *Service) skipAlert(ctx context.Context, run WorkerRun, reason string) (WorkerRun, bool) {
	s.noted(s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, skip_reason = ?, finished_at = ? WHERE id = ? AND status = ?`,
		RunSkipped, reason, store.Ms(s.d.Now()), run.ID, RunQueued))
	return run, false
}

// recentAlertCase is the case of an alert closed within flapWindow, when it was closed, and whether it was dismissed as
// irrelevant: that one stays closed.
func (s *Service) recentAlertCase(ctx context.Context, userID, key string) (id string, closed time.Time, dismissed bool) {
	var phase string
	var ms int64
	err := s.d.DB.QueryRow(ctx, `SELECT k.case_id, st.phase, st.updated_at FROM dot_case_keys k JOIN dot_case_state st ON st.case_id = k.case_id
		WHERE k.user_id = ? AND k.kind = ? AND k.value = ? AND st.merged_into = '' AND st.phase IN (?, ?) AND st.updated_at > ?
		ORDER BY st.updated_at DESC LIMIT 1`, userID, KeyAlert, key, PhaseResolved, PhaseCancelled,
		store.Ms(s.d.Now().Add(-flapWindow))).Scan(&id, &phase, &ms)
	if err != nil {
		return "", time.Time{}, false
	}
	return id, time.UnixMilli(ms), phase == PhaseCancelled
}

// reopenAlertCase opens a recovered alert's case again, with the attention it had before the recovery.
func (s *Service) reopenAlertCase(ctx context.Context, run WorkerRun, caseID string) error {
	attn := AttnFYI
	var raw string
	if s.d.DB.QueryRow(ctx, `SELECT undo_json FROM dot_case_log WHERE case_id = ? AND user_id = ? AND kind = 'attention' AND why LIKE 'Восстановилось в %'
		ORDER BY at DESC LIMIT 1`, caseID, run.UserID).Scan(&raw) == nil {
		var undo undoOp
		if json.Unmarshal([]byte(raw), &undo) == nil {
			for _, row := range undo.Restore {
				if was, _ := row.Set["attention"].(string); was != "" && was != AttnClosed {
					attn = was
				}
			}
		}
	}
	if err := s.SetCasePhase(ctx, run.UserID, caseID, PhaseOpen, "", "алерт сработал снова", "hub", 0); err != nil {
		return err
	}
	return s.setAttention(ctx, run.UserID, caseID, attn, "алерт сработал снова", store.Ms(s.d.Now().Add(attnDefaultLife)), "hub", run.ID)
}

// alertLookedAt says whether a run of the case looked at the alert or is about to: a repeat may be skipped only then.
func (s *Service) alertLookedAt(ctx context.Context, caseID, runID string) bool {
	var n int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE watch_item_id = ? AND id <> ?
		AND status IN (?, ?, ?, 'retry_wait', 'wait_route', 'applying')`, caseID, runID, RunQueued, RunRunning, RunDone).Scan(&n); err != nil || n != 0 {
		return true
	}
	st, err := s.caseState(ctx, s.d.DB, caseID)
	return err != nil || st.CardMessageID != ""
}

func stateSuffix(state string) string {
	if state == "" {
		return ""
	}
	return " · " + state
}

func stillSuffix(state string) string {
	if state == "" || strings.EqualFold(state, "ok") {
		return ""
	}
	return ", всё ещё " + state
}

var reAlertLine = regexp.MustCompile(`(?m)^(?:Повторилось в \d\d:\d\d[^\n]*|Восстановилось в \d\d:\d\d\.)\n?`)

const (
	alertRepeat   = "alert_repeat"
	alertResolved = "alert_resolved"
)
