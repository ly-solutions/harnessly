package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connections"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hub/hubsafe"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
)

// moveHub is a machine's agent before the real broker of the hub's safe, over a fake server.
type moveHub struct {
	mu    sync.Mutex
	kv    *secretstest.MemKV
	owner agent.SafeAnswer
	older bool // a hub of before: no who, no New, no limits
	// noLeases: the hub is of before the leases of the sign-ins.
	noLeases bool
	away     bool   // no answer
	code     string // what every read is refused with
	writes   int    // of a new or changed secret, harnessly's own records aside
	// stop, when not zero, is the write from which on the hub is away.
	stop int
	// lost: the next write under a lease arrives, its answer does not, and the hub is away from then on.
	lost bool
	// before runs before each write, outside the lock.
	before func(name string)
	// reading says whether a read of a name is answered.
	reading func(name string) bool
}

const moveFolder = "h/users/ann/"

func (h *moveHub) set(f func()) { h.mu.Lock(); defer h.mu.Unlock(); f() }

func (h *moveHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req hubproto.SecretsRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	refuse := func(reason, code string) {
		secretJSON(w, http.StatusBadGateway, map[string]string{"error": "refused", "reason": reason, "code": code})
	}
	h.mu.Lock()
	if req.Op == hubproto.SecretsWrite && !strings.HasPrefix(req.Name, "sys/") {
		h.writes++
		if h.stop > 0 && h.writes >= h.stop {
			h.away = true
		}
	}
	away, older, owner, code, before := h.away, h.older, h.owner, h.code, h.before
	owner.Leases = !h.noLeases
	if req.Op == hubproto.SecretsRead && h.reading != nil && !h.reading(req.Name) {
		away = true
	}
	h.mu.Unlock()
	switch {
	case away:
		refuse(secrets.ReasonUnavailable, "")
		return
	case req.Op == hubproto.SecretsWho && older:
		refuse(secrets.ReasonFailed, "")
		return
	case req.Op == hubproto.SecretsWho:
		secretJSON(w, http.StatusOK, owner)
		return
	case code != "" && req.Op == hubproto.SecretsRead:
		refuse(secrets.ReasonDenied, code)
		return
	case req.Person != "" && req.Person != owner.Person:
		refuse(secrets.ReasonDenied, hubproto.CodePersonChanged)
		return
	}
	if before != nil && req.Op == hubproto.SecretsWrite {
		before(req.Name)
	}
	if req.Op == hubproto.SecretsLease || req.Op == hubproto.SecretsSwap || req.Op == hubproto.SecretsRelease {
		var ans agent.SafeAnswer
		var err error
		switch path := moveFolder + req.Name; {
		case !owner.Leases || req.Person == "" || !secrets.ValidName(req.Name):
			refuse(secrets.ReasonFailed, "")
			return
		case req.Op == hubproto.SecretsLease:
			ans.Lease, err = h.kv.Lease(r.Context(), path, req.Holder, req.Force)
		case req.Op == hubproto.SecretsSwap:
			err = h.kv.Swap(r.Context(), path, req.Holder, req.Data)
		default:
			err = h.kv.Release(r.Context(), path, req.Holder)
		}
		h.mu.Lock()
		if h.lost && req.Op == hubproto.SecretsSwap && err == nil {
			h.lost, h.away = false, true
			err = &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("cut")}
		}
		h.mu.Unlock()
		if err != nil {
			refuse(secrets.ReasonOf(err), "")
			return
		}
		secretJSON(w, http.StatusOK, ans)
		return
	}
	names, data, err := hubsafe.New(h.kv, "h", nil).Do(r.Context(), "ann", req)
	if err != nil {
		refuse(secrets.ReasonOf(err), "")
		return
	}
	secretJSON(w, http.StatusOK, agent.SafeAnswer{Names: names, Data: data})
}

// has is the value the hub keeps under a name.
func (h *moveHub) has(name string) string {
	d, _ := h.kv.Read(context.Background(), moveFolder+name)
	return d[secrets.ValueKey]
}

func (h *moveHub) put(name, value string) {
	_ = h.kv.Write(context.Background(), moveFolder+name, map[string]string{secrets.ValueKey: value})
}

func newMoveHub() *moveHub {
	return &moveHub{kv: secretstest.New(), owner: agent.SafeAnswer{Person: "tag-ann"}}
}

