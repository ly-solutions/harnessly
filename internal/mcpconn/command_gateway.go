package mcpconn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// PostHog exposes these reads behind the MCP exec tool. Never accept a command from a recipe.
var postHogPollTools = []string{"query-error-tracking-issues-list", "alerts-list", "insight-get", "execute-sql"}

func postHogCLI(description string) bool {
	return strings.Contains(description, "PostHog") && strings.Contains(description, "CLI-style commands")
}

func commandGateway(specs []ToolSpec) (Gateway, bool) {
	if len(specs) != 1 || specs[0].Name != "exec" || !postHogCLI(specs[0].Description) {
		return Gateway{}, false
	}
	props := properties(specs[0].InputSchema)
	if props["command"] == nil || props["context"] == nil {
		return Gateway{}, false
	}
	return Gateway{List: "exec", Call: "exec", Command: "posthog"}, true
}

func postHogCommand(command string) json.RawMessage {
	args, _ := json.Marshal(map[string]string{"command": command, "context": "Read-only observability poll"})
	return args
}

func (g Gateway) commandArgs(tool string, raw json.RawMessage) (json.RawMessage, error) {
	if g.Command != "posthog" || g.Call != "exec" || !slices.Contains(postHogPollTools, tool) {
		return nil, errors.New("this command is not an allowed poll")
	}
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil || args == nil {
		return nil, errors.New("the command arguments must be a JSON object")
	}
	if tool == "execute-sql" {
		query, _ := args["query"].(string)
		if len(args) != 1 || strings.Contains(query, ";") || !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(query)), "SELECT ") {
			return nil, errors.New("a PostHog metric requires one HogQL SELECT")
		}
	}
	var compact bytes.Buffer
	_ = json.Compact(&compact, raw)
	return postHogCommand("call --json " + tool + " " + compact.String()), nil
}

func CommandGatewaySpecs(ctx context.Context, id string, g Gateway, call candidateCall, selected string) ([]ToolSpec, error) {
	if g.Command != "posthog" || g.List != "exec" || g.Call != "exec" {
		return nil, errors.New("unknown command gateway")
	}
	raw, err := call(ctx, id, g.List, postHogCommand("tools"))
	if err != nil {
		return nil, err
	}
	data, err := ToolAnswer(raw)
	if err != nil {
		return nil, err
	}
	names, ok := data.([]any)
	if !ok {
		return nil, errors.New("the command gateway did not list its tools")
	}
	yes := true
	var out []ToolSpec
	for _, name := range postHogPollTools {
		if (selected != "" && selected != name) || !slices.Contains(names, any(name)) {
			continue
		}
		annotations := &ToolAnnotations{ReadOnlyHint: &yes}
		if selected != "" {
			return []ToolSpec{{Name: name, Annotations: annotations}}, nil
		}
		raw, err := call(ctx, id, g.List, postHogCommand("schema "+name))
		if err != nil {
			continue
		}
		schema, err := ToolAnswer(raw)
		if err != nil {
			continue
		}
		input, _ := json.Marshal(schema)
		if properties(input) == nil {
			continue
		}
		out = append(out, ToolSpec{Name: name, InputSchema: input, Annotations: annotations})
	}
	return out, nil
}
