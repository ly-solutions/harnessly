package remotemcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/history"
)

type empty struct{}

type chatID struct {
	ID string `json:"id" jsonschema:"Chat ID from list_chats or search"`
}

type chatQuery struct {
	Filter  string `json:"filter,omitempty" jsonschema:"all (default), attention (waiting or unread), or working"`
	Machine string `json:"machine,omitempty"`
	Limit   int    `json:"limit,omitempty" jsonschema:"1 to 100, default 20"`
}

type readChat struct {
	ID    string `json:"id"`
	Limit int    `json:"limit,omitempty" jsonschema:"Number of latest turns, 1 to 50"`
}

type startChat struct {
	MachineID string `json:"machineId"`
	ProjectID string `json:"projectId,omitempty" jsonschema:"Use exactly one projectId or cwd from list_projects"`
	Cwd       string `json:"cwd,omitempty"`
	Provider  string `json:"provider" jsonschema:"Selected agent provider from list_agents"`
	Model     string `json:"model,omitempty"`
	Worktree  bool   `json:"worktree,omitempty"`
	Text      string `json:"text"`
	ClientID  string `json:"clientId" jsonschema:"Unique request ID of 1–64 letters, digits, _ or -. Reuse for retries only."`
}

type message struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	ClientID string `json:"clientId" jsonschema:"Unique request ID of 1–64 letters, digits, _ or -. Reuse for retries only."`
}

// SDK-inferred closed schemas validate arguments before any side effect.
// Keep metadata and enforcement together. Missing scopes remove the tool.
func tool[I any](a *account, name, description, scope string, f func(context.Context, I) (any, error)) {
	if !a.p.Can(scope) {
		return
	}
	write := scope == auth.ScopePrompt || scope == scopeNotify
	danger := scope == auth.ScopePrompt || name == "remove_alert"
	open := scope == auth.ScopePrompt
	scopes := []string{auth.ScopeRead}
	if scope != auth.ScopeRead {
		scopes = append(scopes, scope)
	}
	if strings.HasSuffix(name, "_alert") || name == "list_alerts" {
		scopes = append(scopes, auth.ScopeEvents)
	}
	t := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{
		ReadOnlyHint: !write, DestructiveHint: &danger, OpenWorldHint: &open, IdempotentHint: !write,
	}, Meta: mcp.Meta{"securitySchemes": []object{{"type": "oauth2", "scopes": scopes}}}}
	mcp.AddTool(a.server, t, func(ctx context.Context, _ *mcp.CallToolRequest, in I) (*mcp.CallToolResult, any, error) {
		if write {
			if ok, _ := a.Limiter.Allow("mcp:write:"+a.p.User.ID, 30, time.Minute); !ok {
				return nil, nil, errors.New("too many changes, try later")
			}
			a.Auth.Audit(ctx, a.p.User.ID, "mcp_tool_requested", nil, a.p.Token.ID+" "+name)
		}
		out, err := f(ctx, in)
		return nil, out, err
	})
}

// Dispatch in-process on a dedicated mux of client routes. No caller-supplied
// host, path, headers, shell, or URL can reach the hub's main mux.
func (a *account) client(ctx context.Context, route string, values url.Values, body any) (object, error) {
	method := http.MethodGet
	var data []byte
	if body != nil {
		method = http.MethodPost
		var err error
		if data, err = json.Marshal(body); err != nil {
			return nil, errUnavailable
		}
	}
	ctx = context.WithValue(ctx, principalKey{}, a.p)
	r, err := http.NewRequestWithContext(ctx, method, "/api/client/v1/"+route, bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("invalid identifier")
	}
	r.URL.RawQuery = values.Encode()
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	a.api.ServeHTTP(rec, r)
	if rec.Code == http.StatusNoContent {
		return object{"ok": true}, nil
	}
	var out object
	if rec.Body.Len() > 1<<20 {
		return nil, errors.New("result too large, request fewer chats or turns")
	}
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		return nil, errUnavailable
	}
	if rec.Code < 200 || rec.Code >= 300 {
		if msg, ok := out["message"].(string); ok {
			return nil, errors.New(msg)
		}
		return nil, errUnavailable
	}
	if out["delivery"] == "failed" {
		return nil, fmt.Errorf("delivery failed: %v", out["error"])
	}
	return out, nil
}

