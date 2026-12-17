package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The person's marks on Metis's cards. A dislike says why the card was not needed — not mine, not
// interesting, a duplicate, already known, misread, too late — and «important» says it was. A mark is kept as the
// labelling of what the card came from: the event, the run, the case, the source and the filter's arm with its p, so
// that the filter's threshold can be calibrated by arm, a source the person keeps calling «not mine» is demoted by a
// rule, and the cards the person needed but Metis kept quiet make an eval set of misses. Nothing is deleted: a changed
// or withdrawn mark is revoked and stays in the history.

// Reasons of a mark.
const (
	FeedbackNotMine        = "not_mine"
	FeedbackNotInteresting = "not_interesting"
	FeedbackDuplicate      = "duplicate"
	FeedbackKnown          = "known"
	FeedbackMisread        = "misread"
	FeedbackLate           = "late"
)

// FeedbackReasons are the marks a card takes, in the order the card shows them, with their words.
var FeedbackReasons = []struct{ Key, Label string }{
	{FeedbackImportant, "Важно"},
	{FeedbackNotInteresting, "Не интересно"},
	{FeedbackDuplicate, "Дубликат"},
	{FeedbackKnown, "Уже знаю"},
	{FeedbackMisread, "Неверно понял"},
	{FeedbackLate, "Поздно"},
	{FeedbackMissed, "Пропустил"},
}

func validFeedback(reason string) bool {
	if reason == FeedbackNotMine {
		return true // no longer on the cards (HRN-2110); muting a source and old pages still send it
	}
	for _, r := range FeedbackReasons {
		if r.Key == reason {
			return true
		}
	}
	return false
}

// feedbackLabel says what a mark means for the filter: +1 the event was worth showing, -1 it was not, 0 the mark is
// about something else (a duplicate is the router's, not the filter's).
func feedbackLabel(reason string) int {
	switch reason {
	case FeedbackImportant, FeedbackMissed, FeedbackLate, FeedbackMisread:
		return 1
	case FeedbackNotMine, FeedbackNotInteresting, FeedbackKnown:
		return -1
	}
	return 0
}

// Feedback is one mark.
type Feedback struct {
	ID         string   `json:"id"`
	MessageID  string   `json:"messageId"`
	Reason     string   `json:"reason"`
	Note       string   `json:"note,omitempty"`
	RunID      string   `json:"runId,omitempty"`
	EventID    string   `json:"eventId,omitempty"`
	CaseID     string   `json:"caseId,omitempty"`
	Source     string   `json:"source,omitempty"`
	Thread     string   `json:"thread,omitempty"`
	Arm        string   `json:"arm,omitempty"`
	P          *float64 `json:"p,omitempty"`
	Importance int      `json:"importance,omitempty"`
	CreatedAt  int64    `json:"createdAt"`
	RevokedAt  int64    `json:"revokedAt,omitempty"`
}

