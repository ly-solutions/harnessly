// Package automations is the hub's side of automations (docs/hub/automations.md): a rule turns an event from
// outside into a conversation on its owner's machine, the conversation reports what it did, and the owner approves or
// rejects it. The hub keeps the rules and runs (migration 0036), takes events at <platform api>/automations/hook,
// starts the conversation over the machine's link (conversations.start) and takes its automations.result.
//
// It is switched on by HUB_AUTOMATIONS; off, every route answers 503 {code: "automations_off"}.
package automations

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// Linker reaches a machine.
type Linker interface {
	Get(machineID string) *link.Link
	Do(ctx context.Context, machineID, op string, params any, timeout time.Duration) (json.RawMessage, error)
}

// Deps are what the service needs from the hub.
type Deps struct {
	Config *config.Config
	DB     *store.DB
	Auth   *auth.Service
	Links  Linker
	Log    *slog.Logger
	Now    func() time.Time
	// Gate holds the schedule and wait triggers behind SwitchTriggers; nil: on for everyone.
	Gate Gate
	// Bell puts a notice into a person's bell of harnessly (routines' results); nil: no notices.
	Bell func(ctx context.Context, userID, email, icon, key, title, text, link string) bool
	// Operates says whether the person may give tasks to the machine (its space and its access list); nil: only the
	// rule owner's own machines run it.
	Operates func(ctx context.Context, userID string, m store.Machine) bool
	// Bus is the journal of events (docs/hub/event-bus.md); nil: events reach the rules without being journaled.
	Bus *eventbus.Bus
}

// Service serves the rules and runs and starts the runs.
type Service struct {
	cfg    *config.Config
	db     *store.DB
	auth   *auth.Service
	links  Linker
	log    *slog.Logger
	now    func() time.Time
	prefix string
	client *http.Client
	gate   Gate
	bell   func(ctx context.Context, userID, email, icon, key, title, text, link string) bool
	bus    *eventbus.Bus
	// operates is Deps.Operates.
	operates func(ctx context.Context, userID string, m store.Machine) bool
	// hooks takes the webhooks the hub keeps (UseHooks).
	hooks   Hooks
	dot     *dot.Service
	replies replyTransport
	wake    chan struct{}
}

func New(d Deps) *Service {
	s := &Service{wake: make(chan struct{}, 1), cfg: d.Config, db: d.DB, auth: d.Auth, links: d.Links, log: d.Log, now: d.Now, client: &http.Client{}, gate: d.Gate, bell: d.Bell, bus: d.Bus, operates: d.Operates}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.prefix = strings.TrimRight(d.Config.DesignPlatformAPI, "/")
	if s.prefix == "" {
		s.prefix = "/api/platform"
	}
	s.prefix += "/automations"
	return s
}

// Enabled says whether HUB_AUTOMATIONS is on.
func (s *Service) Enabled() bool { return s.cfg.Automations }

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var (
	errOff     = httpx.New(http.StatusServiceUnavailable, "automations_off", "Автоматизации выключены: администратор хаба не включил HUB_AUTOMATIONS")
	errNoRule  = httpx.New(http.StatusNotFound, "not_found", "Правило не найдено")
	errNoRun   = httpx.New(http.StatusNotFound, "not_found", "Запуск не найден")
	errTaken   = httpx.New(http.StatusConflict, "name_taken", "Правило с таким именем уже есть")
	errDecided = httpx.New(http.StatusConflict, "not_awaiting", "Запуск уже не ждёт решения")
)

func invalid(msg string) error { return httpx.New(http.StatusBadRequest, "invalid_request", msg) }

func (s *Service) guard(fn func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error) http.Handler {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		p, err := s.auth.Authenticate(r)
		if err != nil {
			return err
		}
		if p == nil {
			return httpx.ErrUnauthenticated
		}
		if !s.Enabled() {
			return errOff
		}
		return fn(w, r, p)
	})
}

