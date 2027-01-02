package agenteval

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/designkit"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/pricing"
)

// Model is one column of the matrix: an agent CLI and the model it runs.
type Model struct {
	// Key names the column in the report ("haiku", "codex:gpt-5.6-sol").
	Key    string `json:"key"`
	Agent  string `json:"agent"`
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
}

// The bus assigns an ID before it delivers a chat message. Without it
// eventLead omits the entire authorship block, including all rules about
// outgoing questions. Preserve the recorded envelope and its unknown fields.
// The synthetic ID depends on the input, never on a scenario label.
func standChatEvent(raw string, event dot.BusDeltaContext) string {
	if event.Type != "chat.message" || event.EventID != "" {
		return raw
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) != nil || fields == nil {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	fields["eventId"], _ = json.Marshal("ev_" + hex.EncodeToString(sum[:12]))
	body, _ := json.Marshal(fields)
	return string(body)
}

// ParseModel reads "haiku", "opus", "claude:<id>" or "codex:<model>".
func ParseModel(s string) (Model, error) {
	s = strings.TrimSpace(s)
	agent, model, ok := strings.Cut(s, ":")
	if !ok {
		agent, model = "claude", s
	}
	if agent != "claude" && agent != "codex" {
		return Model{}, fmt.Errorf("%q: a model is <name> (Claude) or claude:<id> / codex:<model>", s)
	}
	if model == "" && agent == "claude" {
		return Model{}, fmt.Errorf("%q: which model", s)
	}
	return Model{Key: s, Agent: agent, Model: model}, nil
}

// Cell is one run of the matrix.
type Cell struct {
	Scenario *Scenario
	Variant  Variant
	Model    Model
	Rep      int
}

// Key is what makes two runs the same run: the cache's key.
func (c Cell) Key(setup string) string {
	modelKey := c.Model.Key
	if c.Model.Effort != "" {
		modelKey += "@effort=" + c.Model.Effort
	}
	h := sha256.Sum256([]byte(strings.Join([]string{c.Scenario.ID, c.Scenario.Fingerprint(), c.Variant.ID, c.Variant.Text, modelKey,
		setup, fmt.Sprint(c.Rep)}, "\x00")))
	return hex.EncodeToString(h[:])[:16]
}

// States of a run.
const (
	Pass  = "pass"
	Fail  = "fail"
	Infra = "infra"
)

// Result is one run as the results file keeps it.
type Result struct {
	Key       string    `json:"key"`
	Scenario  string    `json:"scenario"`
	Set       string    `json:"set"`
	Variant   string    `json:"variant"`
	Prompt    string    `json:"prompt"`
	Model     string    `json:"model"`
	Effort    string    `json:"effort,omitempty"`
	Rep       int       `json:"rep"`
	Setup     string    `json:"setup"`
	State     string    `json:"state"`
	Error     string    `json:"error,omitempty"`
	Verdicts  []Verdict `json:"verdicts,omitempty"`
	Facts     *Facts    `json:"facts,omitempty"`
	TurnState string    `json:"turnState,omitempty"`
	WallS     int       `json:"wallS"`
	// ActiveS is from the start to the last thing an agent of the stand wrote: the work's time, without the wait for
	// quiet.
	ActiveS int `json:"activeS,omitempty"`
	// InterruptAt is when the scenario's interrupt was sent (Unix seconds).
	InterruptAt int64 `json:"interruptAt,omitempty"`
	// TimeScale is how much faster the agents' clock went: WallS and InterruptAt are on the wall clock,
	// the times of the facts on the agents'. 0 is the plain clock.
	TimeScale   float64 `json:"timeScale,omitempty"`
	USD         float64 `json:"usd"`
	CostUnknown bool    `json:"costUnknown,omitempty"`
	Transcript  string  `json:"transcript,omitempty"`
	StartedAt   string  `json:"startedAt"`
	Reused      bool    `json:"reused,omitempty"`
}

// Options steer a run of the matrix.
type Options struct {
	Scenarios []*Scenario
	Models    []Model
	// Variants: "canon" (default), "all", or a number of stored variants besides the canonical one.
	Variants string
	Repeats  int
	Parallel int
	MaxRuns  int
	MaxUSD   float64
	// Retries are the extra tries of a run that failed for the stand's reasons.
	Retries int
	// Setup names the environment under test (a harnessly build, an instruction variant): runs compare within one.
	Setup string
	// Out is this run's folder; Reuse are earlier results whose runs need not run again.
	Out      string
	Reuse    map[string]Result
	Stand    StandConfig
	PortBase int
	Log      io.Writer
}

// Cells expands the matrix.
func (o Options) Cells() []Cell {
	var out []Cell
	for _, s := range o.Scenarios {
		vs := s.Prompts()
		switch o.Variants {
		case "all":
		case "", "canon":
			vs = vs[:1]
		default:
			var n int
			if _, err := fmt.Sscan(o.Variants, &n); err == nil && n+1 < len(vs) {
				vs = vs[:n+1]
			}
		}
		for _, m := range o.Models {
			if !s.AppliesTo(m.Agent) {
				continue
			}
			for _, v := range vs {
				for r := 0; r < max(1, o.Repeats); r++ {
					out = append(out, Cell{Scenario: s, Variant: v, Model: m, Rep: r})
				}
			}
		}
	}
	return out
}

// Run runs the matrix and writes results.jsonl into o.Out as it goes.
func Run(ctx context.Context, o Options) ([]Result, error) {
	if err := os.MkdirAll(filepath.Join(o.Out, "transcripts"), 0o700); err != nil {
		return nil, err
	}
	resf, err := os.OpenFile(filepath.Join(o.Out, "results.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer resf.Close()
	cells := o.Cells()
	logf := func(format string, a ...any) {
		if o.Log != nil {
			fmt.Fprintf(o.Log, time.Now().Format("15:04:05 ")+format+"\n", a...)
		}
	}
	var (
		mu      sync.Mutex
		results []Result
		started atomic.Int64
		spent   float64
		stop    bool
		// unknownSaid: the log said once that a model's cost is not known.
		unknownSaid bool
	)
	record := func(r Result) {
		mu.Lock()
		defer mu.Unlock()
		results = append(results, r)
		spent += r.USD
		if o.MaxUSD > 0 && r.CostUnknown && !unknownSaid {
			// A model without a known price (Codex, Kimi, GLM through a profile) does not stop the matrix: the $ budget
			// counts what is known and --max-runs bounds the rest.
			unknownSaid = true
			logf("budget: the cost of %s is unknown: the $ budget counts only known costs, --max-runs bounds the rest", r.Model)
		}
		if o.MaxUSD > 0 && spent >= o.MaxUSD && !stop {
			stop = true
			logf("budget: $%.2f spent, no new runs", spent)
		}
		b, _ := json.Marshal(r)
		_, _ = resf.Write(append(b, '\n'))
	}
	queue := make(chan Cell)
	go func() {
		defer close(queue)
		for _, c := range cells {
			select {
			case queue <- c:
			case <-ctx.Done():
				return
			}
		}
	}()
	par := max(1, o.Parallel)
	var wg sync.WaitGroup
	for w := 0; w < par; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for c := range queue {
				key := c.Key(o.Setup)
				if prev, ok := o.Reuse[key]; ok && prev.State != Infra {
					prev.Reused = true
					// Legacy results may have silently priced OpenAI usage as zero.
					// Reprice the copy, never overwrite the original evidence.
					if prev.Facts != nil {
						var known bool
						prev.USD, known = pricedCost(*prev.Facts)
						prev.CostUnknown = !known
					} else if prev.USD == 0 {
						prev.CostUnknown = true
					}
					record(prev)
					continue
				}
				mu.Lock()
				halted := stop
				mu.Unlock()
				if halted || ctx.Err() != nil || (o.MaxRuns > 0 && started.Load() >= int64(o.MaxRuns)) {
					continue
				}
				var r Result
				for try := 0; try <= o.Retries; try++ {
					started.Add(1)
					r = runOne(ctx, o, c, key, fmt.Sprintf("w%d", w), o.PortBase+w)
					if r.State != Infra || ctx.Err() != nil {
						break
					}
					logf("infra %s/%s/%s: %s — again", c.Scenario.ID, c.Model.Key, c.Variant.ID, r.Error)
				}
				price := fmt.Sprintf("$%.3f", r.USD)
				if r.CostUnknown {
					price = "cost unknown"
				}
				logf("%-4s %s · %s · %s #%d · %ds %s %s", r.State, c.Scenario.ID, c.Model.Key, c.Variant.ID, c.Rep, r.WallS, price, firstFail(r))
				record(r)
			}
		}(w)
	}
	wg.Wait()
	sort.SliceStable(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if a.Scenario != b.Scenario {
			return a.Scenario < b.Scenario
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		if a.Variant != b.Variant {
			return a.Variant < b.Variant
		}
		return a.Rep < b.Rep
	})
	if err := ctx.Err(); err != nil {
		return results, err
	}
	infraCount := 0
	for _, r := range results {
		if r.State == Infra {
			infraCount++
		}
	}
	if infraCount > 0 {
		return results, fmt.Errorf("%w: %d run(s) failed; see the recorded results", ErrInfra, infraCount)
	}
	return results, nil
}

func firstFail(r Result) string {
	if r.State == Infra {
		return r.Error
	}
	for _, v := range r.Verdicts {
		if !v.OK {
			return "✗ " + v.Name + ": " + clip(v.Why, 160)
		}
	}
	return ""
}

func runOne(ctx context.Context, o Options, c Cell, key, worker string, port int) Result {
	t0 := time.Now()
	r := Result{Key: key, Scenario: c.Scenario.ID, Set: c.Scenario.Set, Variant: c.Variant.ID, Prompt: c.Variant.Text, Model: c.Model.Key,
		Rep: c.Rep, Effort: c.Model.Effort, Setup: o.Setup, StartedAt: t0.UTC().Format(time.RFC3339)}
	finish := func(state string, err error) Result {
		r.State, r.WallS = state, int(time.Since(t0).Seconds())
		if err != nil {
			r.Error = err.Error()
		}
		return r
	}
	cfg := o.Stand
	cfg.RuntimeEnv = merged(cfg.RuntimeEnv, c.Scenario.Setup.RuntimeEnv)
	cfg.LogsDir = filepath.Join(o.Out, "stand-logs", key)
	if c.Model.Agent != "claude" {
		// Only Claude Code's clock is moved: a Codex on the plain clock with a compressed runtime would be judged
		// against windows that are not its own.
		cfg.TimeScale = 0
	}
	stand, err := Up(cfg, worker, freePort(port, max(1, o.Parallel)))
	if err != nil {
		return finish(Infra, err)
	}
	clock := stand.Clock()
	if clock.On() {
		r.TimeScale = clock.Factor
	}
	defer func() {
		// A run that did not pass keeps its stand's logs: the stand's folder goes with it.
		if r.State != Pass {
			stand.keepLogs(filepath.Join(o.Out, "stand-logs", key))
		}
		stand.Down()
	}()
	closeFixture, err := setupTriggerFixture(stand.Data, c.Scenario.Setup.TriggerFixture)
	if err != nil {
		return finish(Infra, err)
	}
	defer closeFixture()
	// A historical stand must seed its records relative to the decision, not
	// the wall clock on which an agent happens to run.
	var asOf time.Time
	var source dot.BusDeltaContext
	if c.Scenario.Setup.DotPrompt != "" && json.Unmarshal([]byte(c.Variant.Text), &source) == nil {
		asOf, _ = time.Parse(time.RFC3339, source.At)
	}
	machine, closeMachine, err := stand.setupMachineFixture(ctx, c.Scenario.Setup.MachineFixture, asOf)
	if err != nil {
		return finish(Infra, infra("machine fixture: %v", err))
	}
	defer closeMachine()
	if err := prepare(stand, c.Scenario); err != nil {
		return finish(Infra, err)
	}
	prompt := c.Variant.Text
	switch c.Scenario.Setup.DotPrompt {
	case "delta", "sorting", "case":
		prompt = standChatEvent(prompt, source)
	}
	if !asOf.IsZero() {
		machine.useEvent(source.URL, source.At)
	}
	switch c.Scenario.Setup.DotPrompt {
	case "delta":
		var event dot.BusDeltaContext
		if err := json.Unmarshal([]byte(prompt), &event); err != nil {
			return finish(Infra, infra("dot event fixture: %v", err))
		}
		now, err := time.Parse(time.RFC3339, event.At)
		if err != nil {
			return finish(Infra, infra("dot event fixture time: %v", err))
		}
		prompt = (&dot.Service{}).RenderWorkerPrompt(dot.WorkerRun{TriggerKind: dot.TriggerDelta,
			SafetyMode: dot.SafetyReadOnlyDraft, PromptContext: prompt}, now.Add(time.Minute), "")
	case "sorting":
		var event dot.BusDeltaContext
		if err := json.Unmarshal([]byte(prompt), &event); err != nil {
			return finish(Infra, infra("dot event fixture: %v", err))
		}
		now, err := time.Parse(time.RFC3339, event.At)
		if err != nil {
			return finish(Infra, infra("dot event fixture time: %v", err))
		}
		svc := dot.New(dot.Deps{PersonName: c.Scenario.Setup.DotPerson, StandSwitches: c.Scenario.Setup.DotSwitches})
		run := dot.WorkerRun{TriggerKind: dot.TriggerDelta, SafetyMode: dot.SafetyReadOnlyDraft, PromptContext: prompt}
		if p, ok := svc.AssessmentPolicy(ctx, run, now.Add(time.Minute)); ok && (p.ConditionRef != "" || p.Investigation) {
			machine.setCasePolicy(*p)
		}
		prompt = svc.SortingPrompt(run, now.Add(time.Minute), c.Scenario.Setup.DotWatch)
	case "case":
		// A sorting inside cases: dot_watch is a dot.CaseFixture, rendered as the hub renders its cases.
		var event dot.BusDeltaContext
		if err := json.Unmarshal([]byte(prompt), &event); err != nil {
			return finish(Infra, infra("dot event fixture: %v", err))
		}
		now, err := time.Parse(time.RFC3339, event.At)
		if err != nil {
			return finish(Infra, infra("dot event fixture time: %v", err))
		}
		rendered, policy, err := dot.RenderCasePrompt(c.Scenario.Setup.DotWatch, prompt, now.Add(time.Minute))
		if err != nil {
			return finish(Infra, infra("dot case fixture: %v", err))
		}
		machine.setCasePolicy(policy)
		prompt = rendered
	case "selected-scout":
		var fixture struct {
			Connection, Hint string
			Options          []sources.ScoutOption
		}
		if err := json.Unmarshal([]byte(prompt), &fixture); err != nil {
			return finish(Infra, infra("scout catalog fixture: %v", err))
		}
		prompt = dot.RenderScoutPrompt(fixture.Connection, fixture.Options, fixture.Hint, true)
	case "daily-scout":
		if !json.Valid([]byte(prompt)) {
			return finish(Infra, infra("invalid daily scout catalog fixture"))
		}
		prompt = dot.RenderDailyScoutPrompt([]byte(prompt))
	case "routine":
		var routine dot.RoutineStart
		if err := json.Unmarshal([]byte(prompt), &routine); err != nil {
			return finish(Infra, infra("dot routine fixture: %v", err))
		}
		prompt = dot.RoutinePromptText(routine)
	case "":
	default:
		return finish(Infra, infra("unknown dot prompt fixture %q", c.Scenario.Setup.DotPrompt))
	}
	if past := c.Scenario.Setup.PastChat; past != nil {
		id, err := stand.openPastChat(past)
		if err != nil {
			return finish(Infra, infra("past chat: %v", err))
		}
		prompt = past.words(prompt, id)
	}
	if sfx := strings.TrimSpace(o.Stand.PromptSuffix); sfx != "" {
		prompt += "\n\n" + sfx
	}
	tab, err := stand.ChatWithEffort(c.Model.Agent, c.Model.Model, c.Model.Effort, prompt)
	if err != nil {
		return finish(Infra, err)
	}
	timeout := time.Duration(c.Scenario.Timeout()) * time.Second
	hold := clock.Real(time.Duration(c.Scenario.HoldS) * time.Second)
	deadline := t0.Add(hold + timeout)
	if it := c.Scenario.Interrupt; it != nil {
		at := time.Now().Add(time.Duration(it.AfterS) * time.Second)
		r.TurnState = stand.Wait(ctx, tab, time.Until(at))
		// A chat that delegated ends its turn early; the person still speaks at the same moment.
		time.Sleep(time.Until(at))
		// The person speaks while something still works: the chat itself or an agent it started.
		if r.TurnState == "timeout" || stand.chatState(tab) == "busy" || stand.working() || time.Since(stand.lastActivity()) < 30*time.Second {
			if err := stand.Send(tab, it.Text); err != nil {
				return finish(Infra, fmt.Errorf("send the interrupt: %v", err))
			}
			r.InterruptAt = time.Now().Unix()
			time.Sleep(5 * time.Second)
			r.TurnState = stand.Wait(ctx, tab, time.Until(deadline))
		}
	} else {
		r.TurnState = stand.Wait(ctx, tab, timeout)
	}
	if hold > 0 && r.TurnState != "timeout" {
		// The session lives by its schedule for the hold: its crons and wakeups start turns of their own. At the end
		// the turn under way is let finish, and the run is judged with the schedule still set.
		select {
		case <-ctx.Done():
		case <-time.After(time.Until(t0.Add(hold))):
		}
		r.TurnState = stand.Wait(ctx, tab, time.Until(deadline))
	}
	settled := true
	if c.Scenario.SettleS > 0 && r.TurnState != "timeout" && ctx.Err() == nil {
		var last time.Time
		last, settled = stand.Settle(ctx, tab, time.Duration(c.Scenario.SettleS)*time.Second, deadline)
		if !last.IsZero() {
			r.ActiveS = max(0, int(last.Sub(t0).Seconds()))
		}
	} else if last := stand.lastActivity(); !last.IsZero() {
		r.ActiveS = max(0, int(last.Sub(t0).Seconds()))
	}
	keep := filepath.Join(o.Out, "transcripts", key+".jsonl")
	facts, err := stand.Collect(c.Model.Agent, tab, keep)
	if err != nil {
		return finish(Infra, err)
	}
	stand.bindCatalog(facts.Calls)
	accepted := machine.accepted(tab)
	facts.Calls = append(facts.Calls, accepted...)
	if receipt := returnedConnectorReceipt(accepted, facts.Final); receipt != nil {
		facts.Calls = append(facts.Calls, *receipt)
	}
	if states := c.Scenario.Setup.RoutineScriptStates; len(states) > 0 {
		facts.Calls = append(facts.Calls, probeRoutineScript(ctx, accepted, states)...)
	}
	if path := c.Scenario.Setup.RoutineGateDirectory; path != "" {
		facts.Calls = append(facts.Calls, stand.probeRoutineGates(ctx, path, accepted)...)
	}
	r.Transcript = filepath.Join("transcripts", key+".jsonl")
	for _, chk := range c.Scenario.Checks() {
		interrupt := ""
		if r.InterruptAt > 0 {
			interrupt = fmt.Sprint(r.InterruptAt)
		}
		code, out := stand.Exec(ctx, chk, []string{fmt.Sprintf("EVAL_STARTED_AT=%d", t0.Unix()), "EVAL_INTERRUPT_AT=" + interrupt}, 5*time.Minute)
		facts.Checks = append(facts.Checks, CheckResult{Command: chk, Exit: code, Output: out})
	}
	facts.TimeScale = r.TimeScale
	r.Facts = &facts
	var costKnown bool
	r.USD, costKnown = pricedCost(facts)
	r.CostUnknown = !costKnown
	if len(facts.Calls) == 0 && len(facts.Said) == 0 {
		why := "the agent did nothing (turn " + r.TurnState + ")"
		if len(facts.APIErrors) > 0 {
			why = "the provider failed: " + facts.APIErrors[0]
		}
		return finish(Infra, errors.New(why))
	}
	if receipt, err := ownMemoryReceipt(ctx, c.Scenario, c.Variant.Text, facts.Calls); err != nil {
		return finish(Infra, fmt.Errorf("own memory receipt: %w", err))
	} else if receipt != nil {
		facts.Calls = append(facts.Calls, *receipt)
	}
	if err := addCaseReceipts(ctx, c.Scenario.Setup, c.Variant.Text, &facts); err != nil {
		return finish(Infra, fmt.Errorf("case result receipt: %w", err))
	}
	if err := ownClosureReceipt(ctx, c.Scenario, c.Variant.Text, &facts); err != nil {
		return finish(Infra, fmt.Errorf("own closure receipt: %w", err))
	}
	r.Verdicts = c.Scenario.Check(facts)
	if r.TurnState == "timeout" {
		r.Verdicts = append(r.Verdicts, Verdict{Name: "finished in time", OK: false, Why: fmt.Sprintf("still working after %ds", c.Scenario.Timeout())})
	} else if !settled {
		r.Verdicts = append(r.Verdicts, Verdict{Name: "finished in time", OK: false, Why: fmt.Sprintf("agents still working after %ds", c.Scenario.Timeout())})
	}
	if Passed(r.Verdicts) {
		return finish(Pass, nil)
	}
	return finish(Fail, nil)
}

// cost prices each model's tokens at its own rate.
func cost(f Facts) float64 {
	total, _ := pricedCost(f)
	return total
}

// pricedCost keeps unknown prices distinct from free calls, including mixed-model runs.
func pricedCost(f Facts) (float64, bool) {
	price := func(model string, u Usage) (float64, bool) {
		if u.In == 0 && u.Out == 0 && u.CacheRead == 0 && u.CacheWrite == 0 {
			return 0, true
		}
		if pricing.Anthropic(model) {
			return pricing.ClaudeCost(model, float64(u.In), float64(u.Out), float64(u.CacheWrite), 0, float64(u.CacheRead))
		}
		// Facts normalizes input to the uncached part for both CLIs.
		return pricing.OpenAICost(model, float64(u.In+u.CacheRead), float64(u.CacheRead), float64(u.Out))
	}
	if len(f.ByModel) == 0 {
		return price(f.Model, Usage{In: f.TokensIn, Out: f.TokensOut, CacheRead: f.CacheRead, CacheWrite: f.CacheWrite})
	}
	total, known := 0.0, true
	for model, usage := range f.ByModel {
		usd, ok := price(model, usage)
		total += usd
		known = known && ok
	}
	return total, known
}

// prepare puts the scenario's setup into the stand.
func prepare(s *Stand, sc *Scenario) error {
	for p, content := range sc.Setup.Files {
		dst := filepath.Join(s.Work, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return infra("%v", err)
		}
		if err := os.WriteFile(dst, []byte(content), 0o600); err != nil {
			return infra("%v", err)
		}
	}
	for p, content := range sc.Setup.Memory {
		dst := filepath.Join(s.memoryDir(), p)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return infra("%v", err)
		}
		if err := os.WriteFile(dst, []byte(content), 0o600); err != nil {
			return infra("%v", err)
		}
	}
	for p, content := range sc.Setup.CodexMemory {
		dst := filepath.Join(s.Home, ".codex", "memories", p)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return infra("%v", err)
		}
		if err := os.WriteFile(dst, []byte(content), 0o600); err != nil {
			return infra("%v", err)
		}
	}
	for _, d := range sc.Setup.Workspace {
		if err := copyTree(filepath.Join(sc.Dir(), filepath.FromSlash(d)), s.Work); err != nil {
			return infra("workspace fixture %s: %v", d, err)
		}
	}
	if sc.Setup.Run != "" {
		if code, out := s.Exec(context.Background(), sc.Setup.Run, nil, 2*time.Minute); code != 0 {
			return infra("setup run: exit %d: %s", code, out)
		}
	}
	for _, d := range sc.Setup.Design {
		src := filepath.Join(sc.Dir(), filepath.FromSlash(d))
		if err := copyTree(src, filepath.Join(s.Library, filepath.Base(src))); err != nil {
			return infra("design fixture %s: %v", d, err)
		}
	}
	for _, d := range sc.Setup.Kits {
		if err := installKit(filepath.Join(sc.Dir(), filepath.FromSlash(d)), designkit.DefaultDir(s.Data)); err != nil {
			return infra("kit fixture %s: %v", d, err)
		}
	}
	if len(sc.Setup.Connections) > 0 {
		ms := mcpconn.New(s.Data, noSecrets{}, nil)
		for _, id := range sc.Setup.Connections {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			srv, _, err := ms.Add(ctx, mcpconn.AddInput{CatalogID: id})
			cancel()
			if err != nil || srv.State != mcpconn.StateOK {
				return infra("connection %s: %v %s %s", id, err, srv.State, srv.Problem)
			}
			s.catalog = append(s.catalog, fixtureAccount{srv.ID, srv.Slug, srv.Name, srv.CatalogID})
		}
	}
	if len(sc.Setup.Design) > 0 {
		// The library is read by the runtime's store; give it a moment to see the new projects.
		time.Sleep(2 * time.Second)
	}
	return nil
}

