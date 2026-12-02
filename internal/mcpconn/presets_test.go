package mcpconn

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Every ready trigger belongs to an entry that exists (or to a signature), has a name in both languages, names only
// params it declares, and its source fits the entry: a path for an API, a tool otherwise.
func TestReadyTriggersIntegrity(t *testing.T) {
	for id, set := range catalogPresets {
		base, signed := strings.CutSuffix(id, "@mcp")
		e, ok := catalogEntry(base)
		switch {
		case signed && len(set.Signature) == 0:
			t.Errorf("%s: a signature key with no signature tools", id)
		case !signed && !ok:
			t.Errorf("%s: no such catalog entry", id)
		}
		seen := map[string]bool{}
		for _, p := range set.Presets {
			where := id + "/" + p.ID
			if seen[p.ID] {
				t.Errorf("%s: the id twice", where)
			}
			seen[p.ID] = true
			if p.Name == "" || p.NameRu == "" {
				t.Errorf("%s: a name in both languages", where)
			}
			if (len(p.Recipe) == 0) == (p.Webhook == nil) {
				t.Errorf("%s: a recipe or a webhook, one of them", where)
			}
			declared := map[string]bool{}
			for _, f := range p.Params {
				declared[f.Name] = true
				if f.Label == "" || f.LabelRu == "" {
					t.Errorf("%s: field %s has no label", where, f.Name)
				}
			}
			text := string(p.Recipe)
			if p.Webhook != nil {
				b, _ := json.Marshal(p.Webhook.Values)
				text = string(b)
			}
			for _, m := range presetRefs.FindAllStringSubmatch(text, -1) {
				if !declared[m[1]] {
					t.Errorf("%s: {{param:%s}} is not a field", where, m[1])
				}
			}
			if len(p.Recipe) == 0 || signed {
				continue
			}
			var r struct{ Tool, Path string }
			_ = json.Unmarshal(p.Recipe, &r)
			if (r.Path != "") != (e.Transport == API) {
				t.Errorf("%s: a path recipe is for an API entry, a tool recipe for an MCP one (%s)", where, e.Transport)
			}
		}
	}
	for _, id := range []string{"youtrack", "gmail", "yookassa", "twenty", "atlassian", "linear", "github", "gitlab",
		"google-calendar", "slack", "mattermost", "notion", "tbank-business"} {
		e, ok := catalogEntry(id)
		if !ok || len(e.Presets) == 0 {
			t.Errorf("%s has no ready triggers in the catalog", id)
		}
	}
}

func TestPresetFillDropsAnEmptyOptionalParam(t *testing.T) {
	p, _ := FindPreset(catalogPresets["gmail"].Presets, "inbox")
	raw, err := p.FillRecipe(nil)
	if err != nil || !strings.Contains(string(raw), `"in:inbox newer_than:2d "`) {
		t.Fatalf("%s %v", raw, err)
	}
	y, _ := FindPreset(catalogPresets["youtrack@mcp"].Presets, "project")
	if _, err := y.FillRecipe(nil); err == nil || !strings.Contains(err.Error(), "project") {
		t.Fatalf("a required field left empty: %v", err)
	}
	if _, err := y.FillRecipe(map[string]string{"project": "HRN", "x": "1"}); err == nil {
		t.Fatal("an unknown field is taken")
	}
	raw, _ = y.FillRecipe(map[string]string{"project": "HRN"})
	if !strings.Contains(string(raw), "project: HRN sort by") {
		t.Fatalf("%s", raw)
	}
}

func TestPresetsForASignatureServer(t *testing.T) {
	yt := Server{Slug: "youtrack", Tools: []Tool{{Name: "search_issues"}, {Name: "get_issue_comments"}, {Name: "get_issue_fields_schema"}, {Name: "find_user"}}}
	if ps := PresetsFor(yt, serverToolNames(yt)); len(ps) == 0 || ps[0].ID != "assigned" || !strings.Contains(string(ps[0].Recipe), "issuesPage") {
		t.Fatalf("a plugin's YouTrack: %+v", ps)
	}
	crm := Server{Slug: "crm", Tools: []Tool{{Name: "execute_tool"}, {Name: "learn_tools"}, {Name: "get_tool_catalog"}, {Name: "list_object_metadata_names"}, {Name: "list_skills"}}}
	ps := PresetsFor(crm, serverToolNames(crm))
	if _, ok := FindPreset(ps, "deals"); !ok {
		t.Fatalf("a plugin's Twenty: %+v", ps)
	}
	if PresetsFor(Server{Slug: "x", Tools: []Tool{{Name: "search_issues"}}}, []string{"search_issues"}) != nil {
		t.Fatal("one tool alike is not the service")
	}
	if ps := PresetsFor(Server{CatalogID: "yookassa"}, nil); len(ps) != 3 {
		t.Fatalf("a catalog server: %d", len(ps))
	}
}

