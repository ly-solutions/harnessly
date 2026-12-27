package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/tmux"
)

type rig struct {
	t    *testing.T
	s    *Store
	tm   *fakeTmux
	rec  *recorder
	data string
	home string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	home := t.TempDir()
	data := filepath.Join(home, "data")
	tm := newFakeTmux(home)
	rec := &recorder{}
	s := New(Config{DataDir: data, Tmux: tm, Broadcast: rec, Reconciler: rec, Home: home, MetaKey: "meta",
		AgentTokenHeader: "x-agent-local-token", NewID: sequentialIDs()})
	return &rig{t: t, s: s, tm: tm, rec: rec, data: data, home: home}
}

func (r *rig) writeLayout(wsID, doc string) string {
	r.t.Helper()
	file := filepath.Join(r.data, "workspaces", wsID, "layout.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return file
}

func (r *rig) readFile(rel string) *jsvalue.Object {
	r.t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.data, rel))
	if err != nil {
		r.t.Fatal(err)
	}
	v, err := jsvalue.Parse(raw)
	if err != nil {
		r.t.Fatal(err)
	}
	return v.(*jsvalue.Object)
}

func mustParse(t *testing.T, doc string) *jsvalue.Object {
	t.Helper()
	v, err := jsvalue.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return v.(*jsvalue.Object)
}

func TestVisualOrderOnWrite(t *testing.T) {
	r := newRig(t)
	doc := `{"workspaces":[{"id":"ws-1","name":"a","directories":["/a"]},{"id":"ws-2","name":"b","directories":["/b"],"groupId":"grp-2"},` +
		`{"id":"ws-3","name":"c","directories":["/c"],"groupId":"grp-1"},{"id":"ws-4","name":"d","directories":["/d"],"groupId":"grp-2"}],` +
		`"groups":[{"id":"grp-1","name":"one"},{"id":"grp-2","name":"two"}],"sidebarCollapsed":false,"sidebarWidth":240,"updatedAt":"x"}`
	_ = os.MkdirAll(r.data, 0o755)
	_ = os.WriteFile(filepath.Join(r.data, "workspaces.json"), []byte(doc), 0o600)
	if err := r.s.UpdateActive(jsvalue.NewObject("activeWorkspaceId", "ws-4")); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, ws := range workspacesOf(r.readFile("workspaces.json")) {
		order = append(order, ws.String("id"))
	}
	if !reflect.DeepEqual(order, []string{"ws-3", "ws-2", "ws-4", "ws-1"}) {
		t.Fatal(order)
	}
}

// Ported from the previous runtime's layout-state tests (the parts the runtime runs).
func TestTabStateDiff(t *testing.T) {
	before := mustParse(t, `{"id":"tab-a","sessionName":"s-a","name":"","order":0,"cliState":"idle","lastUserMessage":"старое","agentState":{"providerId":"claude","sessionId":"s1","jsonlPath":null,"summary":null}}`)
	after := jsvalue.Clone(before).(*jsvalue.Object)
	after.Set("cliState", "busy")
	after.Set("agentState", mustParse(t, `{"providerId":"claude","sessionId":"s2","jsonlPath":"/p","summary":null}`))
	after.Delete("lastUserMessage")
	set, unset := tabStateDiff(before, after)
	if string(jsvalue.Stringify(set, "")) != `{"cliState":"busy","agentState":{"providerId":"claude","sessionId":"s2","jsonlPath":"/p","summary":null}}` || !reflect.DeepEqual(unset, []string{"lastUserMessage"}) {
		t.Fatalf("%s %v", jsvalue.Stringify(set, ""), unset)
	}
	if s2, u2 := tabStateDiff(before, jsvalue.Clone(before).(*jsvalue.Object)); s2 != nil || u2 != nil {
		t.Fatal("no change must be nil")
	}
}

func TestTitleAndTabName(t *testing.T) {
	for raw, want := range map[string]string{
		"bash|/home/u/proj": "proj", "zsh|/": "/", "claude|/x": "claude", "node|/x": "node", "user@host: ~/w/app": "app",
		"/srv/app/": "app", "vim file": "vim", "-zsh": "", "   ": "",
	} {
		if got := formatTabTitle(raw, nil); got != want {
			t.Errorf("formatTabTitle(%q) = %q, want %q", raw, got, want)
		}
	}
	if formatTabTitle("node|/x", "codex-cli") != "Codex" {
		t.Error("codex title")
	}
}