func idOK(id string) bool {
	return id != "" && len(id) <= 256 && id != "." && id != ".." && !strings.ContainsAny(id, "/\\?#%\x00\r\n\t ")
}

func (a *account) chats(ctx context.Context, in chatQuery) (object, error) {
	if in.Limit == 0 {
		in.Limit = 20
	}
	if in.Limit < 1 || in.Limit > 100 {
		return nil, errors.New("limit must be 1–100")
	}
	return a.client(ctx, "chats", url.Values{"machine": {in.Machine}, "filter": {in.Filter}, "limit": {strconv.Itoa(in.Limit)}}, nil)
}

func (a *account) chat(ctx context.Context, id string, n int) (object, error) {
	if !idOK(id) {
		return nil, errors.New("invalid chat ID")
	}
	if n == 0 {
		n = 5
	}
	return a.client(ctx, "chats/"+url.PathEscape(id), url.Values{"limit": {strconv.Itoa(n)}}, nil)
}

func (a *account) chatTools() {
	tool(a, "workspace", "Show this connection's scopes, account and own machines with availability.", auth.ScopeRead, func(ctx context.Context, _ empty) (any, error) {
		return a.client(ctx, "me", nil, nil)
	})
	tool(a, "list_chats", "List personal chats with summaries, states, attention counts and direct URLs.", auth.ScopeRead, func(ctx context.Context, in chatQuery) (any, error) {
		return a.chats(ctx, in)
	})
	tool(a, "get_chat", "Read the newest turns of one chat, including prompts, final answers and delivery state.", auth.ScopeRead, func(ctx context.Context, in readChat) (any, error) {
		return a.chat(ctx, in.ID, in.Limit)
	})
	tool(a, "search", "Search the titles and recent messages of your own Harnessly chats. Use fetch on a result ID.", auth.ScopeRead, a.search)
	tool(a, "fetch", "Fetch a chat's recent conversation as a document with its title and citation URL.", auth.ScopeRead, a.fetch)
	tool(a, "list_projects", "List previously used project folders and their machines for starting a chat.", auth.ScopeRead, func(ctx context.Context, in struct {
		Machine string `json:"machine,omitempty"`
	}) (any, error) {
		return a.client(ctx, "projects", url.Values{"machine": {in.Machine}}, nil)
	})
	tool(a, "list_agents", "Discover agent providers and models on your online machine.", auth.ScopeRead, func(ctx context.Context, in struct {
		MachineID string `json:"machineId"`
	}) (any, error) {
		if !idOK(in.MachineID) {
			return nil, errors.New("invalid machine ID")
		}
		return a.client(ctx, "machines/"+url.PathEscape(in.MachineID)+"/agents", nil, nil)
	})
	tool(a, "start_chat", "Start an agent in a listed project only on explicit request. May run commands and incur costs. Queued means pending.", auth.ScopePrompt, a.start)
	tool(a, "send_message", "Queue a new prompt in a specific chat on explicit request. The agent may run commands and incur costs.", auth.ScopePrompt, func(ctx context.Context, in message) (any, error) {
		if !idOK(in.ID) || in.ClientID == "" {
			return nil, errors.New("chat ID and unique clientId required")
		}
		return a.client(ctx, "chats/"+url.PathEscape(in.ID)+"/messages", nil, object{"text": in.Text, "clientId": in.ClientID, "mode": "queue"})
	})
	tool(a, "stop_chat", "Interrupt the current turn of a specific agent only when explicitly requested.", auth.ScopePrompt, func(ctx context.Context, in chatID) (any, error) {
		if !idOK(in.ID) {
			return nil, errors.New("invalid chat ID")
		}
		return a.client(ctx, "chats/"+url.PathEscape(in.ID)+"/stop", nil, empty{})
	})
	tool(a, "wait_for_chat", "Wait up to 20 seconds for a working chat to finish or need input. Return latest reply and state.", auth.ScopeRead, a.waitChat)
}

