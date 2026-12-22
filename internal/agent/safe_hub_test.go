package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// hubMachine is the machine.json of an agent hubtest registered.
func hubMachine(s *hubtest.Stack, m *hubtest.Agent) *MachineFile {
	return &MachineFile{
		MachineID: m.MachineID, HubURL: s.URL, DialURL: "ws" + strings.TrimPrefix(s.URL, "http") + "/agent/v1",
		Ed25519: base64.StdEncoding.EncodeToString(m.Priv.Seed()), X25519: base64.StdEncoding.EncodeToString(m.Enc.Bytes()),
	}
}

// runtimeSafe is the safe the runtime of a machine builds in hub mode, over a loopback agent that dials the hub as mf.
func runtimeSafe(t *testing.T, mf *MachineFile) *secrets.Remote {
	t.Helper()
	return runtimeSafeOf(t, Config{Machine: mf})
}

// runtimeSafeOf is runtimeSafe over an agent with this configuration.
func runtimeSafeOf(t *testing.T, cfg Config) *secrets.Remote {
	t.Helper()
	return runtimeSafeWith(t, &Agent{cfg: cfg})
}

// runtimeSafeWith is runtimeSafe over this agent.
func runtimeSafeWith(t *testing.T, a *Agent) *secrets.Remote {
	t.Helper()
	a.cfg.LocalTokenHeader, a.localToken = "x-agent-local-token", "local"
	srv := httptest.NewServer(http.HandlerFunc(a.handler))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	data := t.TempDir()
	info, _ := json.Marshal(map[string]string{"port": u.Port(), "token": "local"})
	if err := os.WriteFile(filepath.Join(data, "agent.json"), info, 0o600); err != nil {
		t.Fatal(err)
	}
	r := secrets.NewRemote(LocalSafe{DataDir: data}, SafeOwnFolder, t.TempDir())
	r.RefPrefixes = []string{"*"}
	return r
}

// whose is the tag of the machine's owner, "" for a machine the hub does not answer.
func whose(r *secrets.Remote) string {
	o, _ := r.Who()
	return o.Person
}

func hubWithSafe(t *testing.T, kv secrets.KV, flags string) *hubtest.Stack {
	return hubtest.New(t, hubtest.Env("HUB_FEATURES_FORCE", flags), hubtest.WithOptions(func(o *api.Options) { o.SafeKV = kv }))
}