// feedbackContext finds what a card came from: the sorting run of its event (a work step's message points at the
// sorting it rewrote), the event and the filter's verdict.
func (s *Service) feedbackContext(ctx context.Context, userID string, m Message) Feedback {
	fb := Feedback{MessageID: m.ID, CaseID: m.WatchItemID, Importance: m.Importance}
	if m.WorkerChatID == "" {
		return fb
	}
	var runID, key, promptCtx string
	var verdict sql.NullString
	err := s.d.DB.QueryRow(ctx, `SELECT id, dedupe_key, prompt_context, filter_verdict FROM dot_worker_runs
		WHERE user_id = ? AND conversation_id = ? ORDER BY created_at ASC LIMIT 1`, userID, m.WorkerChatID).Scan(&runID, &key, &promptCtx, &verdict)
	if err != nil {
		return fb
	}
	if strings.HasPrefix(runID, "dr_probe_") {
		// A probe has its own conversation but no filter decision. Only the
		// original, scoped event is allowed to supply a calibration sample.
		var child, parent BusDeltaContext
		var parentContext string
		var parentVerdict sql.NullString
		if json.Unmarshal([]byte(promptCtx), &child) == nil && child.Stage == probeStage && child.Probe != nil && child.EventID != "" &&
			s.d.DB.QueryRow(ctx, `SELECT prompt_context,filter_verdict FROM dot_worker_runs WHERE user_id=? AND id=? AND trigger_kind=?`, userID, child.Probe.Parent, TriggerDelta).Scan(&parentContext, &parentVerdict) == nil &&
			json.Unmarshal([]byte(parentContext), &parent) == nil && parent.Stage == "" && parent.EventID == child.EventID {
			runID, promptCtx, verdict = child.Probe.Parent, parentContext, parentVerdict
		}
	} else if base, ok := strings.CutSuffix(key, ":work"); ok {
		var bid, bctx string
		var bv sql.NullString
		if s.d.DB.QueryRow(ctx, `SELECT id, prompt_context, filter_verdict FROM dot_worker_runs WHERE user_id = ? AND dedupe_key = ?
			ORDER BY created_at ASC LIMIT 1`, userID, base).Scan(&bid, &bctx, &bv) == nil {
			runID, promptCtx, verdict = bid, bctx, bv
		}
	}
	fb.RunID = runID
	var e BusDeltaContext
	if json.Unmarshal([]byte(promptCtx), &e) == nil {
		fb.EventID, fb.Thread = e.EventID, e.Thread
		fb.Source = e.Source
		if e.Connection != "" {
			fb.Source = e.Connection
		}
	}
	var v FilterVerdict
	if verdict.Valid && json.Unmarshal([]byte(verdict.String), &v) == nil {
		fb.Arm = v.Arm
		if v.Rule != "" && v.Arm == "" {
			fb.Arm = v.Rule
		}
		if (v.Rule == "" || v.Rule == "batch") && v.Arm != "" && v.Error == "" && v.unjudgedReason() == "" {
			p := v.P
			fb.P = &p
		}
	}
	return fb
}

