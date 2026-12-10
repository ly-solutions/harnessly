// Package mcprecipe is the connector of a poll recipe over an MCP server (docs/connectors.md, «MCP
// recipe»): a service that gives no events — only tools — becomes a source anyway. A recipe is data, not code: which
// read-only tool of a connected MCP server to call, with which arguments (the cursor in them), where the list of
// things is in the answer and which fields of a thing are its id, time, author, title and link. An agent writes the
// recipe once, when the service is connected; from then on the runtime calls the tool by itself on a schedule, with no
// model in the loop, and every thing not seen before is an event — journaled by the hub, digested by the inbox, its
// trigger in the catalog like any other.
//
// The first poll only learns what is there (no flood of the past). A tool the server does not mark read-only is
// refused unless the person allowed it; one it marks destructive never runs.
package mcprecipe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

// ID names the connector in every event.
const ID = "mcp-recipe"

// EventItem is the one type of its events; the recipe's own name of what happened is the fact «trigger».
const EventItem = "feed.item"

// MCP is what the connector needs of the runtime's MCP connections (mcpconn.Service).
type MCP interface {
	List() ([]mcpconn.Server, error)
	ToolSpecs(ctx context.Context, id string) ([]mcpconn.ToolSpec, error)
	CallTool(ctx context.Context, id, tool string, args json.RawMessage) (json.RawMessage, error)
}

// Service is the runtime's MCP connections, set at start; nil: the connector cannot run.
var Service MCP

type scopedMCP struct{ service MCP }

// WithMCP restricts a managed recipe to its binding. Even an unavailable binding must not fall back to local accounts.
func WithMCP(ctx context.Context, svc MCP) context.Context {
	return context.WithValue(ctx, scopedMCPKey{}, scopedMCP{service: svc})
}

type scopedMCPKey struct{}

func serviceFor(ctx context.Context) MCP {
	if scoped, ok := ctx.Value(scopedMCPKey{}).(scopedMCP); ok {
		return scoped.service
	}
	return Service
}

// scopedRecipeAccount recognizes only the explicit account form. Legacy recipes keep their old lookup.
func scopedRecipeAccount(ctx context.Context, ref string) (context.Context, string, error) {
	id, exact := strings.CutPrefix(ref, mcpconn.RecipeAccountPrefix)
	if !exact {
		return ctx, ref, nil
	}
	svc, ok := serviceFor(ctx).(*mcpconn.Service)
	if !ok || svc == nil || id == "" {
		return ctx, "", connectors.Sayf("The recipe's account is not available on this machine")
	}
	account := localRecipeAccount{ms: svc, id: id}
	return WithMCP(ctx, account), id, nil
}

type localRecipeAccount struct {
	ms *mcpconn.Service
	id string
}

func (a localRecipeAccount) List() ([]mcpconn.Server, error) {
	srv, err := a.ms.GetExact(a.id)
	if err != nil || srv.Owner != "" || !srv.Enabled || srv.State == mcpconn.StateSignIn || srv.State == mcpconn.StateDenied {
		return nil, connectors.Sayf("The recipe's account is off, missing, or needs sign-in")
	}
	return []mcpconn.Server{srv}, nil
}

func (a localRecipeAccount) ToolSpecs(ctx context.Context, _ string) ([]mcpconn.ToolSpec, error) {
	srv, err := a.ms.GetExact(a.id)
	if err != nil {
		return nil, err
	}
	if srv.Transport == mcpconn.API {
		return mcpconn.APIPollTools(srv), nil
	}
	return a.ms.ToolSpecsExact(ctx, a.id)
}

func (a localRecipeAccount) CallTool(ctx context.Context, _, tool string, args json.RawMessage) (json.RawMessage, error) {
	srv, err := a.ms.GetExact(a.id)
	if err != nil {
		return nil, err
	}
	if srv.Transport == mcpconn.API {
		return a.ms.CallAPIPoll(ctx, srv, tool, args)
	}
	return a.ms.CallToolExact(ctx, a.id, tool, args)
}

func (a localRecipeAccount) CallAPI(ctx context.Context, _ string, in mcpconn.APIRequest) (mcpconn.APIAnswer, error) {
	return a.ms.CallAPIExact(ctx, a.id, in)
}

