package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/memsync"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// memoryHub is the memory relay of the machine agent over the notes one person has in the hub.
type memoryHub struct {
	mu    sync.Mutex
	notes map[string]hubproto.MemoryNote
	clock int64
	// status answers every call when it is set; older: no list of projects; hang, by project, holds its pull.
	status int
	older  bool
	hang   map[string]chan struct{}
	pulls  []string
	bodies []string
	// person is whose memory it is, "" when it is not compared.
	person string
}

func (h *memoryHub) calls() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.bodies) }

func (h *memoryHub) put(project, name, body string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.notes == nil {
		h.notes = map[string]hubproto.MemoryNote{}
	}
	h.clock++
	h.notes[project+" "+name] = hubproto.MemoryNote{Project: project, Name: name, Body: body, Version: hubproto.MemoryVersion(body), Machine: "other", UpdatedAt: h.clock}
}

func (h *memoryHub) note(project, name string) hubproto.MemoryNote {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.notes[project+" "+name]
}

func (h *memoryHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Projects []string `json:"projects"`
		hubproto.MemoryPut
	}
	raw, _ := json.Marshal(json.RawMessage(readAll(r)))
	_ = json.Unmarshal(raw, &in)
	h.mu.Lock()
	h.bodies = append(h.bodies, r.URL.Path+" "+string(raw))
	status, older := h.status, h.older
	var hang chan struct{}
	if r.URL.Path == "/memory/pull" {
		h.pulls = append(h.pulls, strings.Join(in.Projects, " "))
		if len(in.Projects) > 0 {
			hang = h.hang[in.Projects[0]]
		}
	}
	h.mu.Unlock()
	if hang != nil {
		<-hang
	}
	if status != 0 || older && r.URL.Path == "/memory/projects" {
		peerJSON(w, max(status, 404), map[string]string{"error": "no"})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.person != "" && in.Person != "" && in.Person != h.person {
		peerJSON(w, 409, map[string]string{"error": hubproto.CodePersonChanged})
		return
	}
	switch r.URL.Path {
	case "/memory/projects":
		by := map[string]hubproto.MemoryProject{}
		for _, n := range h.notes {
			p := by[n.Project]
			p.ID, p.UpdatedAt = n.Project, max(p.UpdatedAt, n.UpdatedAt)
			if !n.Deleted {
				p.Notes++
			}
			by[n.Project] = p
		}
		out := hubproto.MemoryProjects{Projects: []hubproto.MemoryProject{}}
		for _, p := range by {
			out.Projects = append(out.Projects, p)
		}
		slices.SortFunc(out.Projects, func(a, b hubproto.MemoryProject) int { return int(b.UpdatedAt - a.UpdatedAt) })
		peerJSON(w, 200, out)
	case "/memory/pull":
		out := hubproto.MemoryNotes{Notes: []hubproto.MemoryNote{}}
		for _, n := range h.notes {
			if slices.Contains(in.Projects, n.Project) {
				out.Notes = append(out.Notes, n)
			}
		}
		peerJSON(w, 200, out)
	case "/memory/put":
		key := in.Project + " " + in.Name
		n := hubproto.MemoryNote{Project: in.Project, Name: in.Name, Body: in.Body, Version: hubproto.MemoryVersion(in.Body)}
		if in.Delete {
			n.Version, n.Deleted = hubproto.MemoryTombstone, true
		}
		if cur, ok := h.notes[key]; ok && cur.Version != in.Base && cur.Version != n.Version {
			peerJSON(w, 200, hubproto.MemoryPutResult{Conflict: &cur})
			return
		}
		if h.notes == nil {
			h.notes = map[string]hubproto.MemoryNote{}
		}
		h.clock++
		n.UpdatedAt = h.clock
		h.notes[key] = n
		peerJSON(w, 200, hubproto.MemoryPutResult{Note: &n})
	}
}

func readAll(r *http.Request) []byte {
	var raw json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&raw)
	return raw
}

// memoryMachine is a machine whose agent relays memory to h, with a safe of its own.
func memoryMachine(t *testing.T, h *memoryHub) (deps, *memoryService) {
	t.Helper()
	t.Setenv("RUNTIME_LOCALE", "en")
	t.Setenv("RUNTIME_MEMORY_SYNC_URL", memoryRelay(t, h))
	data := t.TempDir()
	d := deps{DataDir: data, Home: t.TempDir(), Secret: []byte("fixture-secret"), CLI: &gate.CLIToken{DataDir: data}, SessionOK: func(*http.Request) bool { return true }}
	return d, memoryFor(d)
}

