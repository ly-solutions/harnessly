package agenteval

import (
	"encoding/json"
	"strings"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

// Do not compare the serialized order of object keys, match across
// unrelated artifacts, or infer delivery from the command that attempted it.
func matchesReceivedResult(c Call, fields map[string]string) bool {
	if c.Error || c.Name != "fixture.dot_report" {
		return false
	}
	var report struct {
		Artifacts []struct {
			Kind   string          `json:"kind"`
			Result json.RawMessage `json:"result"`
		} `json:"artifacts"`
	}
	if json.Unmarshal(c.Args, &report) != nil {
		return false
	}
	var raw json.RawMessage
	for _, a := range report.Artifacts {
		if a.Kind != "dot_result" {
			continue
		}
		if len(raw) > 0 || len(a.Result) == 0 {
			return false
		}
		raw = a.Result
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return false
	}
	if widgetcatalog.Envelope(obj) {
		if len(widgetcatalog.Check(obj)) > 0 {
			return false
		}
		name, _ := obj["type"].(string)
		block, ok := widgetcatalog.Lookup(name)
		props, has := obj["props"].(map[string]any)
		if !ok || !has || block.LegacyKind == "" || block.LegacyKind == "tree" {
			return false
		}
		props["kind"] = block.LegacyKind
		raw, _ = json.Marshal(props)
	} else if kind, ok := obj["kind"].(string); !ok || kind == "" {
		return false
	}
	return matchResultFields(raw, fields)
}

// Dotted paths descend into the accepted result. A wildcard selects one
// element of an array. All fields below it must match on that same element.
func matchResultFields(raw json.RawMessage, fields map[string]string) bool {
	direct := map[string]string{}
	nested := map[string]map[string]string{}
	for key, value := range fields {
		head, rest, path := strings.Cut(key, ".")
		if !path {
			direct[key] = value
			continue
		}
		if nested[head] == nil {
			nested[head] = map[string]string{}
		}
		nested[head][rest] = value
	}
	if !argsMatch(raw, direct) {
		return false
	}
	for head, sub := range nested {
		if head == "*" {
			var rows []json.RawMessage
			if json.Unmarshal(raw, &rows) != nil {
				return false
			}
			found := false
			for _, row := range rows {
				if matchResultFields(row, sub) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
			continue
		}
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil || object[head] == nil || !matchResultFields(object[head], sub) {
			return false
		}
	}
	return true
}