// Recipe is the poll of one kind of thing of an MCP server.
type Recipe struct {
	// Trigger is the recipe's name of what happened: «generation.done», «message.new». Goes to the event as a fact.
	Trigger string         `json:"trigger"`
	Tool    string         `json:"tool"`
	Args    map[string]any `json:"args,omitempty"` // "{{cursor}}" in a string value is the cursor ("" on the first poll)
	// Items is the dotted path to the list in the answer ("" — the answer is the list); the answer is the tool's
	// structuredContent, else its first text content read as JSON.
	Items string `json:"items,omitempty"`
	// The dotted paths of a thing's fields; ID is required.
	ID     string `json:"id"`
	At     string `json:"at,omitempty"`
	Actor  string `json:"actor,omitempty"`
	Title  string `json:"title,omitempty"`
	URL    string `json:"url,omitempty"`
	Thread string `json:"thread,omitempty"`
	// Cursor is the field whose greatest value is passed back as {{cursor}} ("" — none: things are told apart by id).
	Cursor      string       `json:"cursor,omitempty"`
	Scout       bool         `json:"scout,omitempty"`
	Metric      *Metric      `json:"metric,omitempty"`
	Format      string       `json:"format,omitempty"`
	Strategy    string       `json:"strategy,omitempty"`
	Ignore      []string     `json:"ignore,omitempty"`
	Comparisons []Comparison `json:"comparisons,omitempty"`
	// Every is how often to poll (Go duration, 1m to 24h; 10m by default).
	Every string `json:"every,omitempty"`
	// Via calls Tool through a gateway server's call tool: Tool is the tool behind it.
	Via *mcpconn.Gateway `json:"via,omitempty"`
	// Filter keeps only the things whose field (a dotted path) contains the text, case aside; all must match.
	Filter map[string]string `json:"filter,omitempty"`
	// Mode is the trigger's mode the first time the hub sees it (digest, notify, agent); the person changes it on /events.
	Mode string `json:"mode,omitempty"`
	// InitialBackfill emits the first snapshot's current/upcoming items (capped at 25) instead of silently seeding baseline.
	// Upcoming calendar/meeting/event items (at in the next 30 days) emit on the first poll automatically.
	InitialBackfill bool `json:"initialBackfill,omitempty"`

	// Watch are fields (dotted paths) whose change on a thing already seen is an event item.changed, with the fact
	// «was → now». Their hash is kept, and a short value that looks like a status.
	Watch []string `json:"watch,omitempty"`
	// Facts are fields put into every event's facts (at most 8, values clipped), for rules to filter by.
	Facts []string `json:"facts,omitempty"`
	// Next reads further pages: the path of the next page's cursor in the answer and the argument it goes in.
	Next *Next `json:"next,omitempty"`
	// PageCursor is an opaque checkpoint on a complete response, even one with an empty item list.
	PageCursor string `json:"pageCursor,omitempty"`
	// Ack makes the recipe a source of the class ack: its call acknowledges what the call before returned
	// ({"ack": "{{cursor:number}}"} for hse-mcp's hse_changes), so the next poll waits until the hub (or every
	// destination on this machine) took the last batch. Without the ack the service gives the same things again and
	// their fingerprints drop them.
	Ack bool `json:"ack,omitempty"`
	// Path and Query make the source an API connection's GET instead of a tool: "{{cursor}}" in them is the cursor.
	Path  string            `json:"path,omitempty"`
	Query map[string]string `json:"query,omitempty"`
	// Script reshapes each answer: a JavaScript function (answer, memo) => ({items, memo}), run in a sandbox with no
	// network, files or timers (internal/scriptbox). A new script is a new version, confirmed by the person.
	Script  string `json:"script,omitempty"`
	Version int    `json:"version,omitempty"`
}

// Next is how to ask for the next page.
type Next struct {
	Path string `json:"path"`
	Arg  string `json:"arg"`
}

// EventChanged is the event of a watched field that changed on a thing already seen.
const EventChanged = "item.changed"

var triggerRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z0-9_-]+)*$`)

func (r Recipe) check() error {
	if r.Metric != nil {
		if err := r.Metric.validate(); err != nil {
			return err
		}
		if r.Script != "" || r.Next != nil || r.PageCursor != "" || r.Cursor != "" || r.ID != "id" {
			return connectors.Sayf("A metric uses a single poll and the id field")
		}
	}

	switch {
	case r.Format != "" && !(r.Format == "error-groups" && r.Tool == "esql" || r.Format == "markdown-table" && r.Tool == "query" && r.Scout):
		return connectors.Sayf("Unsupported observability answer format")
	case !triggerRe.MatchString(r.Trigger) || len(r.Trigger) > 48:
		return connectors.Sayf("The recipe's trigger: lower-case words with dots, like generation.done")
	case r.Tool == "" && r.Path == "":
		return connectors.Sayf("The recipe names no tool (or path of an API)")
	case r.Tool != "" && r.Path != "":
		return connectors.Sayf("The recipe names a tool and a path: one source")
	case r.Ack && r.Cursor == "":
		return connectors.Sayf("The recipe's ack needs a cursor: the field of the thing whose greatest value is acknowledged")
	case r.Path != "" && r.Via != nil:
		return connectors.Sayf("The recipe's via is for a tool, not a path")
	case len(r.Facts) > 8:
		return connectors.Sayf("The recipe's facts: at most 8 fields")
	case len(r.Watch) > 8:
		return connectors.Sayf("The recipe's watch: at most 8 fields")
	case r.PageCursor != "" && (r.Next != nil || r.Cursor != ""):
		return connectors.Sayf("The recipe's pageCursor is for a single response: use it without cursor or next")
	case r.Next != nil && (r.Next.Path == "" || r.Next.Arg == ""):
		return connectors.Sayf("The recipe's next names the path of the next page's cursor and the argument it goes in")
	case len(r.Script) > scriptbox.ScriptMax:
		return connectors.Sayf("The recipe's script is longer than %d bytes", scriptbox.ScriptMax)
	case r.Strategy != "" && !slices.Contains([]string{"cursor", "greatest-id", "last-id", "unique-ids", "snapshot-diff"}, r.Strategy):
		return connectors.Sayf("Unknown recipe strategy %q", r.Strategy)
	case r.Strategy == "cursor" && r.Cursor == "":
		return connectors.Sayf("The cursor strategy needs a cursor field")
	case r.Strategy == "last-id" && r.Next != nil:
		return connectors.Sayf("The last-id strategy requires a single newest-first list")
	case r.ID == "" && r.Strategy != "snapshot-diff":
		return connectors.Sayf("The recipe names no id field of a thing")
	case r.Mode != "" && !slices.Contains([]string{"digest", "notify", "agent"}, r.Mode):
		return connectors.Sayf("The recipe's mode: digest, notify or agent")
	case r.Via != nil && r.Via.Command == "" && (r.Via.Call == "" || r.Via.List == "" || r.Via.NameArg == "" || r.Via.ArgsArg == ""):
		return connectors.Sayf("The recipe's via names the gateway's list and call tools and their arguments")
	}
	for _, filter := range r.Comparisons {
		if filter.Path == "" || !slices.Contains([]string{"=", ">", "changed_to"}, filter.Op) {
			return connectors.Sayf("A comparison needs a path and an operator (=, >, changed_to)")
		}
		if filter.Op == "changed_to" && !slices.Contains(r.Watch, filter.Path) {
			return connectors.Sayf("A changed_to comparison must name a watched field")
		}
	}
	if r.Every != "" {
		d, err := time.ParseDuration(r.Every)
		if err != nil || d < time.Minute || d > 24*time.Hour {
			return connectors.Sayf("The recipe's every: from 1m to 24h")
		}
	}
	return nil
}

func (r Recipe) every() time.Duration {
	if d, err := time.ParseDuration(r.Every); err == nil && d >= time.Minute && d <= 24*time.Hour {
		return d
	}
	return 10 * time.Minute
}

type conn struct{}

func init() { connectors.Register(conn{}) }

func (conn) Spec() connectors.Spec {
	return connectors.Spec{
		ID:    ID,
		Kind:  connectors.Feed,
		Inbox: "feed",
		Title: connectors.T("MCP recipe", "Рецепт MCP"),
		Summary: connectors.T("Updates of a service connected through MCP: a read-only tool polled by a recipe",
			"Обновления сервиса, подключённого через MCP: инструмент на чтение, опрашиваемый по рецепту"),
		Fields: []connectors.Field{
			{ID: "server", Type: connectors.FieldChoice, Discover: true, Label: connectors.T("MCP server", "MCP-сервер")},
			{ID: "recipe", Type: connectors.FieldText, Label: connectors.T("Recipe", "Рецепт"),
				Placeholder: `{"trigger":"generation.done","tool":"list_jobs","args":{"since":"{{cursor}}"},"items":"jobs","id":"id","at":"created_at","title":"prompt","cursor":"created_at"}`,
				Hint: connectors.T("JSON: which tool, where the list is, which fields are the id, time, title, link. An agent writes it for you",
					"JSON: какой инструмент, где список, какие поля — id, время, заголовок, ссылка. Его пишет агент")},
			{ID: "unmarked", Type: connectors.FieldChoice, Optional: true, Default: "no",
				Label: connectors.T("A tool not marked read-only", "Инструмент без пометки «только чтение»"),
				Hint: connectors.T("Only if you know the tool only reads: the server did not say so",
					"Только если вы знаете, что инструмент лишь читает: сервер этого не сказал"),
				Choices: []connectors.Choice{
					{Value: "no", Label: connectors.T("Refuse", "Отказать")},
					{Value: "yes", Label: connectors.T("Allow", "Разрешить")},
				}},
		},
		Events: []string{EventItem, EventChanged},
	}
}

func recipeOf(in connectors.Instance) (Recipe, error) {
	var r Recipe
	if err := json.Unmarshal([]byte(in.Config["recipe"]), &r); err != nil {
		return r, connectors.Sayf("The recipe is not JSON: %s", strings.SplitN(err.Error(), ":", 2)[0])
	}
	return r, r.check()
}

// server finds the MCP connection by its id or slug.
func server(ctx context.Context, ref string) (mcpconn.Server, error) {
	svc := serviceFor(ctx)
	if svc == nil {
		return mcpconn.Server{}, connectors.Sayf("MCP connections are not available on this machine")
	}
	list, err := svc.List()
	if err != nil {
		return mcpconn.Server{}, err
	}
	for _, s := range list {
		if s.Is(ref) {
			return s, nil
		}
	}
	return mcpconn.Server{}, connectors.Sayf("No MCP server %q is connected", ref)
}

// Discover lists the connected MCP servers for the field «server».
func (conn) Discover(_ context.Context, _ connectors.Instance, field string) ([]connectors.Choice, error) {
	if field != "server" || Service == nil {
		return nil, nil
	}
	list, err := Service.List()
	if err != nil {
		return nil, err
	}
	var out []connectors.Choice
	for _, s := range list {
		out = append(out, connectors.Choice{Value: mcpconn.RecipeAccountPrefix + s.ID, Label: connectors.T(s.Name, s.Name)})
	}
	return out, nil
}

// guard refuses a tool that may change something: destructive always, not marked read-only unless allowed. A tool
// behind a gateway is judged by what the gateway's list says of it, not by the call tool (which may do anything).
func guard(ctx context.Context, in connectors.Instance, srv mcpconn.Server, tool string, via *mcpconn.Gateway, scout bool) error {
	svc := serviceFor(ctx)
	if tool == "exec" {
		return connectors.Sayf("Choose a read-only command from the gateway candidates")
	}
	tool0 := tool
	var specs []mcpconn.ToolSpec
	if via != nil && (scout || via.Command != "") {
		top, err := svc.ToolSpecs(ctx, srv.ID)
		if err != nil {
			return err
		}
		expected, ok := mcpconn.DetectGateway(top)
		if !ok || !mcpconn.SameGateway(expected, *via) {
			return connectors.Sayf("the gateway's tool catalog has changed")
		}
	}
	if via != nil && via.Command != "" {
		var err error
		if specs, err = mcpconn.CommandGatewaySpecs(ctx, srv.ID, *via, svc.CallTool, tool); err != nil {
			return err
		}
	} else if via != nil {
		// A gateway that learns schemas by name answers for this one tool (Twenty: learn_tools), not its whole list.
		tool, args := via.List, json.RawMessage("{}")
		if len(via.ListArgs) > 0 {
			args = via.ListArgs
		}
		if via.Learn != "" {
			tool = via.Learn
			args, _ = json.Marshal(map[string]any{"toolNames": []string{tool0}})
		}
		raw, err := svc.CallTool(ctx, srv.ID, tool, args)
		if errors.Is(err, mcpconn.ErrAccountChanged) {
			return err
		}
		if err != nil {
			return connectors.Sayf("%s did not list the tools behind it", srv.Name)
		}
		for _, t := range mcpconn.ParseGatewayTools(raw) {
			if via.Server == "" || t.Server == via.Server {
				specs = append(specs, t.ToolSpec)
			}
		}
	} else {
		var err error
		if specs, err = svc.ToolSpecs(ctx, srv.ID); err != nil {
			return err
		}
	}
	i := slices.IndexFunc(specs, func(t mcpconn.ToolSpec) bool { return t.Name == tool })
	if i < 0 {
		return connectors.Sayf("%s has no tool %q", srv.Name, tool)
	}
	a := specs[i].Annotations
	if (via == nil || via.Command == "") && mcpconn.Classify([]mcpconn.ToolSpec{specs[i]})[0].Excluded {
		return connectors.Sayf("%s marks %q as destructive: a recipe never calls it", srv.Name, tool)
	}
	if (a == nil || a.ReadOnlyHint == nil || !*a.ReadOnlyHint) && in.Config["unmarked"] != "yes" {
		return connectors.Sayf("%s does not mark %q as read-only: allow it in the form only if you know it only reads", srv.Name, tool)
	}
	return nil
}

// answer is the tool's result as data: its structuredContent, else every text block that is JSON, merged (HRN-1840:
// a server that splits its answer into several blocks, or puts a sentence before the JSON, loses nothing). Blocks of
// prose are skipped; an answer with no JSON at all is an error.
func answer(raw json.RawMessage) (any, error) { return answerOf(raw, false) }

// answerOf is answer; text: an answer with no JSON (CSV, Markdown) is given as its text (every block, joined), for a
// recipe's script to read.
func answerOf(raw json.RawMessage, text bool) (any, error) {
	var res struct {
		IsError    bool            `json:"isError"`
		Structured json.RawMessage `json:"structuredContent"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, connectors.Sayf("The tool's answer is not an MCP result")
	}
	if res.IsError {
		return nil, connectors.Sayf("The tool answered with an error")
	}
	var v any
	if len(res.Structured) > 0 && string(res.Structured) != "null" {
		if err := json.Unmarshal(res.Structured, &v); err == nil {
			return v, nil
		}
	}
	var texts, parts []any
	for _, c := range res.Content {
		if c.Type != "text" {
			continue
		}
		texts = append(texts, c.Text)
		var x any
		if err := json.Unmarshal([]byte(c.Text), &x); err == nil {
			parts = append(parts, x)
		}
	}
	if len(parts) == 0 && len(texts) > 1 {
		// One JSON split across blocks.
		var all strings.Builder
		for _, t := range texts {
			all.WriteString(t.(string))
		}
		if err := json.Unmarshal([]byte(all.String()), &v); err == nil {
			return v, nil
		}
	}
	switch len(parts) {
	case 0:
		if len(texts) == 0 {
			return nil, connectors.Sayf("The tool's answer is empty")
		}
		if text {
			joined := make([]string, 0, len(texts))
			for _, t := range texts {
				joined = append(joined, t.(string))
			}
			return strings.Join(joined, "\n"), nil
		}
		return nil, connectors.Sayf("The tool's text is not JSON: a recipe reads JSON only (or a script reads the text)")
	case 1:
		return parts[0], nil
	}
	return mergeParts(parts), nil
}

