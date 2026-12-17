package agenteval

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/hub/automations"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// The synthetic worker can only report a catalog. The hub still applies its
// real ownership, readiness and model policy checks. No dispatch is possible.
type routineCatalog struct{}

func (routineCatalog) Get(id string) *link.Link {
	if id != "eval-machine" {
		return nil
	}
	return &link.Link{MachineID: id}
}
func (c routineCatalog) Do(_ context.Context, id, op string, _ any, _ time.Duration) (json.RawMessage, error) {
	if c.Get(id) == nil || op != hubproto.OpAgentsStatus {
		return nil, fmt.Errorf("unsupported eval worker operation %q", op)
	}
	return json.Marshal(map[string]any{
		"agents":    []hubproto.AgentStatus{{Provider: hubproto.ProviderCodex, Installed: true, Login: hubproto.LoggedIn}},
		"codexExec": true, "promptOnlyV1": true,
		"automationModels": []automationdef.ModelChoice{{Provider: "codex", Model: "eval-review", Effort: "high"}},
	})
}

func workflowWorker(ctx context.Context, db *store.DB, restricted bool) (*dot.Service, error) {
	if err := db.S().CreateMachine(ctx, &store.Machine{ID: "eval-machine", Name: "Eval worker", KeyPub: "eval-only", CreatedBy: "eval-user"}); err != nil {
		return nil, err
	}
	svc := dot.New(dot.Deps{DB: db, Links: routineCatalog{}})
	if restricted {
		if _, err := svc.SaveModelChainPolicy(ctx, "person", "eval-user", "eval-user", dot.ModelChainPolicy{DenyProviders: []string{"codex"}}); err != nil {
			return nil, err
		}
	}
	return svc, nil
}

// Match rendered Markdown structure, not pipe characters inside code samples.
func workflowMarkdown(value string) (table, diagram bool) {
	src := []byte(value)
	doc := goldmark.New(goldmark.WithExtensions(extension.Table)).Parser().Parse(text.NewReader(src))
	_ = ast.Walk(doc, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter {
			switch node := n.(type) {
			case *extast.TableRow:
				table = table || node.ChildCount() >= 2
			case *ast.FencedCodeBlock:
				diagram = diagram || node.Lines().Len() > 0
			}
		}
		return ast.WalkContinue, nil
	})
	return
}

func (f *machineFixture) recordRoutine(rule automations.Rule) {
	rt := rule.Routine
	fields := map[string]any{
		"id": rule.ID, "enabled": rule.Enabled, "schedule": rule.Trigger.Schedule, "prompt": rule.PromptTemplate,
		"context": rt.Context, "chatId": rt.ChatID, "delivery": rt.Delivery, "gate": rt.Gate,
		"gateJs": rt.GateJS, "long": rt.Long, "workflow": rt.Workflow, "modelChain": rt.ModelChain,
		"modelCount": len(rt.ModelChain), "model": rule.Model, "autonomy": rt.Autonomy,
	}
	if w := rt.Workflow; w != nil {
		fields["execution"] = w.Execution
		fields["version"] = w.Version
		fields["stepCount"] = len(w.Steps)
		fields["format"] = w.Format
		fields["example"] = w.Example
		fields["onFailure"] = w.OnFailure
		fields["exampleTable"], _ = workflowMarkdown(w.Example)
		fields["descriptionTable"], fields["descriptionFence"] = workflowMarkdown(w.Description)
	}
	raw, _ := json.Marshal(fields)
	f.record("fixture.routine_created", raw)
}

// Probe the stored JS after the turn using the production script sandbox with
// no broker, network or filesystem writes. Never run a scheduled task.
func probeRoutineScript(ctx context.Context, calls []Call, states []string) []Call {
	for _, call := range calls {
		if call.Name != "fixture.routine_created" {
			continue
		}
		var saved struct{ Execution, GateJS string }
		if json.Unmarshal(call.Args, &saved) != nil || saved.Execution != "script" || saved.GateJS == "" {
			continue
		}
		var probes []Call
		for _, state := range states {
			result, err := scriptbox.RunFilter(ctx, scriptbox.Options{Timeout: 2 * time.Second}, saved.GateJS, map[string]any{"event": map[string]any{}, "state": state}, nil)
			raw, _ := json.Marshal(map[string]string{"state": state, "decision": result.Decision, "reason": result.Reason})
			probes = append(probes, Call{Name: "fixture.routine_script", Args: raw, Error: err != nil})
		}
		return probes
	}
	return nil
}
