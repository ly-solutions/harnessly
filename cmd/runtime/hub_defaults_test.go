package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/peers"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

func fromDocument(value string, more ...func(*hubproto.MachineDefault)) hubproto.MachineDefault {
	d := hubproto.MachineDefault{Value: value, From: hubproto.FromInstallation, ApplyTo: hubproto.ApplyNew}
	for _, f := range more {
		f(&d)
	}
	return d
}

func toAll(d *hubproto.MachineDefault)  { d.ApplyTo = hubproto.ApplyAll }
func locked(d *hubproto.MachineDefault) { d.Locked = true }

func blockOf(defs map[string]hubproto.MachineDefault) *hubproto.InstallationBlock {
	return &hubproto.InstallationBlock{Source: "installation.yaml", DocumentHash: "3f9c1a2b", Defaults: defs}
}

// The order: the machine's line, the person, the installation on a machine it reaches, what a machine does by itself.
func TestWhatWinsOnAMachine(t *testing.T) {
	yes, no := true, false
	on := map[string]string{"safe": "hub", "memory": "on", "messages": "on", "profile": "on"}
	for _, key := range hubproto.MachineDefaultKeys {
		for _, c := range []struct {
			name      string
			def       *hubproto.MachineDefault
			f         defaultsFacts
			value     string
			from, why string
			applied   bool
			deviation bool
		}{
			{name: "no document and an old hub", value: builtinValue(key), from: fromBuiltin},
			{name: "a new machine", def: defOf(fromDocument(on[key])), f: defaultsFacts{Mark: true}, value: on[key], from: fromInstallation, applied: true},
			{name: "an older machine", def: defOf(fromDocument(on[key])), value: builtinValue(key), from: fromBuiltin, why: whyExisting},
			{name: "an older machine and applyTo all", def: defOf(fromDocument(on[key], toAll)), value: on[key], from: fromInstallation, applied: true},
			{name: "a line of the machine", def: defOf(fromDocument(on[key])), f: defaultsFacts{Mark: true, Lines: map[string]string{key: builtinValue(key)}},
				value: builtinValue(key), from: fromMachine, why: whyLine},
			{name: "a line over a locked value", def: defOf(fromDocument(on[key], locked)), f: defaultsFacts{Mark: true, Lines: map[string]string{key: builtinValue(key)}},
				value: builtinValue(key), from: fromMachine, why: whyLine, deviation: true},
			{name: "the same line as the locked value", def: defOf(fromDocument(on[key], locked)), f: defaultsFacts{Mark: true, Lines: map[string]string{key: on[key]}},
				value: on[key], from: fromMachine, why: whyLine},
			{name: "a line over a locked value that does not reach the machine", def: defOf(fromDocument(on[key], locked)), f: defaultsFacts{Lines: map[string]string{key: builtinValue(key)}},
				value: builtinValue(key), from: fromMachine, why: whyLine},
			{name: "refused by the operator", def: defOf(fromDocument(on[key])), f: defaultsFacts{Mark: true, Refuses: []string{key}},
				value: builtinValue(key), from: fromBuiltin, why: whyRefused},
			{name: "another one refused", def: defOf(fromDocument(on[key])), f: defaultsFacts{Mark: true, Refuses: []string{"none"}}, value: on[key], from: fromInstallation, applied: true},
			{name: "a locked value refused", def: defOf(fromDocument(on[key], locked)), f: defaultsFacts{Mark: true, Refuses: []string{key}},
				value: builtinValue(key), from: fromBuiltin, why: whyRefused, deviation: true},
		} {
			if c.def != nil {
				c.f.Block = blockOf(map[string]hubproto.MachineDefault{key: *c.def})
			}
			got := c.f.decide(key)
			if got.Value != c.value || got.From != c.from || got.Why != c.why || got.Applied != c.applied || got.Deviation != c.deviation {
				t.Errorf("%s, %s: %+v", key, c.name, got)
			}
		}
	}

	person := func(v string, d hubproto.MachineDefault) machineSetting {
		return defaultsFacts{Mark: true, Person: map[string]string{"profile": v}, Block: blockOf(map[string]hubproto.MachineDefault{"profile": d})}.decide("profile")
	}
	if got := person("off", fromDocument("on")); got.Value != "off" || got.From != fromPerson || got.Why != whyPerson {
		t.Errorf("the person's off: %+v", got)
	}
	if got := person("on", fromDocument("off")); got.Value != "on" || got.From != fromPerson {
		t.Errorf("the person's on: %+v", got)
	}
	if got := person("on", fromDocument("off", locked)); got.Value != "off" || !got.Applied {
		t.Errorf("a locked off is over the person: %+v", got)
	}

	messages := func(allow *hubproto.EnvAllow) machineSetting {
		return defaultsFacts{Mark: true, Allow: allow, Block: blockOf(map[string]hubproto.MachineDefault{"messages": fromDocument("on")})}.decide("messages")
	}
	for why, allow := range map[string]*hubproto.EnvAllow{
		"":             {Peers: &yes},
		whyPolicyOff:   {Peers: &no},
		whyPolicyUnset: {Peers: &no, Unmentioned: []string{"setup", "peers"}},
	} {
		if got := messages(allow); got.Why != why || got.Applied != (why == "") {
			t.Errorf("policy %q: %+v", why, got)
		}
	}
	if got := messages(nil); !got.Applied {
		t.Errorf("an agent that says nothing of the policy: %+v", got)
	}

	observe := defaultsFacts{Observe: true, Block: blockOf(map[string]hubproto.MachineDefault{"memory": fromDocument("on", toAll)})}
	if got := observe.decide("memory"); got.Applied || got.Why != whyObserve || got.NeedsLine != "AGENT_HUB_MEMORY" {
		t.Errorf("an observe link: %+v", got)
	}
	observe.Opted = map[string]bool{"memory": true}
	if got := observe.decide("memory"); !got.Applied {
		t.Errorf("an observe link whose operator let it through: %+v", got)
	}
}

