package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

// RunIDPrefix marks a Dot worker run among the runs whose reports reach the hub as automations.result.
const RunIDPrefix = "dr_"

// Outcomes a worker reports through the machine agent's /automations/report.
const (
	OutcomeQuiet  = "quiet"  // already done or cancelled: close without a word to the person
	OutcomeUrgent = "urgent" // the person must know now: a push besides the line in the Dot chat
)

const maxWatchUpsertsPerReport = 5

// machineReport is the automations.result event of a machine agent: the worker's report relayed by the agent of the
// machine it ran on (internal/agent/local.go automationReport).
type machineReport struct {
	CostUSD           *float64         `json:"costUsd,omitempty"`
	SessionKey        string           `json:"sessionKey,omitempty"`
	RunID             string           `json:"runId"`
	ResultToken       string           `json:"resultToken"`
	Summary           string           `json:"summary"`
	Outcome           string           `json:"outcome"`
	Body              string           `json:"body"`
	Error             string           `json:"error"`
	ErrorHint         string           `json:"errorHint,omitempty"`
	State             *string          `json:"state,omitempty"`
	Artifacts         []map[string]any `json:"artifacts,omitempty"`
	TelemetryProvider string           `json:"telemetryProvider,omitempty"`
	TelemetryRaw      string           `json:"telemetryRaw,omitempty"`
}

// IsRun says whether a run id is a Dot worker's.
func IsRun(runID string) bool { return strings.HasPrefix(runID, RunIDPrefix) }

// MachineReport takes a worker's report relayed by a machine agent. It answers whether the report was Dot's (then
// nobody else should take it); the work runs off the link's goroutine.
func (s *Service) MachineReport(machineID string, raw json.RawMessage) bool {
	var e machineReport
	if json.Unmarshal(raw, &e) != nil || !IsRun(e.RunID) {
		return false
	}
	if e.ResultToken == "" {
		return true
	}
	safego.Go("dot report", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.takeMachineReport(ctx, machineID, e); err != nil {
			s.d.Log.Warn("dot report not taken", "machine", machineID, "run", e.RunID, "error", err)
		}
	})
	return true
}

func (s *Service) takeMachineReport(ctx context.Context, machineID string, e machineReport) error {
	if strings.HasPrefix(e.RunID, replayWorkerPrefix) {
		return s.takeReplayReport(ctx, machineID, e)
	}
	var ranOn, policy string
	err := s.d.DB.QueryRow(ctx, `SELECT machine_id, COALESCE(report_policy, '') FROM dot_worker_runs WHERE id = ?`, e.RunID).Scan(&ranOn, &policy)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("unknown run")
	}
	if err != nil {
		return err
	}
	// Only the machine the run was started on may report it: another machine of the hub holding a stolen token
	// cannot speak for it.
	if ranOn != machineID {
		return errors.New("report from another machine")
	}
	s.recordRunCostWithTelemetry(ctx, e.RunID, e.CostUSD, e.SessionKey, e.TelemetryProvider, e.TelemetryRaw)
	if policy == "" {
		if err := checkReportArtifacts(e.Artifacts); err != nil {
			return err
		}
	}
	rep := ReportOf(e.RunID, e.ResultToken, e.Summary, e.Outcome, e.Body, e.Error)
	rep.ErrorHint = e.ErrorHint
	rep.RoutineState, rep.RoutineArtifacts = e.State, e.Artifacts
	applyReportArtifacts(&rep, e.Artifacts, s.d.Now())
	_, err = s.HandleReport(ctx, rep)
	return err
}

// ReportOf is the worker report a machine agent's relayed fields stand for.
func ReportOf(runID, token, summary, outcome, body, errText string) WorkerReport {
	outcome = strings.ToLower(strings.TrimSpace(outcome))
	body = strings.TrimSpace(body)
	var scoutBody string
	if len(body) <= 16<<10 && strings.HasPrefix(body, "{") {
		scoutBody = body
	}
	return WorkerReport{
		scoutBody:     scoutBody,
		RunID:         runID,
		ResultToken:   token,
		Quiet:         outcome == OutcomeQuiet,
		Body:          strings.TrimSpace(summary),
		StepNote:      clip(strings.TrimSpace(body), 2000),
		AutoStartTask: outcome == "start_task",
		ThreadSummary: outcome == "thread_summary",
		Urgent:        outcome == OutcomeUrgent,
		Error:         clip(strings.TrimSpace(errText), 2000),
	}
}