// twentyGW is a Twenty MCP server as it answers: a gateway whose list gives names and descriptions only.
type twentyGW struct{ learned []string }

func (f *twentyGW) call(tool string, args json.RawMessage) string {
	switch tool {
	case "get_tool_catalog":
		return `{"catalog":{"DATABASE_CRUD":[{"name":"find_many_tasks","description":"Search for Tasks records using flexible filtering criteria."},{"name":"find_one_task","description":"Retrieve a single Task by ID."},{"name":"group_by_tasks","description":"Group Tasks records."},{"name":"create_one_task","description":"Create a new Task record."},{"name":"find_many_opportunities","description":"Search for Opportunities records."}]}}`
	case "learn_tools":
		var a struct {
			ToolNames []string `json:"toolNames"`
		}
		_ = json.Unmarshal(args, &a)
		f.learned = a.ToolNames
		var out []map[string]any
		for _, n := range a.ToolNames {
			out = append(out, map[string]any{"name": n, "inputSchema": map[string]any{"type": "object",
				"properties": map[string]any{"limit": map[string]any{"type": "integer"}, "offset": map[string]any{"type": "integer"}, "select": map[string]any{"type": "array"}}}})
		}
		b, _ := json.Marshal(map[string]any{"tools": out})
		return string(b)
	}
	return `{}`
}

func TestTwentyGatewayUnfolds(t *testing.T) {
	specs := []ToolSpec{
		{Name: "execute_tool", InputSchema: json.RawMessage(`{"type":"object","properties":{"toolName":{"type":"string"},"arguments":{"type":"object"}}}`)},
		{Name: "learn_tools", InputSchema: json.RawMessage(`{"type":"object","properties":{"toolNames":{"type":"array"}}}`)},
		{Name: "get_tool_catalog", InputSchema: json.RawMessage(`{"type":"object","properties":{"categories":{"type":"array"}}}`)},
		{Name: "list_skills"}, {Name: "load_skills"}, {Name: "list_object_metadata_names"}, {Name: "search_help_center"},
	}
	gw, ok := DetectGateway(specs)
	if !ok || gw.List != "get_tool_catalog" || gw.Call != "execute_tool" || gw.NameArg != "toolName" || gw.ArgsArg != "arguments" || gw.Learn != "learn_tools" || string(gw.ListArgs) == "" {
		t.Fatalf("not a gateway: %+v", gw)
	}
	f := &twentyGW{}
	raw := func(s string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"content": []map[string]any{{"type": "text", "text": s}}})
		return b
	}
	nested := ParseGatewayTools(raw(f.call("get_tool_catalog", gw.ListArgs)))
	if len(nested) != 5 {
		t.Fatalf("nested: %+v", nested)
	}
	// What learnSchemas does without a live service: the listing names go to learn_tools, their schemas come back.
	var names []string
	for _, n := range nested {
		if c := classify(n.ToolSpec); !c.Excluded && !c.Service && nameLists(nameWords(n.Name)) {
			names = append(names, n.Name)
		}
	}
	if strings.Join(names, ",") != "find_many_tasks,find_many_opportunities" {
		t.Fatalf("asked to learn: %v", names)
	}
	args, _ := json.Marshal(map[string]any{"toolNames": names})
	learned := ParseGatewayTools(raw(f.call("learn_tools", args)))
	fits := map[string]bool{}
	for _, l := range learned {
		c := classify(l.ToolSpec)
		fits[c.Tool] = c.Fits
		if c.Tool == "find_many_opportunities" && !strings.HasPrefix(c.LabelRu, "Новые сделки") {
			t.Errorf("label: %s", c.LabelRu)
		}
	}
	if !fits["find_many_tasks"] || !fits["find_many_opportunities"] {
		t.Fatalf("CRUD reads do not fit: %v", fits)
	}
}