// oldMachine is a machine registered before the hub had defaults, in a hub that serves a safe, with no line of its own.
func oldMachine(t *testing.T, h *moveHub) deps {
	t.Helper()
	t.Setenv("RUNTIME_LOCALE", "en")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	a := &loopbackAgent{dir: t.TempDir()}
	a.write(t, "agent.json", fmt.Sprintf(`{"port":%s,"token":"local"}`, srv.URL[strings.LastIndex(srv.URL, ":")+1:]))
	a.machine(t, false)
	a.list(t, hubBlock())
	startedDefaults(t, a.dir)
	return deps{Home: t.TempDir(), DataDir: a.dir, Secret: []byte("0123456789abcdef0123456789abcdef"), CLI: &gate.CLIToken{DataDir: a.dir},
		SessionOK: func(*http.Request) bool { return true }}
}

// againDefaults reads the settings of the machine anew, the lines of its environment too.
func againDefaults(dir string) {
	h := newHubDefaults(dir, machineFiles(dir), os.LookupEnv)
	h.apply()
	h.follow = followSafes
	machineDefaults.Store(h)
}

func putSecret(t *testing.T, d deps, name, value string) {
	t.Helper()
	if _, _, err := safeFor(d).store.Put(name, value); err != nil {
		t.Fatal(err)
	}
}

func usedValue(t *testing.T, d deps, name string) string {
	t.Helper()
	got, err := safeFor(d).store.Reveal([]string{name}, secrets.Use{})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return got[name]
}

func placeCall(t *testing.T, d deps, method, body string) (int, map[string]any, safePlaceView) {
	t.Helper()
	r := httptest.NewRequest(method, "http://machine.example"+platformAPI+"/safe-place", strings.NewReader(body))
	r.Header.Set("Origin", "http://machine.example")
	code, out := serveJSON(t, safeMoveRoutes(d), r)
	var v safePlaceView
	raw, _ := json.Marshal(out["safe"])
	_ = json.Unmarshal(raw, &v)
	return code, out, v
}

func moved(t *testing.T, d deps) safePlaceView {
	t.Helper()
	code, out, v := placeCall(t, d, "POST", `{"to":"hub"}`)
	if code != http.StatusOK || v.Place != "hub" {
		t.Fatalf("the move: %d %v", code, out)
	}
	return v
}

func leftOf(v safePlaceView) map[string]string {
	out := map[string]string{}
	for _, l := range v.Left {
		out[l.ID] = l.Reason + " " + strings.Join(l.Choices, ",")
	}
	return out
}

func fileHas(t *testing.T, d deps, name, want string) {
	t.Helper()
	if got, _, err := safeFor(d).store.Local.Peek(name); err != nil || got != want {
		t.Fatalf("the file's %s changed: %v", name, err)
	}
}

// An existing machine goes to the hub's safe by the person's word: at once, over a restart, and with its secrets.
func TestTheSafeMovesByThePersonsWord(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "deploy", "v-deploy")
	putSecret(t, d, "limited", "v-limited")
	if _, err := safeFor(d).store.Metadata("limited", []string{"https://api.example.com"}, []string{"/work/shop"}); err != nil {
		t.Fatal(err)
	}
	code, _, v := placeCall(t, d, "GET", "")
	if code != http.StatusOK || v.State != safeOffer || !v.CanMove || v.Place != "local" || !strings.Contains(v.Message, "do not reach your other machines") {
		t.Fatalf("the offer: %d %+v", code, v)
	}
	if h.writes != 0 {
		t.Fatal("the look at the page sent something")
	}

	v = moved(t, d)
	if v.State != safeOnHub || !v.CanReturn || !v.Chosen || len(v.Left) != 0 {
		t.Fatalf("after the move: %+v", v)
	}
	if h.has("deploy") != "v-deploy" || h.has("limited") != "v-limited" {
		t.Fatal("the secrets are not on the hub")
	}
	if raw := h.kv.Data[moveFolder+"limited"][secrets.LimitsKey]; !strings.Contains(raw, "/work/shop") || !strings.Contains(raw, "api.example.com") {
		t.Fatalf("the limits did not go along: %q", raw)
	}
	// The limits hold on this machine and the file is as it was.
	if got, err := safeFor(d).store.Reveal([]string{"limited"}, secrets.Use{Project: "/work/shop"}); err != nil || got["limited"] != "v-limited" {
		t.Fatalf("its own project does not get it: %v", err)
	}
	if _, err := safeFor(d).store.Reveal([]string{"limited"}, secrets.Use{Project: "/work/other"}); err == nil {
		t.Fatal("the move opened a limited secret to another project")
	}
	fileHas(t, d, "deploy", "v-deploy")
	// A new secret goes to the hub now.
	putSecret(t, d, "fresh", "v-fresh")
	if h.has("fresh") != "v-fresh" {
		t.Fatal("a new secret stays in the file")
	}
	for _, name := range []string{"hub-move.json"} {
		if raw, err := os.ReadFile(filepath.Join(safeFor(d).dir, name)); err != nil || strings.Contains(string(raw), "v-") {
			t.Fatalf("%s keeps a value or is not there: %v", name, err)
		}
	}
	// The restarted runtime starts there.
	startedDefaults(t, d.DataDir)
	if got := wantedSafe(); got != safeModeHub {
		t.Fatalf("after a restart: %s", got)
	}
	if s := defaultsNow(d.DataDir).of(hubproto.DefaultSafe); s.From != fromPerson || s.Why != whyPerson {
		t.Fatalf("machine config says %+v", s)
	}
	// A second press changes nothing, also when another machine of the person gave a secret a new value meanwhile.
	h.put("deploy", "v-deploy-2")
	n := h.writes
	if v = moved(t, d); h.writes != n || len(v.Left) != 0 || usedValue(t, d, "deploy") != "v-deploy-2" {
		t.Fatalf("the second press: %+v", v)
	}
}