// Mount adds the routes under the platform API prefix.
func (s *Service) Mount(mux *http.ServeMux) {
	p := s.prefix
	mux.Handle("GET "+p+"/rules/{id}/access", s.guard(s.workflowAccess))
	mux.Handle("GET "+p+"/rules/{id}/reply-consent", s.guard(s.replyConsent))
	mux.Handle("POST "+p+"/rules/{id}/reply-consent", s.guard(s.replyConsent))
	mux.Handle("GET "+p+"/rules", s.guard(s.listRules))
	mux.Handle("POST "+p+"/rules", s.guard(s.createRule))
	mux.Handle("GET "+p+"/rules/{id}", s.guard(s.getRule))
	mux.Handle("PATCH "+p+"/rules/{id}", s.guard(s.patchRule))
	mux.Handle("DELETE "+p+"/rules/{id}", s.guard(s.removeRule))
	mux.Handle("GET "+p+"/runs", s.guard(s.listRuns))
	mux.Handle("GET "+p+"/routines", s.guard(s.listRoutines))
	mux.Handle("GET "+p+"/chat-results", s.guard(s.chatResults))
	mux.Handle("GET "+p+"/daily-digests", s.guard(s.digestSettings))
	mux.Handle("PATCH "+p+"/daily-digests", s.guard(s.digestSettings))
	mux.Handle("POST "+p+"/rules/{id}/run", s.guard(s.runNow))
	mux.Handle("POST "+p+"/rules/{id}/fire", s.guard(s.fireRule))
	mux.Handle("POST "+p+"/rules/{id}/fire-key", s.guard(s.newFireKey))
	mux.Handle("POST "+p+"/fire/{id}", httpx.Handler(s.fireOutside))
	mux.Handle("GET "+p+"/routines/feed", httpx.Handler(s.feed))
	mux.Handle("POST "+p+"/runs/{id}/decision", s.guard(s.decision))
	mux.Handle("POST "+p+"/hook", httpx.Handler(s.hook))
	mux.HandleFunc("POST "+p+"/hook/m/{machine}/{conn}", s.webhook)
	mux.HandleFunc("POST "+p+"/hook/m/{machine}/{conn}/{secret}", s.webhook)
	mux.HandleFunc("POST "+p+"/hook/t/{source}/{secret}", s.webhookHub)
	mux.Handle("POST "+p+"/callback", httpx.Handler(s.callback))
}

type ruleBody struct {
	ModelChain        *[]automationdef.ModelChoice `json:"modelChain"`
	ExpectedUpdatedAt *string                      `json:"expectedUpdatedAt"`
	Name              *string                      `json:"name"`
	Trigger           *Trigger                     `json:"trigger"`
	PromptTemplate    *string                      `json:"promptTemplate"`
	Model             *string                      `json:"model"`
	Limits            *Limits                      `json:"limits"`
	MachineID         *string                      `json:"machineId"`
	Enabled           *bool                        `json:"enabled"`
	Routine           *Routine                     `json:"routine"`
	// State replaces a routine's memory; "" clears it.
	State *string `json:"state"`
}

func validLimits(l Limits) error {
	if l.MaxRunsPerDay != nil && (*l.MaxRunsPerDay < 0 || *l.MaxRunsPerDay > 1000) {
		return invalid("maxRunsPerDay: от 0 до 1000")
	}
	for _, h := range []*int{l.QuietHoursStartMsk, l.QuietHoursEndMsk} {
		if h != nil && (*h < 0 || *h > 23) {
			return invalid("Тихие часы: час от 0 до 23")
		}
	}
	return nil
}

