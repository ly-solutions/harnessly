package hlcli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/routinetools"
)

// A card belongs to the creating chat even when each run gets a fresh context.
func (c *cli) bindRoutineChat(rt map[string]any) error {
	if id, _ := rt["chatId"].(string); id != "" {
		return nil
	}
	required := rt["context"] == "continue"
	if session := c.session(); session != "" {
		tabs, err := c.listTabs(c.workspace)
		if err != nil && required {
			return err
		}
		for _, tab := range tabs {
			if tab.SessionName == session && tab.TabID != "" && tab.PanelType != "terminal" {
				rt["chatId"] = tab.TabID
				return nil
			}
		}
	}
	if required {
		return usageErr("--context continue needs a harnessly chat or --chat TAB_ID")
	}
	return nil
}

// Preserve both the stable refusal code and the hub's localized explanation.
func (c *cli) routineRequest(method, path string, query url.Values, body any) ([]byte, error) {
	status, raw, err := c.call(method, path, query, body)
	if err != nil {
		return nil, err
	}
	if status >= 200 && status < 300 {
		return raw, nil
	}
	var e struct{ Error, Message string }
	if json.Unmarshal(raw, &e) == nil && e.Error != "" && e.Message != "" && e.Error != e.Message {
		return nil, fail("%s: %s (HTTP %d)", e.Error, e.Message, status)
	}
	return nil, apiError(status, raw)
}

func routineInput(v string, stdin io.Reader) ([]byte, error) {
	const limit = 200 << 10
	raw := []byte(v)
	if v == "-" {
		if stdin == nil {
			return nil, usageErr("expected JSON on stdin")
		}
		var err error
		raw, err = io.ReadAll(io.LimitReader(stdin, limit+1))
		if err != nil {
			return nil, err
		}
	}
	if len(raw) > limit {
		return nil, usageErr("routine JSON exceeds 200 KiB")
	}
	return raw, nil
}

// --json-body also accepts the existing wire representation. Only check user
// input here, so unknown server-owned settings survive read/modify/write.
func routineKeys(m map[string]any, allowed string) error {
	for k, v := range m {
		if !slices.Contains(strings.Fields(allowed), k) {
			return usageErr("unknown routine field %q", k)
		}
		var fields string
		switch k {
		case "routine":
			fields = "workflow modelChain delivery checks autonomy words once until budgetUsd chatId context machine gate gateJs gateConnections long team"
		case "delivery":
			fields = "when channels file"
		case "gate":
			fields = "command timeoutSec"
		case "limits":
			fields = "maxRunsPerDay quietHoursStartMsk quietHoursEndMsk"
		case "trigger":
			fields = "source filter schedule wait"
		case "schedule":
			fields = "cron tz"
		case "wait":
			fields = "start stop key after"
		case "start", "stop":
			fields = "source filter"
		case "checks":
			checks, ok := v.([]any)
			if !ok {
				return usageErr("checks must be an array")
			}
			for _, check := range checks {
				obj, ok := check.(map[string]any)
				if !ok {
					return usageErr("invalid check")
				}
				if err := routineKeys(obj, "kind value label"); err != nil {
					return err
				}
			}
		}
		if fields != "" {
			if v == nil && k == "gate" {
				continue
			}
			sub, ok := v.(map[string]any)
			if !ok {
				return usageErr("%s must be an object", k)
			}
			if err := routineKeys(sub, fields); err != nil {
				return err
			}
		}
	}
	return nil
}

func mergeRoutine(dst, src map[string]any) {
	for k, v := range src {
		if k == "delivery" || k == "gate" {
			old, _ := dst[k].(map[string]any)
			patch, _ := v.(map[string]any)
			if old != nil && patch != nil {
				next := maps.Clone(old)
				maps.Copy(next, patch)
				dst[k] = next
				continue
			}
		}
		dst[k] = v
	}
}

func finishRoutine(body, flags map[string]any, create bool, previous func() (map[string]any, error)) error {
	rt, _ := body["routine"].(map[string]any)
	if rt == nil {
		rt = map[string]any{}
	}
	for _, key := range []string{"workflow", "modelChain"} {
		if v, ok := body[key]; ok {
			if _, exists := rt[key]; exists {
				return usageErr("duplicate %s", key)
			}
			rt[key] = v
			delete(body, key)
		}
		if _, ok := rt[key]; ok && flags[key] != nil {
			return usageErr("duplicate %s", key)
		}
	}
	mergeRoutine(rt, flags)
	if val, ok := rt["workflow"]; ok {
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		var w *automationdef.Workflow
		if err := json.Unmarshal(raw, &w); err != nil {
			return usageErr("workflow: %v", err)
		}
		if w == nil {
			return usageErr("workflow must be an object")
		}
		if err := automationdef.Validate(w); err != nil {
			return usageErr("%v", err)
		}
		rt["workflow"] = w
		if w.Listen != nil {
			trigger, _ := body["trigger"].(map[string]any)
			if trigger != nil && (trigger["schedule"] != nil || trigger["source"] != "signal") {
				return usageErr("workflow.listen conflicts with trigger")
			}
			body["trigger"] = map[string]any{"source": "signal"}
		}
	}
	if val, ok := rt["modelChain"]; ok {
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		var chain []automationdef.ModelChoice
		if err := json.Unmarshal(raw, &chain); err != nil {
			return usageErr("modelChain: %v", err)
		}
		if chain == nil || body["model"] != nil {
			return usageErr("modelChain requires an array and cannot be combined with model")
		}
		if err := automationdef.ValidateModels(chain); err != nil {
			return usageErr("%v", err)
		}
		if create {
			rt["modelChain"] = chain
		} else {
			body["modelChain"] = chain
			delete(rt, "modelChain")
		}
	}
	if v, ok := body["expectedUpdatedAt"]; ok {
		stamp, _ := v.(string)
		if create || strings.TrimSpace(stamp) == "" {
			return usageErr("expectedUpdatedAt requires set and a nonempty updatedAt")
		}
	}
	delete(body, "routine")
	writeSettings := create || len(rt) > 0
	if !create && previous != nil && (writeSettings || body["modelChain"] != nil) {
		prev, err := previous()
		if err != nil {
			return err
		}
		if prev == nil {
			return fmt.Errorf("missing current routine settings")
		}
		next := maps.Clone(prev)
		mergeRoutine(next, rt)
		rt = next
	}
	if chain, ok := body["modelChain"]; ok {
		rt["modelChain"] = chain
	}
	if body["model"] != nil {
		delete(rt, "modelChain")
	}
	if err := routinetools.CheckScript(rt, body["model"]); err != nil {
		return usageErr("%v", err)
	}
	if writeSettings {
		body["routine"] = rt
	}
	return nil
}
