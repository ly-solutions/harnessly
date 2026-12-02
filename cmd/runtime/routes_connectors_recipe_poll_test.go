package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// fakeKeyedIssues is an MCP server behind a key with one read-only tool that lists issues; add puts one more.
func fakeKeyedIssues(t *testing.T, key string, rotated ...string) (*httptest.Server, func(issue map[string]any)) {
	t.Helper()
	ts, add, _ := hookedKeyedIssues(t, key, rotated...)
	return ts, add
}

func hookedKeyedIssues(t *testing.T, key string, rotated ...string) (*httptest.Server, func(map[string]any), func(func())) {
	t.Helper()
	var mu sync.Mutex
	var issues []map[string]any
	var nextCall func()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != key && !slices.Contains(rotated, got) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "issues"}}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "list_issues", "inputSchema": map[string]any{"type": "object"},
				"annotations": map[string]any{"readOnlyHint": true}}}}
		case "tools/call":
			mu.Lock()
			body, _ := json.Marshal(map[string]any{"issues": issues})
			after := nextCall
			nextCall = nil
			mu.Unlock()
			if after != nil {
				after()
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": string(body)}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}))
	t.Cleanup(ts.Close)
	return ts, func(issue map[string]any) { mu.Lock(); issues = append(issues, issue); mu.Unlock() },
		func(after func()) { mu.Lock(); nextCall = after; mu.Unlock() }
}

// The machine's half of a recipe's way: the connector polls a server signed in with a key through the
// runtime's MCP service, a new thing becomes an event, and its envelope to the hub carries the trigger, its mode and
// the recipe's facts, without the thing's title. The hub's half is TestRecipeEventReachesTheAgent.
func TestRecipePollsASignedInServerToTheHub(t *testing.T) {
	ts, add := fakeKeyedIssues(t, "Bearer tok")
	data := t.TempDir()
	d := deps{DataDir: data, Home: t.TempDir(), CLI: &gate.CLIToken{DataDir: data, Headers: []string{"x-cli-token"}}}
	sf := safeFor(d)
	t.Cleanup(sf.files.Close)
	ctx := context.Background()
	if _, _, err := mcpFor(d).Add(ctx, mcpconn.AddInput{URL: ts.URL + "/mcp", CatalogID: "linear",
		Header: &mcpconn.HeaderInput{Name: "Authorization", Value: "Bearer tok"}}); err != nil {
		t.Fatal(err)
	}
	mcprecipe.Service = recipeMCP(d)
	t.Cleanup(func() { mcprecipe.Service = nil })
	list, err := mcprecipe.Service.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("servers %v %v", list, err)
	}
	memo := json.RawMessage(nil)
	in := connectors.Instance{ID: "c1", Connector: mcprecipe.ID, Config: map[string]string{"server": list[0].Slug,
		"recipe": `{"trigger":"issue.new","tool":"list_issues","items":"issues","id":"id","at":"created","title":"title","mode":"agent","facts":["status"]}`},
		Load: func(v any) error {
			if memo == nil {
				return nil
			}
			return json.Unmarshal(memo, v)
		},
		Store: func(v any) error { b, err := json.Marshal(v); memo = b; return err },
	}
	c, ok := connectors.Lookup(mcprecipe.ID)
	if !ok {
		t.Fatal("no recipe connector")
	}
	src := c.(connectors.Poller)
	add(map[string]any{"id": 1, "created": "2026-11-28T09:00:00Z", "title": "old", "status": "open"})
	if evs, _, err := src.Poll(ctx, in, ""); err != nil || len(evs) != 0 {
		t.Fatalf("first poll: %v %v", evs, err)
	}
	add(map[string]any{"id": 2, "created": "2026-11-28T10:00:00Z", "title": "a secret issue", "status": "open"})
	evs, _, err := src.Poll(ctx, in, "")
	if err != nil || len(evs) != 1 {
		t.Fatalf("second poll: %v %v", evs, err)
	}
	env := connectors.Envelope{Event: evs[0], Connector: mcprecipe.ID, Kind: c.Spec().Kind, Connection: in.ID,
		Fingerprint: mcprecipe.ID + ":c1:" + evs[0].ID}
	source, _, raw := env.HubEvent()
	var got struct {
		Type, Connector, ID string
		Facts               map[string]string
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if source != "feed" || got.Type != mcprecipe.EventItem || got.Connector != mcprecipe.ID || got.ID != "issue.new:2" ||
		got.Facts["trigger"] != "issue.new" || got.Facts["mode"] != "agent" || got.Facts["status"] != "open" {
		t.Fatalf("envelope %s %s", source, raw)
	}
	if strings.Contains(string(raw), "a secret issue") {
		t.Fatalf("the envelope carries the title: %s", raw)
	}
}