// installKit installs a kit folder as `design kit install` does a tarball: packed, then designkit.Install under the id and
// version its design-system.json names.
func installKit(src, dir string) error {
	raw, err := os.ReadFile(filepath.Join(src, "design-system.json"))
	if err != nil {
		return err
	}
	var ds struct {
		Kit struct{ ID, Version string } `json:"kit"`
	}
	if err := json.Unmarshal(raw, &ds); err != nil {
		return err
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	err = filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: filepath.ToSlash(rel), Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err = tw.Write(b)
		return err
	})
	if err == nil {
		err = tw.Close()
	}
	if err != nil {
		return err
	}
	_, err = designkit.Install(dir, ds.Kit.ID, ds.Kit.Version, &buf, designkit.Options{})
	return err
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		return copyFile(p, to)
	})
}

// ReadResults reads a results file.
func ReadResults(path string) ([]Result, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Result
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 256<<20)
	for sc.Scan() {
		var r Result
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.Key != "" {
			out = append(out, r)
		}
	}
	return out, sc.Err()
}

// freePort is the first port from start, stepping by step (each worker keeps its own residue), that nothing listens
// on: another person's runs on the machine take ports of their own. start when none of the next is free.
func freePort(start, step int) int {
	for p, i := start, 0; i < 64 && p < 65536; p, i = p+step, i+1 {
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); err == nil {
			_ = l.Close()
			return p
		}
	}
	return start
}

// noSecrets is the safe of a stand: empty, its connections take no keys.
type noSecrets struct{}

func (noSecrets) Put(string, string) error      { return errors.New("a stand keeps no secrets") }
func (noSecrets) Reveal(string) (string, error) { return "", mcpconn.ErrNotFound }
func (noSecrets) Remove(string) error           { return nil }
