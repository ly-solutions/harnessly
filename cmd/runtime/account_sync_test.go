package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/memsync"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// syncHub is the machine agent's route to the hub's safe over one person's folder in kv.
type syncHub struct {
	kv *secretstest.MemKV
	// answer, when it says something, is what every call is refused with; older: the hub does not know who.
	code, reason string
	older        bool
	// noLeases: the hub is of before the leases of the sign-ins.
	noLeases bool
	mu       sync.Mutex
	calls    []string
}

// refuseAll makes every call refused with reason, "" none, while calls may be on their way.
func (h *syncHub) refuseAll(reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reason = reason
}

func (h *syncHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req hubproto.SecretsRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	h.mu.Lock()
	h.calls = append(h.calls, req.Op+" "+req.Name)
	h.mu.Unlock()
	refuse := func(reason, code string) {
		secretJSON(w, http.StatusBadGateway, map[string]string{"error": "refused", "reason": reason, "code": code})
	}
	h.mu.Lock()
	reason, code := h.reason, h.code
	h.mu.Unlock()
	if reason != "" {
		refuse(reason, code)
		return
	}
	var out agent.SafeAnswer
	var err error
	switch req.Op {
	case hubproto.SecretsWho:
		if h.older {
			refuse(secrets.ReasonFailed, "")
			return
		}
		out.Person, out.Leases = "tag", !h.noLeases
	case hubproto.SecretsList:
		var names []string
		if names, err = h.kv.List(r.Context(), "p"); secrets.ReasonOf(err) == secrets.ReasonNotFound {
			err = nil
		}
		out.Names = slices.DeleteFunc(names, func(n string) bool { return strings.HasSuffix(n, "/") })
	case hubproto.SecretsRead:
		out.Data, err = h.kv.Read(r.Context(), "p/"+req.Name)
	case hubproto.SecretsWrite:
		err = h.kv.Write(r.Context(), "p/"+req.Name, req.Data)
	case hubproto.SecretsLease:
		out.Lease, err = h.kv.Lease(r.Context(), "p/"+req.Name, req.Holder, req.Force)
	case hubproto.SecretsSwap:
		err = h.kv.Swap(r.Context(), "p/"+req.Name, req.Holder, req.Data)
	case hubproto.SecretsRelease:
		err = h.kv.Release(r.Context(), "p/"+req.Name, req.Holder)
	case hubproto.SecretsDelete:
		err = h.kv.Delete(r.Context(), "p/"+req.Name)
	}
	if err != nil {
		refuse(secrets.ReasonOf(err), "")
		return
	}
	secretJSON(w, http.StatusOK, out)
}