// The order of the words: the machine's line, then the person's, then the installation's default; its lock is over the person.
func TestThePersonsSafeChoiceAmongTheOthers(t *testing.T) {
	block := func(v string, more ...func(*hubproto.MachineDefault)) *hubproto.InstallationBlock {
		return blockOf(map[string]hubproto.MachineDefault{"safe": fromDocument(v, more...)})
	}
	for name, c := range map[string]struct {
		f    defaultsFacts
		want string
		from string
	}{
		"over an existing machine":  {defaultsFacts{Block: block("hub")}, "hub", fromPerson},
		"over the default":          {defaultsFacts{Mark: true, Block: block("local")}, "hub", fromPerson},
		"under the machine's line":  {defaultsFacts{Block: block("hub"), Lines: map[string]string{"safe": "local"}}, "local", fromMachine},
		"under a locked value":      {defaultsFacts{Mark: true, Block: block("local", locked)}, "local", fromInstallation},
		"with a hub of before, too": {defaultsFacts{}, "hub", fromPerson},
	} {
		c.f.Person = map[string]string{"safe": "hub"}
		if got := c.f.decide("safe"); got.Value != c.want || got.From != c.from {
			t.Errorf("%s: %+v", name, got)
		}
	}
	dir := t.TempDir()
	if _, ok := personSafe(dir); ok {
		t.Error("a choice nobody made")
	}
	_ = os.MkdirAll(filepath.Join(dir, "v2"), 0o700)
	_ = os.WriteFile(personSafeFile(dir), []byte("vault\n"), 0o600)
	if _, ok := personSafe(dir); ok {
		t.Error("only hub and local are choices")
	}
}

// A line in the environment wins, and the page says which.
func TestALineOfTheMachineIsOverTheChoice(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	t.Setenv("RUNTIME_SECRETS_MODE", "local")
	againDefaults(d.DataDir)
	_, _, v := placeCall(t, d, "GET", "")
	if v.State != safeByLine || v.CanMove || !strings.Contains(v.Message, "RUNTIME_SECRETS_MODE=local") {
		t.Fatalf("%+v", v)
	}
	code, out, _ := placeCall(t, d, "POST", `{"to":"hub"}`)
	if code != http.StatusConflict || out["error"] != safeByLine || h.writes != 0 {
		t.Fatalf("%d %v", code, out)
	}
	if _, ok := personSafe(d.DataDir); ok {
		t.Fatal("a refused choice is kept")
	}
}