func defOf(v hubproto.MachineDefault) *hubproto.MachineDefault { return &v }

func TestRefusalsAreRead(t *testing.T) {
	all := hubproto.MachineDefaultKeys
	for v, want := range map[string][]string{"": {}, "on": {}, "OFF": all, "-messages, -memory": {"messages", "memory"}} {
		if got, bad := parseRefuses(v); !slices.Equal(got, want) || len(bad) > 0 {
			t.Errorf("%q: %v %v", v, got, bad)
		}
	}
	for _, v := range []string{"-mesages", "memory", "-memory,all"} {
		if got, bad := parseRefuses(v); !slices.Equal(got, all) || len(bad) != 1 {
			t.Errorf("%q must refuse everything: %v %v", v, got, bad)
		}
	}
}

// loopbackAgent is the machine's agent on the loopback, in a hub that has memory, messages and a safe.
type loopbackAgent struct {
	dir     string
	secret  []byte
	memory  atomic.Int32 // the status /memory answers with
	pulls   atomic.Int32
	relayed atomic.Int32
	safe    sync.Map
	away    atomic.Bool
}

func newLoopbackAgent(t *testing.T, dir string) *loopbackAgent {
	t.Helper()
	a := &loopbackAgent{dir: dir, secret: []byte("0123456789abcdef0123456789abcdef")}
	a.memory.Store(200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		signed := func(audience string) bool {
			_, ok := agent.VerifiedAudience(a.secret, bearer, audience, time.Now())
			return ok
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/memory/") && signed(agent.MemoryRelayAudience):
			a.pulls.Add(1)
			w.WriteHeader(int(a.memory.Load()))
			_, _ = w.Write([]byte(`{"notes":[],"error":"the hub does not keep memory"}`))
		case r.URL.Path == "/peers/directory" && signed(agent.PeerRelayAudience):
			a.relayed.Add(1)
			_, _ = w.Write([]byte(`{"chats":[{"ref":"other/tab-1","title":"Other"}]}`))
		case r.URL.Path == agent.SafeRoute && r.Header.Get("x-agent-local-token") == "local":
			var req hubproto.SecretsRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			ans := agent.SafeAnswer{}
			switch {
			case a.away.Load():
				w.WriteHeader(502)
				_, _ = w.Write([]byte(`{"error":"no hub","reason":"unavailable"}`))
				return
			case req.Op == hubproto.SecretsWrite:
				a.safe.Store(req.Name, req.Data)
			case req.Op == hubproto.SecretsList:
				a.safe.Range(func(k, _ any) bool { ans.Names = append(ans.Names, k.(string)); return true })
			case req.Op == hubproto.SecretsRead:
				v, ok := a.safe.Load(req.Name)
				if !ok {
					w.WriteHeader(502)
					_, _ = w.Write([]byte(`{"error":"none","reason":"not-found"}`))
					return
				}
				ans.Data = v.(map[string]string)
			}
			_ = json.NewEncoder(w).Encode(ans)
		default:
			w.WriteHeader(403)
		}
	}))
	t.Cleanup(srv.Close)
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	a.write(t, "agent.json", fmt.Sprintf(`{"port":%s,"token":"local"}`, port))
	return a
}