// Ported from the previous runtime's tab metadata tests.
func TestMergeMeta(t *testing.T) {
	current := mustParse(t, `{"mode":"automation","launch":{"model":"opus","effort":"high"}}`)
	next, changed := MergeMeta(current, mustParse(t, `{"launch":{"model":"opus","effort":null}}`))
	if !changed || string(jsvalue.Stringify(next, "")) != `{"mode":"automation","launch":{"model":"opus","effort":null}}` {
		t.Fatal(string(jsvalue.Stringify(next, "")))
	}
	if e, _ := current.Object("launch").Get("effort"); e != "high" {
		t.Fatal("the stored metadata changed")
	}
	reordered := mustParse(t, `{"launch":{"model":"opus","effort":"high"},"mode":"automation"}`)
	if _, changed := MergeMeta(reordered, mustParse(t, `{"launch":{"effort":"high","model":"opus"},"mode":"automation"}`)); changed {
		t.Fatal("equal values in another key order")
	}
	if next, _ := MergeMeta(nil, jsvalue.NewObject()); next.Len() != 0 {
		t.Fatal("empty")
	}
	retired := mustParse(t, `{"mode":"design","designId":"ds_1","canvasUrl":"https://example.com/design"}`)
	next, _ = MergeMeta(retired, mustParse(t, `{"launch":{"model":"opus","effort":null},"secret":"no"}`))
	if string(jsvalue.Stringify(next, "")) != `{"mode":"design","designId":"ds_1","canvasUrl":"https://example.com/design","launch":{"model":"opus","effort":null}}` {
		t.Fatal(string(jsvalue.Stringify(next, "")))
	}
}

func TestUpdateTabMeta(t *testing.T) {
	r := newRig(t)
	session := "tk-ws-a1-pane-b2-tab-c3"
	r.writeLayout("ws-a1", `{"root":{"type":"pane","id":"pane-b2","activeTabId":"tab-c3","tabs":[{"id":"tab-c3","sessionName":"`+session+`","name":"Claude","order":0,"panelType":"claude-code"}]},"activePaneId":"pane-b2","updatedAt":"2026-09-25T00:00:00.000Z"}`)
	got, err := r.s.UpdateTabMeta(session, jsvalue.NewObject("mode", "automation"))
	if err != nil || string(jsvalue.Stringify(got, "")) != `{"mode":"automation"}` {
		t.Fatal(got, err)
	}
	written := r.readFile("workspaces/ws-a1/layout.json")
	if string(jsvalue.Stringify(tabsOf(root(written))[0].Object("meta"), "")) != `{"mode":"automation"}` {
		t.Fatal(jsvalue.Stringify(written, ""))
	}
	stamp := written.String("updatedAt")
	if got, _ := r.s.UpdateTabMeta(session, jsvalue.NewObject("mode", "automation")); string(jsvalue.Stringify(got, "")) != `{"mode":"automation"}` {
		t.Fatal(got)
	}
	if r.readFile("workspaces/ws-a1/layout.json").String("updatedAt") != stamp {
		t.Fatal("an unchanged patch touched the file")
	}
	if got, _ := r.s.UpdateTabMeta("tk-ws-a1-pane-b2-tab-gone", jsvalue.NewObject("mode", "automation")); got != nil {
		t.Fatal("missing tab")
	}
	if got, _ := r.s.UpdateTabMeta("not-a-session", jsvalue.NewObject("mode", "automation")); got != nil {
		t.Fatal("not a session")
	}
}

// Ported from the previous runtime's recovered-session tests.
func TestStoreRecoveredSession(t *testing.T) {
	const id = "425055ec-bbc8-4e3c-87d0-36fa74c1cccb"
	session := "tk-ws-a1-pane-b2-tab-c3"
	transcript := "/home/u/.claude/projects/-srv-admin/" + id + ".jsonl"
	setup := func(state string) *rig {
		r := newRig(t)
		r.writeLayout("ws-a1", `{"root":{"type":"pane","id":"pane-b2","activeTabId":"tab-c3","tabs":[{"id":"tab-c3","sessionName":"`+session+`","name":"Claude","order":0,"panelType":"claude-code","agentState":`+state+`}]},"activePaneId":"pane-b2","updatedAt":"2026-10-12T00:00:00.000Z"}`)
		return r
	}
	tab := func(r *rig) *jsvalue.Object { return tabsOf(root(r.readFile("workspaces/ws-a1/layout.json")))[0] }

	lost := setup(`{"providerId":"claude","sessionId":null,"jsonlPath":"` + transcript + `","summary":"x"}`)
	if v, _ := Claude.readField(tab(lost), "sessionId"); v != id {
		t.Fatalf("the id is read back from the transcript path: %v", v)
	}
	if err := lost.s.StoreRecoveredAgentSession(session, Claude, id, transcript); err != nil {
		t.Fatal(err)
	}
	healed := tab(lost)
	if s, _ := healed.Object("agentState").Get("sessionId"); s != id || healed.String("claudeSessionId") != id {
		t.Fatal(jsvalue.Stringify(healed, ""))
	}

	stored := setup(`{"providerId":"claude","sessionId":"` + id + `","jsonlPath":"` + transcript + `","summary":null}`)
	if err := stored.s.StoreRecoveredAgentSession(session, Claude, id, transcript); err != nil {
		t.Fatal(err)
	}
	if got := stored.readFile("workspaces/ws-a1/layout.json").String("updatedAt"); got != "2026-10-12T00:00:00.000Z" {
		t.Fatal("an equal session touched the file")
	}
}