// A name with two values is written over in neither place, and this machine uses its own until the person chooses.
func TestANameWithTwoValuesWaitsForThePerson(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	for _, n := range []string{"one", "two", "same", "narrow"} {
		putSecret(t, d, n, "here-"+n)
	}
	if _, err := safeFor(d).store.Metadata("narrow", nil, []string{"/work/shop"}); err != nil {
		t.Fatal(err)
	}
	h.put("one", "hub-one")
	h.put("two", "hub-two")
	h.put("same", "here-same")
	h.put("narrow", "here-narrow")
	v := moved(t, d)
	want := map[string]string{"one": "clash here,hub", "two": "clash here,hub", "narrow": "limits here,hub"}
	if got := leftOf(v); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("left %v", got)
	}
	if h.has("one") != "hub-one" || h.has("two") != "hub-two" || usedValue(t, d, "one") != "here-one" || usedValue(t, d, "two") != "here-two" {
		t.Fatal("a value was written over, or the machine changed the one it uses")
	}
	if _, err := safeFor(d).store.Reveal([]string{"narrow"}, secrets.Use{Project: "/work/other"}); err == nil {
		t.Fatal("the hub's wider limits took over")
	}
	// The list of the safe shows each name once, and a new value of a held name stays off the hub.
	list, err := safeFor(d).store.List()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range list {
		if s.Name == "one" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("one is listed %d times", n)
	}
	putSecret(t, d, "one", "here-one-new")
	if h.has("one") != "hub-one" || usedValue(t, d, "one") != "here-one-new" {
		t.Fatal("a new value of a held name went over the hub's")
	}
	// It is so after a restart too.
	startedDefaults(t, d.DataDir)
	store := newSafe(d).store
	if got, err := store.Reveal([]string{"two"}, secrets.Use{}); err != nil || got["two"] != "here-two" {
		t.Fatalf("after a restart: %v", err)
	}

	if code, out, v := placeCall(t, d, "POST", `{"name":"one","use":"here"}`); code != http.StatusOK || leftOf(v)["one"] != "" {
		t.Fatalf("%d %v", code, out)
	}
	if code, out, _ := placeCall(t, d, "POST", `{"name":"two","use":"hub"}`); code != http.StatusOK {
		t.Fatalf("%d %v", code, out)
	}
	if code, out, _ := placeCall(t, d, "POST", `{"name":"narrow","use":"here"}`); code != http.StatusOK {
		t.Fatalf("%d %v", code, out)
	}
	if h.has("one") != "here-one-new" || usedValue(t, d, "two") != "hub-two" || h.has("two") != "hub-two" {
		t.Fatal("the choices are not in force")
	}
	if raw := h.kv.Data[moveFolder+"narrow"][secrets.LimitsKey]; !strings.Contains(raw, "/work/shop") {
		t.Fatalf("this machine's limits did not go to the hub: %q", raw)
	}
	fileHas(t, d, "two", "here-two")
	// What was chosen is not asked again.
	if v := moved(t, d); len(v.Left) != 0 || usedValue(t, d, "two") != "hub-two" {
		t.Fatalf("asked again: %+v", v.Left)
	}
	if code, _, _ := placeCall(t, d, "POST", `{"name":"two","use":"here"}`); code != http.StatusConflict {
		t.Fatalf("a choice nobody offers: %d", code)
	}
}

// Another machine takes the name between the look and the write: the hub refuses the write of a new name.
func TestANameTakenInTheSameMomentIsNotOverwritten(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "race", "here-race")
	h.before = func(name string) {
		if name == "race" {
			h.put("race", "other-machine")
		}
	}
	v := moved(t, d)
	if h.has("race") != "other-machine" || usedValue(t, d, "race") != "here-race" || leftOf(v)["race"] != "clash here,hub" {
		t.Fatalf("left %v", leftOf(v))
	}
}

// The hub goes away at any write: the machine stays with its file, and the next press ends the move.
func TestAMoveCutShortGoesOn(t *testing.T) {
	names := []string{"a", "b", "c"}
	for stop := 1; stop <= len(names); stop++ {
		t.Run(fmt.Sprint(stop), func(t *testing.T) {
			h := newMoveHub()
			d := oldMachine(t, h)
			for _, n := range names {
				putSecret(t, d, n, "v-"+n)
			}
			h.set(func() { h.stop = stop })
			code, out, _ := placeCall(t, d, "POST", `{"to":"hub"}`)
			if code != http.StatusConflict || out["error"] != "away" {
				t.Fatalf("%d %v", code, out)
			}
			if safeFor(d).at().Mode != safeModeLocal {
				t.Fatal("the machine went to the hub half way")
			}
			for _, n := range names {
				if usedValue(t, d, n) != "v-"+n {
					t.Fatalf("%s does not work", n)
				}
			}
			if _, ok := personSafe(d.DataDir); ok {
				t.Fatal("the choice is kept though the move did not end")
			}
			h.set(func() { h.stop, h.away = 0, false })
			startedDefaults(t, d.DataDir)
			if _, _, v := placeCall(t, d, "GET", ""); v.State != safeUnfinished || !v.CanMove || len(v.Left) != 0 {
				t.Fatalf("%+v", v)
			}
			if v := moved(t, d); len(v.Left) != 0 {
				t.Fatalf("its own copies are taken for a clash: %+v", v.Left)
			}
			for _, n := range names {
				if h.has(n) != "v-"+n {
					t.Fatalf("%s is not on the hub", n)
				}
			}
		})
	}
}