func (a *loopbackAgent) write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(a.dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// machine writes machine.json as the version did that registered it.
func (a *loopbackAgent) machine(t *testing.T, isNew bool) {
	t.Helper()
	key := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	m := agent.MachineFile{MachineID: "abcdefghijklmnopqrst", HubURL: "https://hub.example.org", DialURL: "wss://hub.example.org/agent/v1",
		RuntimeBasePath: "/m/abcdefghijklmnopqrst", Profile: hubproto.ProfileDir, Ed25519: key, X25519: key, RegisteredAt: "2026-01-01T00:00:00Z", HubDefaults: isNew}
	raw, _ := json.Marshal(m)
	a.write(t, "machine.json", string(raw))
	if _, err := agent.LoadMachine(filepath.Join(a.dir, "machine.json")); err != nil {
		t.Fatal(err)
	}
}

func (a *loopbackAgent) list(t *testing.T, b *hubproto.InstallationBlock) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"rev": 1, "hash": "x", "items": []any{}, "installation": b})
	a.write(t, "environment.json", string(raw))
}

// hubBlock is what a hub without a document sends: auto, resolved.
func hubBlock() *hubproto.InstallationBlock {
	d := func(v string) hubproto.MachineDefault {
		return hubproto.MachineDefault{Value: v, From: hubproto.FromBuiltin, ApplyTo: hubproto.ApplyNew}
	}
	messages := d("on")
	messages.Approve = hubproto.ApproveOthers
	return &hubproto.InstallationBlock{Defaults: map[string]hubproto.MachineDefault{"safe": d("hub"), "memory": d("on"), "messages": messages, "profile": d("off")}}
}

// startedDefaults is the runtime's start as main does it, without lines of the environment that speak of these settings.
func startedDefaults(t *testing.T, dir string) *hubDefaults {
	t.Helper()
	for _, name := range append([]string{hubDefaultsEnv, "AGENT_MACHINE_FILE", "AGENT_HUB_OBSERVE_FILE"}, slicesOf(defaultsLines)...) {
		if _, ok := os.LookupEnv(name); ok {
			t.Setenv(name, "")
			os.Unsetenv(name)
		}
	}
	h := newHubDefaults(dir, machineFiles(dir), os.LookupEnv)
	h.apply()
	h.follow = followSafes
	machineDefaults.Store(h)
	t.Cleanup(func() { machineDefaults.Store(nil) })
	return h
}