func applyReportArtifacts(rep *WorkerReport, artifacts []map[string]any, now time.Time) {
	for _, a := range artifacts {
		kind := strings.ToLower(strField(a, "kind"))
		switch kind {
		case "area":
			// work or life: the part of the person's life the message is about (the feed tells them apart).
			if v := strings.ToLower(strings.TrimSpace(strField(a, "value"))); v == AreaWork || v == AreaLife {
				rep.Area = v
			}
		case "importance":
			// 1–5 and one line of why: the feed ranks by it, 1 goes to the digest.
			if n, ok := a["value"].(float64); ok && n >= 1 && n <= 5 {
				rep.Importance = int(n)
				rep.ImportanceWhy = clip(strings.TrimSpace(strField(a, "why")), 160)
			}
		case "dot_result":
			if obj, ok := a["result"].(map[string]any); ok && widgetcatalog.IsWidget(obj) {
				if result, err := resultFromWidget(obj); err == nil && result.Kind != "watch" {
					rep.Result = result
				}
			} else if raw, err := json.Marshal(a["result"]); err == nil && len(raw) <= 16<<10 {
				if result := decodeResult(string(raw)); result != nil && result.Kind != "watch" {
					rep.Result = result
				}
			}
		case "watch_plan":
			raw, _ := json.Marshal(a["plan"])
			if len(raw) > 0 && len(raw) <= 64<<10 {
				rep.WatchPlan = raw
			}
		case "watch_upsert":
			if len(rep.WatchUpserts) >= maxWatchUpsertsPerReport {
				continue
			}
			title := strings.TrimSpace(strField(a, "title"))
			if title == "" {
				continue
			}
			wk := strings.ToLower(strings.TrimSpace(strField(a, "watchKind")))
			if wk == "start_task" || wk == "start_deed" {
				rep.AutoStartTask = true
				rep.Deed = rep.Deed || wk == "start_deed"
				wk = KindCase
			} else if wk != KindCase {
				wk = KindReminder
			}
			notes := strings.TrimSpace(strField(a, "notes"))
			parentID := strings.TrimSpace(strField(a, "parentId"))
			parentRef := strings.TrimSpace(strField(a, "parentRef"))
			parentTitle := strings.TrimSpace(strField(a, "parentTitle"))
			if parentID == "" && parentRef == "" {
				notes, parentID, parentRef, parentTitle = extractParentDirective(notes)
			}
			spec := WatchUpsertSpec{
				Kind:        wk,
				ParentID:    clip(parentID, 80),
				ParentRef:   clip(parentRef, 160),
				ParentTitle: clip(parentTitle, 240),
				Title:       clip(title, 240),
				Notes:       clip(notes, 1000),
				ExternalRef: clip(strings.TrimSpace(strField(a, "externalRef")), 160),
				WakeRaw:     strings.TrimSpace(strField(a, "wake")),
			}
			if ms := int64Field(a, "wakeAt"); ms > 0 {
				spec.WakeAt = ms
			} else if spec.WakeRaw != "" {
				spec.WakeAt = parseWakeTime(spec.WakeRaw, now)
			}
			rep.WatchUpserts = append(rep.WatchUpserts, spec)
		case "watch_done":
			id := strings.TrimSpace(strField(a, "id"))
			if id == "" {
				id = strings.TrimSpace(strField(a, "externalRef"))
			}
			if id != "" && len(rep.WatchDone) < maxWatchUpsertsPerReport {
				rep.WatchDone = append(rep.WatchDone, id)
			}
		case "rule_upsert":
			if len(rep.RuleUpserts) >= maxRuleUpsertsInRep {
				continue
			}
			spec := RuleUpsertSpec{
				PresetKey:   clip(strings.TrimSpace(strField(a, "presetKey")), 80),
				Title:       clip(strings.TrimSpace(strField(a, "title")), maxRuleTitleRunes),
				Instruction: clip(strings.TrimSpace(strField(a, "instruction")), maxRuleInstrRunes),
				Scope:       strings.TrimSpace(strField(a, "scope")),
			}
			if spec.PresetKey == "" && spec.Instruction == "" {
				continue
			}
			rep.RuleUpserts = append(rep.RuleUpserts, spec)
		case "rule_delete":
			ref := strings.TrimSpace(strField(a, "id"))
			if ref != "" && len(rep.RuleDeletes) < maxRuleUpsertsInRep {
				rep.RuleDeletes = append(rep.RuleDeletes, ref)
			}
		case "draft":
			body := strings.TrimSpace(strField(a, "body"))
			if body == "" {
				continue
			}
			title := strings.TrimSpace(strField(a, "title"))
			if title == "" {
				title = "Черновик ответа"
			}
			rep.Attachment = &Attachment{
				Kind:     "draft",
				Tone:     "draft",
				Icon:     "mail",
				Title:    clip(title, 160),
				Subtitle: clip(strings.TrimSpace(strField(a, "target")), 160),
				Preview:  clip(body, 2000),
			}
			if len(rep.Actions) == 0 {
				rep.Actions = []ActionButton{
					{ID: "copy", Label: "Скопировать черновик", Primary: true, Kind: "copy", DoneText: "Скопировано"},
					{ID: "dismiss", Label: "Пропустить", Kind: "dismiss", DoneText: "Пропущено"},
				}
			}
		}
	}
	// A worker that judged the message 4 or 5 and still closed it quiet contradicts itself (haiku did on a customer's
	// question): what matters that much is shown.
	if rep.Quiet && rep.Importance >= 4 && strings.TrimSpace(rep.Body) != "" {
		rep.requestedQuiet = true
		rep.Quiet = false
	}
}