// What was here before the machine became this person's does not leave it.
func TestAHandedOverMachineSendsNothingOfItsFormerOwner(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "theirs", "former-owner")
	putSecret(t, d, "both", "former-both")
	if err := safeFor(d).store.Local.PutApp("tracker", "token", "former-app"); err != nil {
		t.Fatal(err)
	}
	h.put("both", "ann-both")
	time.Sleep(5 * time.Millisecond)
	since := time.Now().UnixMilli()
	time.Sleep(5 * time.Millisecond)
	putSecret(t, d, "mine", "ann-mine")
	h.owner = agent.SafeAnswer{Person: "tag-ann", Handed: true, Since: since}
	v := moved(t, d)
	if h.has("theirs") != "" || h.has("app/tracker/token") != "" || h.has("both") != "ann-both" || h.has("mine") != "ann-mine" {
		t.Fatal("the former owner's secret left the machine, or the new owner's stayed")
	}
	got := leftOf(v)
	if got["theirs"] != "private " || got["app/tracker/token"] != "private " || got["both"] != "private hub" {
		t.Fatalf("left %v", got)
	}
	if err := safeMoverFor(d).decide("theirs", useHere); err == nil {
		t.Fatal("a held secret was sent by a choice")
	}
	// The hourly round of the apps' secrets does not send them either.
	safeFor(d).store.Local.ShareApps()
	if h.has("app/tracker/token") != "" {
		t.Fatal("the round of the apps sent it")
	}
	if usedValue(t, d, "theirs") != "former-owner" {
		t.Fatal("it does not work here any more")
	}
}

// A machine that was moved for one person and is another's now is a handed over one, whatever the hub remembers.
func TestAnotherPersonAfterAMoveIsAHandover(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "k", "ann")
	moved(t, d)
	if code, out, _ := placeCall(t, d, "POST", `{"to":"local"}`); code != http.StatusOK {
		t.Fatalf("%v", out)
	}
	h.set(func() { h.owner.Person = "tag-bob"; _ = h.kv.Delete(context.Background(), moveFolder+"k") })
	if v := moved(t, d); leftOf(v)["k"] != "private " || h.has("k") != "" {
		t.Fatalf("%v", leftOf(v))
	}
}

// What belongs to the machine, a sign-in and the parts with a sync of their own.
func TestWhatIsNotAPersonsSecretIsTreatedByItsKind(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	signIn := "sk-ant-" + "oat01-" + strings.Repeat("Ab3_", 20) + "AA"
	local := safeFor(d).store.Local
	for n, v := range map[string]string{
		"login":                    `{"token":"` + signIn + `"}`,
		"mcp-m0123456789ab":        "mcp-login",
		"connector-cx0123456789ab": "connector-login",
		"mcp-agent-tracker-key":    "agent-key",
		"plain":                    "v-plain",
	} {
		if _, _, err := local.Put(n, v); err != nil {
			t.Fatal(n, err)
		}
	}
	if err := local.PutIntegration("github", "token", "gh-built-in"); err != nil {
		t.Fatal(err)
	}
	if err := local.PutApp("tracker", "token", "app-token"); err != nil {
		t.Fatal(err)
	}
	if err := local.PutApp("tracker", "other", "app-here"); err != nil {
		t.Fatal(err)
	}
	h.put("app/tracker/other", "app-hub")
	h.put("mcp-agent-tracker-key", "other-agent-key")
	connBefore(t, d, "c0123456789ab", "https://jira.example.com", connFixture)
	v := moved(t, d)

	var onHub []string
	for p := range h.kv.Data {
		if n := strings.TrimPrefix(p, moveFolder); !strings.HasPrefix(n, "sys/") {
			onHub = append(onHub, n)
		}
	}
	slices.Sort(onHub)
	if got := strings.Join(onHub, " "); got != "app/tracker/other app/tracker/token mcp-agent-tracker-key plain" {
		t.Fatalf("on the hub: %s", got)
	}
	if got := leftOf(v); fmt.Sprint(got) != fmt.Sprint(map[string]string{"login": "sign-in ", "app/tracker/other": "clash here,hub"}) || v.Stays != 2 { // the connector's and the agent's server's: an MCP service has its own list
		t.Fatalf("left %v, stays %d", got, v.Stays)
	}
	if h.has("app/tracker/other") != "app-hub" || h.has("mcp-agent-tracker-key") != "other-agent-key" || usedValue(t, d, "mcp-agent-tracker-key") != "agent-key" {
		t.Fatal("a value of the machine and one of the hub got mixed")
	}
	if got, err := local.RevealApp("tracker", []string{"other"}); err != nil || got["other"] != "app-here" {
		t.Fatalf("the app reads the hub's value before the person chose: %v", err)
	}
	// The connection goes with the connections' own list, credentials included.
	if err := connectionsFor(d).Sync(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.has("conn-c0123456789ab"), connFixture) {
		t.Fatal("the connections' sync did not take its credentials")
	}
	if code, out, _ := placeCall(t, d, "POST", `{"name":"app/tracker/other","use":"hub"}`); code != http.StatusOK {
		t.Fatalf("%v", out)
	}
	if got, err := local.RevealApp("tracker", []string{"other"}); err != nil || got["other"] != "app-hub" {
		t.Fatalf("the choice for an app: %v", err)
	}

	// And everything works after the way back, the connection too.
	if code, out, _ := placeCall(t, d, "POST", `{"to":"local"}`); code != http.StatusOK {
		t.Fatalf("%v", out)
	}
	if tok := connectionsFor(d).OwnToken(connections.Jira, "jira.example.com"); tok != connFixture {
		t.Fatal("the connection lost its credentials on the way back")
	}
	if usedValue(t, d, "mcp-m0123456789ab") != "mcp-login" || !strings.Contains(usedValue(t, d, "login"), signIn) {
		t.Fatal("a secret of the machine is lost")
	}
}