func TestHubSafeEndToEnd(t *testing.T) {
	kv := secretstest.New()
	kv.Data["shared/ci/deploy"] = map[string]string{"key": "ci-key"}
	kv.Data["other/x"] = map[string]string{"key": "no"}
	s := hubWithSafe(t, kv, "secrets.vault")
	s.Hub.Safe.RefPrefixes = []string{"shared"}

	alice := s.SignIn("alice@example.com")
	aid, _ := alice.NewSpace("Acme")
	am := alice.Machine(aid, nil)
	bob := s.SignIn("bob@example.com")
	bid, _ := bob.NewSpace("Beta")
	bm := bob.Machine(bid, nil)

	safe := runtimeSafe(t, hubMachine(s, am))
	if _, created, err := safe.Put("gh-token", "alice-value"); err != nil || !created {
		t.Fatalf("put: %v %v", created, err)
	}
	// The value lies in the owner's folder the hub chose, under the owner's id, not where the machine asked.
	var owner string
	for p := range kv.Data {
		if rest, ok := strings.CutPrefix(p, "harnessly/users/"); ok && strings.HasSuffix(rest, "/gh-token") {
			owner = strings.TrimSuffix(rest, "/gh-token")
		}
	}
	if owner == "" || kv.Data["harnessly/users/"+owner+"/gh-token"]["value"] != "alice-value" {
		t.Fatalf("stored at %v", kv.Data)
	}
	views, err := safe.List()
	if err != nil || len(views) != 1 || views[0].Name != "gh-token" {
		t.Fatalf("list: %+v %v", views, err)
	}
	for range 3 { // a runtime reads its secrets again and again in the background
		values, err := safe.Reveal([]string{"gh-token"}, secrets.Use{})
		if err != nil || values["gh-token"] != "alice-value" {
			t.Fatalf("reveal: %v", err)
		}
	}
	big := strings.Repeat("b", secrets.MaxValue)
	if _, _, err := safe.Put("big", big); err != nil {
		t.Fatalf("a value of the largest size: %v", err)
	}
	if values, err := safe.Reveal([]string{"big"}, secrets.Use{}); err != nil || values["big"] != big {
		t.Fatalf("reveal big: %v", err)
	}
	if v, err := safe.ReadRef("shared/ci/deploy", "key"); err != nil || v != "ci-key" {
		t.Fatalf("ref: %q %v", v, err)
	}
	for _, p := range []string{"other/x", "harnessly/users/" + owner + "/gh-token"} {
		if _, err := safe.ReadRef(p, "value"); secrets.ReasonOf(err) != secrets.ReasonDenied {
			t.Fatalf("ref %s: %v", p, err)
		}
	}

	// Bob's machine sees a folder of its own: Alice's secret is not there.
	bobs := runtimeSafe(t, hubMachine(s, bm))
	if views, err := bobs.List(); err != nil || len(views) != 0 {
		t.Fatalf("bob's list: %+v %v", views, err)
	}
	if _, err := bobs.Reveal([]string{"gh-token"}, secrets.Use{}); err == nil {
		t.Fatal("bob read alice's secret")
	}

	if err := safe.Remove("gh-token"); err != nil {
		t.Fatal(err)
	}
	if _, ok := kv.Data["harnessly/users/"+owner+"/gh-token"]; ok {
		t.Fatal("not removed")
	}

	// The journal says who did what to which secret, never a value.
	events, err := s.DB.S().Audit(context.Background(), store.AuditFilter{SpaceID: aid, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	seen, reads := map[string]bool{}, 0
	for _, e := range events {
		if e.Action == "secret.read" && e.TargetID == "gh-token" && strings.Contains(e.After, `"outcome":"ok"`) {
			reads++
		}
		if strings.Contains(e.After, "alice-value") || strings.Contains(e.Before, "alice-value") {
			t.Fatalf("a value in the journal: %+v", e)
		}
		if e.TargetKind == "secret" {
			seen[e.Action+":"+e.TargetID] = true
		}
	}
	for _, want := range []string{"secret.write:gh-token", "secret.read:gh-token", "secret.ref:shared/ci/deploy", "secret.delete:gh-token"} {
		if !seen[want] {
			t.Errorf("journal lacks %s: %v", want, seen)
		}
	}
	if reads != 1 {
		t.Errorf("%d lines for the same machine reading the same secret, want 1", reads)
	}
	if strings.Contains(s.Logs.String(), "alice-value") {
		t.Fatal("a value in the hub's log")
	}
}

func TestHubSafeRefusesWithoutFlagOrProof(t *testing.T) {
	kv := secretstest.New()
	s := hubWithSafe(t, kv, "")
	owner := s.SignIn("owner@example.com")
	id, _ := owner.NewSpace("Acme")
	m := owner.Machine(id, nil)
	mf := hubMachine(s, m)
	ctx := context.Background()

	// The flag is off: the safe is not there, and nothing is written.
	if _, err := RequestSafe(ctx, mf, nil, s.Clock.Now(), hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "n", Data: map[string]string{"value": "v"}}); secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Fatalf("flag off: %v", err)
	}
	if len(kv.Data) != 0 {
		t.Fatalf("written with the flag off: %v", kv.Data)
	}

	s2 := hubWithSafe(t, kv, "secrets.vault")
	o2 := s2.SignIn("owner@example.com")
	id2, _ := o2.NewSpace("Acme")
	m2 := o2.Machine(id2, nil)
	host, _ := hubproto.DialHost(s2.Cfg.AgentURL)
	post := func(auth string, body []byte) int {
		req, _ := http.NewRequest(http.MethodPost, s2.URL+hubproto.SecretsPath, strings.NewReader(string(body)))
		req.Header.Set("Authorization", auth)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	body := []byte(`{"op":"list"}`)
	dial, _ := hubproto.SignDial(m2.Priv, m2.MachineID, s2.Clock.Now(), host)
	if code := post(dial, body); code != http.StatusUnauthorized {
		t.Fatalf("a dial signature: %d", code)
	}
	auth, _ := hubproto.SignSecrets(m2.Priv, m2.MachineID, s2.Clock.Now(), host, body)
	if code := post(auth, []byte(`{"op":"read","name":"gh-token"}`)); code != http.StatusUnauthorized {
		t.Fatalf("a signature over another body: %d", code)
	}
	auth, _ = hubproto.SignSecrets(m2.Priv, m2.MachineID, s2.Clock.Now(), host, body)
	if code := post(auth, body); code != http.StatusOK {
		t.Fatalf("good: %d", code)
	}
	if code := post(auth, body); code != http.StatusUnauthorized {
		t.Fatalf("replayed: %d", code)
	}
	// Another machine's key does not speak for this one.
	auth, _ = hubproto.SignSecrets(m.Priv, m2.MachineID, s2.Clock.Now(), host, body)
	if code := post(auth, body); code != http.StatusUnauthorized {
		t.Fatalf("a foreign key: %d", code)
	}
}

// A closed cluster's machine whose hub only observes it keeps its safe at home, unless its operator opts in.
func TestHubSafeOnObserveLinkOnlyWhenOptedIn(t *testing.T) {
	kv := secretstest.New()
	s := hubWithSafe(t, kv, "secrets.vault")
	alice := s.SignIn("alice@example.com")
	aid, _ := alice.NewSpace("Acme")
	mf := hubMachine(s, alice.Machine(aid, nil))

	closed := runtimeSafeOf(t, Config{ObserveMachine: mf})
	if _, _, err := closed.Put("gh-token", "v"); secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Fatalf("an observe link without AGENT_HUB_SAFE=on: %v", err)
	}
	if len(kv.Data) != 0 {
		t.Fatalf("written without the opt-in: %v", kv.Data)
	}
	opted := runtimeSafeOf(t, Config{ObserveMachine: mf, ObserveSafe: true})
	if _, created, err := opted.Put("gh-token", "observed-value"); err != nil || !created {
		t.Fatalf("put over the observe link: %v %v", created, err)
	}
	if v, err := opted.Reveal([]string{"gh-token"}, secrets.Use{}); err != nil || v["gh-token"] != "observed-value" {
		t.Fatalf("reveal over the observe link: %q %v", v, err)
	}
}