func slicesOf(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func (a *loopbackAgent) deps() deps {
	return deps{Home: a.dir, DataDir: a.dir, Secret: a.secret, CLI: &gate.CLIToken{DataDir: a.dir, Headers: []string{"x-cli-token"}},
		SessionOK: func(*http.Request) bool { return true }}
}

// The whole point: in a hub with a safe, memory and messages a machine registered by this version uses them without a line
// in its environment; the same program on a machine registered before changes nothing. Both say why.
func TestANewMachineConnectsAndAnOldOneDoesNot(t *testing.T) {
	for _, isNew := range []bool{true, false} {
		t.Run(fmt.Sprintf("new=%v", isNew), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude"))
			a := newLoopbackAgent(t, dir)
			a.machine(t, isNew)
			a.list(t, hubBlock())
			before := os.Environ()
			startedDefaults(t, dir)
			d := a.deps()

			m := newMemoryService(d)
			if m.on() != isNew {
				t.Errorf("memory on: %v", m.on())
			}
			if isNew {
				if _, err := m.syncer.Client.Pull(context.Background(), "", []string{"git:example.org/acme/app"}); err != nil || a.pulls.Load() != 1 {
					t.Errorf("memory: %v, %d pulls", err, a.pulls.Load())
				}
			}

			p := newPeers(d, nil)
			_, errs := p.Directory(context.Background(), p.Self, true)
			if connected := a.relayed.Load() == 1 && !slices.Contains(errs, string(peers.RefuseNoRelay)); connected != isNew || p.Connected() != isNew {
				t.Errorf("messages: relayed %d, %v", a.relayed.Load(), errs)
			}
			approve := map[bool]peers.Approval{true: peers.ApproveOthers, false: peers.ApproveNone}[isNew]
			if got := p.Settings.Get(); got.Approve != approve || !got.Accept {
				t.Errorf("the settings of messages start at %+v", got)
			}

			sf := safeFor(d)
			if _, _, err := sf.store.Put("deploy", "v"); err != nil {
				t.Fatal(err)
			}
			if _, onHub := a.safe.Load("deploy"); onHub != isNew || sf.store.Local.Has("deploy") == isNew || (sf.at().Mode == safeModeHub) != isNew {
				t.Errorf("the safe: on the hub %v, mode %s", onHub, sf.at().Mode)
			}
			if profileMode(dir) {
				t.Error("the profile is on by nobody's word")
			}

			why, from := "", fromAuto
			if !isNew {
				why, from = whyExisting, fromBuiltin
			}
			r := httptest.NewRecorder()
			for _, rt := range machineCheckRoutes(d, nil) {
				if q := httptest.NewRequest("GET", platformAPI+"/machine/config", nil); rt.Match(q) {
					rt.Handler.ServeHTTP(r, q)
				}
			}
			var st defaultsState
			if err := json.Unmarshal(r.Body.Bytes(), &st); err != nil || st.New != isNew || !st.Linked {
				t.Fatalf("%v %s", err, r.Body)
			}
			for _, key := range []string{"safe", "memory", "messages"} {
				if s := st.of(key); s.Applied != isNew || s.Why != why || s.From != from || s.Line {
					t.Errorf("explained: %+v", s)
				}
			}
			if strings.Contains(r.Body.String(), "local\"token") || strings.Contains(r.Body.String(), "127.0.0.1") {
				t.Errorf("the answer names more than the settings: %s", r.Body)
			}
			if after := os.Environ(); !slices.Equal(before, after) {
				t.Error("the process's environment changed")
			}
		})
	}
}

func TestAMachineWithoutTheHubsWordIsAsBefore(t *testing.T) {
	dir := t.TempDir()
	a := newLoopbackAgent(t, dir)
	d := a.deps()
	h := startedDefaults(t, dir) // no machine.json at all
	check := func(what string) {
		t.Helper()
		if newMemoryService(d).on() || newPeers(d, nil).Connected() || newPeers(d, nil).Settings.Get().Approve != peers.ApproveNone || wantedSafe() != safeModeLocal || profileMode(dir) {
			t.Errorf("%s: something is on", what)
		}
	}
	check("no hub")
	a.machine(t, true)
	h.apply()
	check("a hub that sends no settings")
}