func memoryRelay(t *testing.T, h *memoryHub) string {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL + "/memory"
}

// memoryClone makes a folder with a git remote and answers its path and the project it is.
func memoryClone(t *testing.T, name string) (dir, id string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), name)
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "remote", "add", "origin", "https://example.com/acme/" + name + ".git"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
	}
	return dir, "git:example.com/acme/" + name
}

func memoryNote(m *memoryService, cwd, name string) string {
	raw, err := os.ReadFile(filepath.Join(memsync.MemoryDir(m.projects, cwd), name))
	if err != nil {
		return ""
	}
	return string(raw)
}

func writeMemory(t *testing.T, m *memoryService, cwd, name, body string) {
	t.Helper()
	dir := memsync.MemoryDir(m.projects, cwd)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

func waitingIDs(v *syncView) (out []string) {
	for _, l := range v.Waiting {
		out = append(out, l.ID)
	}
	return out
}

// A new machine: the notes of a project whose clone is here come with the runtime, without a start of Claude; one
// without a folder is said to wait and comes once its folder is added; no empty folder is made, nothing is deleted.
func TestMemoryArrivesOnANewMachine(t *testing.T) {
	h := &memoryHub{}
	_, m := memoryMachine(t, h)
	app, appID := memoryClone(t, "app")
	lib, libID := memoryClone(t, "lib")
	empty, emptyID := memoryClone(t, "empty")
	h.put(appID, "MEMORY.md", "the app")
	h.put(libID, "MEMORY.md", "the lib")
	if v := m.view(); v.State != syncStarting || !strings.HasPrefix(v.Message, "Waiting for the hub") {
		t.Fatalf("before the first round: %+v", v)
	}
	m.registry([]wire.Project{{Path: app}, {Path: empty}, {Path: filepath.Join(app, "no-such-folder")}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	until(t, "the notes did not come", func() bool { return m.view().State == syncOK })
	if got := memoryNote(m, app, "MEMORY.md"); got != "the app" {
		t.Fatalf("the app's note: %q", got)
	}
	if got := waitingIDs(m.view()); !slices.Equal(got, []string{libID}) {
		t.Fatalf("waiting: %v", got)
	}
	if _, err := os.Stat(memsync.MemoryDir(m.projects, empty)); err == nil {
		t.Fatal("an empty memory folder was made")
	}
	m.registry([]wire.Project{{Path: app}, {Path: empty}, {Path: lib}})
	until(t, "the lib's notes did not come", func() bool { return memoryNote(m, lib, "MEMORY.md") == "the lib" })
	until(t, "the lib still waits", func() bool { return len(m.view().Waiting) == 0 })
	for _, p := range []string{appID, libID} {
		if h.note(p, "MEMORY.md").Deleted {
			t.Fatalf("%s: a new machine deleted a note", p)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if slices.Contains(h.pulls, emptyID) || slices.ContainsFunc(h.pulls, func(p string) bool { return strings.Contains(p, " ") }) {
		t.Fatalf("pulled %v", h.pulls)
	}
}

// What did not change on either side is not asked for again; what changed on one is.
func TestMemoryRoundsAskOnlyForWhatChanged(t *testing.T) {
	h := &memoryHub{}
	_, m := memoryMachine(t, h)
	app, id := memoryClone(t, "app")
	h.put(id, "n.md", "one")
	m.registry([]wire.Project{{Path: app}})
	ctx := context.Background()
	pulls := func() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.pulls) }
	settle := func() {
		t.Helper()
		for range 3 {
			if err := m.round(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	settle()
	n := pulls()
	settle()
	if pulls() != n {
		t.Fatalf("asked again: %v", h.pulls)
	}
	h.put(id, "n.md", "two")
	settle()
	if memoryNote(m, app, "n.md") != "two" {
		t.Fatal("a change elsewhere did not come")
	}
	writeMemory(t, m, app, "n.md", "three!")
	settle()
	if h.note(id, "n.md").Body != "three!" {
		t.Fatal("a change here did not go")
	}
	if err := os.Remove(filepath.Join(memsync.MemoryDir(m.projects, app), "n.md")); err != nil {
		t.Fatal(err)
	}
	settle()
	if !h.note(id, "n.md").Deleted {
		t.Fatal("a removal here did not go")
	}
}

// A note Claude wrote in a turn goes to the hub after the turn, without another start; one of another agent, or a turn
// that wrote nothing, asks for nothing. A start is not held by a round that hangs on another project.
func TestMemoryAfterATurnAndBeforeAStart(t *testing.T) {
	h := &memoryHub{hang: map[string]chan struct{}{}}
	_, m := memoryMachine(t, h)
	m.wait = 10 * time.Millisecond
	memorySync.Store(m)
	t.Cleanup(func() { memorySync.Store(nil) })
	app, id := memoryClone(t, "app")
	notices := &chatNotices{owns: func(string) bool { return true }, after: func(time.Duration, func()) {}}
	turn := func(p string) {
		notices.notice(convo.Notice{Kind: convo.NoticeTurnEnded, Conv: wire.Conversation{Session: "s", Provider: wire.Provider(p), Cwd: app}})
	}
	writeMemory(t, m, app, "n.md", "learned in the turn")
	turn(agents.Codex)
	time.Sleep(50 * time.Millisecond)
	if h.calls() != 0 {
		t.Fatal("a turn of another agent synced")
	}
	turn(agents.Claude)
	until(t, "the note did not go", func() bool { return h.note(id, "n.md").Body == "learned in the turn" })
	until(t, "no turn's end left", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return len(m.timers) == 0 && m.seen[memsync.MemoryDir(m.projects, app)].mark != ""
	})
	n := h.calls()
	turn(agents.Claude)
	time.Sleep(100 * time.Millisecond)
	if h.calls() != n {
		t.Fatal("a turn without a new note asked the hub")
	}

	lib, libID := memoryClone(t, "lib")
	h.put(libID, "n.md", "x")
	h.put(id, "more.md", "from elsewhere")
	stuck := make(chan struct{})
	h.mu.Lock()
	h.hang[libID] = stuck
	h.mu.Unlock()
	m.registry([]wire.Project{{Path: lib}})
	done := make(chan error, 1)
	go func() { done <- m.round(context.Background()) }()
	until(t, "the round did not reach the lib", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return slices.Contains(h.pulls, libID) })
	at := time.Now()
	memoryBeforeAgent(agents.Claude, app)
	if took := time.Since(at); took > memorySyncAtStart || memoryNote(m, app, "more.md") != "from elsewhere" {
		t.Fatalf("the start took %v, the note is %q", took, memoryNote(m, app, "more.md"))
	}
	close(stuck)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestMemoryWithAnOlderHub(t *testing.T) {
	h := &memoryHub{older: true}
	_, m := memoryMachine(t, h)
	app, id := memoryClone(t, "app")
	h.put(id, "n.md", "from elsewhere")
	m.registry([]wire.Project{{Path: app}})
	if err := m.round(context.Background()); err != nil {
		t.Fatal(err)
	}
	v := m.view()
	if memoryNote(m, app, "n.md") != "from elsewhere" || v.State != syncOlder || !strings.Contains(v.Message, "earlier version") || len(m.last().Errors) != 0 {
		t.Fatalf("%+v %+v", v, m.last())
	}
	// A hub that keeps no memory is told from it, with a project here and without one.
	h.status = http.StatusNotImplemented
	_, other := memoryMachine(t, h)
	for _, m := range []*memoryService{m, other} {
		if err := m.round(context.Background()); err == nil {
			t.Fatal("no error")
		}
		if v := m.view(); v.State != syncRefusal || !strings.Contains(v.Message, "HUB_MEMORY_SYNC") {
			t.Fatalf("%+v", v)
		}
	}
	h.status = http.StatusServiceUnavailable
	if _ = m.round(context.Background()); !strings.Contains(m.view().Message, "kill switch") {
		t.Fatalf("%+v", m.view())
	}
	h.status = http.StatusBadGateway
	if _ = m.round(context.Background()); m.view().State != syncAway {
		t.Fatalf("%+v", m.view())
	}
	if memoryNote(m, app, "n.md") != "from elsewhere" {
		t.Fatal("a hub away took a note")
	}
}

// Off, or with one folder for all projects, nothing syncs by itself; by hand it does.
func TestMemorySwitch(t *testing.T) {
	h := &memoryHub{}
	d, m := memoryMachine(t, h)
	memorySync.Store(m)
	t.Cleanup(func() { memorySync.Store(nil) })
	app, id := memoryClone(t, "app")
	m.registry([]wire.Project{{Path: app}})
	writeMemory(t, m, app, "n.md", "one")
	item := memorySyncItem(d)
	if v, _ := item.Get(); v != "on" || !item.Shown() {
		t.Fatalf("by default %q", v)
	}
	quiet := func(state, words string) {
		t.Helper()
		n := h.calls()
		_ = m.round(context.Background())
		memoryBeforeAgent(agents.Claude, app)
		m.syncFolder(context.Background(), app, true)
		if h.calls() != n {
			t.Fatalf("%s: the hub was asked", state)
		}
		if v := m.view(); v.State != state || !strings.Contains(strings.Join(item.State(), "\n"), words) {
			t.Fatalf("%+v", v)
		}
	}
	if err := item.Set("off"); err != nil {
		t.Fatal(err)
	}
	quiet(syncOff, "harnessly memory sync")
	if rep := m.byHand(context.Background(), app); len(rep.Pushed) != 1 || h.note(id, "n.md").Body != "one" {
		t.Fatalf("by hand: %+v", rep)
	}
	if err := item.Set("on"); err != nil {
		t.Fatal(err)
	}
	writeMemory(t, m, app, "n.md", "two!")
	if err := os.WriteFile(filepath.Join(m.claudeDir, "settings.json"), []byte(`{"autoMemoryDirectory":"~/notes"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	quiet(syncIdle, "autoMemoryDirectory")
	if rep := m.byHand(context.Background(), app); len(rep.Pushed) != 1 {
		t.Fatalf("by hand: %+v", rep)
	}

	// The page: the switch and the one place that shows what came.
	call := func(method, path, body string) (int, map[string]any) {
		r := httptest.NewRequest(method, "http://machine.example"+platformAPI+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://machine.example")
		return serveJSON(t, personSyncRoutes(d), r)
	}
	if code, out := call("PUT", "/sync/memory", `{"on":false}`); code != 200 || syncState(out) != "off" || m.on() {
		t.Fatalf("%d %v", code, out)
	}
	if code, out := call("GET", "/sync", ""); code != 200 || out["memory"] == nil || out["accounts"] != nil || out["connections"] != nil {
		t.Fatalf("a machine with a safe of its own: %d %v", code, out)
	}
	closed := d
	closed.SessionOK = func(*http.Request) bool { return false }
	r := httptest.NewRequest("GET", "http://machine.example"+platformAPI+"/sync", nil)
	if code, _ := serveJSON(t, personSyncRoutes(closed), r); code != http.StatusUnauthorized {
		t.Fatalf("without a session: %d", code)
	}
	foreign := httptest.NewRequest("PUT", "http://machine.example"+platformAPI+"/sync/memory", strings.NewReader(`{"on":true}`))
	foreign.Header.Set("Origin", "http://evil.example")
	if code, _ := serveJSON(t, personSyncRoutes(d), foreign); code != http.StatusForbidden || m.on() {
		t.Fatalf("from another site: %d", code)
	}
}

// The machine became somebody else's: the notes that were in it are not theirs to send, until they say so in the
// folder. A hub that cannot say whose the machine is changes nothing, one that is away stops everything.
func TestMemoryOfThePreviousOwnerStays(t *testing.T) {
	h := &memoryHub{}
	_, m := memoryMachine(t, h)
	app, id := memoryClone(t, "app")
	lib, libID := memoryClone(t, "lib")
	m.registry([]wire.Project{{Path: app}, {Path: lib}})
	owner, fail := secrets.Owner{Person: "ann"}, error(nil)
	m.owner = func(context.Context) (secrets.Owner, error) { return owner, fail }
	ask := func() { m.mu.Lock(); m.asked = time.Time{}; m.mu.Unlock() }
	ctx := context.Background()

	fail = &secrets.Refusal{Reason: secrets.ReasonDenied, Err: &agent.SafeSays{Code: agent.SafeRelink}}
	writeMemory(t, m, app, "n.md", "ann's")
	if err := m.round(ctx); err == nil || h.calls() != 0 || !strings.Contains(m.view().Message, "Accept it") {
		t.Fatalf("%v, %d calls, %+v", err, h.calls(), m.view())
	}
	fail = secrets.ErrWhoUnknown
	ask()
	if err := m.round(ctx); err != nil || h.note(id, "n.md").Body != "ann's" {
		t.Fatalf("an older hub: %v", err)
	}
	fail = nil
	ask()
	if err := m.round(ctx); err != nil || len(m.view().Here) != 0 {
		t.Fatalf("%v %+v", err, m.view())
	}

	h.notes = nil // bob's memory in the hub
	owner = secrets.Owner{Person: "bob", Handed: true}
	h.put(libID, "n.md", "bob's")
	ask()
	if err := m.round(ctx); err != nil {
		t.Fatal(err)
	}
	if v := m.view(); len(v.Here) != 1 || v.Here[0].ID != id || v.Here[0].Reason != "previous-owner" || h.note(id, "n.md").Body != "" {
		t.Fatalf("%+v", v)
	}
	if memoryNote(m, lib, "n.md") != "bob's" {
		t.Fatal("bob's own project did not come")
	}
	if rep := m.byHand(ctx, ""); !slices.Equal(rep.Held, []string{id}) || h.note(id, "n.md").Body != "" {
		t.Fatalf("all by hand: %+v", rep)
	}
	if rep := m.byHand(ctx, app); len(rep.Pushed) != 1 || len(m.view().Here) != 0 {
		t.Fatalf("by hand in the folder: %+v", rep)
	}
}

// The hub's word on the owner is kept for a minute. A handover within it: what is sent for the owner before is refused,
// and the next round asks whose the machine is instead of waiting the minute out.
func TestMemoryRightAfterAHandover(t *testing.T) {
	h := &memoryHub{person: "ann"}
	_, m := memoryMachine(t, h)
	app, id := memoryClone(t, "app")
	m.registry([]wire.Project{{Path: app}})
	owner := secrets.Owner{Person: "ann"}
	m.owner = func(context.Context) (secrets.Owner, error) { return owner, nil }
	writeMemory(t, m, app, "n.md", "ann's")
	ctx := context.Background()
	if err := m.round(ctx); err != nil || h.note(id, "n.md").Body != "ann's" {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.notes, h.person = nil, "bob"
	h.mu.Unlock()
	owner = secrets.Owner{Person: "bob", Handed: true}
	writeMemory(t, m, app, "n.md", "ann's, a later word")
	if rep := m.byHand(ctx, app); rep.Err() == nil || h.note(id, "n.md").Body != "" {
		t.Fatalf("ann's note went to bob: %+v", rep)
	}
	if err := m.round(ctx); err != nil || h.note(id, "n.md").Body != "" {
		t.Fatalf("the next round: %v", err)
	}
	if v := m.view(); len(v.Here) != 1 || v.Here[0].Reason != "previous-owner" {
		t.Fatalf("%+v", v)
	}
}

// The upgrade of a machine that was transferred long ago: nothing on it says whose the notes are, and what its owner
// synced already goes on.
func TestMemoryOfATransferredMachineGoesOnAfterTheUpgrade(t *testing.T) {
	h := &memoryHub{}
	_, m := memoryMachine(t, h)
	app, id := memoryClone(t, "app")
	m.registry([]wire.Project{{Path: app}})
	writeMemory(t, m, app, "n.md", "bob's")
	ctx := context.Background()
	if err := m.round(ctx); err != nil { // the runtime of before: nobody asks whose
		t.Fatal(err)
	}
	m.owner = func(context.Context) (secrets.Owner, error) { return secrets.Owner{Person: "bob", Handed: true}, nil }
	m.askAgain()
	writeMemory(t, m, app, "n.md", "bob's, a later word")
	if err := m.round(ctx); err != nil || len(m.view().Here) != 0 || h.note(id, "n.md").Body != "bob's, a later word" {
		t.Fatalf("%v %+v", err, m.view())
	}
}

func TestMemoryKeepsASignInHere(t *testing.T) {
	h := &memoryHub{}
	_, m := memoryMachine(t, h)
	app, id := memoryClone(t, "app")
	token := "sk-ant-" + "oat01-" + strings.Repeat("y", 40)
	writeMemory(t, m, app, "n.md", "CLAUDE_CODE_OAUTH_TOKEN=\""+token+"\"\n")
	writeMemory(t, m, app, "ok.md", "fine")
	rep := m.byHand(context.Background(), app)
	if len(rep.Pushed) != 1 || len(rep.Errors) != 1 || h.note(id, "ok.md").Body != "fine" || strings.Contains(rep.Errors[0], token) {
		t.Fatalf("%+v", rep)
	}
	if strings.Contains(strings.Join(h.bodies, "\n"), token) {
		t.Fatal("it was sent")
	}
}