// An API account's key goes with the account's own sync; a name taken by another key does not get into its place.
func TestTheKeysOfAPIAccountsGoWithTheirList(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	p, err := extProvidersFor(d).Create(extproviders.Input{Name: "Main", BaseURL: "https://llm.example.com/v1", API: extproviders.APIOpenAI, Key: "acc-key"})
	if err != nil {
		t.Fatal(err)
	}
	own, err := extProvidersFor(d).OwnKeys()
	if err != nil || len(own) != 1 {
		t.Fatalf("%v %v", own, err)
	}
	var ref string
	for ref = range own {
	}
	if v := moved(t, d); len(v.Left) != 0 {
		t.Fatalf("left %v", leftOf(v))
	}
	if h.has(ref) != "" {
		t.Fatal("the move sent the key by itself")
	}
	if err := accountSyncFor(d).shared.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.has(ref) != "acc-key" {
		t.Fatalf("the accounts' sync did not take the key of %s", p.ID)
	}
	if usedValue(t, d, ref) != "acc-key" {
		t.Fatal("the account lost its key")
	}
}

// The hub has another key under the name of an account's: neither is lost, and the account keeps its own.
func TestAnAccountsKeyUnderATakenName(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	if _, err := extProvidersFor(d).Create(extproviders.Input{Name: "Main", BaseURL: "https://llm.example.com/v1", API: extproviders.APIOpenAI, Key: "acc-key"}); err != nil {
		t.Fatal(err)
	}
	own, err := extProvidersFor(d).OwnKeys()
	if err != nil {
		t.Fatal(err)
	}
	for ref := range own {
		h.put(ref, "another-key")
	}
	v := moved(t, d)
	for ref := range own {
		if leftOf(v)[ref] != "account " || usedValue(t, d, ref) != "acc-key" {
			t.Fatalf("left %v", leftOf(v))
		}
	}
	for range 2 {
		if err := accountSyncFor(d).shared.Sync(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for ref := range own {
		if h.has(ref) != "another-key" {
			t.Fatal("the hub's key was written over")
		}
	}
	list, err := extProvidersFor(d).Store.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	if key, err := extProvidersFor(d).Key(list[0]); err != nil || key != "acc-key" {
		t.Fatalf("the account's key: %v", err)
	}
	if _, _, v := placeCall(t, d, "GET", ""); len(v.Left) != 0 {
		t.Fatalf("still waits: %v", leftOf(v))
	}
}

// The way back brings what came to the hub since, and loses nothing on either side.
func TestTheWayBackLosesNothing(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "changed", "v1")
	putSecret(t, d, "clash", "here")
	h.put("clash", "hub")
	moved(t, d)
	putSecret(t, d, "changed", "v2")
	putSecret(t, d, "added", "v-added")
	if _, err := safeFor(d).store.Metadata("added", nil, []string{"/work/shop"}); err != nil {
		t.Fatal(err)
	}
	h.put("other-machine", "v-other")
	h.put("connector-cx0123456789ab", "of another machine")

	h.set(func() { h.away = true })
	code, out, _ := placeCall(t, d, "POST", `{"to":"local"}`)
	if code != http.StatusConflict || out["error"] != "away" || safeFor(d).at().Mode != safeModeHub {
		t.Fatalf("back without the hub: %d %v", code, out)
	}
	h.set(func() { h.away = false })
	code, out, v := placeCall(t, d, "POST", `{"to":"local"}`)
	if code != http.StatusOK || v.Place != "local" || v.State != safeOffer || !v.Chosen {
		t.Fatalf("%d %v", code, out)
	}
	for n, want := range map[string]string{"changed": "v2", "clash": "here", "other-machine": "v-other"} {
		if got := usedValue(t, d, n); got != want {
			t.Errorf("%s is %q", n, got)
		}
	}
	if safeFor(d).store.Has("connector-cx0123456789ab") {
		t.Error("the sign-in of another machine's connector came along")
	}
	if got, err := safeFor(d).store.Reveal([]string{"added"}, secrets.Use{Project: "/work/shop"}); err != nil || got["added"] != "v-added" {
		t.Errorf("what was added on the hub did not come: %v", err)
	}
	if _, err := safeFor(d).store.Reveal([]string{"added"}, secrets.Use{Project: "/work/other"}); err == nil {
		t.Error("the limits were lost on the way back")
	}
	if h.has("changed") != "v2" || h.has("clash") != "hub" || h.has("added") != "v-added" {
		t.Error("the way back took something from the hub")
	}
	// The installation's word does not bring it back by itself, and the person may move again.
	startedDefaults(t, d.DataDir)
	if wantedSafe() != safeModeLocal {
		t.Error("the way back does not hold over a restart")
	}
	if v := moved(t, d); leftOf(v)["clash"] != "clash here,hub" || len(v.Left) != 1 {
		t.Errorf("moved again: %v", leftOf(v))
	}
}

// A way back that is cut short changes nothing: the hub's values stay in use, also over a restart.
func TestAWayBackCutShortChangesNothing(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "a-two", "here")
	putSecret(t, d, "gone", "removed later")
	h.put("a-two", "hub")
	moved(t, d)
	if err := safeMoverFor(d).decide("a-two", useHub); err != nil {
		t.Fatal(err)
	}
	h.put("b", "v-b")
	reads := 0
	h.set(func() {
		h.reading = func(name string) bool { // the hub goes away after it gave b
			if !strings.HasPrefix(name, "sys/") {
				reads++
			}
			return name != "gone"
		}
	})
	if code, out, _ := placeCall(t, d, "POST", `{"to":"local"}`); code != http.StatusConflict || reads < 3 {
		t.Fatalf("%d %v after %d reads", code, out, reads)
	}
	h.set(func() { h.reading = nil })
	startedDefaults(t, d.DataDir)
	if got, err := newSafe(d).store.Reveal([]string{"a-two"}, secrets.Use{}); err != nil || got["a-two"] != "hub" {
		t.Fatalf("the machine changed the value it uses: %v", err)
	}
	// One removed on another machine is not used from the copy in the file.
	_ = h.kv.Delete(context.Background(), moveFolder+"gone")
	if _, err := newSafe(d).store.Reveal([]string{"gone"}, secrets.Use{}); secrets.ReasonOf(err) != secrets.ReasonNotFound {
		t.Fatalf("a removed secret works: %v", err)
	}
	if code, out, _ := placeCall(t, d, "POST", `{"to":"local"}`); code != http.StatusOK || usedValue(t, d, "b") != "v-b" || usedValue(t, d, "a-two") != "here" {
		t.Fatalf("%d %v", code, out)
	}
	if _, _, v := placeCall(t, d, "GET", ""); leftOf(v)["a-two"] != "differs " {
		t.Fatalf("not said that the two differ: %v", leftOf(v))
	}
}