// The hub's list may come and change while the runtime works. A hub that is away, a list that cannot be read and an
// agent that is gone change nothing.
func TestTheSafeFollowsTheInstallationNotTheOutages(t *testing.T) {
	dir := t.TempDir()
	a := newLoopbackAgent(t, dir)
	a.machine(t, true)
	h := startedDefaults(t, dir)
	d := a.deps()
	sf := safeFor(d)
	conns, accounts := connectionsFor(d), accountSyncFor(d)
	follows := func(want bool, when string) {
		t.Helper()
		if conns.Following() != want || accounts.shared.Following() != want || accounts.on() != want || (connSyncView(d, conns) != nil) != want ||
			mcpFor(d).Following() != want || (mcpSyncView(d, mcpFor(d)) != nil) != want {
			t.Errorf("%s: the connections follow %v, the accounts %v", when, conns.Following(), accounts.on())
		}
	}
	follows(false, "before the list")
	store := sf.store // a holder from the start, as the connections and the providers are
	if _, _, err := store.Put("early", "here"); err != nil || !store.Local.Has("early") {
		t.Fatalf("before the list: %v", err)
	}

	a.list(t, hubBlock())
	if !h.apply() || sf.at().Mode != safeModeHub {
		t.Fatal("the list did not switch the safe")
	}
	follows(true, "with the hub's safe")
	if _, up := a.safe.Load("early"); up {
		t.Error("a secret of the machine went to the hub by itself")
	}
	if _, _, err := store.Put("late", "there"); err != nil || store.Local.Has("late") {
		t.Errorf("a new secret: %v", err)
	}

	a.away.Store(true)
	h.apply()
	a.write(t, "environment.json", `{"rev":2,"installa`)
	h.apply()
	if sf.at().Mode != safeModeHub {
		t.Fatal("an outage or a torn file led back to the local file")
	}
	if v, err := store.Reveal([]string{"early"}, secrets.Use{}); err != nil || v["early"] != "here" {
		t.Errorf("the machine's own secret during the outage: %v", err)
	}
	if _, _, err := store.Put("never", "x"); secrets.ReasonOf(err) != secrets.ReasonUnavailable || store.Local.Has("never") {
		t.Errorf("a new secret during the outage: %v", err)
	}
	views, where, err := sf.list()
	if err != nil || where.Error == "" || len(views) == 0 || views[0].Where != secrets.WhereLocal {
		t.Errorf("the list during the outage: %+v %+v %v", views, where, err)
	}
	a.away.Store(false)

	// Only another word of the installation moves it back.
	b := hubBlock()
	b.Defaults["safe"] = hubproto.MachineDefault{Value: "local", From: hubproto.FromInstallation, ApplyTo: hubproto.ApplyNew}
	a.list(t, b)
	h.apply()
	if sf.at().Mode != safeModeLocal || !store.Has("early") || store.Has("late") {
		t.Errorf("back by the installation's word: %s", sf.at().Mode)
	}
	follows(false, "back in the file")
}

// Memory comes and goes with the installation's word while the runtime works; the person's switch stands under it, and a
// locked one leaves nothing to switch.
func TestTheMemoryFollowsTheInstallationAndThenThePerson(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	dir := t.TempDir()
	a := newLoopbackAgent(t, dir)
	a.machine(t, true)
	h := startedDefaults(t, dir)
	m := newMemoryService(a.deps())
	if m.served() || m.on() {
		t.Fatal("on before the list")
	}
	a.list(t, hubBlock())
	h.apply()
	if !m.served() || !m.on() {
		t.Fatal("the list did not turn it on")
	}
	if err := m.turn(false); err != nil || m.on() || !m.served() {
		t.Fatalf("the person's no: %v", err)
	}
	b := hubBlock()
	b.Defaults["memory"] = hubproto.MachineDefault{Value: "on", From: hubproto.FromInstallation, ApplyTo: hubproto.ApplyAll, Locked: true}
	a.list(t, b)
	h.apply()
	if !m.on() || m.turn(false) == nil {
		t.Error("a locked memory was switched off")
	}
}