// syncMachine is a machine whose safe is the hub's.
func syncMachine(t *testing.T, h *syncHub) deps {
	t.Helper()
	t.Setenv("RUNTIME_SECRETS_MODE", "hub")
	t.Setenv("RUNTIME_LOCALE", "en")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	data := t.TempDir()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	if err := os.WriteFile(filepath.Join(data, "agent.json"), []byte(`{"port":`+port+`,"token":"local"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return deps{DataDir: data, Home: t.TempDir(), CLI: &gate.CLIToken{DataDir: data}, SessionOK: func(*http.Request) bool { return true }}
}

func extCall(t *testing.T, d deps, method, path, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "http://machine.example"+platformAPI+"/ext-providers"+path, strings.NewReader(body))
	r.Header.Set("Origin", "http://machine.example")
	w := httptest.NewRecorder()
	for _, route := range extProviderRoutes(d) {
		if route.Match(r) {
			route.Handler.ServeHTTP(w, r)
			break
		}
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func syncState(out map[string]any) string {
	s, _ := out["sync"].(map[string]any)
	state, _ := s["state"].(string)
	return state
}

// The setting is on with nobody's word, off stays off over a restart, and the environment of the machine has the last
// word over the person's.
func TestSyncProvidersSetting(t *testing.T) {
	h := &syncHub{kv: secretstest.New()}
	d := syncMachine(t, h)
	item := providerTransferItem(d)
	is := func(want string) {
		t.Helper()
		if v, err := item.Get(); err != nil || v != want {
			t.Fatalf("got %q %v, want %q", v, err, want)
		}
	}
	if !item.Shown() {
		t.Fatal("not shown on a machine of a hub")
	}
	is("on")
	if err := item.Set("off"); err != nil {
		t.Fatal(err)
	}
	is("off")
	if fi, err := os.Stat(filepath.Join(d.DataDir, "v2", "providers-sync")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the choice is kept as %v %v", fi, err)
	}
	again := newAccountSync(d.DataDir, func() string { return safeModeHub })
	if again.on() {
		t.Fatal("off did not survive a restart")
	}
	n := len(h.calls)
	if err := accountSyncFor(d).shared.Sync(context.Background()); err != nil || len(h.calls) != n {
		t.Fatalf("off, and the hub was asked: %v", h.calls[n:])
	}
	if got := strings.Join(item.State(), "\n"); !strings.HasPrefix(got, "Off:") {
		t.Fatalf("state: %s", got)
	}
	t.Setenv("RUNTIME_PROVIDERS_SYNC", "on")
	is("on")
	if err := item.Set("off"); err == nil || !strings.Contains(err.Error(), "RUNTIME_PROVIDERS_SYNC") {
		t.Fatalf("switched past the environment: %v", err)
	}
	if code, out := extCall(t, d, "PUT", "/sync", `{"on":false}`); code != http.StatusConflict || out["error"] != "pinned" {
		t.Fatalf("switched past the environment on the page: %d %v", code, out)
	}
	t.Setenv("RUNTIME_PROVIDERS_SYNC", "off")
	is("off")
	t.Setenv("RUNTIME_PROVIDERS_SYNC", "")
	is("off")
	if err := item.Set("on"); err != nil {
		t.Fatal(err)
	}
	is("on")
	if got := item.State(); len(got) != 2 || !strings.HasPrefix(got[1], "Last sync: ") {
		t.Fatalf("switched on, the first round is made at once: %q", got)
	}

	// Another kind of safe has no list to follow.
	t.Setenv("RUNTIME_SECRETS_MODE", "")
	data := t.TempDir()
	local := deps{DataDir: data, Home: t.TempDir(), CLI: &gate.CLIToken{DataDir: data}, SessionOK: func(*http.Request) bool { return true }}
	if providerTransferItem(local).Shown() || accountSyncFor(local).on() {
		t.Fatal("a machine with a safe of its own follows a list")
	}
	if code, out := extCall(t, local, "GET", "", ""); code != 200 || out["sync"] != nil {
		t.Fatalf("its page shows a sync: %v", out)
	}
	if code, out := extCall(t, local, "POST", "/sync", ""); code != http.StatusConflict || out["error"] != "no-hub" {
		t.Fatalf("%d %v", code, out)
	}
	v, err := extProvidersFor(local).Create(extproviders.Input{Name: "DeepSeek", BaseURL: "https://api.example.com", API: extproviders.APIOpenAI, Key: "value-key-1"})
	if err != nil || v.ID != "deepseek" || !safeFor(local).store.Local.Has("provider-deepseek-key") {
		t.Fatalf("a safe of the machine alone makes other names than before: %+v %v", v, err)
	}
}

func TestSyncProvidersOnThePage(t *testing.T) {
	kv := secretstest.New()
	ha, hb := &syncHub{kv: kv}, &syncHub{kv: kv}
	a, b := syncMachine(t, ha), syncMachine(t, hb)
	code, out := extCall(t, a, "POST", "", `{"name":"Demo","baseUrl":"https://api.example.com/v1","api":"openai","key":"value-key-1","models":[{"id":"m1"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("%d %v", code, out)
	}
	extCall(t, a, "POST", "", `{"name":"Lan","baseUrl":"http://10.0.0.7:8000/v1","api":"openai","models":[{"id":"m1"}]}`)
	if _, out = extCall(t, a, "GET", "", ""); syncState(out) != "starting" {
		t.Fatalf("before the first round: %v", out["sync"])
	}
	code, out = extCall(t, a, "POST", "/sync", "")
	s := out["sync"].(map[string]any)
	here, _ := s["here"].([]any)
	if code != 200 || syncState(out) != "ok" || s["on"] != true || len(here) != 1 {
		t.Fatalf("%d %v", code, out)
	}
	if l := here[0].(map[string]any); l["name"] != "Lan" || l["reason"] != "local" || l["message"] == "" {
		t.Fatalf("what stays: %v", l)
	}
	extCall(t, b, "POST", "/sync", "")
	_, out = extCall(t, b, "GET", "", "")
	list := out["providers"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["hasKey"] != true || list[0].(map[string]any)["shared"] != true {
		t.Fatalf("the other machine: %v", list)
	}
	if raw, _ := json.Marshal(out); strings.Contains(string(raw), "value-key") {
		t.Fatal("a key in an answer")
	}
	// The card of an agent's removal says where else it goes from.
	id := list[0].(map[string]any)["id"].(string)
	label := providersItem(extProvidersFor(b)).Label
	if got := label(`{"id":"` + id + `","remove":true}`); !strings.Contains(got, "other machines too: Demo") {
		t.Fatalf("the card says %q", got)
	}
	if got := label(`[]`); !strings.Contains(got, "other machines too: Demo") {
		t.Fatalf("the card of an empty list says %q", got)
	}
	if code, _ := extCall(t, b, "PUT", "/sync", `{"on":false}`); code != 200 {
		t.Fatal(code)
	}
	if got := label(`{"id":"` + id + `","remove":true}`); strings.Contains(got, "other machines") {
		t.Fatalf("switched off, the card says %q", got)
	}
	if _, out = extCall(t, b, "GET", "", ""); syncState(out) != "off" {
		t.Fatalf("off: %v", out["sync"])
	}

	// What the hub or the machine says about itself is passed on.
	for _, c := range []struct{ reason, code, state, words string }{
		{secrets.ReasonDenied, agent.SafeRecordOff, "refused", "providers-shared"},
		{secrets.ReasonDenied, agent.SafeRelink, "refused", "Accept it"},
		{secrets.ReasonDenied, agent.SafePolicy, "refused", "policy.toml"},
		{secrets.ReasonDenied, agent.SafeKillSwitch, "refused", "kill switch"},
		{secrets.ReasonUnavailable, agent.SafeNotEnabled, "away", "no safe"},
		{secrets.ReasonUnavailable, "", "away", "does not answer"},
	} {
		ha.reason, ha.code = c.reason, c.code
		_, out = extCall(t, a, "POST", "/sync", "")
		if msg, _ := out["sync"].(map[string]any)["message"].(string); syncState(out) != c.state || !strings.Contains(msg, c.words) {
			t.Errorf("%s: %v", c.code, out["sync"])
		}
	}
	ha.reason, ha.code, ha.older = "", "", true
	if _, out = extCall(t, a, "POST", "/sync", ""); syncState(out) != "older-hub" {
		t.Errorf("an older hub: %v", out["sync"])
	}
	if err := providerTransferItem(a).Set("publish"); err != nil {
		t.Errorf("publish with an older hub: %v", err)
	}
}

// The copy of a key the chats read leaves with the account, on the machine that removed it and on the others, and is
// not kept for a server the key is not for.
func TestSyncedRemovalTakesTheKeyCopy(t *testing.T) {
	kv := secretstest.New()
	a, b := syncMachine(t, &syncHub{kv: kv}), syncMachine(t, &syncHub{kv: kv})
	t.Cleanup(func() { providers.SetCustom(nil); providers.SetBacked(nil) })
	view, err := extProvidersFor(a).Create(extproviders.Input{Name: "Demo", BaseURL: "https://api.example.com", API: extproviders.APIAnthropic, Key: "value-key-1", Models: []extproviders.Model{{ID: "m1"}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	stores := map[string]*providers.Store{}
	machines := map[string]deps{"a": a, "b": b}
	for _, name := range []string{"a", "b"} {
		d := machines[name]
		svc := extProvidersFor(d)
		store := &providers.Store{Dir: filepath.Join(d.DataDir, "providers"), Safe: profileSecrets(svc)}
		stores[name] = store
		followExtProviders(d.DataDir, svc, store, func() {})
		if err := accountSyncFor(d).shared.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		// The profiles are the process's: each machine makes them its own before it reads.
		syncExtProfiles(svc, store)
		if k, err := store.Key(extProfileID(view.ID)); err != nil || k != "value-key-1" {
			t.Fatalf("%s: %q %v", name, k, err)
		}
	}
	if _, err := stores["a"].Safe(extProvidersOf(t, a, view.ID).KeyRef, "https://evil.example.com"); !errors.Is(err, providers.ErrUnbound) {
		t.Fatalf("the profiles read the key for another server: %v", err)
	}
	if err := extProvidersFor(a).Remove(view.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		d := machines[name]
		if name == "b" {
			_ = accountSyncFor(a).shared.Sync(ctx)
			_ = accountSyncFor(d).shared.Sync(ctx)
		}
		if _, err := os.Stat(stores[name].KeyFile(extProfileID(view.ID))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the copy of the key stayed: %v", name, err)
		}
	}
}

func extProvidersOf(t *testing.T, d deps, id string) extproviders.Provider {
	t.Helper()
	p, err := extProvidersFor(d).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The sign-ins of Claude never travel. Here they are named pipes: whoever opens one to read never comes back.
func TestSyncNeverTouchesClaudeSignIns(t *testing.T) {
	logs := filepath.Join(t.TempDir(), "log")
	f, err := os.Create(logs)
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = f
	t.Cleanup(func() { os.Stdout = stdout; f.Close() })

	home := t.TempDir()
	t.Setenv("HOME", home)
	extra := filepath.Join(home, ".claude-second")
	t.Setenv("CLAUDE_CONFIG_DIR", extra)
	pipes := []string{filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, ".claude.json"),
		filepath.Join(extra, ".credentials.json"), filepath.Join(extra, ".claude.json")}
	for _, p := range pipes {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kv := secretstest.New()
	done := make(chan error, 1)
	a, b := syncMachine(t, &syncHub{kv: kv}), syncMachine(t, &syncHub{kv: kv})
	a.Home, b.Home = home, home
	notes := &memoryHub{}
	relay := memoryRelay(t, notes)
	t.Setenv("CLAUDE_CONFIG_DIR", extra)
	t.Setenv("RUNTIME_MEMORY_SYNC_URL", relay)
	a.Secret, b.Secret = []byte("fixture-secret"), []byte("fixture-secret")
	connBefore(t, a, "c1", "https://jira.example.com", connFixture)
	app, appID := memoryClone(t, "app")
	writeMemory(t, memoryFor(a), app, "MEMORY.md", "the app")
	// Sign-ins somebody put beside the notes are no notes.
	for _, name := range []string{".credentials.json", ".claude.json"} {
		p := filepath.Join(memsync.MemoryDir(memoryFor(a).projects, app), name)
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
		pipes = append(pipes, p)
	}
	token := "sk-ant-" + "oat01-" + strings.Repeat("y", 40)
	go func() {
		done <- func() error {
			if _, err := extProvidersFor(a).Create(extproviders.Input{Name: "Demo", BaseURL: "https://api.example.com", API: extproviders.APIAnthropic, Key: "value-key-1"}); err != nil {
				return err
			}
			if _, _, err := safeFor(a).store.Local.Put("claude-sign-in", token); err != nil {
				return err
			}
			ctx := context.Background()
			for _, d := range []deps{a, b, a} {
				if err := accountSyncFor(d).shared.Sync(ctx); err != nil {
					return err
				}
				if err := accountSyncFor(d).shared.Publish(ctx); err != nil {
					return err
				}
				if err := accountSyncFor(d).shared.Take(ctx); err != nil {
					return err
				}
			}
			if list, err := extProvidersFor(b).List(); err != nil || len(list) != 1 {
				return errors.New("the account did not arrive")
			}
			for _, d := range []deps{a, b, a} {
				if err := connectionsFor(d).Sync(); err != nil {
					return err
				}
				m := memoryFor(d)
				m.registry([]wire.Project{{Path: app}})
				if err := m.round(ctx); err != nil {
					return err
				}
				m.syncFolder(ctx, app, false)
				if rep := m.byHand(ctx, ""); len(rep.Errors) != 0 {
					return errors.New(strings.Join(rep.Errors, "; "))
				}
				if out := personSyncOf(d); out.Accounts == nil || out.Connections == nil || out.Memory == nil || out.Memory.State != syncOK {
					return errors.New("not everything is told of")
				}
			}
			// Not List: it asks the hub again in the background, and that would outlive the test.
			if ids := connectionsFor(b).SharedIDs(); len(ids) != 1 {
				return errors.New("the connection did not arrive")
			}
			if notes.note(appID, "MEMORY.md").Body != "the app" {
				return errors.New("the note did not go")
			}
			return nil
		}()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("somebody reads a sign-in of Claude")
	}
	raw, _ := json.Marshal(kv.Data)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	logged, _ := io.ReadAll(f)
	if len(logged) == 0 {
		t.Fatal("nothing was logged: the check below says nothing")
	}
	for what, said := range map[string]string{"hub": string(raw), "log": string(logged), "memory": strings.Join(notes.bodies, "\n")} {
		for _, no := range append([]string{token, ".claude", "credentials", home, "claude-sign-in"}, pipes...) {
			if strings.Contains(said, no) {
				t.Errorf("the %s has %q", what, no)
			}
		}
	}
	if strings.Contains(string(logged), "value-key-1") || strings.Contains(string(logged), connFixture) {
		t.Error("the log has a key")
	}
}