// The person's two lists are on with no row, behind their switches, in the owner's folder, and never among the
// person's secrets.
func TestHubSafeKeepsThePersonsListsBehindTheirSwitches(t *testing.T) {
	kv := secretstest.New()
	s := hubWithSafe(t, kv, "secrets.vault")
	alice := s.SignIn("alice@example.com")
	aid, _ := alice.NewSpace("Acme")
	firstAgent := alice.Machine(aid, nil)
	first := runtimeSafe(t, hubMachine(s, firstAgent))
	second := runtimeSafe(t, hubMachine(s, alice.Machine(aid, nil)))
	bob := s.SignIn("bob@example.com")
	bid, _ := bob.NewSpace("Beta")
	bobs := runtimeSafe(t, hubMachine(s, bob.Machine(bid, nil)))

	records := map[string]string{secrets.SysConnections: `{"version":1}`, secrets.SysProviders: `{"version":2,"accounts":[]}`, secrets.SysMCP: `{"version":1,"servers":[]}`}
	for name, value := range records {
		if err := first.WriteSys(whose(first), name, value); err != nil {
			t.Fatalf("%s with no row: %v", name, err)
		}
		if v, err := second.ReadSys(whose(second), name); err != nil || v != value {
			t.Fatalf("%s on the second machine of the person: %q %v", name, v, err)
		}
		if _, err := bobs.ReadSys(whose(bobs), name); secrets.ReasonOf(err) != secrets.ReasonNotFound {
			t.Fatalf("%s on another person's machine: %v", name, err)
		}
	}
	if views, err := first.List(); err != nil || len(views) != 0 {
		t.Fatalf("a list among the person's secrets: %+v %v", views, err)
	}
	if _, err := first.ReadSys(whose(first), "sys/other"); secrets.ReasonOf(err) != secrets.ReasonBadName {
		t.Fatalf("another record: %v", err)
	}

	ctx := context.Background()
	set := func(feature, person, machine string, on bool) {
		t.Helper()
		if err := s.Hub.Switches.Set(ctx, feature, person, machine, on, "", "test"); err != nil {
			t.Fatal(err)
		}
	}
	says := func(when string, connections, providers, mcp bool) {
		t.Helper()
		for name, want := range map[string]bool{secrets.SysConnections: connections, secrets.SysProviders: providers, secrets.SysMCP: mcp} {
			_, err := first.ReadSys(whose(first), name)
			werr := first.WriteSys(whose(first), name, records[name])
			if want && (err != nil || werr != nil) {
				t.Errorf("%s: %s: %v %v", when, name, err, werr)
			}
			if !want && (SafeCode(err) != SafeRecordOff || secrets.ReasonOf(werr) != secrets.ReasonDenied) {
				t.Errorf("%s: %s is not refused: %v %v", when, name, err, werr)
			}
		}
	}
	for _, scope := range [][2]string{{"*", "*"}, {"alice@example.com", "*"}, {"*", firstAgent.MachineID}} {
		set("providers-shared", scope[0], scope[1], false)
		says("providers-shared off for "+scope[0]+" "+scope[1], true, false, true)
		if err := s.Hub.Switches.Remove(ctx, "providers-shared", scope[0], scope[1]); err != nil {
			t.Fatal(err)
		}
		set("mcp-shared", scope[0], scope[1], false)
		says("mcp-shared off for "+scope[0]+" "+scope[1], true, true, false)
		if err := s.Hub.Switches.Remove(ctx, "mcp-shared", scope[0], scope[1]); err != nil {
			t.Fatal(err)
		}
		// A row of before the accounts had a switch of their own turned both lists off, and still does.
		set("connections-shared", scope[0], scope[1], false)
		says("connections-shared off for "+scope[0]+" "+scope[1], false, false, false)
		if err := s.Hub.Switches.Remove(ctx, "connections-shared", scope[0], scope[1]); err != nil {
			t.Fatal(err)
		}
	}
	says("no rows again", true, true, true)

	// A look at a list is no line of the journal; a change of one and a refused look are.
	events, err := s.DB.S().Audit(ctx, store.AuditFilter{SpaceID: aid, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	for _, e := range events {
		if e.TargetID != secrets.SysProviders {
			continue
		}
		ok := strings.Contains(e.After, `"outcome":"ok"`)
		if e.Action == "secret.read" && ok {
			t.Fatalf("a look at the list in the journal: %+v", e)
		}
		if e.Action == "secret.write" && ok {
			writes++
		}
	}
	if writes == 0 {
		t.Fatal("a change of the list is not in the journal")
	}

	// Without the safe the answer is that there is none, whatever the switches say.
	off := hubWithSafe(t, kv, "")
	carol := off.SignIn("carol@example.com")
	cid, _ := carol.NewSpace("Acme")
	none := runtimeSafe(t, hubMachine(off, carol.Machine(cid, nil)))
	if _, err := none.ReadSys(whose(none), secrets.SysProviders); SafeCode(err) != SafeNotEnabled || secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Fatalf("without the safe: %v", err)
	}
	if _, err := none.Who(); SafeCode(err) != SafeNotEnabled {
		t.Fatalf("who without the safe: %v", err)
	}
}

// Only a machine its person has gets their lists, and is told whose it is.
func TestHubSafeSaysWhoseMachineItIs(t *testing.T) {
	kv := secretstest.New()
	s := hubWithSafe(t, kv, "secrets.vault")
	ctx := context.Background()
	admin, alice, bob := s.SignIn("admin@example.com"), s.SignIn("alice@example.com"), s.SignIn("bob@example.com")
	space, _ := admin.NewSpace("Acme")
	admin.Join(space, alice)
	admin.Join(space, bob)
	st := s.DB.S()
	refused := func(what string, r *secrets.Remote, code string) {
		t.Helper()
		if o, err := r.Who(); err == nil || o.Person != "" || secrets.ReasonOf(err) != secrets.ReasonDenied || code != "" && SafeCode(err) != code {
			t.Errorf("%s: who: %+v %v", what, o, err)
		}
		if _, err := r.ReadSys(whose(r), secrets.SysProviders); secrets.ReasonOf(err) != secrets.ReasonDenied {
			t.Errorf("%s: read: %v", what, err)
		}
		if err := r.WriteSys(whose(r), secrets.SysProviders, "{}"); secrets.ReasonOf(err) != secrets.ReasonDenied {
			t.Errorf("%s: write: %v", what, err)
		}
	}

	m1, m2 := alice.Machine(space, nil), alice.Machine(space, nil)
	one, two := runtimeSafe(t, hubMachine(s, m1)), runtimeSafe(t, hubMachine(s, m2))
	if err := one.WriteSys(whose(one), secrets.SysProviders, `{"version":2}`); err != nil {
		t.Fatal(err)
	}
	a, err := one.Who()
	if err != nil || a.Person == "" || a.Handed || strings.Contains(a.Person, alice.ID) || strings.Contains(a.Person, "alice") {
		t.Fatalf("who: %+v %v", a, err)
	}
	if b, err := two.Who(); err != nil || b != a {
		t.Fatalf("the same person on another machine: %+v %v", b, err)
	}
	bobs := runtimeSafe(t, hubMachine(s, bob.Machine(space, nil)))
	if b, err := bobs.Who(); err != nil || b.Person == a.Person {
		t.Fatalf("another person: %+v %v", b, err)
	}
	if _, err := bobs.ReadSys(whose(bobs), secrets.SysProviders); secrets.ReasonOf(err) != secrets.ReasonNotFound {
		t.Fatalf("another person's machine reads the list: %v", err)
	}

	// Handed over: nothing until the new owner accepts it, and then it says that it was.
	if err := st.SetMachineOwner(ctx, m2.MachineID, bob.ID); err != nil {
		t.Fatal(err)
	}
	refused("handed over and not accepted", two, SafeRelink)
	if ok, err := st.AcceptMachineKeys(ctx, m2.MachineID, bob.ID); err != nil || !ok {
		t.Fatalf("accept: %v %v", ok, err)
	}
	if b, err := two.Who(); err != nil || !b.Handed || b.Person == a.Person {
		t.Fatalf("handed over and accepted: %+v %v", b, err)
	}

	// Switched off, revoked, and one whose owner's account is off.
	now := s.Clock.Now()
	if err := st.SetMachineDisabled(ctx, m2.MachineID, &now); err != nil {
		t.Fatal(err)
	}
	refused("switched off", two, "")
	m3 := alice.Machine(space, nil)
	three := runtimeSafe(t, hubMachine(s, m3))
	if _, err := st.RevokeMachine(ctx, m3.MachineID, now); err != nil {
		t.Fatal(err)
	}
	refused("revoked", three, "")
	if _, err := st.DisableUser(ctx, alice.ID, now); err != nil {
		t.Fatal(err)
	}
	refused("the owner is switched off", one, SafeOwnerOff)
	for path, data := range kv.Data {
		if strings.Contains(path, "sys/providers") && data["value"] != `{"version":2}` {
			t.Errorf("a refused machine changed %s", path)
		}
	}
}

// The machine's own word comes before anything reaches the hub: the kill switch, keys = false and a broken policy file
// refuse the person's lists, while a secret asked for by name is given as before.
func TestHubSafeAsksThePolicyBeforeAPersonsList(t *testing.T) {
	kv := secretstest.New()
	s := hubWithSafe(t, kv, "secrets.vault")
	alice := s.SignIn("alice@example.com")
	aid, _ := alice.NewSpace("Acme")
	kv.Data["harnessly/users/"+alice.ID+"/gh-token"] = map[string]string{"value": "v"}
	for _, observe := range []bool{false, true} {
		dir := t.TempDir()
		policy := newTrustedStore(filepath.Join(dir, "policy.toml"), dir)
		r := runtimeSafeWith(t, &Agent{cfg: Config{Machine: hubMachine(s, alice.Machine(aid, nil))}, hub: &hub{policy: policy, observe: observe}})
		look := func(when, code string) {
			t.Helper()
			delete(kv.Data, "harnessly/users/"+alice.ID+"/sys/providers")
			before := len(kv.Data)
			for name, err := range map[string]error{"read": func() error { _, err := r.ReadSys(whose(r), secrets.SysProviders); return err }(),
				"write": r.WriteSys(whose(r), secrets.SysProviders, "{}")} {
				if code == "" && err != nil && secrets.ReasonOf(err) != secrets.ReasonNotFound {
					t.Errorf("observe=%v %s: %s: %v", observe, when, name, err)
				}
				if code != "" && (SafeCode(err) != code || secrets.ReasonOf(err) != secrets.ReasonDenied) {
					t.Errorf("observe=%v %s: %s is not refused: %v", observe, when, name, err)
				}
			}
			if code != "" && len(kv.Data) != before {
				t.Errorf("observe=%v %s: the hub got it", observe, when)
			}
			if got, err := r.Reveal([]string{"gh-token"}, secrets.Use{}); err != nil || got["gh-token"] != "v" {
				t.Errorf("observe=%v %s: an ordinary secret: %v", observe, when, err)
			}
			if _, err := r.Who(); err != nil {
				t.Errorf("observe=%v %s: who: %v", observe, when, err)
			}
		}
		unlessObserve := func(code string) string {
			if observe {
				return ""
			}
			return code
		}
		write := func(name, body string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			policy.Reload(true)
		}
		write("policy.toml", "keys = false\n")
		look("keys = false", unlessObserve(SafePolicy))
		write("policy.toml", "this is no policy = = \n")
		look("a broken policy", unlessObserve(SafePolicy))
		write("policy.toml", "keys = true\n")
		look("keys allowed", "")
		write("disabled", "")
		look("the kill switch", SafeKillSwitch)
	}
}

// One machine of a person at a time changes a secret under its lease, whatever the clock and the other machine do.
func TestHubSafeLeases(t *testing.T) {
	kv := secretstest.New()
	s := hubWithSafe(t, kv, "secrets.vault")
	alice := s.SignIn("alice@example.com")
	aid, _ := alice.NewSpace("Acme")
	a := runtimeSafe(t, hubMachine(s, alice.Machine(aid, nil)))
	b := runtimeSafe(t, hubMachine(s, alice.Machine(aid, nil)))
	bob := s.SignIn("bob@example.com")
	bid, _ := bob.NewSpace("Beta")
	bobs := runtimeSafe(t, hubMachine(s, bob.Machine(bid, nil)))
	const name, one, two, three = "mcp-m0123456789ab", "holder-one-000000", "holder-two-000000", "holder-three-0000"
	me := whose(a)
	if o, err := a.Who(); err != nil || !o.Leases {
		t.Fatalf("the hub does not say that it keeps leases: %+v %v", o, err)
	}
	lease := func(r *secrets.Remote, holder string, force bool, want string) {
		t.Helper()
		if got, err := r.Lease(whose(r), name, holder, force); err != nil || got != want {
			t.Fatalf("lease for %s: %q %v, want %s", holder, got, err, want)
		}
	}
	lost := func(err error) {
		t.Helper()
		if secrets.ReasonOf(err) != secrets.ReasonLeaseLost {
			t.Fatalf("written without the lease: %v", err)
		}
	}
	value := func(want string) {
		t.Helper()
		if v, _, err := b.Peek(name); err != nil || v != want {
			t.Fatalf("the safe has %q %v, want %q", v, err, want)
		}
	}
	lost(a.Swap(me, name, one, "v0"))
	lease(a, one, false, hubproto.LeaseGranted)
	lease(a, one, false, hubproto.LeaseGranted)
	lease(b, two, false, hubproto.LeaseBusy)
	// Another person's secret of the same name has a lease of its own.
	lease(bobs, three, false, hubproto.LeaseGranted)
	if err := a.Swap(me, name, one, "v1"); err != nil {
		t.Fatal(err)
	}
	value("v1")
	lost(a.Swap(me, name, one, "again")) // the write gave the lease up
	lease(b, two, false, hubproto.LeaseGranted)

	// A lease nobody gave up is told apart from a free one, and is taken by force alone.
	if _, err := s.DB.Exec(context.Background(), `UPDATE job_leases SET lease_until = ? WHERE name LIKE 'safe:%'`, store.Ms(s.Clock.Now().Add(-time.Second))); err != nil {
		t.Fatal(err)
	}
	lease(a, one, false, hubproto.LeaseAbandoned)
	if err := b.Swap(me, name, two, "v2"); err != nil {
		t.Fatalf("late, and nobody took it: %v", err)
	}
	value("v2")
	lease(b, two, false, hubproto.LeaseGranted)
	lease(a, one, true, hubproto.LeaseGranted)
	lost(b.Swap(me, name, two, "stale"))
	if err := b.Release(me, name, two); err != nil {
		t.Fatal(err)
	}
	lease(b, two, false, hubproto.LeaseBusy)
	value("v2")

	// A secret that was removed is not brought back by a renewal under way.
	if err := b.Remove(name); err != nil {
		t.Fatal(err)
	}
	lost(a.Swap(me, name, one, "back"))
	if _, _, err := b.Peek(name); secrets.ReasonOf(err) != secrets.ReasonNotFound {
		t.Fatalf("it came back: %v", err)
	}

	// Without the person, or with a holder that is none, there is no lease; the hub's own records have none.
	for _, c := range []struct{ person, name, holder string }{{"", name, one}, {me, name, "short"}, {me, name, ""}, {"somebody", name, one}} {
		if _, err := a.Lease(c.person, c.name, c.holder, false); err == nil {
			t.Errorf("a lease for %+v", c)
		}
		if err := a.Swap(c.person, c.name, c.holder, "x"); err == nil {
			t.Errorf("a write for %+v", c)
		}
	}
	// The store being down is an outage, and the lease stays for the next try.
	lease(a, one, false, hubproto.LeaseGranted)
	kv.Down = true
	if err := a.Swap(me, name, one, "v3"); secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Fatal(err)
	}
	kv.Down = false
	if err := a.Swap(me, name, one, "v3"); err != nil {
		t.Fatal(err)
	}
	value("v3")
}