// A line of the machine keeps the safe where the operator put it.
func TestALineKeepsTheSafe(t *testing.T) {
	dir := t.TempDir()
	a := newLoopbackAgent(t, dir)
	a.machine(t, true)
	a.list(t, hubBlock())
	startedDefaults(t, dir)
	t.Setenv("RUNTIME_SECRETS_MODE", "local")
	h := newHubDefaults(dir, machineFiles(dir), os.LookupEnv)
	h.apply()
	machineDefaults.Store(h)
	sf := safeFor(a.deps())
	if followSafes(); sf.at().Mode != safeModeLocal || h.setting("safe").From != fromMachine {
		t.Errorf("%+v", h.setting("safe"))
	}
}

func TestMemoryIsNotAskedAgainOfAHubWithoutIt(t *testing.T) {
	dir := t.TempDir()
	a := newLoopbackAgent(t, dir)
	a.machine(t, true)
	a.list(t, hubBlock())
	startedDefaults(t, dir)
	a.memory.Store(501)
	now := time.Unix(1000, 0)
	r := &memoryLink{dataDir: dir, secret: a.secret, now: func() time.Time { return now }}
	for range 3 {
		_, _ = r.Pull(context.Background(), "", []string{"p"})
	}
	if a.pulls.Load() != 1 || !r.paused() {
		t.Errorf("asked %d times", a.pulls.Load())
	}
	now = now.Add(notServedFor + time.Second)
	a.memory.Store(200)
	if _, err := r.Pull(context.Background(), "", []string{"p"}); err != nil || r.paused() {
		t.Errorf("later: %v", err)
	}
	// The operator's address is asked every time, as before.
	line := &memoryLink{line: agent.LocalURL(dir, "/memory"), secret: a.secret, now: func() time.Time { return now }}
	a.memory.Store(501)
	a.pulls.Store(0)
	for range 2 {
		_, _ = line.Pull(context.Background(), "", []string{"p"})
	}
	if a.pulls.Load() != 2 {
		t.Errorf("the line's address was asked %d times", a.pulls.Load())
	}
	// A hub that does not answer is not one without memory.
	a.memory.Store(503)
	_, _ = r.Pull(context.Background(), "", []string{"p"})
	if r.paused() {
		t.Error("an outage is remembered as «no memory»")
	}
}