// mergeParts makes one answer of several JSON blocks: lists are joined, objects merged key by key (their lists
// joined, a later block's other values winning, as the last page's «next» should), anything else listed as it is.
func mergeParts(parts []any) any {
	allLists, allObjects := true, true
	for _, p := range parts {
		_, l := p.([]any)
		_, o := p.(map[string]any)
		allLists, allObjects = allLists && l, allObjects && o
	}
	switch {
	case allLists:
		var out []any
		for _, p := range parts {
			out = append(out, p.([]any)...)
		}
		return out
	case allObjects:
		out := map[string]any{}
		for _, p := range parts {
			for k, x := range p.(map[string]any) {
				if a, ok := out[k].([]any); ok {
					if b, ok := x.([]any); ok {
						out[k] = append(a, b...)
						continue
					}
				}
				if m, ok := out[k].(map[string]any); ok {
					if n, ok := x.(map[string]any); ok {
						out[k] = mergeParts([]any{m, n})
						continue
					}
				}
				out[k] = x
			}
		}
		return out
	}
	return parts
}

// pick follows a dotted path ("data.items", "items.0.id"); "" is the value itself.
func pick(v any, path string) any {
	if path == "" {
		return v
	}
	for _, k := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

// field is a field of a thing as text; a field the recipe does not name is empty, never the whole thing (whose title
// and every field would then leave the machine as the event's actor or thread).
func field(v any, path string) string {
	if path == "" {
		return ""
	}
	return str(pick(v, path))
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// when reads a time: RFC 3339, or Unix seconds or milliseconds.
func when(v any) time.Time {
	switch x := v.(type) {
	case string:
		if t, ok := parseTime(x); ok {
			return t
		}
		if n, err := strconv.ParseFloat(x, 64); err == nil {
			return when(n)
		}
	case float64:
		if x > 1e12 {
			return time.UnixMilli(int64(x))
		}
		if x > 1e8 {
			return time.Unix(int64(x), 0)
		}
	}
	return time.Time{}
}

// withCursor puts the cursor where a string argument says {{cursor}}.
// withCursor puts the cursor into the arguments. "{{cursor}}" alone is left out on the first poll (no cursor yet),
// "{{cursor:number}}" passes it as a number (a time in milliseconds, an id) and is left out until there is one.
func withCursor(args map[string]any, cursor string) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		s, ok := v.(string)
		switch {
		case !ok:
			out[k] = v
		case s == "{{cursor:number}}":
			if n, err := strconv.ParseFloat(cursor, 64); err == nil {
				out[k] = n
			}
		case s == "{{cursor}}" && cursor == "":
		case cursorFallback.MatchString(s):
			out[k] = strings.ReplaceAll(withFallback(s, cursor), "{{cursor}}", cursor)
		default:
			out[k] = strings.ReplaceAll(s, "{{cursor}}", cursor)
		}
	}
	return out
}