func (a *account) start(ctx context.Context, in startChat) (any, error) {
	if in.ClientID == "" || in.Provider == "" || (in.ProjectID == "") == (in.Cwd == "") {
		return nil, errors.New("provide a clientId, provider and exactly one of projectId or cwd")
	}
	result, err := a.client(ctx, "projects", url.Values{"machine": {in.MachineID}}, nil)
	if err != nil {
		return nil, err
	}
	projects, _ := result["projects"].([]any)
	for _, item := range projects {
		p, _ := item.(object)
		if p["machineId"] == in.MachineID && (in.ProjectID != "" && p["projectId"] == in.ProjectID || in.Cwd != "" && p["cwd"] == in.Cwd) {
			return a.client(ctx, "chats", nil, in)
		}
	}
	return nil, errors.New("use a project and machine returned by list_projects")
}

type searchInput struct {
	Query string `json:"query"`
}

func (a *account) search(ctx context.Context, in searchInput) (any, error) {
	if len(strings.TrimSpace(in.Query)) < 2 || len(in.Query) > 300 {
		return nil, errors.New("supply a short search query")
	}
	if ok, _ := a.Limiter.Allow("mcp:search:"+a.p.User.ID, 20, time.Minute); !ok {
		return nil, errors.New("too many searches, try later")
	}
	me, err := a.client(ctx, "me", nil, nil)
	if err != nil {
		return nil, err
	}
	rows, _ := me["machines"].([]any)
	var machines []string
	for _, row := range rows {
		m, _ := row.(object)
		if id, _ := m["id"].(string); id != "" {
			machines = append(machines, id)
		}
	}
	hits, err := history.SearchScoped(ctx, a.DB, a.p.User.ID, machines, nil, in.Query, "mine", 30)
	if err != nil {
		return nil, errUnavailable
	}
	seen := map[string]bool{}
	results := []object{}
	for _, h := range hits.Hits {
		if seen[h.ConvID] || h.Shared || !idOK(h.ConvID) {
			continue
		}
		seen[h.ConvID] = true
		title := h.Title
		if title == "" {
			title = h.ConvID
		}
		results = append(results, object{"id": h.ConvID, "title": title, "url": a.base + "/agents/?c=" + url.QueryEscape("agent:"+h.MachineID+":"+h.ConvID), "snippet": h.Snippet})
	}
	return object{"results": results, "partial": hits.Partial}, nil
}

func (a *account) fetch(ctx context.Context, in chatID) (any, error) {
	doc, err := a.chat(ctx, in.ID, 10)
	if err != nil {
		return nil, err
	}
	header, _ := doc["chat"].(object)
	turns, _ := doc["turns"].([]any)
	var b strings.Builder
	for _, v := range turns {
		t, _ := v.(object)
		fmt.Fprintf(&b, "User\n%v\n\nAgent\n%v\n\n", t["prompt"], t["answer"])
	}
	return object{"id": in.ID, "title": header["title"], "url": header["url"], "text": b.String(), "metadata": object{"complete": doc["complete"], "state": header["state"]}}, nil
}

func (a *account) waitChat(ctx context.Context, in chatID) (any, error) {
	deadline := time.Now().Add(20 * time.Second)
	for {
		out, err := a.chat(ctx, in.ID, 1)
		if err != nil {
			return nil, err
		}
		h, _ := out["chat"].(object)
		working := h["state"] == "working" || h["state"] == "starting"
		if !working || !time.Now().Before(deadline) {
			out["timedOut"] = working
			return out, nil
		}
		select {
		case <-ctx.Done():
			return nil, errUnavailable
		case <-time.After(2 * time.Second):
		}
		if !a.active(ctx) {
			return nil, errUnavailable
		}
	}
}
