package automationdef

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"unicode/utf8"
)

const (
	maxSteps         = 32
	maxSources       = 32
	maxGrants        = 16
	maxTools         = 64
	maxResources     = 64
	maxTypes         = 32
	maxThreads       = 128
	maxModels        = 8
	maxText          = 16384
	maxDetail        = 4096
	maxLabel         = 200
	maxURL           = 2048
	maxID            = 128
	maxWorkflowBytes = 96 << 10
)

type schema = map[string]any

func object(required []string, props schema) schema {
	return schema{"type": "object", "additionalProperties": false, "required": required, "properties": props}
}
func array(min, max int, items schema) schema {
	return schema{"type": "array", "minItems": min, "maxItems": max, "items": items}
}
func field(limit int) schema         { return schema{"type": "string", "maxLength": limit, "minLength": 1} }
func choice(values ...string) schema { return schema{"type": "string", "enum": values} }

var providers = []string{"claude", "codex", "antigravity", "qwen"}

func modelSchema() schema {
	return object([]string{"provider", "model"}, schema{"provider": choice(slices.Clone(providers)...), "model": field(maxID), "effort": field(32)})
}

// Schema returns the two portable input properties shared by CLI and MCP.
func Schema() map[string]any {
	workflow := object([]string{"version", "description", "steps"}, schema{
		"version":     schema{"type": "integer", "enum": []int{1}},
		"description": field(maxText),
		"steps":       array(1, maxSteps, object([]string{"title", "detail"}, schema{"title": field(maxLabel), "detail": field(maxDetail)})),
		"format":      field(maxDetail), "example": field(maxText), "onFailure": field(maxDetail),
		"session":   choice("fresh", "persistent", "partitioned"),
		"execution": choice("", "agent", "script"),
		"sources":   array(0, maxSources, object([]string{"label", "url"}, schema{"label": field(maxLabel), "url": schema{"type": "string", "format": "uri", "pattern": "^https?://", "maxLength": maxURL}})),
		"grants": array(0, maxGrants, object([]string{"connection", "tools", "resources"}, schema{
			"connection": field(maxID), "tools": array(1, maxTools, field(maxID)), "resources": array(1, maxResources, field(maxURL)),
		})),
		"listen": object([]string{"types", "connection", "threads"}, schema{
			"types": array(1, maxTypes, field(maxID)), "connection": field(maxID), "threads": array(1, maxThreads, field(512)),
		}),
	})
	workflow["description"] = "Version 1. Safe Markdown with tables and fenced diagrams. Grants only describe existing access. Use listen without cron for a recurring event workflow. Script requires gate_js and no model."
	chain := array(0, maxModels, modelSchema())
	chain["description"] = "Ordered choices from capabilities.models. One is strict, [] restores automatic selection."
	return schema{"workflow": workflow, "modelChain": chain}
}

// Check keys before decoding. encoding/json otherwise accepts case variants,
// duplicate keys and null for scalar fields, including event filters.
func checkShape(d *json.Decoder, s schema, path string) error {
	tok, err := d.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		return fmt.Errorf("%s cannot be null", path)
	}
	switch s["type"] {
	case "object":
		if tok != json.Delim('{') {
			return fmt.Errorf("%s must be an object", path)
		}
		props := s["properties"].(schema)
		seen := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := k.(string)
			if !ok {
				return fmt.Errorf("%s: invalid key", path)
			}
			child, ok := props[key].(schema)
			if !ok {
				return fmt.Errorf("%s: unknown field %q", path, key)
			}
			if seen[key] {
				return fmt.Errorf("%s: duplicate field %q", path, key)
			}
			seen[key] = true
			if err := checkShape(d, child, path+"."+key); err != nil {
				return err
			}
		}
		for _, key := range s["required"].([]string) {
			if !seen[key] {
				return fmt.Errorf("%s.%s is required", path, key)
			}
		}
		_, err = d.Token()
	case "array":
		if tok != json.Delim('[') {
			return fmt.Errorf("%s must be an array", path)
		}
		for i := 0; d.More(); i++ {
			if i >= s["maxItems"].(int) {
				return fmt.Errorf("%s: too many entries", path)
			}
			if err := checkShape(d, s["items"].(schema), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		_, err = d.Token()
	default:
		if _, ok := tok.(json.Delim); ok {
			return fmt.Errorf("%s: expected scalar", path)
		}
	}
	return err
}

func decode(raw []byte, shape schema, path string, dst any) error {
	if !utf8.Valid(raw) {
		return fmt.Errorf("%s: invalid UTF-8", path)
	}
	if err := checkShape(json.NewDecoder(bytes.NewReader(raw)), shape, path); err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func (w *Workflow) UnmarshalJSON(raw []byte) error {
	type plain Workflow
	var value plain
	if err := decode(raw, Schema()["workflow"].(schema), "workflow", &value); err != nil {
		return err
	}
	*w = Workflow(value)
	return nil
}

func (m *ModelChoice) UnmarshalJSON(raw []byte) error {
	type plain ModelChoice
	var value plain
	if err := decode(raw, modelSchema(), "modelChain[]", &value); err != nil {
		return err
	}
	*m = ModelChoice(value)
	return nil
}
