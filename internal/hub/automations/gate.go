package automations

// A routine's gate and its signal (docs/hub/routines.md#the-gate).
//
// The gate is a command on the run's machine, read-only by contract and under a timeout, that decides whether the run
// is worth an agent: most «tell me if something changed» checks should not spend tokens. Before the run's conversation
// starts the hub asks the machine to run it (hubproto.OpRoutineGate) and reads the decision from what it printed: the
// last line that is a JSON object with `wake` — {"wake": false} or {"wake": true, "message": "…", "state": "…"} — or,
// with no such line, the exit code: 0 wakes, 1 lets the agent sleep, anything else (or the timeout) is the gate's
// failure, and the run fails as a run that did not start. A run the gate let sleep ends `skipped`: no conversation, only
// the counts move. A run by hand or by a signal is not gated: the person or the alert already decided.
//
// The signal is a run with a text: POST <p>/rules/{id}/fire by the owner, or POST <p>/fire/{id} with the rule's fire
// key from outside (an alert's webhook: the body is the text). The text goes into the run's prompt as data.

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const (
	gateDefaultTimeout = 30
	maxGateCommand     = 4000
	maxGateMessage     = 8 << 10
	maxFireText        = 32 << 10
	// skippedKeep is how long a skipped run stays: longer than the schedule looks back for a missed slot.
	skippedKeep = 3 * 24 * time.Hour
)

// RunGate is a routine's precondition.
type RunGate struct {
	// Command runs as `sh -c` in the machine's work folder, with the routine's memory in HARNESS_ROUTINE_STATE. A
	// connector's question is a command too: `harnessly connector read …`.
	Command    string `json:"command"`
	TimeoutSec int    `json:"timeoutSec,omitempty"`
}

// GateCounts are a rule's gate checks so far and how many woke the agent.
type GateCounts struct {
	Checks int    `json:"checks"`
	Wakes  int    `json:"wakes"`
	LastAt string `json:"lastAt,omitempty"`
}

func checkGate(g *RunGate) error {
	if g == nil {
		return nil
	}
	g.Command = strings.TrimSpace(g.Command)
	switch {
	case g.Command == "":
		return invalid("Предусловие: нужна команда (gate.command)")
	case len(g.Command) > maxGateCommand:
		return invalid("Предусловие: команда длиннее 4000 символов")
	case g.TimeoutSec < 0 || g.TimeoutSec > hubproto.GateMaxTimeout:
		return invalid("Предусловие: timeoutSec от 1 до 120")
	}
	if g.TimeoutSec == 0 {
		g.TimeoutSec = gateDefaultTimeout
	}
	return nil
}

// gateDecision is what a gate's command came to.
type gateDecision struct {
	Wake    bool
	Message string
	State   *string
}

// decideGate reads the decision from the command's answer; an error is the gate's failure.
func decideGate(ans hubproto.GateAnswer) (gateDecision, error) {
	lines := strings.Split(strings.TrimSpace(ans.Stdout), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var v struct {
			Wake    *bool   `json:"wake"`
			Message string  `json:"message"`
			State   *string `json:"state"`
		}
		if json.Unmarshal([]byte(line), &v) != nil || v.Wake == nil {
			continue
		}
		d := gateDecision{Wake: *v.Wake, Message: clip(strings.TrimSpace(v.Message), maxGateMessage), State: v.State}
		if d.State != nil {
			st := clip(*d.State, maxState)
			d.State = &st
		}
		return d, nil
	}
	switch {
	case ans.TimedOut:
		return gateDecision{}, errors.New("предусловие не уложилось в своё время")
	case ans.ExitCode == 0:
		return gateDecision{Wake: true, Message: clip(strings.TrimSpace(ans.Stdout), maxGateMessage)}, nil
	case ans.ExitCode == 1:
		return gateDecision{}, nil
	}
	msg := "предусловие завершилось с кодом " + strconv.Itoa(ans.ExitCode)
	if e := strings.TrimSpace(ans.Stderr); e != "" {
		msg += ": " + clip(e, 500)
	}
	return gateDecision{}, errors.New(msg)
}