// apply puts the body's fields on r and checks the result.
func (s *Service) apply(ctx context.Context, r *Rule, b ruleBody) error {
	if b.Name != nil {
		r.Name = strings.TrimSpace(*b.Name)
	}
	if b.Trigger != nil {
		r.Trigger = *b.Trigger
	}
	if b.PromptTemplate != nil {
		r.PromptTemplate = *b.PromptTemplate
	}
	if b.Model != nil {
		r.Model = strings.TrimSpace(*b.Model)
	}
	if b.Limits != nil {
		r.Limits = *b.Limits
	}
	if b.MachineID != nil {
		r.MachineID = strings.TrimSpace(*b.MachineID)
	}
	if b.Enabled != nil {
		if *b.Enabled && !r.Enabled {
			r.FailStreak, r.PausedReason = 0, ""
		}
		r.Enabled = *b.Enabled
	}
	if b.Routine != nil {
		if r.Routine != nil && r.Routine.Workflow != nil {
			b.Routine.Machine, b.Routine.ChatID = r.Routine.Machine, r.Routine.ChatID
		}
		r.Routine = b.Routine
	}
	if b.ExpectedUpdatedAt != nil && (*b.ExpectedUpdatedAt == "" || *b.ExpectedUpdatedAt != r.UpdatedAt) {
		return errRevision
	}
	if b.ModelChain != nil {
		if r.Routine == nil {
			return invalid("modelChain доступен для автоматизаций")
		}
		r.Routine.ModelChain = *b.ModelChain
		r.Model = ""
	} else if b.Model != nil && r.Routine != nil && b.Routine == nil {
		r.Routine.ModelChain = nil
	}
	if b.State != nil {
		r.State = clip(*b.State, maxState)
	}
	if b.Enabled != nil && !*b.Enabled && b.Routine == nil && b.ModelChain == nil && b.Trigger == nil && b.Model == nil && b.MachineID == nil && b.PromptTemplate == nil && b.Name == nil && b.State == nil {
		return nil // Revoked access must never prevent stopping an existing task.
	}
	if err := checkRoutine(r.Routine); err != nil {
		return err
	}
	if r.Routine != nil && r.Routine.GateJS != "" {
		if !s.dotRoutine(ctx, *r) {
			return invalid("JS-предпроверка доступна с Дотом")
		}
		if err := s.dot.CheckRoutineConnections(ctx, r.OwnerID, r.Routine.GateConnections); err != nil {
			return invalid(err.Error())
		}
	}
	if err := s.validateWorkflow(ctx, *r); err != nil {
		return err
	}
	if rt := r.Routine; rt != nil && len(rt.ModelChain) > 0 && (b.ModelChain != nil || b.Routine != nil) && s.dot != nil {
		preferred := firstNonEmpty(r.MachineID, rt.Machine)
		if !s.dot.VerifyAutomationModels(ctx, r.OwnerID, preferred, rt.ModelChain) {
			return invalid("Модель недоступна исполнителю. Проверьте capabilities.models")
		}
	}
	routineDefaults(r)
	if r.Model == "" && r.Routine == nil {
		r.Model = "sonnet"
	}
	switch {
	case r.Name == "" || len(r.Name) > 120:
		return invalid("Имя правила: от 1 до 120 символов")
	case strings.TrimSpace(r.PromptTemplate) == "" || len(r.PromptTemplate) > 20000:
		return invalid("Текст задачи: от 1 до 20000 символов")
	}
	if err := checkTrigger(&r.Trigger); err != nil {
		return err
	}
	if b.Trigger != nil && r.Trigger.newKind() && !s.triggersOn(ctx, r.OwnerID) {
		return httpx.New(http.StatusForbidden, "triggers_off", "Расписания и ожидания в автоматизациях пока включены не всем")
	}
	if err := validLimits(r.Limits); err != nil {
		return err
	}
	if r.MachineID != "" {
		var n int
		if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM machines WHERE id = ? AND created_by = ? AND revoked_at IS NULL`, r.MachineID, r.OwnerID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return invalid("Это не ваша машина")
		}
	}
	return nil
}

func (s *Service) listRules(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	rules, err := s.rules(r.Context(), p.User.ID, false)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"rules": rules})
	return nil
}

func (s *Service) createRule(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var b ruleBody
	if err := httpx.Decode(r, &b); err != nil {
		return err
	}
	rule := Rule{OwnerID: p.User.ID}
	if err := s.apply(r.Context(), &rule, b); err != nil {
		return err
	}
	rule, ok, err := s.addRule(r.Context(), rule)
	if err != nil {
		return err
	}
	if !ok {
		return errTaken
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"rule": rule})
	return nil
}

func ruleOrNotFound(r Rule, err error) (Rule, error) {
	if err == store.ErrNotFound {
		return Rule{}, errNoRule
	}
	return r, err
}

func (s *Service) getRule(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	rule, err := ruleOrNotFound(s.ruleOf(r.Context(), r.PathValue("id"), p.User.ID))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"rule": rule})
	return nil
}

func (s *Service) patchRule(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var b ruleBody
	if err := httpx.Decode(r, &b); err != nil {
		return err
	}
	rule, err := ruleOrNotFound(s.ruleOf(r.Context(), r.PathValue("id"), p.User.ID))
	if err != nil {
		return err
	}
	if strings.HasPrefix(rule.ID, digestRulePrefix) {
		return invalid("Измени расписание сводки в настройках Метиса")
	}
	if err := s.apply(r.Context(), &rule, b); err != nil {
		return err
	}
	if err := s.saveRevision(r.Context(), rule, b.ExpectedUpdatedAt); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return errTaken
		}
		return err
	}
	rule, err = s.ruleOf(r.Context(), rule.ID, p.User.ID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"rule": rule})
	return nil
}

func (s *Service) removeRule(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if strings.HasPrefix(r.PathValue("id"), digestRulePrefix) {
		return invalid("Выключи сводку в настройках Метиса")
	}
	gone, err := s.deleteRule(r.Context(), r.PathValue("id"), p.User.ID)
	if err != nil {
		return err
	}
	if !gone {
		return errNoRule
	}
	httpx.NoContent(w)
	return nil
}

func (s *Service) listRuns(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	runs, err := s.runs(r.Context(), p.User.ID, r.URL.Query().Get("rule"), 50)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"runs": runs})
	return nil
}

// decision is the owner's answer to a finished run: {action: "approve"|"reject"}. The hub records it and, when it is set
// up for GitLab and the owner is an operator, merges or closes the run's merge request (actions.go,
// docs/hub/automations.md).
func (s *Service) decision(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var b struct {
		Action string `json:"action"`
	}
	if err := httpx.Decode(r, &b); err != nil {
		return err
	}
	status := map[string]string{"approve": StatusApproved, "reject": StatusRejected}[b.Action]
	if status == "" {
		return invalid("action: approve или reject")
	}
	operator, err := s.operator(r.Context(), p.User.ID)
	if err != nil {
		return err
	}
	run, ok, err := s.decide(r.Context(), r.PathValue("id"), p.User.ID, status)
	if err == store.ErrNotFound {
		return errNoRun
	}
	if err != nil {
		return err
	}
	if !ok {
		return errDecided
	}
	var out Outcome
	if operator || p.Admin || run.MRURL == "" || !s.gitlabOn() {
		out = s.settle(r.Context(), run)
	} else {
		out = Outcome{Run: run, Reason: "only an administrator or an operator of automations merges or closes merge requests with the hub's token: do it in GitLab"}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"run": out.Run, "merged": out.Merged, "reason": out.Reason})
	return nil
}

// matchesFilter says whether the event has every field of the filter with the same value. An object in the filter is
// matched the same way, field by field: {"facts": {"kind": "ci.failed"}} takes an event whose facts have that kind among
// others.
func matchesFilter(filter map[string]any, event map[string]any) bool {
	for k, want := range filter {
		got, ok := event[k]
		if !ok {
			return false
		}
		if sub, isObj := want.(map[string]any); isObj {
			have, ok := got.(map[string]any)
			if !ok || !matchesFilter(sub, have) {
				return false
			}
			continue
		}
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		if string(a) != string(b) {
			return false
		}
	}
	return true
}

// hook takes an event from outside: {source, fingerprint, event}, with HUB_AUTOMATIONS_SECRET in X-Automation-Secret.
// Every enabled rule of that source whose filter the event meets gets a queued run.
func (s *Service) hook(w http.ResponseWriter, r *http.Request) error {
	if !s.Enabled() {
		return errOff
	}
	given := r.Header.Get("X-Automation-Secret")
	if s.cfg.AutomationsSecret == "" || subtle.ConstantTimeCompare([]byte(given), []byte(s.cfg.AutomationsSecret)) != 1 {
		return httpx.ErrForbidden
	}
	var b struct {
		Source      string          `json:"source"`
		Fingerprint string          `json:"fingerprint"`
		Event       json.RawMessage `json:"event"`
	}
	if err := httpx.Decode(r, &b); err != nil {
		return err
	}
	var event map[string]any
	if b.Source == "" || b.Fingerprint == "" || len(b.Fingerprint) > 500 || json.Unmarshal(b.Event, &event) != nil || event == nil {
		return invalid("Нужны source, fingerprint и event (объект)")
	}
	if reserved(b.Source) {
		return invalid(`Источники "schedule" и "wait" хаб ставит сам`)
	}
	s.journal(r.Context(), hookBusEvent("", b.Source, b.Fingerprint, event))
	results, waits, err := s.take(r.Context(), "", b.Source, b.Fingerprint, event, b.Event)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"matched": len(results), "results": results, "waits": waits})
	return nil
}

// take queues the runs of an event for the enabled rules of its source, of every operator ("" — the deployment's /hook,
// see operator) or of one owner (a machine's connector event): every rule whose filter the event meets gets a queued
// run, and every wait the event starts or stops moves.
func (s *Service) take(ctx context.Context, owner, source, fingerprint string, event map[string]any, raw json.RawMessage) ([]map[string]any, []WaitOutcome, error) {
	rules, err := s.rules(ctx, owner, true)
	if err != nil {
		return nil, nil, err
	}
	results := []map[string]any{}
	waits := []WaitOutcome{}
	on := map[string]bool{}
	operators := map[string]bool{}
	for _, rule := range rules {
		if owner == "" {
			v, seen := operators[rule.OwnerID]
			if !seen {
				if v, err = s.operator(ctx, rule.OwnerID); err != nil {
					return nil, nil, err
				}
				operators[rule.OwnerID] = v
			}
			if !v {
				continue
			}
		}
		if rule.Trigger.Wait != nil {
			v, seen := on[rule.OwnerID]
			if !seen {
				v = s.triggersOn(ctx, rule.OwnerID)
				on[rule.OwnerID] = v
			}
			if !v {
				continue
			}
			out, ok, err := s.onWait(ctx, rule, source, event, raw)
			if err != nil {
				return nil, nil, err
			}
			if ok {
				s.log.Info("automation event touched a wait", "rule", rule.ID, "armed", out.Armed, "cleared", out.Cleared)
				waits = append(waits, out)
			}
			continue
		}
		if rule.Trigger.Source != source || !matchesFilter(rule.Trigger.Filter, event) {
			continue
		}
		out, err := s.queueRun(ctx, rule, fingerprint, raw)
		if err != nil {
			return nil, nil, err
		}
		s.log.Info("automation event matched a rule", "rule", rule.ID, "queued", out.Queued, "reason", out.Reason)
		results = append(results, map[string]any{"ruleId": rule.ID, "queued": out.Queued, "runId": out.RunID, "reason": out.Reason})
	}
	return results, waits, nil
}

var (
	issueRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}-\d{1,9}$`)
	mrRe    = regexp.MustCompile(`^https://[^\s/]+/\S*$`)
)