// listOf is the things of an answer: a list, or an object of id → thing (Mattermost's posts), its values in key order.
func listOf(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k, e := range x {
			if _, obj := e.(map[string]any); !obj {
				return nil, false
			}
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := make([]any, 0, len(keys))
		for _, k := range keys {
			out = append(out, x[k])
		}
		return out, true
	}
	return nil, false
}

// passes says whether a thing matches the recipe's filter.
func (r Recipe) passes(v any) bool {
	for path, want := range r.Filter {
		if !strings.Contains(strings.ToLower(str(pick(v, path))), strings.ToLower(want)) {
			return false
		}
	}
	return r.matchesValues(v)
}

// Check is the dry run of the recipe when the person connects it: the tool is called, the answer mapped, and the form
// shows how many things it found and the first one — what the events will look like.
// Acks: a recipe with ack is a source of the class ack (connectors.AckPoller).
func (conn) Acks(in connectors.Instance) bool {
	r, err := recipeOf(in)
	return err == nil && r.Ack
}

func (conn) Check(ctx context.Context, in connectors.Instance) (connectors.Account, error) {
	r, err := recipeOf(in)
	if err != nil {
		return connectors.Account{}, err
	}
	res, err := run(ctx, in, r, "", nil)
	if err != nil {
		return connectors.Account{}, err
	}
	things := res.things
	label := fmt.Sprintf("%s · %s: %d now", res.account, r.Trigger, len(things))
	if len(things) > 0 && things[0].title != "" {
		label += " · «" + clip(things[0].title, 60) + "»"
	}
	return connectors.Account{Label: label}, nil
}

// Interval is the recipe's every.
func (conn) Interval(in connectors.Instance) time.Duration {
	r, _ := recipeOf(in)
	return r.every()
}

// memo is what the connection keeps between polls.
type memo struct {
	Cursor string   `json:"cursor"`
	Seen   []string `json:"seen"` // the newest ids, to tell new things from old without a cursor
	Primed bool     `json:"primed"`
	// Snap is the version of snapshot ids the Seen were made with: a poll after a change of snapshotID learns
	// again in silence instead of telling every thing as new.
	Snap int `json:"snap,omitempty"`
	// Watched is, per thing, its watched fields as hashes (and a short status-like value, to say «was»).
	Watched map[string]map[string]string `json:"watched,omitempty"`
	// Script is the recipe's script's own memo.
	Script json.RawMessage `json:"script,omitempty"`
	// Resume is the page a walk of more than pageMax pages goes on from at the next poll; the cursor stays where it
	// was until the walk ends, and Ahead keeps the newest cursor seen meanwhile.
	Resume string `json:"resume,omitempty"`
	Ahead  string `json:"ahead,omitempty"`
	// Pend is what a poll that gave events learned: it counts only once those events are kept (the next poll starts
	// from its Ver, the cursor the runner kept with them); a poll whose events were not kept is learned again.
	Pend *progress `json:"pend,omitempty"`
}