// GateWakes interprets a dry-run gate response using the scheduler's decision rules.
func GateWakes(ans hubproto.GateAnswer) (bool, error) {
	decision, err := decideGate(ans)
	return decision.Wake, err
}

// gated says whether a run passes the routine's gate first: a routine's run by schedule or event, not by hand or signal.
func gated(rule Rule, run Run) bool {
	if rule.Routine == nil || rule.Routine.Gate == nil {
		return false
	}
	return !strings.HasPrefix(run.Fingerprint, "manual:") && !strings.HasPrefix(run.Fingerprint, "fire:")
}

// errGateUnknown says a connected agent cannot check this prerequisite.
var errGateUnknown = errors.New("the machine does not run gates")

// runGate asks the machine to run the gate and decides.
func (s *Service) runGate(ctx context.Context, rule Rule, run Run, machine string) (gateDecision, error) {
	g := rule.Routine.Gate
	timeout := g.TimeoutSec
	if timeout <= 0 {
		timeout = gateDefaultTimeout
	}
	raw, err := s.links.Do(ctx, machine, hubproto.OpRoutineGate, hubproto.GateCall{
		RunID: run.ID, Command: g.Command, TimeoutSec: timeout, State: rule.State,
	}, time.Duration(timeout)*time.Second+15*time.Second)
	if err != nil {
		if strings.Contains(err.Error(), "unknown operation") {
			return gateDecision{Wake: true}, errGateUnknown
		}
		return gateDecision{}, err
	}
	var ans hubproto.GateAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return gateDecision{}, errors.New("предусловие: машина ответила не так: " + err.Error())
	}
	return decideGate(ans)
}

// countGate moves the rule's counts after a check and keeps the state the gate left. It writes the columns alone: the
// rule's updated_at, which the schedule reads, stays.
func (s *Service) countGate(ctx context.Context, rule Rule, d gateDecision) {
	q := `gate_checks = COALESCE(gate_checks, 0) + 1, gate_wakes = COALESCE(gate_wakes, 0) + ?, gate_at = ?`
	args := []any{b2i(d.Wake), store.Ms(s.now())}
	if d.State != nil {
		q += `, state = ?`
		args = append(args, nullable(*d.State))
		if err := s.updateRoutineProgress(ctx, rule, q, args...); err != nil {
			s.log.Warn("routine gate state not kept", "rule", rule.ID, "error", err)
		}
		return
	}
	if _, err := s.db.Exec(ctx, "UPDATE automation_rules SET "+q+" WHERE id = ?", append(args, rule.ID)...); err != nil {
		s.log.Warn("routine gate not counted", "rule", rule.ID, "error", err)
	}
}

// skipRun ends a run the gate let sleep.
func (s *Service) skipRun(ctx context.Context, id string) {
	if _, err := s.db.Exec(ctx, `UPDATE automation_runs SET status = 'skipped', lease_until = NULL, result_token_hash = NULL, finished_at = ?
		WHERE id = ? AND status = 'running'`, store.Ms(s.now()), id); err != nil {
		s.log.Warn("automation run not skipped", "run", id, "error", err)
	}
}

// pruneSkipped drops the skipped runs old enough that no schedule looks at their slot again.
func (s *Service) pruneSkipped(ctx context.Context) {
	if _, err := s.db.Exec(ctx, `DELETE FROM automation_runs WHERE status = 'skipped' AND created_at < ?`, store.Ms(s.now().Add(-skippedKeep))); err != nil && ctx.Err() == nil {
		s.log.Warn("skipped runs not pruned", "error", err)
	}
}

// fireText reads the text of a run fired with one, empty for any other run.
func fireText(run Run) string {
	var ev struct {
		Fire struct {
			Text string `json:"text"`
		} `json:"fire"`
	}
	if json.Unmarshal(run.EventPayload, &ev) != nil {
		return ""
	}
	return ev.Fire.Text
}