// a tab that keeps no session takes the one of its chat's record; a tab that keeps one is left alone.
func TestAdoptAgentSession(t *testing.T) {
	const id, other = "425055ec-bbc8-4e3c-87d0-36fa74c1cccb", "11111111-2222-4333-8444-555555555555"
	session := "tk-ws-a1-pane-b2-tab-c3"
	transcript := "/home/u/.claude/projects/-srv-admin/" + id + ".jsonl"
	setup := func(state string) *rig {
		r := newRig(t)
		r.writeLayout("ws-a1", `{"root":{"type":"pane","id":"pane-b2","activeTabId":"tab-c3","tabs":[{"id":"tab-c3","sessionName":"`+session+`","name":"Claude","order":0,"panelType":"claude-code","agentState":`+state+`}]},"activePaneId":"pane-b2","updatedAt":"2026-10-12T00:00:00.000Z"}`)
		return r
	}
	tab := func(r *rig) *jsvalue.Object { return tabsOf(root(r.readFile("workspaces/ws-a1/layout.json")))[0] }

	rollout := "/sessions/rollout-2026-12-15T15-38-54-" + id + ".jsonl"
	broken := setup(`{"providerId":"codex","sessionId":"` + other + `","jsonlPath":"` + rollout + `"}`)
	if changed, err := broken.s.AdoptAgentSession(session, Codex, id, "/different"+rollout); changed || err != nil {
		t.Fatal("overrode a distinct rollout", err)
	}
	if changed, err := broken.s.AdoptAgentSession(session, Codex, id, rollout); !changed || err != nil || Codex.SessionID(tab(broken)) != id {
		t.Fatal("failed to restore the rollout session", err)
	}

	lost := setup(`{"providerId":"claude","sessionId":null,"jsonlPath":null,"summary":"x"}`)
	if adopted, err := lost.s.AdoptAgentSession(session, Claude, id, transcript); err != nil || !adopted {
		t.Fatalf("adopted %v, err %v", adopted, err)
	}
	healed := tab(lost)
	if s, _ := healed.Object("agentState").Get("sessionId"); s != id || healed.String("claudeSessionId") != id {
		t.Fatal(jsvalue.Stringify(healed, ""))
	}
	if p, _ := healed.Object("agentState").Get("jsonlPath"); p != transcript {
		t.Fatalf("transcript %v", p)
	}

	kept := setup(`{"providerId":"claude","sessionId":"` + other + `","jsonlPath":null,"summary":null}`)
	if adopted, err := kept.s.AdoptAgentSession(session, Claude, id, transcript); err != nil || adopted {
		t.Fatalf("a tab with a session adopted another: %v, %v", adopted, err)
	}
	if s, _ := tab(kept).Object("agentState").Get("sessionId"); s != other {
		t.Fatalf("session %v", s)
	}
	if adopted, _ := setup(`{"providerId":"claude","sessionId":null}`).s.AdoptAgentSession(session, Claude, "", ""); adopted {
		t.Fatal("nothing to adopt")
	}
}