// blindKV does not show in a list what it has: a name another machine took after this one looked.
type blindKV struct{ *secretstest.MemKV }

func (blindKV) List(context.Context, string) ([]string, error) { return nil, nil }

// Through the agent and the hub: a copy takes a free name with its limits and leaves a taken one as it is, also one that
// was taken after the look.
func TestHubSafeCopiesOnlyToAFreeName(t *testing.T) {
	kv := secretstest.New()
	s := hubWithSafe(t, blindKV{kv}, "secrets.vault")
	alice := s.SignIn("alice@example.com")
	id, _ := alice.NewSpace("Acme")
	mf := hubMachine(s, alice.Machine(id, nil))
	r := runtimeSafe(t, mf)
	person := whose(r)
	if person == "" {
		t.Fatal("the hub does not say whose machine it is")
	}
	limits := secrets.View{Projects: []string{"p"}}
	if err := r.Copy(person, "deploy", "one", limits); err != nil {
		t.Fatal(err)
	}
	if err := runtimeSafe(t, mf).Copy(person, "deploy", "two", limits); secrets.ReasonOf(err) != secrets.ReasonExists {
		t.Fatalf("a taken name: %v", err)
	}
	if got, v, err := r.Peek("deploy"); err != nil || got != "one" || !secrets.SameLimits(v, limits) {
		t.Fatalf("%+v %v", v, err)
	}
	if err := r.Copy("somebody-else", "late", "v", limits); err == nil || r.Has("late") {
		t.Fatalf("into another person's safe: %v", err)
	}
}