// Without the hub the person may still go back, to what the file has.
func TestTheWayBackWithoutTheHub(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "k", "v")
	moved(t, d)
	h.set(func() { h.away = true })
	if code, out, _ := placeCall(t, d, "POST", `{"to":"local","anyway":true}`); code != http.StatusOK {
		t.Fatalf("%d %v", code, out)
	}
	if usedValue(t, d, "k") != "v" {
		t.Fatal("the file's own secret does not work")
	}
}

// Where the move cannot be made, there is no button, and the page says why or nothing.
func TestWhenTheMoveIsNotOffered(t *testing.T) {
	set := func(value, reason string) func(*testing.T, deps, *moveHub) {
		return func(t *testing.T, d deps, _ *moveHub) {
			b := hubBlock()
			b.Defaults["safe"] = hubproto.MachineDefault{Value: value, From: hubproto.FromBuiltin, ApplyTo: hubproto.ApplyNew, Reason: reason}
			(&loopbackAgent{dir: d.DataDir}).list(t, b)
		}
	}
	for name, c := range map[string]struct {
		do    func(*testing.T, deps, *moveHub)
		state string
		says  string
	}{
		"the hub is away":           {func(_ *testing.T, _ deps, h *moveHub) { h.set(func() { h.away = true }) }, safeBlocked, "does not answer"},
		"a hub that does not know":  {func(_ *testing.T, _ deps, h *moveHub) { h.set(func() { h.older = true }) }, safeBlocked, "earlier version"},
		"a hub without the flag":    {set("local", hubproto.ReasonNotServed), safeNone, "keeps no safe"},
		"a hub of before the block": {func(t *testing.T, d deps, _ *moveHub) { (&loopbackAgent{dir: d.DataDir}).list(t, nil) }, safeNone, "keeps no safe"},
		"refused by the operator":   {func(t *testing.T, _ deps, _ *moveHub) { t.Setenv(hubDefaultsEnv, "-safe") }, safeBlocked, hubDefaultsEnv},
		"not linked":                {func(_ *testing.T, d deps, _ *moveHub) { _ = os.Remove(filepath.Join(d.DataDir, "machine.json")) }, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newMoveHub()
			d := oldMachine(t, h)
			putSecret(t, d, "k", "v")
			c.do(t, d, h)
			againDefaults(d.DataDir)
			code, out, v := placeCall(t, d, "GET", "")
			if code != http.StatusOK || v.State != c.state || v.CanMove || !strings.Contains(v.Message, c.says) {
				t.Fatalf("%d %v", code, out)
			}
			if code, _, _ := placeCall(t, d, "POST", `{"to":"hub"}`); code != http.StatusConflict {
				t.Fatalf("moved all the same: %d", code)
			}
			if h.has("k") != "" || usedValue(t, d, "k") != "v" {
				t.Fatal("something was sent or lost")
			}
		})
	}
}