func TestBrokenFiles(t *testing.T) {
	r := newRig(t)
	file := r.writeLayout("ws-x", `{"root": `)
	if r.s.Layout("ws-x") != nil {
		t.Fatal("a broken layout reads as absent")
	}
	if b, err := os.ReadFile(file + ".bak"); err != nil || string(b) != `{"root": ` {
		t.Fatal("no .bak copy")
	}
	r.writeLayout("ws-y", `null`)
	if r.s.Layout("ws-y") != nil {
		t.Fatal("null")
	}
	if _, err := os.Stat(filepath.Join(r.data, "workspaces", "ws-y", "layout.json.bak")); err == nil {
		t.Fatal("valid JSON is not backed up")
	}
	_ = os.WriteFile(filepath.Join(r.data, "workspaces.json"), []byte(`{"workspaces":"no"}`), 0o600)
	if r.s.Workspace("ws-x") != nil {
		t.Fatal("not a list")
	}
	if _, err := os.Stat(filepath.Join(r.data, "workspaces.json.bak")); err != nil {
		t.Fatal("a document that is not a workspace list is backed up")
	}
	if !ValidWorkspaceID("ws-a_b-1") || ValidWorkspaceID("../x") || ValidWorkspaceID("") || ValidWorkspaceID("a/b") {
		t.Fatal("workspace ids")
	}
	if _, err := r.s.GetLayout("../x", ""); err == nil {
		t.Fatal("a workspace id outside the data directory")
	}
}

func TestWritesAreAtomicPrivateAndUnchangedOnesSkipped(t *testing.T) {
	r := newRig(t)
	r.writeLayout("x1", `{"root":{"type":"pane","id":"pane-a","tabs":[{"id":"t1","sessionName":"s1","name":"","order":0}],"activeTabId":"t1"},"activePaneId":"pane-a","updatedAt":"x"}`)
	activate := func(l *jsvalue.Object) bool { root(l).Set("activeTabId", "t1"); return true }
	l, err := r.s.mutate("x1", activate)
	if err != nil || l == nil {
		t.Fatal(err)
	}
	file := filepath.Join(r.data, "workspaces", "x1", "layout.json")
	st, _ := os.Stat(file)
	raw, _ := os.ReadFile(file)
	if st.Mode().Perm() != 0o600 || strings.HasSuffix(string(raw), "\n") {
		t.Fatalf("mode %v, newline at end %v", st.Mode(), strings.HasSuffix(string(raw), "\n"))
	}
	entries, _ := os.ReadDir(filepath.Dir(file))
	if len(entries) != 1 {
		t.Fatalf("leftovers: %v", entries)
	}
	// A workspace id without the usual prefix is announced too.
	if len(r.rec.events) != 1 || !reflect.DeepEqual(r.rec.events[0], map[string]any{"type": "layout", "workspaceId": "x1"}) {
		t.Fatalf("events %v", r.rec.events)
	}
	r.rec.events = nil
	if _, err := r.s.mutate("x1", activate); err != nil || len(r.rec.events) != 0 {
		t.Fatalf("an unchanged layout was written again: %v", r.rec.events)
	}
	// The cluster's change clears the cache, so the next write goes out.
	r.s.LayoutChangedByCluster("x1")
	r.rec.events = nil
	if _, err := r.s.mutate("x1", activate); err != nil || len(r.rec.events) != 1 {
		t.Fatalf("after a cluster change: %v", r.rec.events)
	}
	if err := r.s.StateChanged("workspaces/x1/layout.json"); err != nil {
		t.Fatal(err)
	}
	var e *Error
	if err := r.s.StateChanged("workspaces/../layout.json"); !errors.As(err, &e) || e.Message != "unknown state file" {
		t.Fatal(err)
	}
}