// progress is what one poll moves the memo by.
type progress struct {
	Ver     string                       `json:"ver"`
	Seen    []string                     `json:"seen,omitempty"`
	Watched map[string]map[string]string `json:"watched,omitempty"`
	Cursor  string                       `json:"cursor,omitempty"`
	Ahead   string                       `json:"ahead,omitempty"`
	Resume  string                       `json:"resume,omitempty"`
	Script  json.RawMessage              `json:"script,omitempty"`
	Primed  bool                         `json:"primed,omitempty"`
	Snap    int                          `json:"snap,omitempty"`
}

// apply moves the memo by a poll's progress.
func (m *memo) apply(p progress) {
	m.Seen = append(m.Seen, p.Seen...)
	if m.Watched == nil {
		m.Watched = map[string]map[string]string{}
	}
	for id, marks := range p.Watched {
		m.Watched[id] = marks
	}
	m.Cursor, m.Ahead, m.Resume, m.Script = p.Cursor, p.Ahead, p.Resume, p.Script
	m.Primed = m.Primed || p.Primed
	m.Snap = max(m.Snap, p.Snap)
	m.Pend = nil
}

const seenMax = 1000

// statusLike is a value short and plain enough to keep as it is, to say «was → now»: a status, a stage, a number.
var statusLike = regexp.MustCompile(`^[\p{L}\p{N}_. :/-]{1,32}$`)

// watchMark is what the memo keeps of a watched value: its hash, and the value itself when it is status-like.
func watchMark(v string) string {
	sum := sha256.Sum256([]byte(v))
	h := hex.EncodeToString(sum[:6])
	if statusLike.MatchString(v) {
		return h + "=" + v
	}
	return h
}

// wasOf is the value a mark kept, or "…" when only its hash is.
func wasOf(mark string) string {
	if _, v, ok := strings.Cut(mark, "="); ok {
		return v
	}
	return "…"
}

func sameMark(a, b string) bool {
	ha, _, _ := strings.Cut(a, "=")
	hb, _, _ := strings.Cut(b, "=")
	return ha == hb
}

// Poll asks the source and gives the things not seen before as events, and item.changed for a watched field that
// changed. The first poll gives none: it learns what is there already, so connecting a service does not pour its past
// into the digest.
func (c conn) Poll(ctx context.Context, in connectors.Instance, from connectors.Cursor) ([]connectors.Event, connectors.Cursor, error) {
	return c.poll(ctx, in, from, nil)
}