// SetFeedback puts the person's mark on a card, replacing the one it had; an empty reason withdraws it. A third «not
// mine» of one source turns into a rule that demotes it; «important» or «missed» on that source turns the rule off.
func (s *Service) SetFeedback(ctx context.Context, userID, msgID, reason, note string) (*Feedback, error) {
	reason = strings.TrimSpace(reason)
	if reason != "" && !validFeedback(reason) {
		return nil, httpx.Invalid("reason", "Неизвестная отметка")
	}
	m, err := s.getMessage(ctx, userID, msgID)
	if err != nil {
		return nil, err
	}
	now := store.Ms(s.d.Now())
	var current string
	_ = s.d.DB.QueryRow(ctx, `SELECT reason FROM dot_feedback WHERE user_id = ? AND message_id = ? AND revoked_at = 0 ORDER BY created_at DESC LIMIT 1`,
		userID, m.ID).Scan(&current)
	if current == reason && reason != "" {
		return s.activeFeedbackOf(ctx, userID, m.ID)
	}
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_feedback SET revoked_at = ? WHERE user_id = ? AND message_id = ? AND revoked_at = 0`, now, userID, m.ID); err != nil {
		return nil, err
	}
	if current == FeedbackNotMine {
		// A withdrawn or changed «not mine» no longer counts: the demotion it made may have to go.
		s.recheckDemotion(ctx, userID, s.feedbackContext(ctx, userID, m))
	}
	if reason == "" {
		return nil, nil
	}
	fb := s.feedbackContext(ctx, userID, m)
	fb.ID, fb.Reason, fb.Note, fb.CreatedAt = newID("dfb"), reason, clip(strings.TrimSpace(note), 500), now
	var p any
	if fb.P != nil {
		p = *fb.P
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_feedback (id, user_id, message_id, reason, note, run_id, event_id, case_id, source, thread, arm, p, importance, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		fb.ID, userID, fb.MessageID, fb.Reason, fb.Note, fb.RunID, fb.EventID, fb.CaseID, fb.Source, fb.Thread, fb.Arm, p, fb.Importance, fb.CreatedAt); err != nil {
		return nil, err
	}
	s.applyFeedbackRule(ctx, userID, fb)
	return &fb, nil
}

func (s *Service) activeFeedbackOf(ctx context.Context, userID, msgID string) (*Feedback, error) {
	list, err := s.listFeedback(ctx, `user_id = ? AND message_id = ? AND revoked_at = 0`, userID, msgID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

const feedbackColumns = `id, message_id, reason, note, run_id, event_id, case_id, source, thread, arm, p, importance, created_at, revoked_at`

func (s *Service) listFeedback(ctx context.Context, where string, args ...any) ([]Feedback, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT `+feedbackColumns+` FROM dot_feedback WHERE `+where+` ORDER BY created_at DESC LIMIT 5000`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Feedback
	for rows.Next() {
		var f Feedback
		var p sql.NullFloat64
		if err := rows.Scan(&f.ID, &f.MessageID, &f.Reason, &f.Note, &f.RunID, &f.EventID, &f.CaseID, &f.Source, &f.Thread, &f.Arm, &p,
			&f.Importance, &f.CreatedAt, &f.RevokedAt); err != nil {
			return nil, err
		}
		if p.Valid {
			v := p.Float64
			f.P = &v
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// withFeedback puts the person's active mark on each message.
func (s *Service) withFeedback(ctx context.Context, userID string, msgs []Message) {
	if s.d.DB == nil || len(msgs) == 0 || userID == "" {
		return
	}
	rows, err := s.d.DB.Query(ctx, `SELECT message_id, reason FROM dot_feedback WHERE user_id = ? AND revoked_at = 0 AND created_at >= ?`,
		userID, msgs[0].CreatedAt-24*3600*1000)
	if err != nil {
		return
	}
	defer rows.Close()
	marks := map[string]string{}
	for rows.Next() {
		var id, reason string
		if rows.Scan(&id, &reason) == nil {
			marks[id] = reason
		}
	}
	for i := range msgs {
		msgs[i].Feedback = marks[msgs[i].ID]
	}
}

// Demoting a source the person keeps calling «not mine».
const (
	demoteAfter      = 3
	demoteWindow     = 30 * 24 * time.Hour
	demotePresetPref = "feedback-not-mine:"
)

func feedbackKey(fb Feedback) string {
	if fb.Thread != "" {
		return fb.Thread
	}
	return fb.Source
}

// applyFeedbackRule demotes a source after demoteAfter «not mine» in the window with no «important» of it, and turns
// the rule off when the person marks one of its events as important or missed (the rule is not deleted).
func (s *Service) applyFeedbackRule(ctx context.Context, userID string, fb Feedback) {
	key := feedbackKey(fb)
	if key == "" {
		return
	}
	preset := demotePresetPref + clip(key, 60)
	since := store.Ms(s.d.Now().Add(-demoteWindow))
	switch feedbackLabel(fb.Reason) {
	case 1:
		var id string
		if s.d.DB.QueryRow(ctx, `SELECT id FROM dot_rules WHERE user_id = ? AND preset_key = ? AND enabled = 1`, userID, preset).Scan(&id) == nil {
			off := false
			if _, err := s.UpdateRule(ctx, userID, id, RulePatch{Enabled: &off}); err != nil {
				s.d.Log.Warn("dot feedback: demote rule not turned off", "rule", id, "error", err)
			}
		}
		return
	}
	if fb.Reason != FeedbackNotMine {
		return
	}
	var notMine, needed int
	col := "thread"
	if fb.Thread == "" {
		col = "source"
	}
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(DISTINCT message_id) FROM dot_feedback WHERE user_id = ? AND `+col+` = ? AND reason = ? AND revoked_at = 0 AND created_at >= ?`,
		userID, key, FeedbackNotMine, since).Scan(&notMine)
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_feedback WHERE user_id = ? AND `+col+` = ? AND reason IN (?, ?) AND revoked_at = 0 AND created_at >= ?`,
		userID, key, FeedbackImportant, FeedbackMissed, since).Scan(&needed)
	if notMine < demoteAfter || needed > 0 {
		return
	}
	_, err := s.UpsertRule(ctx, userID, Rule{
		PresetKey: preset,
		Title:     clip("Реже: "+key, maxRuleTitleRunes),
		Instruction: fmt.Sprintf("События из %s человек %d раза убрал как лишние. Если к нему там прямо не обращаются и не ждут его ответа, "+
			"ставь важность не выше 2 и не зови шаг работы. Правило снимается, если он отметит событие оттуда как важное.", key, notMine),
		Scope:   RuleScopeTriage,
		Enabled: true,
	})
	if err != nil {
		s.d.Log.Warn("dot feedback: demote rule not made", "source", key, "error", err)
	}
}

// recheckDemotion turns a source's demotion off when its «not mine» marks fell under demoteAfter.
func (s *Service) recheckDemotion(ctx context.Context, userID string, fb Feedback) {
	key := feedbackKey(fb)
	if key == "" {
		return
	}
	col := "thread"
	if fb.Thread == "" {
		col = "source"
	}
	var notMine int
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(DISTINCT message_id) FROM dot_feedback WHERE user_id = ? AND `+col+` = ? AND reason = ? AND revoked_at = 0 AND created_at >= ?`,
		userID, key, FeedbackNotMine, store.Ms(s.d.Now().Add(-demoteWindow))).Scan(&notMine)
	var id string
	if notMine < demoteAfter && s.d.DB.QueryRow(ctx, `SELECT id FROM dot_rules WHERE user_id = ? AND preset_key = ? AND enabled = 1`,
		userID, demotePresetPref+clip(key, 60)).Scan(&id) == nil {
		off := false
		_, _ = s.UpdateRule(ctx, userID, id, RulePatch{Enabled: &off})
	}
}

// demoteRuleOn says whether the demote rule of a source is on (for tests and the report).
func (s *Service) demoteRuleOn(ctx context.Context, userID, key string) bool {
	var en int
	return s.d.DB.QueryRow(ctx, `SELECT enabled FROM dot_rules WHERE user_id = ? AND preset_key = ?`, userID, demotePresetPref+clip(key, 60)).Scan(&en) == nil && en == 1
}

// CalibrationBin is the share of needed events among the labelled ones whose p fell in [From, To).
type CalibrationBin struct {
	From     float64 `json:"from"`
	To       float64 `json:"to"`
	Labelled int     `json:"labelled"`
	Needed   int     `json:"needed"`
}

// ArmCalibration is what the person's marks say of one arm of the filter.
type ArmCalibration struct {
	Arm       string           `json:"arm"`
	Labelled  int              `json:"labelled"`
	Needed    int              `json:"needed"`
	NotNeeded int              `json:"notNeeded"`
	Bins      []CalibrationBin `json:"bins"`
	Threshold float64          `json:"threshold"`
	// LostAtThreshold are the needed events under the threshold, CutAtThreshold the not needed ones it stopped.
	LostAtThreshold int `json:"lostAtThreshold"`
	CutAtThreshold  int `json:"cutAtThreshold"`
	// Suggested is the highest threshold that loses none of the needed events (never above current+0.1 without any).
	Suggested      float64 `json:"suggested"`
	CutAtSuggested int     `json:"cutAtSuggested"`
	Brier          float64 `json:"brier"`
	Note           string  `json:"note,omitempty"`
}

// calibrationMinLabels is how many marks an arm needs before a threshold is suggested.
const calibrationMinLabels = 8

// LabelledP is one marked event with the filter's p.
type LabelledP struct {
	P      float64
	Needed bool
}

// Calibrate reads the person's marks of one arm against its threshold.
func Calibrate(arm string, labels []LabelledP, threshold float64) ArmCalibration {
	c := ArmCalibration{Arm: arm, Threshold: threshold, Suggested: threshold}
	for i := 0; i < 5; i++ {
		c.Bins = append(c.Bins, CalibrationBin{From: float64(i) / 5, To: float64(i+1) / 5})
	}
	var brier float64
	minNeeded := 2.0
	for _, l := range labels {
		c.Labelled++
		y := 0.0
		if l.Needed {
			c.Needed++
			y = 1
			minNeeded = math.Min(minNeeded, l.P)
			if l.P < threshold {
				c.LostAtThreshold++
			}
		} else {
			c.NotNeeded++
			if l.P < threshold {
				c.CutAtThreshold++
			}
		}
		brier += (l.P - y) * (l.P - y)
		b := int(l.P * 5)
		b = max(0, min(b, 4))
		c.Bins[b].Labelled++
		if l.Needed {
			c.Bins[b].Needed++
		}
	}
	if c.Labelled > 0 {
		c.Brier = math.Round(brier/float64(c.Labelled)*1000) / 1000
	}
	if c.Labelled < calibrationMinLabels {
		c.Note = fmt.Sprintf("мало разметки: %d из %d", c.Labelled, calibrationMinLabels)
		return c
	}
	var best float64
	if c.Needed == 0 {
		best = math.Min(threshold+0.1, 0.9)
		c.Note = "нет ни одного нужного события: порог поднят осторожно"
	} else {
		// The highest step of 0.05 under the least p of a needed event, never above 0.9.
		best = math.Floor(minNeeded*20) / 20
		if best >= minNeeded {
			best -= 0.05
		}
		best = math.Max(0.05, math.Min(best, 0.9))
	}
	c.Suggested = math.Round(best*100) / 100
	for _, l := range labels {
		if !l.Needed && l.P < c.Suggested {
			c.CutAtSuggested++
		}
	}
	return c
}

// FeedbackReport is the person's marks over some days: by reason, by arm with calibration, and the misses.
type FeedbackReport struct {
	Days     int              `json:"days"`
	ByReason map[string]int   `json:"byReason"`
	Arms     []ArmCalibration `json:"arms"`
	// Missed are the events the person needed that Metis showed quietly (importance ≤2) or late: the eval set of misses.
	Missed []Feedback `json:"missed"`
	Rules  []string   `json:"rules,omitempty"`
}

// FeedbackReport sums the person's active marks since a time.
func (s *Service) FeedbackReport(ctx context.Context, userID string, since time.Time) (FeedbackReport, error) {
	rep := FeedbackReport{ByReason: map[string]int{}}
	list, err := s.listFeedback(ctx, `user_id = ? AND revoked_at = 0 AND created_at >= ?`, userID, store.Ms(since))
	if err != nil {
		return rep, err
	}
	byArm := map[string][]LabelledP{}
	for _, f := range list {
		rep.ByReason[f.Reason]++
		label := feedbackLabel(f.Reason)
		if f.P != nil && label != 0 && f.Arm != "" {
			byArm[f.Arm] = append(byArm[f.Arm], LabelledP{P: *f.P, Needed: label > 0})
		}
		if f.Reason == FeedbackMissed || f.Reason == FeedbackLate || (f.Reason == FeedbackImportant && f.Importance > 0 && f.Importance <= 2) {
			rep.Missed = append(rep.Missed, f)
		}
	}
	cfg := s.FilterConfigForUser(ctx, userID)
	arms := make([]string, 0, len(byArm))
	for a := range byArm {
		arms = append(arms, a)
	}
	sort.Strings(arms)
	for _, a := range arms {
		rep.Arms = append(rep.Arms, Calibrate(a, byArm[a], cfg.Threshold))
	}
	rows, err := s.d.DB.Query(ctx, `SELECT title FROM dot_rules WHERE user_id = ? AND preset_key LIKE ? AND enabled = 1`, userID, demotePresetPref+"%")
	if err == nil {
		for rows.Next() {
			var t string
			if rows.Scan(&t) == nil {
				rep.Rules = append(rep.Rules, t)
			}
		}
		rows.Close()
	}
	return rep, nil
}

// feedbackByArm is the person's marks on cards by day, the filter's arm and the mark (for the cost report).
func (s *Service) feedbackByArm(ctx context.Context, userID string, start, end time.Time, dayOf func(int64) string) (map[string]map[string]map[string]int, error) {
	if s.d.DB == nil {
		return nil, nil
	}
	rows, err := s.d.DB.Query(ctx, `SELECT f.arm, f.reason, m.created_at FROM dot_feedback f JOIN dot_messages m ON m.id = f.message_id
		WHERE f.user_id = ? AND f.revoked_at = 0 AND m.created_at >= ? AND m.created_at < ?`, userID, store.Ms(start), store.Ms(end))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]map[string]int{}
	for rows.Next() {
		var arm, reason string
		var at int64
		if err := rows.Scan(&arm, &reason, &at); err != nil {
			return nil, err
		}
		day := dayOf(at)
		if out[day] == nil {
			out[day] = map[string]map[string]int{}
		}
		if out[day][arm] == nil {
			out[day][arm] = map[string]int{}
		}
		out[day][arm][reason]++
	}
	return out, rows.Err()
}

func (s *Service) handleFeedback(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Reason string `json:"reason"`
		Note   string `json:"note"`
	}
	if r.Method != http.MethodDelete {
		if err := readJSON(r, &in); err != nil {
			return err
		}
	}
	fb, err := s.SetFeedback(r.Context(), p.User.ID, r.PathValue("id"), in.Reason, in.Note)
	if err != nil {
		return err
	}
	m, err := s.getMessage(r.Context(), p.User.ID, r.PathValue("id"))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"feedback": fb, "message": m})
	return nil
}