func TestConcurrentTabsOnOneWorkspace(t *testing.T) {
	r := newRig(t)
	r.writeLayout("ws-x", `{"root":{"type":"pane","id":"pane-a","tabs":[],"activeTabId":null},"activePaneId":"pane-a","updatedAt":"x"}`)
	r.s.cfg.NewID = func() string { return nanoid(6) }
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.s.AddTab("ws-x", "pane-a", TabOptions{}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := len(tabsOf(root(r.s.Layout("ws-x")))); n != 20 {
		t.Fatalf("%d tabs", n)
	}
}

// A tab whose session tmux made too late is not added, and the session it may have made goes: a launch retried on a
// loaded machine leaves no idle shells behind.
func TestAddTabEndsTheSessionOfAFailedCreate(t *testing.T) {
	r := newRig(t)
	r.writeLayout("ws-x", `{"root":{"type":"pane","id":"pane-a","tabs":[],"activeTabId":null},"activePaneId":"pane-a","updatedAt":"x"}`)
	slow := &tmux.SlowError{Command: "new-session", After: time.Second}
	r.tm.createErr = slow
	if _, err := r.s.AddTab("ws-x", "pane-a", TabOptions{Command: "claude"}); !errors.Is(err, slow) {
		t.Fatalf("err %v", err)
	}
	if left := r.tm.ListSessions(); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	if n := len(tabsOf(root(r.s.Layout("ws-x")))); n != 0 {
		t.Fatalf("%d tabs", n)
	}
}

// fakeAgent is the machine agent's loopback state routes.
type fakeAgent struct {
	mu       sync.Mutex
	requests []map[string]any
	answer   func(route string, body map[string]any) (int, string)
}

func (a *fakeAgent) start(t *testing.T, data string) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		body["_route"] = r.URL.Path
		body["_token"] = r.Header.Get("x-agent-local-token")
		body["_raw"] = string(raw)
		a.mu.Lock()
		a.requests = append(a.requests, body)
		a.mu.Unlock()
		status, out := a.answer(r.URL.Path, body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(srv.Close)
	port := srv.URL[strings.LastIndexByte(srv.URL, ':')+1:]
	_ = os.MkdirAll(data, 0o755)
	_ = os.WriteFile(filepath.Join(data, "agent.json"), []byte(`{"port":`+port+`,"token":"tok"}`), 0o600)
	_ = os.WriteFile(filepath.Join(data, "state-mode.json"), []byte(`{"owned":true,"headless":false,"at":"x"}`+"\n"), 0o600)
}

// setDiff is a layout change of the whole document.
func setDiff(v *jsvalue.Object) func(*jsvalue.Object) bool {
	return func(l *jsvalue.Object) bool { l.Set("diffSettings", v); return true }
}

func TestOwnedCommitAdoptsTheClustersCopy(t *testing.T) {
	r := newRig(t)
	agent := &fakeAgent{answer: func(route string, body map[string]any) (int, string) {
		content := body["content"].(map[string]any)
		content["stateVersion"] = 7
		content["fromCluster"] = true
		delete(content, "stateDirty")
		c, _ := json.Marshal(content)
		return 200, `{"ok":true,"version":7,"content":` + string(c) + `}`
	}}
	agent.start(t, r.data)
	r.writeLayout("ws-x", `{"root":{"type":"pane","id":"pane-a","tabs":[{"id":"t1","sessionName":"tk-ws-x-pane-a-t1","name":"","order":0}],"activeTabId":"t1"},"activePaneId":"pane-a","updatedAt":"x","stateVersion":5}`)
	l, err := r.s.mutate("ws-x", setDiff(jsvalue.NewObject("viewMode", "split")))
	if err != nil {
		t.Fatal(err)
	}
	req := agent.requests[0]
	if req["_route"] != "/state/commit" || req["_token"] != "tok" || req["name"] != "workspaces/ws-x/layout.json" || req["base"] != float64(5) {
		t.Fatalf("%v", req)
	}
	if !strings.HasPrefix(req["_raw"].(string), `{"name":"workspaces/ws-x/layout.json","base":5,"content":{"root":`) {
		t.Fatalf("body %s", req["_raw"])
	}
	stored := r.readFile("workspaces/ws-x/layout.json")
	if v, _ := stored.Get("stateVersion"); v != float64(7) || stored.Has("stateDirty") || !stored.Has("fromCluster") || !l.Has("fromCluster") {
		t.Fatalf("%s", jsvalue.Stringify(stored, ""))
	}
	// Unchanged after the adopted copy: nothing goes to the cluster.
	if _, err := r.s.mutate("ws-x", setDiff(jsvalue.NewObject("viewMode", "split"))); err != nil || len(agent.requests) != 1 {
		t.Fatalf("%d requests", len(agent.requests))
	}
}

func TestOwnedCommitFailureMarksDirty(t *testing.T) {
	for name, answer := range map[string]func(string, map[string]any) (int, string){
		"refused": func(string, map[string]any) (int, string) {
			return 502, `{"ok":false,"error":"the cluster did not answer"}`
		},
		"no content": func(string, map[string]any) (int, string) { return 200, `{"ok":true,"version":3}` },
		"garbage":    func(string, map[string]any) (int, string) { return 200, `nope` },
	} {
		r := newRig(t)
		(&fakeAgent{answer: answer}).start(t, r.data)
		r.writeLayout("ws-x", `{"root":{"type":"pane","id":"pane-a","tabs":[],"activeTabId":null},"activePaneId":"pane-a","updatedAt":"x"}`)
		if _, err := r.s.mutate("ws-x", setDiff(jsvalue.NewObject("a", 1))); err != nil {
			t.Fatal(err)
		}
		if d, _ := r.readFile("workspaces/ws-x/layout.json").Get("stateDirty"); d != true {
			t.Errorf("%s: not marked dirty", name)
		}
	}
	// No agent.json at all.
	r := newRig(t)
	_ = os.MkdirAll(r.data, 0o755)
	_ = os.WriteFile(filepath.Join(r.data, "state-mode.json"), []byte(`{"owned":true}`), 0o600)
	if err := r.s.UpdateActive(jsvalue.NewObject("sidebarWidth", 300)); err != nil {
		t.Fatal(err)
	}
	if d, _ := r.readFile("workspaces.json").Get("stateDirty"); d != true {
		t.Fatal("workspace list not marked dirty")
	}
}

func TestOwnedTabChangeGoesAsAPatch(t *testing.T) {
	r := newRig(t)
	refuse := false
	agent := &fakeAgent{}
	agent.answer = func(route string, body map[string]any) (int, string) {
		if refuse {
			return 502, `{"ok":false,"error":"no such tab in the stored layout"}`
		}
		return 200, `{"ok":true,"version":9}`
	}
	agent.start(t, r.data)
	session := "tk-ws-x-pane-a-tab-1"
	r.writeLayout("ws-x", `{"root":{"type":"pane","id":"pane-a","tabs":[{"id":"tab-1","sessionName":"`+session+`","name":"","order":0,"lastUserMessage":"old"}],"activeTabId":"tab-1"},"activePaneId":"pane-a","updatedAt":"x","stateVersion":4}`)
	if err := r.s.UpdateTabCliStatus(session, "busy", nil, nil); err != nil {
		t.Fatal(err)
	}
	req := agent.requests[0]
	if req["_route"] != "/state/patch" || req["sessionName"] != session || !reflect.DeepEqual(req["set"], map[string]any{"cliState": "busy", "lastEventName": nil}) || !reflect.DeepEqual(req["unset"], []any{}) {
		t.Fatalf("%v", req)
	}
	stored := r.readFile("workspaces/ws-x/layout.json")
	if v, _ := stored.Get("stateVersion"); v != float64(4) || stored.Has("stateDirty") {
		t.Fatalf("the file keeps its version until the cluster's copy arrives: %s", jsvalue.Stringify(stored, ""))
	}
	refuse = true
	if err := r.s.UpdateTabLastUserMessage(session, nil); err != nil {
		t.Fatal(err)
	}
	if d, _ := r.readFile("workspaces/ws-x/layout.json").Get("stateDirty"); d != true {
		t.Fatal("a refused patch marks the file dirty")
	}
	// The tab path always writes, so the same change written twice goes out twice.
	n := len(agent.requests)
	if err := r.s.UpdateTabLastUserMessage(session, "again"); err != nil || len(agent.requests) != n+1 {
		t.Fatal(err)
	}
}

func TestMigrationFromTheSingleLayout(t *testing.T) {
	r := newRig(t)
	_ = os.MkdirAll(r.data, 0o755)
	_ = os.WriteFile(filepath.Join(r.data, "tabs.json"), []byte(`{"tabs":[{"id":"tab-1","sessionName":"tk-old","name":"","order":0}],"activeTabId":"tab-1"}`), 0o600)
	r.tm.sessions["tk-old"] = true
	if err := r.s.Init(); err != nil {
		t.Fatal(err)
	}
	list := r.readFile("workspaces.json")
	ws := workspacesOf(list)
	if len(ws) != 1 || ws[0].String("id") != "ws-default" || ws[0].String("name") != "default" || ws[0].Array("directories")[0] != r.home {
		t.Fatal(string(jsvalue.Stringify(list, "")))
	}
	layout := r.readFile("workspaces/ws-default/layout.json")
	if tabsOf(root(layout))[0].String("sessionName") != "tk-old" {
		t.Fatal(string(jsvalue.Stringify(layout, "")))
	}
}

// With tmux on the machine, the stores drive a private tmux server of this test only.
func TestWithRealTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	socket := fmt.Sprintf("hs-test-%d", rand.IntN(1_000_000_000))
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", socket, "kill-server").Run()
		dir := os.Getenv("TMUX_TMPDIR")
		if dir == "" {
			dir = "/tmp"
		}
		_ = os.Remove(filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()), socket))
	})
	home := t.TempDir()
	tm := tmux.NewConfig(tmux.Config{Names: tmux.Names{Socket: socket, Prefix: "hs-"}, ConfigFile: "/dev/null", Home: home,
		Env: []string{"HOME=" + home, "SHELL=/bin/sh"}})
	s := New(Config{DataDir: filepath.Join(home, "data"), Tmux: FromTmux(tm), Home: home})
	ws, err := s.CreateWorkspace(home, "", "")
	if err != nil {
		t.Fatal(err)
	}
	l, _ := s.GetLayout(ws.String("id"), "")
	session := tabsOf(root(l))[0].String("sessionName")
	if !tm.HasSession(session) || !strings.HasPrefix(session, "hs-"+ws.String("id")+"-pane-") {
		t.Fatalf("session %s", session)
	}
	tab, err := s.AddTab(ws.String("id"), root(l).String("id"), TabOptions{Cwd: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveTab(ws.String("id"), root(l).String("id"), tab.String("id")); err != nil || tm.HasSession(tab.String("sessionName")) {
		t.Fatalf("remove: %v", err)
	}
}

// A tab whose id was chosen ahead (a launch line that names its chat) is added under that id.
func TestAddTabTakesTheChosenID(t *testing.T) {
	r := newRig(t)
	r.writeLayout("ws-x", `{"root":{"type":"pane","id":"pane-a","tabs":[],"activeTabId":null},"activePaneId":"pane-a","updatedAt":"x"}`)
	r.s.cfg.NewID = func() string { return nanoid(6) }
	id := r.s.NewTabID()
	tab, err := r.s.AddTab("ws-x", "pane-a", TabOptions{ID: id})
	if err != nil || tab.String("id") != id || !strings.Contains(tab.String("sessionName"), id) {
		t.Fatalf("tab %v: %v", tab, err)
	}
	if other, _ := r.s.AddTab("ws-x", "pane-a", TabOptions{}); other == nil || other.String("id") == id {
		t.Fatalf("a tab without a chosen id: %v", other)
	}
}

// a GPT chat's relay reads the tab's fast mode off its launch.
func TestTabLaunchFast(t *testing.T) {
	r := newRig(t)
	session := "tk-ws-a1-pane-b2-tab-c3"
	r.writeLayout("ws-a1", `{"root":{"type":"pane","id":"pane-b2","activeTabId":"tab-c3","tabs":[{"id":"tab-c3","sessionName":"`+session+`","name":"Claude","order":0,"panelType":"claude-code"}]},"activePaneId":"pane-b2","updatedAt":"2026-09-25T00:00:00.000Z"}`)
	if fast, ok := r.s.TabLaunchFast(session); fast || !ok {
		t.Fatalf("a tab without a launch: %v %v", fast, ok)
	}
	if err := r.s.SetTabLaunchModes(session, true, "ask"); err != nil {
		t.Fatal(err)
	}
	if fast, ok := r.s.TabLaunchFast(session); !fast || !ok {
		t.Fatalf("on: %v %v", fast, ok)
	}
	if err := r.s.SetTabLaunchModes(session, false, "ask"); err != nil {
		t.Fatal(err)
	}
	if fast, _ := r.s.TabLaunchFast(session); fast {
		t.Fatal("off")
	}
	if _, ok := r.s.TabLaunchFast("tk-ws-a1-pane-b2-tab-gone"); ok {
		t.Fatal("a missing tab")
	}
}

// At start only the tabs whose agents were up get their missing sessions back: a stopped chat lives without one.
func TestRestoreSessionsLeavesStoppedChatsWithoutASession(t *testing.T) {
	r := newRig(t)
	if err := r.s.InitLayouts(); err != nil {
		t.Fatal(err)
	}
	ws, err := r.s.CreateWorkspace(r.home, "", "")
	if err != nil {
		t.Fatal(err)
	}
	id := ws.String("id")
	tab := func(name, panel, cliState string) string {
		o := jsvalue.NewObject("id", "tab-"+name, "sessionName", "tk-"+id+"-pane-a-tab-"+name, "name", "", "order", 0, "cwd", r.home)
		if panel != "" {
			o.Set("panelType", panel)
		}
		if cliState != "" {
			o.Set("cliState", cliState)
		}
		return string(jsvalue.Stringify(o, ""))
	}
	states := map[string]string{"busy": "busy", "asks": "needs-input", "idle": "idle", "review": "ready-for-review",
		"stopped": "inactive", "fresh": ""}
	var tabs []string
	for _, name := range []string{"busy", "asks", "idle", "review", "stopped", "fresh"} {
		tabs = append(tabs, tab(name, "claude-code", states[name]))
	}
	tabs = append(tabs, tab("codex", "codex-cli", "inactive"), tab("shell", "", ""), tab("kept", "claude-code", "inactive"))
	r.writeLayout(id, `{"root":{"type":"pane","id":"pane-a","tabs":[`+strings.Join(tabs, ",")+`],"activeTabId":"tab-busy"},"activePaneId":"pane-a","updatedAt":"x"}`)
	r.s.LayoutChangedByCluster(id)
	for s := range r.tm.sessions {
		delete(r.tm.sessions, s)
	}
	// A stopped chat's session that is still there is nobody's to end here.
	kept := "tk-" + id + "-pane-a-tab-kept"
	r.tm.sessions[kept] = true
	r.tm.calls = nil

	if err := r.s.RestoreSessions(); err != nil {
		t.Fatal(err)
	}
	var made []string
	for _, c := range r.tm.calls {
		if c[0] != "create" {
			t.Fatalf("unexpected tmux call %v", c)
		}
		made = append(made, strings.TrimPrefix(c[1].(string), "tk-"+id+"-pane-a-tab-"))
	}
	sort.Strings(made)
	if want := []string{"asks", "busy", "idle", "review"}; !reflect.DeepEqual(made, want) {
		t.Fatalf("sessions made for %v, want %v", made, want)
	}
	if !r.tm.sessions[kept] {
		t.Fatal("a session that was there is gone")
	}
	// The tabs stay in the layout, with or without a session.
	if got := len(AllTabs(r.s.Layout(id))); got != len(tabs) {
		t.Fatalf("%d tabs left of %d", got, len(tabs))
	}

	// A start that finds nothing owed makes nothing.
	r.tm.calls = nil
	if err := r.s.RestoreSessions(); err != nil || len(r.tm.calls) != 0 {
		t.Fatalf("second start: %v, calls %v", err, r.tm.calls)
	}
}

// A tab whose session is a chat's gets none at a start, whatever its agent was doing: the chat's owner makes it when
// the chat needs it.
func TestRestoreSessionsLeavesOwnedSessionsToTheirOwner(t *testing.T) {
	r := newRig(t)
	if err := r.s.InitLayouts(); err != nil {
		t.Fatal(err)
	}
	ws, err := r.s.CreateWorkspace(r.home, "", "")
	if err != nil {
		t.Fatal(err)
	}
	id := ws.String("id")
	prefix := "tk-" + id + "-pane-a-tab-"
	tab := func(name string) string {
		return string(jsvalue.Stringify(jsvalue.NewObject("id", "tab-"+name, "sessionName", prefix+name, "name", "", "order", 0,
			"cwd", r.home, "panelType", "claude-code", "cliState", "busy"), ""))
	}
	r.writeLayout(id, `{"root":{"type":"pane","id":"pane-a","tabs":[`+tab("chat")+","+tab("tab")+`],"activeTabId":"tab-chat"},"activePaneId":"pane-a","updatedAt":"x"}`)
	r.s.LayoutChangedByCluster(id)
	for s := range r.tm.sessions {
		delete(r.tm.sessions, s)
	}
	r.tm.calls = nil
	r.s.cfg.SessionOwned = func(session string) bool { return session == prefix+"chat" }

	if err := r.s.RestoreSessions(); err != nil {
		t.Fatal(err)
	}
	var made []string
	for _, c := range r.tm.calls {
		if c[0] == "create" {
			made = append(made, c[1].(string))
		}
	}
	if want := []string{prefix + "tab"}; !reflect.DeepEqual(made, want) {
		t.Fatalf("sessions made for %v, want %v", made, want)
	}
	if got := len(AllTabs(r.s.Layout(id))); got != 2 {
		t.Fatalf("%d tabs left of 2", got)
	}
}

// A tab's metadata given to AddTab is there from the tab's first write, with only the keys a merge may set.
func TestAddTabWritesItsMetaAtOnce(t *testing.T) {
	r := newRig(t)
	r.writeLayout("ws-x", `{"root":{"type":"pane","id":"pane-a","tabs":[],"activeTabId":null},"activePaneId":"pane-a","updatedAt":"x"}`)
	from := jsvalue.NewObject("app", "inbox", "label", "Inbox")
	tab, err := r.s.AddTab("ws-x", "pane-a", TabOptions{Meta: jsvalue.NewObject("from", from, "secret", "no")})
	if err != nil {
		t.Fatal(err)
	}
	meta := tabsOf(root(r.s.Layout("ws-x")))[0].Object("meta")
	if meta == nil || meta.Object("from").String("app") != "inbox" || meta.Len() != 1 || tab.Object("meta") == nil {
		t.Fatalf("meta %v", meta)
	}
}