// queueFire queues a run of the rule with a text: by its owner (by is their email) or from outside (by is "key").
func (s *Service) queueFire(ctx context.Context, rule Rule, text, by string) (QueueOutcome, error) {
	if rule.Routine != nil && rule.Routine.Workflow != nil && rule.Routine.Workflow.Listen != nil {
		return QueueOutcome{}, invalid("Ожидается событие подключённого источника")
	}
	if !rule.Enabled {
		return QueueOutcome{}, httpx.New(http.StatusConflict, "paused", "Задача на паузе: сначала возобнови её")
	}
	text = strings.TrimSpace(text)
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "�")
	}
	if len(text) > maxFireText {
		text = clip(text, maxFireText)
	}
	now := s.now()
	event, _ := json.Marshal(map[string]any{"fire": map[string]any{"text": text, "by": by, "at": now.UTC().Format(time.RFC3339)}})
	out, err := s.queueRun(ctx, rule, "fire:"+strconv.FormatInt(now.UnixMilli(), 10)+":"+newToken()[:8], event)
	if err != nil {
		return out, err
	}
	if !out.Queued {
		return out, httpx.New(http.StatusTooManyRequests, out.Reason, "Дневной лимит запусков исчерпан")
	}
	return out, nil
}

// fireBody is the owner's signal.
type fireBody struct {
	Text string `json:"text"`
}

// fireRule is POST <p>/rules/{id}/fire: a run now with a text, by the rule's owner.
func (s *Service) fireRule(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	rule, err := ruleOrNotFound(s.ruleOf(r.Context(), r.PathValue("id"), p.User.ID))
	if err != nil {
		return err
	}
	var b fireBody
	if err := json.NewDecoder(io.LimitReader(r.Body, maxFireText+4096)).Decode(&b); err != nil && !errors.Is(err, io.EOF) {
		return invalid("Тело: {\"text\": \"…\"}")
	}
	out, err := s.queueFire(r.Context(), rule, b.Text, p.User.Email)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusAccepted, out)
	return nil
}

// newFireKey is POST <p>/rules/{id}/fire-key: a new key to fire the rule from outside; the old one stops working. The
// key is shown once.
func (s *Service) newFireKey(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	rule, err := ruleOrNotFound(s.ruleOf(r.Context(), r.PathValue("id"), p.User.ID))
	if err != nil {
		return err
	}
	key, err := s.makeFireKey(r.Context(), rule)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, key)
	return nil
}

// FireKey is a new fire key with the address to post to.
type FireKey struct {
	Key string `json:"key"`
	URL string `json:"url"`
}

func (s *Service) makeFireKey(ctx context.Context, rule Rule) (FireKey, error) {
	key := "hfk_" + newToken()
	if _, err := s.db.Exec(ctx, `UPDATE automation_rules SET fire_key_hash = ? WHERE id = ?`, tokenHash(key), rule.ID); err != nil {
		return FireKey{}, err
	}
	return FireKey{Key: key, URL: strings.TrimRight(s.cfg.PublicURL, "/") + s.prefix + "/fire/" + rule.ID}, nil
}

// fireOutside is POST <p>/fire/{id} with `Authorization: Bearer <fire key>`: a run of the rule whose text is the body —
// its `text` when it is JSON with one, else the body itself (an alert's JSON as it came).
func (s *Service) fireOutside(w http.ResponseWriter, r *http.Request) error {
	if !s.Enabled() {
		return errOff
	}
	key := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if key == "" {
		key = r.Header.Get("X-Fire-Key")
	}
	ctx := r.Context()
	rule, err := s.ruleByID(ctx, r.PathValue("id"))
	var hash *string
	if err == nil {
		err = s.db.QueryRow(ctx, `SELECT fire_key_hash FROM automation_rules WHERE id = ?`, rule.ID).Scan(&hash)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err != nil || hash == nil || *hash == "" || key == "" || subtle.ConstantTimeCompare([]byte(*hash), []byte(tokenHash(key))) != 1 {
		return httpx.New(http.StatusForbidden, "forbidden", "Неверный ключ")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxFireText+1))
	if err != nil {
		return invalid("Тело не прочитано")
	}
	text := string(body)
	var b fireBody
	if json.Unmarshal(body, &b) == nil && strings.TrimSpace(b.Text) != "" {
		text = b.Text
	}
	out, err := s.queueFire(ctx, rule, text, "key")
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusAccepted, out)
	return nil
}