// The noise the audit saw on live connections is no candidate any more, or has the right name.
func TestClassifierNoise(t *testing.T) {
	ro := &ToolAnnotations{ReadOnlyHint: ptr(true)}
	since := json.RawMessage(`{"type":"object","properties":{"since":{"type":"string"},"limit":{"type":"integer"}}}`)
	for _, name := range []string{"list_skills", "get_tool_catalog", "learn_tools", "list_object_metadata_names",
		"list_dashboard_versions", "find_user", "find_one_task", "group_by_tasks", "count_logs", "get_issue_fields_schema"} {
		if c := classify(ToolSpec{Name: name, Annotations: ro, InputSchema: since}); c.Fits {
			t.Errorf("%s fits: %+v", name, c.Plus)
		}
	}
	c := classify(ToolSpec{Name: "get_pod_logs", Description: "Logs of a pod; see incidents.", Annotations: ro, InputSchema: since})
	if c.LabelRu != "Новые строки логов" {
		t.Errorf("get_pod_logs is %q", c.LabelRu)
	}
	for _, name := range []string{"search_issues", "list_alert_groups", "list_notifications", "find_many_people", "get_channel_posts"} {
		if c := classify(ToolSpec{Name: name, Annotations: ro, InputSchema: since}); !c.Fits {
			t.Errorf("%s does not fit: %v", name, c.Minus)
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestTriggerAddTurnsOnAReadyTrigger(t *testing.T) {
	s := New(t.TempDir(), newSecrets(), nil)
	yt := Server{ID: "y1", Name: "YouTrack", Slug: "youtrack", URL: "https://yt.example.com/mcp", Transport: HTTP, Enabled: true,
		Tools: []Tool{{Name: "search_issues"}, {Name: "get_issue_comments"}, {Name: "get_issue_fields_schema"}}}
	gl := Server{ID: "g1", Name: "GitLab", Slug: "gitlab", URL: "https://gitlab.com/api/v4/mcp", Transport: HTTP, Enabled: true, CatalogID: "gitlab"}
	if err := s.writeAll(stored{Servers: []Server{yt, gl}}); err != nil {
		t.Fatal(err)
	}
	var planned string
	var unmarkedSeen bool
	var hooked map[string]string
	h := &Hub{S: s, ConfirmWait: time.Second,
		Triggers: func(_ context.Context, slug string, recipe json.RawMessage, unmarked bool, name, _ string) (TriggerPlan, error) {
			planned, unmarkedSeen = string(recipe), unmarked
			return TriggerPlan{Name: name, Save: func(context.Context) (string, error) { return "Made the trigger " + name, nil }}, nil
		},
		Webhooks: func(_ context.Context, slug, name string, values map[string]string, _ TriggerPreset) (TriggerPlan, error) {
			hooked = values
			return TriggerPlan{Name: name, Save: func(context.Context) (string, error) { return "Made the webhook", nil }}, nil
		},
		Confirm: func(ctx context.Context, req ConfirmRequest, _ time.Duration) (ConfirmAnswer, error) {
			res, err := req.Run(ctx)
			return ConfirmAnswer{ID: "p1", State: "done", Result: res}, err
		}}
	call := func(args string) (string, bool) {
		return resultText(t, h.triggerAdd(context.Background(), json.RawMessage(args)))
	}
	text, isErr := call(`{"connection":"youtrack","candidates":true}`)
	if isErr || !strings.Contains(text, "Ready triggers") || !strings.Contains(text, "- assigned") {
		t.Fatalf("candidates: %s", text)
	}
	text, isErr = call(`{"connection":"youtrack","preset":"project","params":{"project":"HRN"},"why":"сообщай об изменениях HRN"}`)
	if isErr || !strings.Contains(planned, "project: HRN") || !strings.Contains(text, "Made the trigger YouTrack · Изменения в проекте") || unmarkedSeen {
		t.Fatalf("preset: %s / %s", text, planned)
	}
	if text, isErr = call(`{"connection":"youtrack","preset":"nope"}`); !isErr || !strings.Contains(text, "assigned") {
		t.Fatalf("an unknown preset: %s", text)
	}
	if text, isErr = call(`{"connection":"gitlab","preset":"project-webhook","params":{"target":"g/p","token":"glpat-x"}}`); !isErr || !strings.Contains(text, "typed by the person") {
		t.Fatalf("an agent's token: %s", text)
	}
	text, isErr = call(`{"connection":"gitlab","preset":"project-webhook","params":{"target":"g/p"}}`)
	if isErr || hooked["preset"] != "gitlab" || hooked["target"] != "g/p" || hooked["apiToken"] != "" {
		t.Fatalf("webhook: %s %v", text, hooked)
	}
}
