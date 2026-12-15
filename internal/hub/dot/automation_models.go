package dot

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/safego"
)

type modelProbe struct {
	gate  chan struct{}
	at    time.Time
	state workerProviderState
}

// No organization is supplied by the routine writer. Intersect the policies
// of all memberships instead of trusting an arbitrary first organization.
func (s *Service) automationPolicies(ctx context.Context, user string) ([]ModelChainPolicy, bool) {
	rows, err := s.d.DB.Query(ctx, `SELECT DISTINCT m.scope_kind,m.scope_id,m.policy_json FROM dot_model_chains m
  WHERE m.scope_kind='system' OR (m.scope_kind='person' AND m.scope_id=?) OR
  (m.scope_kind='org' AND m.scope_id IN (SELECT sp.org_id FROM memberships mem JOIN spaces sp ON sp.id=mem.space_id WHERE mem.user_id=? AND sp.org_id IS NOT NULL))`, user, user)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	var policies []ModelChainPolicy
	for rows.Next() {
		var kind, id, raw string
		var p ModelChainPolicy
		if rows.Scan(&kind, &id, &raw) != nil || json.Unmarshal([]byte(raw), &p) != nil {
			return nil, false
		}
		policies = append(policies, p)
	}
	return policies, rows.Err() == nil
}

func allowedModel(policies []ModelChainPolicy, provider string) bool {
	if provider == "gpt" || provider == "codex-exec" {
		provider = "codex"
	}
	for _, policy := range policies {
		contains := func(in []string) bool {
			for _, name := range in {
				name = strings.ToLower(strings.TrimSpace(name))
				if name == "gpt" || name == "codex-exec" {
					name = "codex"
				}
				if name == provider {
					return true
				}
			}
			return false
		}
		if contains(policy.DenyProviders) || len(policy.AllowProviders) > 0 && !contains(policy.AllowProviders) {
			return false
		}
	}
	return true
}

func (s *Service) AutomationChainAllowed(ctx context.Context, user string, chain []automationdef.ModelChoice) bool {
	policies, ok := s.automationPolicies(ctx, user)
	if !ok {
		return false
	}
	for _, p := range policies {
		if p.PinStrict && len(chain) > 1 {
			return false
		}
	}
	for _, step := range chain {
		if !allowedModel(policies, step.Provider) {
			return false
		}
	}
	return true
}

// A cache is for the picker only. A save is a separate request, possibly
// served by another replica which saw an incomplete list before reconnect.
func (s *Service) AutomationModels(ctx context.Context, owner, preferred string) []automationdef.ModelChoice {
	return s.availableModels(ctx, owner, preferred, false)
}

func (s *Service) VerifyAutomationModels(ctx context.Context, owner, preferred string, selected []automationdef.ModelChoice) bool {
	live := s.availableModels(ctx, owner, preferred, true)
	for _, choice := range selected {
		if !slices.Contains(live, choice) {
			return false
		}
	}
	return true
}

func (s *Service) catalogState(ctx context.Context, owner, id string, fresh bool) workerProviderState {
	// A capability from a previous machine owner must not cross a transfer.
	key := owner + "\x00" + id
	raw, _ := s.automationCatalog.LoadOrStore(key, &modelProbe{gate: make(chan struct{}, 1)})
	entry := raw.(*modelProbe)
	select {
	case <-ctx.Done():
		return workerProviderState{}
	case entry.gate <- struct{}{}:
	}
	defer func() { <-entry.gate }()
	if !fresh && !entry.at.IsZero() && s.d.Now().Sub(entry.at) < time.Minute {
		return entry.state
	}
	state := s.probeWorker(ctx, id, true)
	entry.at = time.Time{}
	if ctx.Err() != nil || len(state.automationModels) == 0 {
		return workerProviderState{}
	}
	entry.state = state
	entry.at = s.d.Now()
	return state
}

func (s *Service) availableModels(ctx context.Context, owner, preferred string, fresh bool) []automationdef.ModelChoice {
	out := []automationdef.ModelChoice{}
	if s.d.Links == nil {
		return out
	}
	policies, ok := s.automationPolicies(ctx, owner)
	if !ok {
		return out
	}
	machines := s.ownMachines(ctx, owner)
	if i := slices.Index(machines, preferred); i > 0 {
		machines[0], machines[i] = machines[i], machines[0]
	}
	// One slow login check must not consume the entire budget before another
	// signed-in machine can be queried. Merge in the original stable order.
	deadline, cancel := context.WithTimeout(ctx, workerProviderProbeTimeout+time.Second)
	defer cancel()
	states := make([]workerProviderState, len(machines))
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, id := range machines {
		if deadline.Err() != nil {
			break
		}
		if s.d.Links.Get(id) == nil {
			continue
		}
		select {
		case <-deadline.Done():
			continue
		case slots <- struct{}{}:
		}
		wg.Add(1)
		safego.Go("automation model catalog", func() {
			defer wg.Done()
			defer func() { <-slots }()
			states[i] = s.catalogState(deadline, owner, id, fresh)
		})
	}
	wg.Wait()
	for _, st := range states {
		for _, choice := range st.automationModels {
			if !allowedModel(policies, choice.Provider) || slices.Contains(out, choice) || automationdef.ValidateModels([]automationdef.ModelChoice{choice}) != nil {
				continue
			}
			if choice.Provider == "claude" && st.ready || choice.Provider == "codex" && st.codexReadOnlyReady || choice.Provider == "antigravity" && st.agyReadOnlyReady && st.promptOnly {
				out = append(out, choice)
			}
		}
	}
	return out
}

func routineBrief(run WorkerRun) RoutineStart {
	var a RoutineStart
	if run.TriggerKind == triggerRoutine {
		_ = json.Unmarshal([]byte(run.PromptContext), &a)
	}
	return a
}

func (s *Service) automationRoutes(ctx context.Context, r WorkerRun) ([]string, []ModelChainStep) {
	// Keep each model in order, even when two steps use the same provider.
	var routes []string
	var steps []ModelChainStep
	spec := routineBrief(r)
	var pol []ModelChainPolicy
	if r.TriggerKind == triggerRoutine {
		var ok bool
		pol, ok = s.automationPolicies(ctx, r.UserID)
		if !ok {
			return nil, nil
		}
	}
	strict := slices.ContainsFunc(pol, func(p ModelChainPolicy) bool { return p.PinStrict })
	add := func(rt string, step ModelChainStep) {
		if strict && len(routes) != 0 || !allowedModel(pol, rt) || limited(spec.Workflow) && rt != "antigravity" {
			return
		}
		routes = append(routes, rt)
		steps = append(steps, step)
	}
	if len(spec.ModelChain) > 0 {
		for _, c := range spec.ModelChain {
			rt := c.Provider
			if rt == "codex" {
				rt = "codex-exec"
			}
			add(rt, ModelChainStep{Provider: c.Provider, Model: c.Model, Effort: c.Effort})
			if strict {
				break
			}
		}
	} else {
		defaults, byName := s.workerRoutesForRun(ctx, r)
		for _, rt := range defaults {
			add(rt, byName[rt])
		}
	}
	return routes, steps
}

func compatibleWorker(a RoutineStart, route string, st workerProviderState, step ModelChainStep) bool {
	if limited(a.Workflow) && (!st.promptOnly || route != "antigravity") {
		return false
	}
	if len(a.ModelChain) == 0 {
		return true
	}
	return slices.Contains(st.automationModels, automationdef.ModelChoice{Provider: step.Provider, Model: step.Model, Effort: step.Effort})
}