func (conn) poll(ctx context.Context, in connectors.Instance, from connectors.Cursor, preview *[]Sample) ([]connectors.Event, connectors.Cursor, error) {
	r, err := recipeOf(in)
	if err != nil {
		return nil, from, err
	}
	var m memo
	if in.Load != nil {
		if err := in.Load(&m); err != nil {
			// Never learned again in silence: a recipe that forgot what it saw would pour or skip things.
			trace(in, connectors.TraceError, "the recipe's record is not read: "+err.Error(), nil)
			return nil, from, connectors.Sayf("The recipe's record on this machine is damaged (%v): check the connection to start it afresh", err)
		}
	}
	if m.Pend != nil {
		if string(from) == m.Pend.Ver {
			m.apply(*m.Pend)
		} else {
			// The events of the last poll were not kept: what it learned is dropped, and read again now.
			trace(in, connectors.TraceWarn, "the last poll's events were not kept: read again", map[string]any{"ver": m.Pend.Ver, "cursor": string(from)})
			m.Pend = nil
		}
	}
	if r.Strategy == "snapshot-diff" && m.Snap < snapVersion {
		m.Primed = false // the ids it saw were made otherwise: this poll learns them again and tells nothing
	}
	before := m.Cursor
	// An ack recipe acknowledges with the runner's cursor, not the memo's: the runner keeps it in one write with the
	// batch (and the hub with the frame), so a crash between this poll and that write acknowledges nothing it lost.
	callCursor, ackNext := m.Cursor, string(from)
	if r.Ack {
		callCursor = string(from)
	}
	res, err := run(ctx, in, r, callCursor, m.Script, m.Resume)
	if err != nil && m.Resume != "" && !errors.Is(err, mcpconn.ErrAccountChanged) {
		// An ordinary page failure restarts the walk. Losing authority to read must not change its state.
		m.Resume = ""
		if in.Store != nil {
			_ = in.Store(m)
		}
	}
	if err != nil {
		return nil, from, err
	}
	things := res.things
	if preview != nil {
		*preview = samples(things)
	}
	p := progress{Cursor: m.Cursor, Ahead: m.Ahead, Script: res.memo, Primed: true, Snap: snapVersion, Watched: map[string]map[string]string{}}
	if in.Warn != nil {
		if res.capped {
			in.Warn(fmt.Sprintf("More than %d pages at once: the rest is read at the next poll", pageMax))
		} else {
			in.Warn("")
		}
	}
	seen := map[string]bool{}
	for _, id := range m.Seen {
		seen[id] = true
	}
	if m.Watched == nil {
		m.Watched = map[string]map[string]string{}
	}
	base := func(t thing) map[string]string {
		facts := map[string]string{"trigger": r.Trigger, "server": in.Config["server"]}
		if r.Scout {
			facts["summary"] = scoutSummary(r, t)
		}
		if r.Mode != "" {
			facts["mode"] = r.Mode // the trigger's first mode in the hub's catalog
		}
		return facts
	}
	newest := m.Ahead
	var events []connectors.Event
	var current []string // the ids of this answer already known, kept as the newest of Seen
	changed := 0
	initialEmitted := 0
	nowUTC := time.Now().UTC()
	for _, t := range things {
		t.at = seenTime(r, t.at, nowUTC)
		if r.Strategy == "last-id" && t.id == before {
			break
		}
		if r.Strategy == "greatest-id" {
			t.cursor = t.id
			if !later(t.id, before) {
				continue
			}
		}
		marks := map[string]string{}
		for f, v := range t.watch {
			marks[f] = watchMark(v)
		}
		if t.cursor != "" && later(t.cursor, newest) {
			newest = t.cursor
		}
		if r.Ack && t.cursor != "" && later(t.cursor, ackNext) {
			ackNext = t.cursor
		}
		if r.Ack && seen[t.id] && m.Primed {
			// The service gives again only what was not acknowledged: the batch before was not taken. The same event
			// again; the runner's and the bus's fingerprints drop what was taken.
			facts := base(t)
			for k, v := range t.facts {
				facts[factKey(k)] = v
			}
			events = append(events, connectors.Event{Type: EventItem, ID: r.Trigger + ":" + t.id, At: t.at, Actor: t.actor,
				Title: t.title, URL: t.url, Thread: t.thread, Facts: facts})
			continue
		}
		if seen[t.id] {
			if slices.Contains(m.Seen, t.id) {
				current = append(current, t.id)
			}
			old := m.Watched[t.id]
			var fields []string
			for f, mark := range marks {
				if prev, ok := old[f]; ok && !sameMark(prev, mark) {
					fields = append(fields, f)
				}
			}
			if len(marks) > 0 {
				p.Watched[t.id] = marks
			}
			if len(fields) == 0 || !m.Primed || !r.matchesChange(t, fields) {
				continue
			}
			slices.Sort(fields)
			facts := base(t)
			for k, v := range t.facts {
				facts[factKey(k)] = v
			}
			var key []string
			for _, f := range fields {
				facts[factKey(f)] = wasOf(old[f]) + " → " + clip(t.watch[f], factMax)
				key = append(key, strings.SplitN(marks[f], "=", 2)[0])
			}
			facts["changed"] = strings.Join(fields, ",")
			if r.Trigger == "alert.state" || r.Trigger == "incident.state" {
				// Seeing the same state again after another transition is a new event.
				observed := t.at
				if observed.IsZero() {
					observed = time.Now().UTC()
				}
				key = append(key, strconv.FormatInt(observed.UnixMilli(), 10))
			}

			events = append(events, connectors.Event{Type: EventChanged, ID: r.Trigger + ":" + t.id + ":" + strings.Join(key, "."),
				At: t.at, Actor: t.actor, Title: t.title, URL: t.url, Thread: t.thread, Facts: facts})
			changed++
			continue
		}
		seen[t.id] = true
		p.Seen = append(p.Seen, t.id)
		if len(marks) > 0 {
			p.Watched[t.id] = marks
		}
		if !m.Primed {
			if !shouldEmitInitial(r, t, nowUTC, initialEmitted) || !r.matchesChange(t, nil) {
				continue
			}
			initialEmitted++
			facts := base(t)
			facts["initial"] = "true"
			for k, v := range t.facts {
				facts[factKey(k)] = v
			}
			events = append(events, connectors.Event{Type: EventItem, ID: r.Trigger + ":" + t.id, At: t.at, Actor: t.actor,
				Title: t.title, URL: t.url, Thread: t.thread, Facts: facts})
			continue
		}
		if !r.matchesChange(t, nil) {
			continue
		}
		facts := base(t)
		for k, v := range t.facts {
			facts[factKey(k)] = v
		}
		events = append(events, connectors.Event{Type: EventItem, ID: r.Trigger + ":" + t.id, At: t.at, Actor: t.actor,
			Title: t.title, URL: t.url, Thread: t.thread, Facts: facts})
	}
	// The cursor moves only when every page was read: a walk left halfway keeps it, so the older pages of a
	// newest-first answer are not skipped.
	if res.capped {
		p.Resume, p.Ahead = res.next, newest
	} else {
		if res.checkpoint != "" {
			p.Cursor = res.checkpoint
		} else if newest != "" && later(newest, p.Cursor) {
			p.Cursor = newest
		}
		p.Resume, p.Ahead = "", ""
	}
	if r.Strategy == "last-id" && len(things) > 0 {
		p.Cursor = things[0].id
	}
	if connectors.Trace.On() {
		fresh := make([]string, 0, len(events))
		for _, ev := range events {
			fresh = append(fresh, ev.ID)
		}
		line := fmt.Sprintf("%d things, %d new, %d changed", len(things), len(fresh)-changed, changed)
		if !m.Primed {
			line = fmt.Sprintf("first poll learned %d things, no events", len(things))
		}
		trace(in, connectors.TraceInfo, line, map[string]any{"things": len(things), "new": fresh,
			"cursorBefore": before, "cursorAfter": p.Cursor, "resume": p.Resume, "primed": m.Primed, "capped": res.capped})
	}
	// Seen keeps the newest: the ids this answer still holds go last, the ones it no longer names are dropped first.
	if len(current) > 0 {
		cur := map[string]bool{}
		for _, id := range current {
			cur[id] = true
		}
		m.Seen = append(slices.DeleteFunc(m.Seen, func(id string) bool { return cur[id] }), current...)
	}
	if n := len(current) + len(p.Seen); n > seenMax {
		msg := fmt.Sprintf("One answer holds %d things, more than the %d the recipe remembers: older ones may be told again", n, seenMax)
		trace(in, connectors.TraceWarn, msg, map[string]any{"things": n, "seenMax": seenMax})
		if in.Warn != nil {
			in.Warn(msg)
		}
	}
	next := from
	if len(events) > 0 && !r.Ack {
		p.Ver = strconv.FormatInt(time.Now().UnixNano(), 36)
		m.Pend, next = &p, connectors.Cursor(p.Ver)
	} else {
		// An ack recipe needs no pending memo: what was not taken the service gives again.
		m.apply(p)
	}
	trim(&m)
	if in.Store != nil {
		if err := in.Store(m); err != nil {
			return nil, from, err
		}
	}
	if r.Ack {
		return events, connectors.Cursor(ackNext), nil
	}
	return events, next, nil
}