func TestTriggerKeepsTheSelectedAccountThroughConfirmationAndPolling(t *testing.T) {
	t.Setenv("RUNTIME_WEB_FEATURES", "unified-connections")
	a, addA, afterNextACall := hookedKeyedIssues(t, "Bearer fixture-a", "Bearer fixture-rotated")
	b, addB, afterNextBCall := hookedKeyedIssues(t, "Bearer fixture-b", "Bearer fixture-b-renewed")
	addA(map[string]any{"id": "a", "title": "First account"})
	addB(map[string]any{"id": "b", "title": "Second account"})
	data := t.TempDir()
	d := deps{DataDir: data, Home: t.TempDir(), CLI: &gate.CLIToken{DataDir: data, Headers: []string{"x-cli-token"}}}
	sf := safeFor(d)
	t.Cleanup(sf.files.Close)
	local := connectors.New(filepath.Join(data, "connectors"), &connSecrets{store: sf.store}, http.DefaultClient)
	connectorsMu.Lock()
	connectorsAll[data] = local // Keep polling under the test's control.
	connectorsMu.Unlock()
	t.Cleanup(func() {
		connectorsMu.Lock()
		delete(connectorsAll, data)
		connectorsMu.Unlock()
	})
	ms := mcpFor(d)
	ctx := context.Background()
	add := func(url, key string) mcpconn.Server {
		t.Helper()
		srv, _, err := ms.Add(ctx, mcpconn.AddInput{URL: url + "/mcp", Name: "Issues", CatalogID: "linear",
			Header: &mcpconn.HeaderInput{Name: "Authorization", Value: key}})
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}
	first, second := add(a.URL, "Bearer fixture-a"), add(b.URL, "Bearer fixture-b")
	ref := mcpconn.RecipeAccountPrefix + first.ID
	const recipe = `{"trigger":"issue.new","tool":"list_issues","items":"issues","id":"id","title":"title"}`
	propose := func() mcpconn.TriggerPlan {
		t.Helper()
		plan, err := triggerPlanner(d)(ctx, ref, json.RawMessage(recipe), false, "", "")
		if err != nil || !strings.Contains(plan.Found, "First account") || strings.Contains(plan.Found, "Second account") {
			t.Fatalf("preview: %q, %v", plan.Found, err)
		}
		return plan
	}
	plan := propose()
	if _, err := ms.Rename(first.ID, "Renamed issues"); err != nil {
		t.Fatal(err)
	}
	if reused, err := ms.Rename(second.ID, first.Slug); err != nil || reused.Slug != first.Slug {
		t.Fatalf("reuse slug: %q, %v", reused.Slug, err)
	}
	if _, err := plan.Save(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := local.List()
	if err != nil || len(list) != 1 || list[0].Config["server"] != ref {
		t.Fatalf("stored account: %v, %v", list, err)
	}

	var draft triggerPageInput
	if err := json.Unmarshal([]byte(recipe), &draft.Recipe); err != nil {
		t.Fatal(err)
	}
	page := func(id, sub string, in any, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/triggers/"+sub, bytes.NewReader(raw))
		mcpTriggersRoute(w, req, d, ms, id, sub, func(r *http.Request) (context.Context, context.CancelFunc) {
			return context.WithCancel(r.Context())
		})
		if w.Code != status {
			t.Fatalf("page %s: got HTTP %d, want %d: %s", sub, w.Code, status, w.Body.String())
		}
		return w
	}
	check := func(id string, in triggerPageInput, title string) triggerPageInput {
		t.Helper()
		w := page(id, "try", in, http.StatusOK)
		var out struct {
			Preview string             `json:"preview"`
			Samples []mcprecipe.Sample `json:"samples"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Preview == "" ||
			len(out.Samples) != 1 || out.Samples[0].Title != title || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("page preview did not bind the selected account: %s, %v", w.Body.String(), err)
		}
		in.Preview = out.Preview
		return in
	}
	page(first.ID, "", draft, http.StatusConflict)
	firstPreview := check(first.ID, draft, "First account")
	secondPreview := check(second.ID, draft, "Second account")
	page(first.ID, "", secondPreview, http.StatusConflict)
	modified := secondPreview
	modified.Recipe.Mode = "agent"
	page(second.ID, "", modified, http.StatusConflict)
	modified = secondPreview
	modified.Unmarked = true
	page(second.ID, "", modified, http.StatusConflict)

	changed := propose()
	if _, err := ms.SetHeader(ctx, first.ID, "Authorization", "Bearer fixture-rotated"); err != nil {
		t.Fatal(err)
	}
	if _, err := changed.Save(ctx); !errors.Is(err, mcpconn.ErrAccountChanged) {
		t.Fatalf("confirmation used a replacement credential: %v", err)
	}
	stale := page(first.ID, "", firstPreview, http.StatusUnprocessableEntity)
	if !strings.Contains(stale.Body.String(), mcpconn.ErrAccountChanged.Error()) {
		t.Fatalf("page confirmation did not report a changed credential: %s", stale.Body.String())
	}
	disabled := propose()
	if _, err := ms.SetEnabled(first.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := disabled.Save(ctx); !errors.Is(err, mcpconn.ErrAccountChanged) {
		t.Fatalf("confirmation used a disabled account: %v", err)
	}
	if after, err := local.List(); err != nil || len(after) != 1 {
		t.Fatalf("stale confirmations saved extra triggers: %v, %v", after, err)
	}

	// A valid preview can create one trigger only, and two editors cannot replace the same version successively.
	secondPreview.Name = "A named trigger"
	created := page(second.ID, "", secondPreview, http.StatusOK)
	var out struct {
		Connection connectors.Conn `json:"connection"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &out); err != nil || out.Connection.ID == "" ||
		out.Connection.Name != secondPreview.Name || out.Connection.Config["server"] != mcpconn.RecipeAccountPrefix+second.ID {
		t.Fatalf("wrong trigger stored: %s, %v", created.Body.String(), err)
	}
	page(second.ID, "", secondPreview, http.StatusConflict)
	changeA := draft
	changeA.Replace, changeA.Recipe.Mode = out.Connection.ID, "notify"
	changeB := changeA
	changeB.Recipe.Mode = "agent"
	checkedA := check(second.ID, changeA, "Second account")
	checkedB := check(second.ID, changeB, "Second account")
	page(second.ID, "", checkedA, http.StatusOK)
	stale = page(second.ID, "", checkedB, http.StatusUnprocessableEntity)
	if !strings.Contains(stale.Body.String(), connectors.ErrConfigChanged.Error()) {
		t.Fatalf("stale version was not reported: %s", stale.Body.String())
	}
	kept, err := local.Get(out.Connection.ID)
	var current mcprecipe.Recipe
	if err != nil || json.Unmarshal([]byte(kept.Config["recipe"]), &current) != nil || current.Version != 2 || current.Mode != "notify" {
		t.Fatalf("wrong recipe version after competing saves: %v, %v", kept.Config, err)
	}

	// A ready preset is one click, but its check and save must not straddle two sign-ins.
	afterNextBCall(func() {
		if _, err := ms.SetHeader(ctx, second.ID, "Authorization", "Bearer fixture-b-renewed"); err != nil {
			t.Errorf("renew sign-in during preset check: %v", err)
		}
	})
	preset := map[string]string{"preset": "assigned", "name": "My issues"}
	stale = page(second.ID, "preset", preset, http.StatusUnprocessableEntity)
	if !strings.Contains(stale.Body.String(), mcpconn.ErrAccountChanged.Error()) {
		t.Fatalf("preset did not report a changed sign-in: %s", stale.Body.String())
	}
	if after, err := local.List(); err != nil || len(after) != 2 {
		t.Fatalf("stale preset changed the triggers: %v, %v", after, err)
	}
	created = page(second.ID, "preset", preset, http.StatusOK)
	out.Connection = connectors.Conn{}
	if err := json.Unmarshal(created.Body.Bytes(), &out); err != nil || out.Connection.Name != preset["name"] ||
		out.Connection.Config["server"] != mcpconn.RecipeAccountPrefix+second.ID {
		t.Fatalf("wrong preset stored after a fresh click: %s, %v", created.Body.String(), err)
	}

	c, _ := connectors.Lookup(mcprecipe.ID)
	src := c.(connectors.Poller)
	ctx = mcprecipe.WithMCP(ctx, ms)
	var memo json.RawMessage
	in := connectors.Instance{ID: list[0].ID, Connector: mcprecipe.ID, Config: list[0].Config,
		Load: func(v any) error {
			if memo == nil {
				return nil
			}
			return json.Unmarshal(memo, v)
		},
		Store: func(v any) error { body, err := json.Marshal(v); memo = body; return err }}
	if evs, _, err := src.Poll(ctx, in, ""); err == nil || len(evs) != 0 {
		t.Fatalf("poll with disabled account: %v, %v", evs, err)
	}
	if _, err := ms.SetEnabled(first.ID, true); err != nil {
		t.Fatal(err)
	}
	if evs, _, err := src.Poll(ctx, in, ""); err != nil || len(evs) != 0 {
		t.Fatalf("first poll: %v, %v", evs, err)
	}
	addA(map[string]any{"id": "a2", "title": "New item from first account"})
	addB(map[string]any{"id": "b2", "title": "New item from second account"})
	before := string(memo)
	afterNextACall(func() {
		if _, err := ms.SetHeader(ctx, first.ID, "Authorization", "Bearer fixture-a"); err != nil {
			t.Errorf("renew sign-in during poll: %v", err)
		}
	})
	if evs, next, err := src.Poll(ctx, in, ""); !errors.Is(err, mcpconn.ErrAccountChanged) || len(evs) != 0 || next != "" || string(memo) != before {
		t.Fatalf("poll with changed sign-in: %v, %q, %v; memo unchanged: %t", evs, next, err, string(memo) == before)
	}
	if evs, _, err := src.Poll(ctx, in, ""); err != nil || len(evs) != 1 || evs[0].ID != "issue.new:a2" {
		t.Fatalf("poll after reuse of the slug: %v, %v", evs, err)
	}
	if err := ms.Remove(first.ID); err != nil {
		t.Fatal(err)
	}
	if evs, _, err := src.Poll(ctx, in, ""); err == nil || len(evs) != 0 {
		t.Fatalf("poll with removed account: %v, %v", evs, err)
	}
}