func TestMessagesStart(t *testing.T) {
	dir := t.TempDir()
	a := newLoopbackAgent(t, dir)
	a.machine(t, true)
	a.list(t, hubBlock())
	h := startedDefaults(t, dir)
	p := newPeers(a.deps(), nil)
	saved := peers.Defaults()
	if _, err := p.Settings.Put(saved); err != nil || p.Settings.Get().Approve != peers.ApproveNone {
		t.Errorf("a saved file always wins: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "v2", "peers.json")); err != nil {
		t.Fatal(err)
	}
	b := hubBlock()
	b.Source, b.DocumentHash = "installation.yaml", "3f9c1a2b"
	b.Defaults["messages"] = hubproto.MachineDefault{Value: "off", From: hubproto.FromInstallation, ApplyTo: hubproto.ApplyNew, Approve: hubproto.ApproveOthers}
	a.list(t, b)
	h.apply()
	if p.Connected() || p.Settings.Get().Accept {
		t.Error("a document that turns the messages off leaves the way in open")
	}
	// The operator's own relay keeps the settings of always.
	t.Setenv("RUNTIME_PEER_RELAY_URL", "http://127.0.0.1:1/peers")
	if own := newPeers(a.deps(), nil); !own.Connected() || !reflectEqualSettings(own.Settings.Get(), peers.Defaults()) {
		t.Errorf("a machine with its own line: %+v", own.Settings.Get())
	}
}

func reflectEqualSettings(a, b peers.Settings) bool { return sameJSONValue(a, b) }

func TestTheProfileFollowsTheInstallationUntilThePersonChooses(t *testing.T) {
	dir := t.TempDir()
	a := newLoopbackAgent(t, dir)
	a.machine(t, true)
	h := startedDefaults(t, dir)
	set := func(d hubproto.MachineDefault) {
		b := hubBlock()
		b.Source, b.DocumentHash = "installation.yaml", "3f9c1a2b"
		b.Defaults["profile"] = d
		a.list(t, b)
		h.apply()
	}
	set(fromDocument("on"))
	if !profileMode(dir) {
		t.Error("the installation's on")
	}
	if err := profileItem(dir).Set("off"); err != nil || profileMode(dir) {
		t.Error("the person's off")
	}
	if err := profileItem(dir).Set("on"); err != nil || !profileMode(dir) {
		t.Error("the person's on")
	}
	set(fromDocument("off", locked))
	if profileMode(dir) || !profileLockedOff(h.setting("profile")) {
		t.Error("a locked off")
	}
	t.Setenv("RUNTIME_PROFILE_SYNC", "hub")
	if !profileMode(dir) {
		t.Error("the machine's line is over it")
	}
}

func TestInstallationChecks(t *testing.T) {
	dir := t.TempDir()
	a := newLoopbackAgent(t, dir)
	a.machine(t, true)
	policy := filepath.Join(dir, "policy.toml")
	a.write(t, "policy.toml", "terminal = true")
	ids := func(allow string, block *hubproto.InstallationBlock) map[string]machineCheck {
		t.Helper()
		a.write(t, hubproto.EnvAllowFile, allow)
		a.list(t, block)
		h := startedDefaults(t, dir)
		out := map[string]machineCheck{}
		for _, c := range defaultsChecks(h.state.Load()) {
			out[c.ID] = c
		}
		return out
	}
	unset := fmt.Sprintf(`{"setup":true,"at":1,"peers":false,"unmentioned":["peers"],"policyFile":%q}`, policy)
	c, ok := ids(unset, hubBlock())["installation_peers_off"]
	if !ok || c.OK || c.Fixable || c.FixCommand != `printf '\npeers = true\n' >> '`+policy+`'` {
		t.Errorf("a policy that does not know peers: %+v", c)
	}
	if c := appendLineCommand("/nonexistent/policy.toml", "peers = true"); !strings.Contains(c, "sudo tee -a '/nonexistent/policy.toml'") {
		t.Errorf("a file of root: %s", c)
	}
	if got := ids(`{"setup":true,"at":1,"peers":false}`, hubBlock()); len(got) != 0 {
		t.Errorf("`peers = false` is an answer: %+v", got)
	}
	off := hubBlock()
	off.Defaults["messages"] = hubproto.MachineDefault{Value: "off", From: hubproto.FromBuiltin, ApplyTo: hubproto.ApplyNew, Reason: hubproto.ReasonNotServed}
	if got := ids(unset, off); len(got) != 0 {
		t.Errorf("messages nobody wants: %+v", got)
	}

	lock := blockOf(map[string]hubproto.MachineDefault{"safe": fromDocument("hub", locked), "memory": fromDocument("on")})
	a.list(t, lock)
	vars := map[string]string{"RUNTIME_SECRETS_MODE": "local", hubDefaultsEnv: "-memory"}
	h := newHubDefaults(dir, machineFiles(dir), func(k string) (string, bool) { v, ok := vars[k]; return v, ok })
	h.apply()
	got := defaultsChecks(h.state.Load())
	if len(got) != 1 || got[0].ID != "installation_deviation" || got[0].Title != "installation.yaml" || got[0].Detail != "machines.safe: hub, local (RUNTIME_SECRETS_MODE)" {
		t.Errorf("a locked value and a line of the machine: %+v", got)
	}
}