// The machine's own kill switch and policy hold for the move.
func TestTheMachinesPolicyStopsTheMove(t *testing.T) {
	for _, code := range []string{agent.SafeKillSwitch, agent.SafePolicy} {
		h := newMoveHub()
		d := oldMachine(t, h)
		putSecret(t, d, "k", "v")
		h.set(func() { h.code = code })
		if got, out, _ := placeCall(t, d, "POST", `{"to":"hub"}`); got != http.StatusConflict || out["error"] != "refused" || h.writes != 0 {
			t.Fatalf("%s: %d %v", code, got, out)
		}
	}
}

// The setting is the move for an agent: its card says what goes where, and every refusal has its words.
func TestSafePlaceSetting(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	item := safePlaceItem(d)
	putSecret(t, d, "two", "here")
	h.put("two", "hub")
	if v, err := item.Get(); err != nil || v != "local" || !item.Shown() {
		t.Fatalf("%q %v", v, err)
	}
	if item.Free("here:two") || !strings.Contains(item.Label("hub"), "copied to your folder on the hub") {
		t.Fatal("a choice before the move, or a card without words")
	}
	h.set(func() { h.away = true })
	var said *settingsctl.Said
	if err := item.Set("hub"); !errors.As(err, &said) || !strings.Contains(said.Message, "does not answer") {
		t.Fatalf("%v", err)
	}
	h.set(func() { h.away = false })
	if err := item.Set("hub"); err != nil {
		t.Fatal(err)
	}
	if v, _ := item.Get(); v != "hub" {
		t.Fatal(v)
	}
	if state := strings.Join(item.State(), "\n"); !strings.Contains(state, "here:two or hub:two") {
		t.Fatalf("the state does not say how to choose: %s", state)
	}
	if !item.Free("here:two") || item.Free("here:nothing") || item.Free("theirs:two") {
		t.Fatal("the choices the setting takes")
	}
	if err := item.Set("hub:two"); err != nil || usedValue(t, d, "two") != "hub" {
		t.Fatal(err)
	}
	if err := item.Set("local"); err != nil {
		t.Fatal(err)
	}
	if v, _ := item.Get(); v != "local" {
		t.Fatal(v)
	}
}

// The page's route needs its session and its origin.
func TestSafePlaceIsThePersonsPage(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	r := httptest.NewRequest("POST", "http://machine.example"+platformAPI+"/safe-place", strings.NewReader(`{"to":"hub"}`))
	r.Header.Set("Origin", "http://elsewhere.example")
	if code, _ := serveJSON(t, safeMoveRoutes(d), r); code != http.StatusForbidden {
		t.Errorf("another origin: %d", code)
	}
	d.SessionOK = func(*http.Request) bool { return false }
	if code, _, _ := placeCall(t, d, "GET", ""); code != http.StatusUnauthorized {
		t.Errorf("no session: %d", code)
	}
	if _, err := os.Stat(personSafeFile(d.DataDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a choice was kept")
	}
}