// trim keeps the memo within seenMax things.
func trim(m *memo) {
	if len(m.Seen) > seenMax {
		m.Seen = slices.Clone(m.Seen[len(m.Seen)-seenMax:])
	}
	if len(m.Watched) > seenMax {
		keep := map[string]bool{}
		for _, id := range m.Seen {
			keep[id] = true
		}
		if m.Pend != nil {
			for _, id := range m.Pend.Seen {
				keep[id] = true
			}
		}
		for id := range m.Watched {
			if !keep[id] {
				delete(m.Watched, id)
			}
		}
	}
}

// later says a is after b: times as times (RFC 3339 of any precision and zone), numbers as numbers, the rest as text.
func later(a, b string) bool {
	if b == "" {
		return true
	}
	if x, ok := parseTime(a); ok {
		if y, ok := parseTime(b); ok {
			return x.After(y)
		}
	}
	x, e1 := strconv.ParseFloat(a, 64)
	y, e2 := strconv.ParseFloat(b, 64)
	if e1 == nil && e2 == nil {
		return x > y
	}
	return a > b
}

// seenTime is when a thing happened, as its event says it. A server that writes its own clock without a zone (the tracker:
// "2026-12-10 15:01:00" in Moscow) reads as UTC, so the news comes from hours ahead; a thing that is not about the future
// has not happened yet only by such a clock: it happened when the poll saw it.
func seenTime(r Recipe, at, now time.Time) time.Time {
	if at.After(now.Add(2*time.Minute)) && at.Before(now.Add(15*time.Hour)) && !isUpcomingTrigger(r) {
		return now
	}
	return at
}

// timeLayouts are the written times a cursor may be.
var timeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999Z0700", "2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", "2006-01-02"}

func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if len(s) < 10 || s[4] != '-' {
		return time.Time{}, false
	}
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

const (
	maxInitialBackfill      = 25
	upcomingBackfillHorizon = 30 * 24 * time.Hour
)

func isUpcomingTrigger(r Recipe) bool {
	s := strings.ToLower(r.Trigger + " " + r.Tool)
	for _, kw := range []string{"meeting", "calendar", "event", "schedule", "appointment", "class", "lesson", "deadline"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

// shouldEmitInitial decides whether an item seen on the very first poll (!m.Primed) should be emitted immediately
// rather than silently absorbed into the baseline:
//   - Explicit InitialBackfill recipes emit up to maxInitialBackfill items.
//   - Calendar / meeting / event recipes automatically emit upcoming future events within the next 30 days so newly
//     connected calendars immediately feed upcoming meetings into Metis without flooding past history.
func shouldEmitInitial(r Recipe, t thing, now time.Time, emitted int) bool {
	if emitted >= maxInitialBackfill {
		return false
	}
	if r.InitialBackfill {
		return true
	}
	if !t.at.IsZero() && t.at.After(now) && t.at.Before(now.Add(upcomingBackfillHorizon)) && isUpcomingTrigger(r) {
		return true
	}
	return false
}

// trace writes to the developer mode's trace of the connection.
func trace(in connectors.Instance, level, line string, data any) {
	connectors.Trace.Add(in.ID, "recipe", level, line, data)
}