// parseWakeTime parses an RFC3339 timestamp, Unix milliseconds, or relative duration (+30m, +2h, +2d).
func parseWakeTime(raw string, now time.Time) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if strings.HasPrefix(s, "+") {
		dStr := strings.TrimPrefix(s, "+")
		if strings.HasSuffix(dStr, "d") {
			if days, err := strconv.Atoi(strings.TrimSuffix(dStr, "d")); err == nil && days > 0 {
				return now.Add(time.Duration(days) * 24 * time.Hour).UnixMilli()
			}
		}
		if d, err := time.ParseDuration(dStr); err == nil && d > 0 {
			return now.Add(d).UnixMilli()
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UnixMilli()
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		if n < 1e12 {
			return n * 1000
		}
		return n
	}
	return 0
}

func strField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func int64Field(m map[string]any, key string) int64 {
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case string:
		p, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return p
	}
	return 0
}

// extractParentDirective parses an optional leading "parent:<id-or-ref>|<title>" line from notes so older CLI
// binaries without --watch-parent can still attach subtasks to an epic/parent case.
func extractParentDirective(notes string) (cleanNotes, parentID, parentRef, parentTitle string) {
	notes = strings.TrimSpace(notes)
	if notes == "" {
		return "", "", "", ""
	}
	first, rest, hasRest := strings.Cut(notes, "\n")
	trimmed := strings.TrimSpace(first)
	low := strings.ToLower(trimmed)
	var val string
	switch {
	case strings.HasPrefix(low, "parent:"):
		val = strings.TrimSpace(trimmed[len("parent:"):])
	case strings.HasPrefix(low, "epic:"):
		val = strings.TrimSpace(trimmed[len("epic:"):])
	default:
		return notes, "", "", ""
	}
	if val == "" {
		return strings.TrimSpace(rest), "", "", ""
	}
	ref, title, _ := strings.Cut(val, "|")
	ref = strings.TrimSpace(ref)
	title = strings.TrimSpace(title)
	if strings.HasPrefix(ref, "dw_") {
		parentID = ref
	} else {
		parentRef = ref
	}
	parentTitle = title
	if hasRest {
		cleanNotes = strings.TrimSpace(rest)
	}
	return cleanNotes, parentID, parentRef, parentTitle
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
