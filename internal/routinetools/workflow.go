package routinetools

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// Planning is the common contract of the SDK and the provisioned skills.
const Planning = automationdef.Planning

func definitionProps() *jsvalue.Object {
	raw, _ := json.Marshal(automationdef.Schema())
	v, _ := jsvalue.Parse(raw)
	return v.(*jsvalue.Object)
}

func updateProps() *jsvalue.Object {
	upd := routineProps()
	upd.Set("id", str("The routine's id or its name."))
	upd.Set("enabled", jsvalue.NewObject("type", "boolean", "description", "false pauses the routine, true resumes it."))
	upd.Set("state", str("Replaces the routine's memory. An empty string clears it."))
	upd.Set("expectedUpdatedAt", str("Use updatedAt from the rule you reviewed. Defaults to the latest GET."))
	return upd
}

// Reject unknown keys even for MCP hosts that ignore additionalProperties.
func validateArgs(name string, in *jsvalue.Object, a args) error {
	var props *jsvalue.Object
	switch name {
	case ToolList:
		props = jsvalue.NewObject("schema", true)
	case ToolCreate:
		props = routineProps()
	case ToolUpdate:
		props = updateProps()
	case ToolRun, ToolRuns, ToolDelete:
		props = jsvalue.NewObject("id", true)
	case ToolFire:
		props = jsvalue.NewObject("id", true, "text", true)
	default:
		return nil
	}
	for _, k := range in.Keys() {
		if !props.Has(k) {
			return fmt.Errorf("%s: unknown field %q", name, k)
		}
		if v, _ := in.Get(k); v == nil {
			return fmt.Errorf("%s cannot be null", k)
		}
	}
	if name == ToolFire && !in.Has("text") {
		return fmt.Errorf("text required")
	}
	if name != ToolCreate && name != ToolList && strings.TrimSpace(a.ID) == "" {
		return fmt.Errorf("routine id required")
	}
	if name == ToolCreate && (a.Name == nil || a.Prompt == nil || strings.TrimSpace(*a.Name) == "" || strings.TrimSpace(*a.Prompt) == "") {
		return fmt.Errorf("name and prompt required")
	}
	if name != ToolCreate && name != ToolUpdate {
		return nil
	}
	for i, check := range a.Checks {
		if check["kind"] == nil {
			return fmt.Errorf("checks[%d].kind required", i)
		}
		for key, val := range check {
			if key != "kind" && key != "label" && key != "value" {
				return fmt.Errorf("checks[%d]: unknown field %q", i, key)
			}
			if _, ok := val.(string); !ok {
				return fmt.Errorf("checks[%d].%s must be a string", i, key)
			}
		}
	}
	if err := automationdef.Validate(a.Workflow); err != nil {
		return err
	}
	if err := automationdef.ValidateModels(a.ModelChain); err != nil {
		return err
	}
	if a.Model != nil && a.ModelChain != nil {
		return fmt.Errorf("choose either model or modelChain")
	}
	if a.Workflow != nil && a.Workflow.Listen != nil && (a.Event != "" || a.Cron != "" || a.TZ != "") {
		return fmt.Errorf("workflow.listen conflicts with event or cron")
	}
	if a.ExpectedUpdatedAt != nil && strings.TrimSpace(*a.ExpectedUpdatedAt) == "" {
		return fmt.Errorf("expectedUpdatedAt must be nonempty")
	}
	return nil
}

// CheckScript validates the effective settings after merging a partial update.
// The hub checks the gate code and authorizes access independently.
func CheckScript(rt map[string]any, model any) error {
	var execution string
	switch w := rt["workflow"].(type) {
	case *automationdef.Workflow:
		execution = w.Execution
	case map[string]any:
		execution, _ = w["execution"].(string)
	}
	if execution != "script" {
		return nil
	}
	gate, _ := rt["gateJs"].(string)
	if strings.TrimSpace(gate) == "" {
		return fmt.Errorf("workflow.execution=script requires gate_js (--gate-js)")
	}
	chain := 0
	switch models := rt["modelChain"].(type) {
	case []automationdef.ModelChoice:
		chain = len(models)
	case []any:
		chain = len(models)
	}
	if chain > 0 || model != nil && model != "" && model != "default" && model != "auto" {
		return fmt.Errorf("workflow.execution=script cannot select a model")
	}
	return nil
}