// textKeys are what a connector event must not carry to the hub: the text of a letter or a message stays on the
// machine, and the agent of a run reads it there by the event's ref (docs/connectors.md).
var textKeys = []string{"title", "excerpt", "text", "body", "content", "snippet"}

// connectorEvent takes the automations.event of a machine: a connector's event, for the rules of the machine's owner
// only. It never blocks the link.
func (s *Service) connectorEvent(m store.Machine, ev link.Event) {
	safego.Go("automations connector event", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		results, err := s.machineEvent(ctx, m, ev.Raw)
		if err != nil {
			s.log.Warn("connector event not taken", "machine", m.ID, "error", err)
			return
		}
		s.log.Info("connector event taken", "machine", m.ID, "matched", len(results))
	})
}

// machineEvent queues the runs of a machine's connector event for the rules of the machine's owner, with the text keys
// dropped. The frame is {event: "automations.event", source, fingerprint, data}: what /hook takes, with the event under
// data because "event" names the frame.
func (s *Service) machineEvent(ctx context.Context, m store.Machine, raw json.RawMessage) ([]map[string]any, error) {
	var b struct {
		Source      string         `json:"source"`
		Fingerprint string         `json:"fingerprint"`
		Event       map[string]any `json:"data"`
	}
	if json.Unmarshal(raw, &b) != nil || b.Source == "" || b.Fingerprint == "" || len(b.Fingerprint) > 500 || b.Event == nil {
		return nil, invalid("Нужны source, fingerprint и event (объект)")
	}
	if reserved(b.Source) || m.CreatedBy == "" {
		return nil, invalid("Источник или машина не подходят")
	}
	// The text of a chat message goes to the journal sealed for its owner, never to the rules.
	content := str(b.Event, "content")
	for _, k := range textKeys {
		delete(b.Event, k)
	}
	clean, err := json.Marshal(b.Event)
	if err != nil {
		return nil, err
	}
	be := machineBusEvent(m, b.Source, b.Fingerprint, b.Event)
	be.Content = content
	s.journal(ctx, be)
	results, _, err := s.take(ctx, m.CreatedBy, b.Source, b.Fingerprint, b.Event, clean)
	return results, err
}

