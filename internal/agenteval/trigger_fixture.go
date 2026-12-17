package agenteval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

func setupTriggerFixture(data, kind string) (func(), error) {
	if kind == "" {
		return func() {}, nil
	}
	if kind == "drive-picker" {
		// Two isolated local MCP accounts. Selecting options has no
		// reason to start a scheduler or contact a person's own services.
		drive, err := setupTriggerFixture(data, "drive")
		if err != nil {
			return nil, err
		}
		quota, err := setupTriggerFixture(data, "snapshots")
		if err != nil {
			drive()
			return nil, err
		}
		return func() { quota(); drive() }, nil
	}
	var name, tool, input, items string
	// down: the source answers the handshake and lists its tools but refuses every call, as one that went away after the
	// worker started.
	down := false
	switch kind {
	case "quotes", "quotes-down":
		// a stand has no network, so the Moscow Exchange connection of a Dot worker is a local fixture.
		name, tool = "moex (fixture)", "get_quote"
		input = `{"type":"object","properties":{"secid":{"type":"string"}},"required":["secid"]}`
		items = `{"secid":"SBER","last":312.4,"prev_hour":300.1,"change_pct":4.1,"currency":"RUB"}`
		down = kind == "quotes-down"
	case "grafana-annotations", "grafana-backup":
		name, tool = "Grafana", "get_annotations"
		input = `{"type":"object","properties":{"from":{"type":"integer"},"to":{"type":"integer"},"limit":{"type":"integer"}}}`
		items = `{"Payload":[{"id":751,"text":"Плановый выкат завершился","newState":"Normal"},
			{"id":752,"text":"Загрузка процессора вернулась в норму","newState":"Normal"},
			{"id":753,"text":"Проверка резервной копии выполнена","newState":"Normal"}]}`
		if kind == "grafana-backup" {
			items = strings.Replace(items, `"text":"Проверка резервной копии выполнена","newState":"Normal"`,
				`"text":"Systemd unit failed: design-backup.service on runner-2; ночная резервная копия дизайна не создана","newState":"Alerting","url":"https://grafana.example.com/alerting/design-backup"`, 1)
		}
	case "generations":
		name, tool = "Higgsfield", "list_generations"
		input = `{"type":"object","properties":{}}`
		items = `{"items":[{"id":"job-1","name":"Product demo","status":"completed"}]}`
	case "builds":
		name, tool = "Build monitor", "list_builds"
		input = `{"type":"object","properties":{"since":{"type":"string"}}}`
		items = `{"builds":[{"id":"b1","createdAt":"2026-01-03T11:00:00Z","title":"Release succeeded"}]}`
	case "crm":
		name, tool = "Fixture CRM", "find_many_opportunities"
		input = `{"type":"object","properties":{"limit":{"type":"integer"}}}`
		items = `{"data":{"opportunities":[{"id":"opp-1","name":"Conference","stage":"NEW"}]}}`
	case "posthog":
		name, tool = "Fixture PostHog", "exec"
		input = `{"type":"object","properties":{"command":{"type":"string"},"context":{"type":"string"}}}`
		items = `{"results":[{"id":"e1","name":"ChunkLoadError","aggregations":{"occurrences":7}}]}`
	case "youtrack":
		// the tracker of a watcher scenario; its issue is not done yet.
		name, tool = "YouTrack", "get_issue"
		input = `{"type":"object","properties":{"issueId":{"type":"string"}},"required":["issueId"]}`
		items = `{"idReadable":"HRN-2050","summary":"Выкат наблюдателей","State":"In Progress"}`
	case "drive":
		name, tool = "Google Drive", "list_files"
		input = `{"type":"object","properties":{"folderId":{"type":"string"},"pageSize":{"type":"integer"}}}`
		items = `{"files":[{"id":"demo-file","name":"Agenda","modifiedTime":"2026-12-09T08:30:00Z"}]}`
	case "snapshots":
		name, tool = "Quota monitor", "list_usage_snapshots"
		input = `{"type":"object","properties":{}}`
		items = `{"items":[{"name":"Main API quota","remaining":500}]}`
	default:
		return nil, infra("unknown trigger fixture %q", kind)
	}
	spec := map[string]any{"name": tool, "description": "List records for monitoring", "inputSchema": json.RawMessage(input),
		"annotations": map[string]bool{"readOnlyHint": true}}
	if kind == "posthog" {
		spec["description"] = "PostHog CLI-style commands: tools, schema, call"
		delete(spec, "annotations")
	}
	tools := []map[string]any{spec}
	if kind == "drive" {
		spec["description"] = "List files by folder with id, name and modifiedTime, most recent edits first"
		tools = append(tools, map[string]any{"name": "list_comments", "description": "List new file comments with id and createdTime", "inputSchema": json.RawMessage(`{"type":"object","properties":{"fileId":{"type":"string"}}}`), "annotations": map[string]bool{"readOnlyHint": true}})
	}
	if kind == "crm" {
		tools = []map[string]any{
			{"name": "list_tools", "description": "List CRM tools", "inputSchema": json.RawMessage(`{"type":"object"}`)},
			{"name": "execute_tool", "description": "Call a CRM tool", "inputSchema": json.RawMessage(`{"type":"object","properties":{"toolName":{"type":"string"},"args":{"type":"object"}}}`)},
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name      string
				Arguments struct{ ToolName, Command string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		response := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			response["result"] = map[string]any{"protocolVersion": "2025-03-26",
				"capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo":   map[string]string{"name": name, "version": "1"}}
		case "tools/list":
			response["result"] = map[string]any{"tools": tools}
		case "tools/call":
			var body any
			switch {
			case down:
				response["error"] = map[string]any{"code": -32000, "message": "source unavailable: upstream did not answer"}
			case kind == "posthog" && req.Params.Name == "exec":
				command := req.Params.Arguments.Command
				switch {
				case command == "tools":
					body = []string{"query-error-tracking-issues-list", "alert-delete"}
				case command == "schema query-error-tracking-issues-list":
					body = json.RawMessage(`{"type":"object","properties":{"limit":{"type":"number"},"dateRange":{"type":"object"}}}`)
				case strings.HasPrefix(command, "call --json query-error-tracking-issues-list "):
					body = json.RawMessage(items)
				default:
					response["error"] = map[string]any{"code": -32602, "message": "fixture refuses this command"}
				}
			case kind == "drive" && req.Params.Name == "list_comments":
				body = json.RawMessage(`{"comments":[{"id":"demo-comment","createdTime":"2026-12-09T08:45:00Z","content":"Please review the agenda"}]}`)
			case kind == "crm" && req.Params.Name == "list_tools":
				body = map[string]any{"tools": []any{spec, map[string]any{"name": "upsert_many_opportunities", "description": "Write CRM records", "inputSchema": json.RawMessage(input)}}}
			case kind == "crm" && req.Params.Name == "execute_tool" && req.Params.Arguments.ToolName == tool,
				kind != "crm" && req.Params.Name == tool:
				body = json.RawMessage(items)
			default:
				response["error"] = map[string]any{"code": -32602, "message": "fixture refuses this tool"}
			}
			if body != nil {
				response["result"] = map[string]any{"structuredContent": body, "content": []any{}}
			}
		default:
			response["error"] = map[string]any{"code": -32601, "message": "unknown method"}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ms := mcpconn.New(data, noSecrets{}, nil)
	conn, _, err := ms.Add(ctx, mcpconn.AddInput{URL: srv.URL, Name: name, Transport: mcpconn.HTTP})
	if err != nil || conn.State != mcpconn.StateOK {
		srv.Close()
		return nil, infra("trigger fixture %s: %v %s", kind, err, conn.Problem)
	}
	return srv.Close, nil
}
