package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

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
	a, ok := alertOf(s.runText(ctx, run))
	if !ok {
		return run, true
	}
	ev, _ := caseEventOf(run)
	at := runAnchor(run, s.d.Now()).In(markZone(""))
	caseID := s.openAlertCase(ctx, run.UserID, a.Key)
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
		_, _ = s.AddCaseKeys(ctx, run.UserID, it.ID, keys)
		_, _ = s.appendCaseLog(ctx, s.d.DB, run.UserID, it.ID, CaseLogEntry{Actor: "hub", Kind: "created",
			Summary: fmt.Sprintf("алерт %s в %s%s", a.Label, at.Format("15:04"), stateSuffix(a.State)), Ref: ev.eventID, RunID: run.ID}, nil)
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET watch_item_id = ? WHERE id = ? AND watch_item_id = ''`, it.ID, run.ID); err != nil {
			return run, true
		}
		run.WatchItemID = it.ID
		s.linkCaseEvent(ctx, run, it.ID, ev, "алерт "+a.Key, 1)
		return run, true
	}
	s.linkCaseEvent(ctx, run, caseID, ev, "тот же алерт "+a.Key, 1)
	var line, reason string
	if a.Resolved {
		line = fmt.Sprintf("Восстановилось в %s.", at.Format("15:04"))
		reason = "case_alert_resolved:" + caseID
		_ = s.SetCasePhase(ctx, run.UserID, caseID, PhaseResolved, line, "алерт закрылся", "hub", 0)
		_ = s.setAttention(ctx, run.UserID, caseID, AttnClosed, line, 0, "hub", run.ID)
	} else {
		line = fmt.Sprintf("Повторилось в %s%s.", at.Format("15:04"), stillSuffix(a.State))
		reason = "case_alert_repeat:" + caseID
		_, _ = s.appendCaseLog(ctx, s.d.DB, run.UserID, caseID, CaseLogEntry{Actor: "hub", Kind: "repeat", Summary: strings.ToLower(line[:1]) + line[1:],
			Ref: ev.eventID, RunID: run.ID}, nil)
	}
	if c, err := s.GetCase(ctx, run.UserID, caseID); err == nil {
		kind := alertRepeat
		if a.Resolved {
			kind = alertResolved
		}
		if _, err = s.publishCaseCard(ctx, run, c, Message{Body: line}, kind, false, false); err != nil {
			s.d.Log.Warn("alert card update failed", "case", caseID, "error", err)
		}
	}
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, skip_reason = ?, finished_at = ? WHERE id = ? AND status = ?`,
		RunSkipped, reason, store.Ms(s.d.Now()), run.ID, RunQueued)
	return run, false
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