// Event takes what a machine's agent sends about automations: a run's report (automations.result) or a connector's
// event (automations.event). It never blocks the link.
func (s *Service) Event(m store.Machine, ev link.Event) {
	if !s.Enabled() {
		return
	}
	if ev.Name == hubproto.EventAutomationEvent {
		s.connectorEvent(m, ev)
		return
	}
	if ev.Name != hubproto.EventAutomationResult {
		return
	}
	var e Report
	if json.Unmarshal(ev.Raw, &e) != nil || e.RunID == "" || e.ResultToken == "" {
		return
	}
	safego.Go("automations Event", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		// What the conversation wrote is kept only when it looks like what it should be.
		if e.BugIssueID != "" && !issueRe.MatchString(e.BugIssueID) {
			s.log.Warn("automation report: malformed bugIssueId dropped", "run", e.RunID)
			e.BugIssueID = ""
		}
		if e.MRURL != "" && !mrRe.MatchString(e.MRURL) {
			s.log.Warn("automation report: disallowed mrUrl dropped", "run", e.RunID)
			e.MRURL = ""
		}
		if len(e.Summary) > 8000 {
			e.Summary = clip(e.Summary, 8000)
		}
		if rule, err := s.ruleOfRun(ctx, e.RunID); err == nil && rule.Routine != nil {
			if _, err := s.recordRoutine(ctx, rule, e); err != nil {
				s.log.Warn("routine report not taken", "machine", m.ID, "run", e.RunID, "error", err)
			}
			return
		}
		if err := s.recordResult(ctx, e.RunID, e.ResultToken, e.Summary, e.BugIssueID, e.MRURL); err != nil {
			s.log.Warn("automation report not taken", "machine", m.ID, "run", e.RunID, "error", err)
			return
		}
		if run, err := s.runByID(ctx, e.RunID); err == nil {
			s.notify(ctx, run)
		}
	})
}
