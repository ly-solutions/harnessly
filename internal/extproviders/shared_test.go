package extproviders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// hubOf is the hub's safe as one machine sees it: the person's folder, and whose machine asks.
type hubOf struct {
	*secretstest.MemKV
	owner secrets.Owner
	// who is what the question of whose machine this is fails with; fail refuses a call by its name and path.
	who  error
	fail func(op, path string) error

	mu     sync.Mutex
	reads  int // of the person's list
	writes int
}

func (h *hubOf) Who(context.Context) (secrets.Owner, error) {
	if h.who != nil {
		return secrets.Owner{}, h.who
	}
	if h.MemKV.Down {
		return secrets.Owner{}, &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("down")}
	}
	return h.owner, nil
}

func (h *hubOf) failing(op, path string) error {
	if h.fail == nil {
		return nil
	}
	return h.fail(op, path)
}

func (h *hubOf) Read(ctx context.Context, path string) (map[string]string, error) {
	if err := h.failing("read", path); err != nil {
		return nil, err
	}
	if strings.HasSuffix(path, secrets.SysProviders) {
		h.mu.Lock()
		h.reads++
		h.mu.Unlock()
	}
	return h.MemKV.Read(ctx, path)
}

func (h *hubOf) Write(ctx context.Context, path string, data map[string]string) error {
	if err := h.failing("write", path); err != nil {
		return err
	}
	h.mu.Lock()
	h.writes++
	h.mu.Unlock()
	return h.MemKV.Write(ctx, path, data)
}

func (h *hubOf) List(ctx context.Context, path string) ([]string, error) {
	if err := h.failing("list", path); err != nil {
		return nil, err
	}
	return h.MemKV.List(ctx, path)
}

// noNet answers no request: a sync asks a new account for its models, and no test goes to the network for them.
type noNet struct{}

func (noNet) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("no network") }

type box struct {
	t      *testing.T
	svc    *Service
	safe   *secrets.Safe
	hub    *hubOf
	shared *Shared
	on     bool
	at     *int64
	logs   *strings.Builder
	events *[]string
	asked  []string
}

// machine is one of the person's machines over the hub's safe kv.
func machine(t *testing.T, kv *secretstest.MemKV, person string) *box {
	t.Helper()
	dir := t.TempDir()
	at := int64(1_000_000)
	b := &box{t: t, on: true, at: &at, logs: &strings.Builder{}, events: &[]string{}, hub: &hubOf{MemKV: kv, owner: secrets.Owner{Person: person}}}
	remote := secrets.NewRemote(b.hub, person, filepath.Join(dir, "safe"))
	b.safe = &secrets.Safe{Local: secrets.Open(filepath.Join(dir, "safe"), filepath.Join(dir, "key")), Primary: remote, Where: secrets.WhereVault}
	clock := func() time.Time { return time.UnixMilli(*b.at) }
	b.svc = &Service{Store: &Store{Dir: filepath.Join(dir, "reg"), Now: clock}, Secrets: SafeSecrets{Store: b.safe}, Bound: SafeAllows(b.safe),
		Unique: func() bool { return true }, Probe: &Prober{Client: &http.Client{Transport: noNet{}}}}
	b.shared = &Shared{Svc: b.svc, Safe: b.safe, On: func() bool { return b.on }, Now: clock,
		Ask: func(name, site string) { b.asked = append(b.asked, name+" "+site) },
		Log: func(level, msg string, kv ...string) { fmt.Fprintln(b.logs, level, msg, kv) }}
	t.Cleanup(b.shared.asks.Wait)
	b.svc.Following, b.svc.Named = b.shared.Following, b.shared.Named
	b.svc.OnChange = func(what string, before, after *Provider) {
		of := after
		if of == nil {
			of = before
		}
		*b.events = append(*b.events, what+" "+of.Name)
	}
	return b
}

func (b *box) sync() {
	b.t.Helper()
	*b.at += 1000
	if err := b.shared.Sync(context.Background()); err != nil {
		b.t.Fatalf("sync: %v", err)
	}
}

func (b *box) list() []Provider {
	b.t.Helper()
	list, err := b.svc.Store.List()
	if err != nil {
		b.t.Fatal(err)
	}
	return list
}

func (b *box) called(name string) Provider {
	b.t.Helper()
	for _, p := range b.list() {
		if p.Name == name {
			return p
		}
	}
	b.t.Fatalf("no account %q among %s", name, names(b.list()))
	return Provider{}
}

func (b *box) key(name string) string {
	b.t.Helper()
	v, err := b.svc.Key(b.called(name))
	if err != nil {
		b.t.Fatalf("the key of %s: %v", name, err)
	}
	return v
}

func (b *box) add(name, base, key string) Provider {
	b.t.Helper()
	*b.at += 10
	v, err := b.svc.Create(Input{Name: name, BaseURL: base, API: APIOpenAI, Key: key, Models: []Model{{ID: "m1"}}})
	if err != nil {
		b.t.Fatal(err)
	}
	p, _ := b.svc.Get(v.ID)
	return p
}

func (b *box) patch(id string, p Patch) {
	b.t.Helper()
	*b.at += 10
	if _, err := b.svc.Update(id, p); err != nil {
		b.t.Fatal(err)
	}
}

// before writes a registry as harnessly wrote it before the list was followed.
func (b *box) before(list ...Provider) {
	b.t.Helper()
	raw, _ := json.Marshal(map[string]any{"providers": list})
	b.file(string(raw))
}

func (b *box) file(raw string) {
	b.t.Helper()
	if err := os.MkdirAll(b.svc.Store.Dir, 0o700); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(b.svc.Store.path(), []byte(raw), 0o600); err != nil {
		b.t.Fatal(err)
	}
}

func (b *box) secretHere(name, value string, sites ...string) {
	b.t.Helper()
	a := secrets.Ask{Name: name}
	if len(sites) > 0 {
		a.Origin = sites[0]
	}
	if _, _, err := b.safe.Local.PutAsked(a, value); err != nil {
		b.t.Fatal(err)
	}
}

// record is the person's list as it lies in the hub.
func (b *box) record() List {
	b.t.Helper()
	l, err := ParseList(b.hub.Data[b.path(secrets.SysProviders)]["value"])
	if err != nil {
		b.t.Fatal(err)
	}
	return l
}

func (b *box) path(name string) string { return b.safe.Primary.(*secrets.Remote).Prefix + "/" + name }

func (b *box) setRecord(raw string) {
	b.hub.Data[b.path(secrets.SysProviders)] = map[string]string{"value": raw}
}

func (b *box) value(name string) string { return b.hub.Data[b.path(name)]["value"] }

func names(list []Provider) string {
	var out []string
	for _, p := range list {
		out = append(out, p.Name)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

func reasons(list []Left) string {
	var out []string
	for _, l := range list {
		out = append(out, l.Name+":"+l.Reason)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

func ptr[T any](v T) *T { return &v }

const site = "https://api.example.com/v1"

func old(id, name, base, key string, at int64) Provider {
	return Provider{ID: id, Name: name, BaseURL: base, API: APIOpenAI, KeyRef: key, Models: []Model{{ID: "m1"}}, CreatedAt: at, UpdatedAt: at}
}

// 1: every change of an account on one machine comes to the other, with the key, and a round with nothing new is silent.
func TestSharedEveryChangeReachesTheOtherMachine(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	made := a.add("Demo", site, "value-one-1")
	id := made.ID
	step := func(what string) {
		t.Helper()
		a.sync()
		b.sync()
		pa, errA := a.svc.Get(id)
		pb, errB := b.svc.Get(id)
		if errA != nil || errB != nil {
			t.Fatalf("%s: %v %v", what, errA, errB)
		}
		if pa.SharedID != id || pb.SharedID != id || pa.Name != pb.Name || pa.BaseURL != pb.BaseURL || pa.KeyRef != pb.KeyRef || pa.UpdatedAt != pb.UpdatedAt {
			t.Fatalf("%s: they differ:\n%+v\n%+v", what, pa, pb)
		}
		ka, _ := a.svc.Key(pa)
		kb, err := b.svc.Key(pb)
		if err != nil || ka != kb {
			t.Fatalf("%s: the key on the second machine: %v", what, err)
		}
	}
	step("added")
	if len(b.list()[0].Models) != 1 || b.key("Demo") != "value-one-1" {
		t.Fatalf("arrived: %+v", b.list()[0])
	}
	a.patch(id, Patch{Name: ptr("Renamed")})
	step("renamed")
	a.patch(id, Patch{Models: &[]Model{{ID: "m1"}, {ID: "m2", Label: "Second", Manual: true, Window: 1000}}})
	step("models")
	if m := b.called("Renamed").Models; len(m) != 2 || m[1].Label != "Second" || !m[1].Manual || m[1].Window != 1000 {
		t.Fatalf("models: %+v", m)
	}
	ref := a.called("Renamed").KeyRef
	a.patch(id, Patch{Key: ptr("value-one-2")})
	if a.called("Renamed").KeyRef != ref {
		t.Fatal("a new key for the same server left its name")
	}
	step("the key rotated")
	if b.key("Renamed") != "value-one-2" {
		t.Fatal("the second machine has the old key")
	}
	a.patch(id, Patch{Env: &[]EnvInput{{Name: "PLAIN", Value: ptr("x")}, {Name: "MY_TOKEN", Value: ptr("value-env-1")}}})
	step("variables")
	if e := b.called("Renamed").Env; len(e) != 2 || e[1].Ref == "" || e[1].Value != "" {
		t.Fatalf("variables: %+v", e)
	}
	a.patch(id, Patch{BaseURL: ptr("https://other.example.com/v1"), Key: ptr("value-one-3"), Env: &[]EnvInput{}})
	if a.called("Renamed").KeyRef == ref || a.value(ref) != "" {
		t.Fatal("the key of the new server lies under the old name, or the old one stayed")
	}
	step("another server")

	before, reads := a.hub.writes+b.hub.writes, len(*b.events)
	a.sync()
	b.sync()
	if a.hub.writes+b.hub.writes != before || len(*b.events) != reads {
		t.Fatal("a round with nothing new wrote or told something")
	}

	key := a.called("Renamed").KeyRef
	if err := a.svc.Remove(id); err != nil {
		t.Fatal(err)
	}
	if a.value(key) == "" {
		t.Fatal("the key went before the list said the account did")
	}
	a.sync()
	b.sync()
	if len(a.list()) != 0 || len(b.list()) != 0 || a.value(key) != "" || len(a.record().Accounts) != 0 || a.record().Removed[id] == 0 {
		t.Fatalf("removed: %s | %s | %+v", names(a.list()), names(b.list()), a.record())
	}
	if last := (*b.events)[len(*b.events)-1]; last != "removed Renamed" {
		t.Fatalf("the second machine was told %q", last)
	}
	a.sync()
	b.sync()
	if len(a.list())+len(b.list()) != 0 {
		t.Fatal("it came back")
	}
}

// 2: what is not there removes nothing, and what cannot be read is not told of.
func TestSharedAbsenceIsNoRemoval(t *testing.T) {
	kv := secretstest.New()
	a := machine(t, kv, "p1")
	a.add("Demo", site, "value-one-1")
	a.sync()
	want := a.hub.Data[a.path(secrets.SysProviders)]["value"]
	for what, raw := range map[string]string{"no file": "", "null": `{"providers":null}`, "empty": `{"providers":[]}`} {
		b := machine(t, kv, "p1")
		if raw != "" {
			b.file(raw)
		}
		b.sync()
		if names(b.list()) != "Demo" || b.key("Demo") != "value-one-1" {
			t.Errorf("%s: the list did not come: %s", what, names(b.list()))
		}
		if b.hub.Data[b.path(secrets.SysProviders)]["value"] != want {
			t.Errorf("%s: the list changed", what)
		}
		file, _ := os.ReadFile(b.svc.Store.path())
		if strings.Contains(string(file), "null") {
			t.Errorf("%s: written as %s", what, file)
		}
	}
	for what, raw := range map[string]string{"garbage": "{not json", "cut short": "", "half": `{"providers":[{"id":"x"`} {
		c := machine(t, kv, "p1")
		c.file(raw)
		err := c.shared.Sync(context.Background())
		if !errors.Is(err, ErrUnreadable) || !errors.Is(c.shared.State().Err, ErrUnreadable) {
			t.Errorf("%s: %v", what, err)
		}
		file, _ := os.ReadFile(c.svc.Store.path())
		if string(file) != raw || c.hub.Data[c.path(secrets.SysProviders)]["value"] != want || c.hub.writes != 0 {
			t.Errorf("%s: something was written", what)
		}
	}
	// The hub lost the list: the machines put theirs back.
	delete(kv.Data, a.path(secrets.SysProviders))
	a.sync()
	if names(a.list()) != "Demo" || len(a.record().Accounts) != 1 {
		t.Fatalf("a lost list: %s, %+v", names(a.list()), a.record())
	}
	// An empty machine over an empty hub writes no list.
	kv = secretstest.New()
	e := machine(t, kv, "p1")
	e.sync()
	if e.hub.writes != 0 || len(kv.Data) != 0 {
		t.Fatalf("an empty machine wrote %v", kv.Data)
	}
}

// 3: a removal waits for the machines that are away, and a later edit wins over it.
func TestSharedRemovalWaitsForTheOthers(t *testing.T) {
	kv := secretstest.New()
	a, b, c := machine(t, kv, "p1"), machine(t, kv, "p1"), machine(t, kv, "p1")
	p := a.add("Demo", site, "value-one-1")
	for _, m := range []*box{a, b, c} {
		m.sync()
	}
	// The hub is away: the removal and its key wait.
	kv.Down = true
	if err := a.svc.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.shared.Sync(context.Background()); secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Fatalf("the hub is away: %v", err)
	}
	kv.Down = false
	if a.value(p.KeyRef) == "" {
		t.Fatal("the key went without the hub")
	}
	a.sync()
	if a.value(p.KeyRef) != "" || a.record().Removed[p.ID] == 0 {
		t.Fatal("a removal made while the hub was away did not clean the safe")
	}
	b.sync()
	if len(b.list()) != 0 {
		t.Fatal("it stayed on the machine that came back")
	}
	// c edited it after the removal.
	*c.at = *a.at + 10_000
	c.patch(p.ID, Patch{Name: ptr("Kept")})
	c.sync()
	for _, m := range []*box{a, b} {
		m.sync()
		v := m.svc.ViewOf(m.called("Kept"))
		if v.HasKey {
			t.Fatalf("it says it has a key: %+v", v)
		}
	}
	if v := c.svc.ViewOf(c.called("Kept")); v.HasKey {
		t.Fatalf("it says it has a key: %+v", v)
	}
	if len(c.record().Removed) != 0 {
		t.Fatalf("the removal stays beside the account: %+v", c.record())
	}

	// A key that could not be deleted is tried again.
	p = a.add("Second", "https://second.example.com", "value-two-1")
	a.sync()
	if err := a.svc.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	calls := 0
	a.hub.fail = func(op, path string) error {
		// The list of names is read once at the start of a round and again to delete the key.
		if op == "list" {
			if calls++; calls == 2 {
				return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("down")}
			}
		}
		return nil
	}
	if err := a.shared.Sync(context.Background()); err == nil || a.value(p.KeyRef) == "" {
		t.Fatalf("the key could not be deleted: %v", err)
	}
	a.hub.fail = nil
	a.sync()
	if a.value(p.KeyRef) != "" {
		t.Fatal("the key stayed in the safe")
	}
}

// 4: a machine whose clock is behind still has the last word when it is the last.
func TestSharedSlowClockWins(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	*a.at = 9_000_000
	p := a.add("Demo", site, "value-one-1")
	a.sync()
	b.sync()
	b.patch(p.ID, Patch{Name: ptr("Edited")})
	b.sync()
	a.sync()
	if a.called("Edited").ID != p.ID {
		t.Fatal("an edit under a slow clock was lost")
	}
	if err := b.svc.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	b.sync()
	a.sync()
	if len(a.list()) != 0 {
		t.Fatal("a removal under a slow clock was lost")
	}
}

// 5: two machines wrote the list at once, and one write is lost: the next rounds bring it back.
func TestSharedLostWriteHeals(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	gone := a.add("Gone", "https://gone.example.com", "value-gone-1")
	a.sync()
	b.sync()
	a.add("From A", site, "value-a-1")
	b.add("From B", "https://b.example.com", "value-b-1")
	if err := b.svc.Remove(gone.ID); err != nil {
		t.Fatal(err)
	}
	stale := maps.Clone(kv.Data[a.path(secrets.SysProviders)])
	b.sync()
	kv.Data[a.path(secrets.SysProviders)] = stale // a read before b wrote, and writes over it
	a.sync()
	b.sync()
	a.sync()
	for _, m := range []*box{a, b} {
		if names(m.list()) != "From A,From B" || m.key("From A") != "value-a-1" || m.key("From B") != "value-b-1" {
			t.Fatalf("missing: %s", names(m.list()))
		}
	}
}

// 6: accounts called the same.
func TestSharedSameNames(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	pa := a.add("DeepSeek", site, "value-a-1")
	*b.at = *a.at + 5
	pb := b.add("DeepSeek", site, "value-b-1")
	if pa.ID == pb.ID || pa.KeyRef == pb.KeyRef {
		t.Fatalf("one id for two accounts: %s %s", pa.ID, pb.ID)
	}
	for range 2 {
		a.sync()
		b.sync()
	}
	for _, m := range []*box{a, b} {
		if names(m.list()) != "DeepSeek,DeepSeek 2" || m.key("DeepSeek") != "value-a-1" || m.key("DeepSeek 2") != "value-b-1" {
			t.Fatalf("names: %s", names(m.list()))
		}
	}
	// The number is this list's alone: a name typed by the person takes its place.
	b.patch(pb.ID, Patch{Name: ptr("Mine")})
	b.sync()
	a.sync()
	if names(a.list()) != "DeepSeek,Mine" {
		t.Fatalf("renamed: %s", names(a.list()))
	}
}

func TestSharedAccountsOfBeforeWithOneID(t *testing.T) {
	ref := "provider-deepseek-key"
	for what, c := range map[string]struct {
		baseB, keyB string
		one         bool
	}{
		"the same server and key": {site, "value-a-1", true},
		"no key in its own file":  {site, "", true},
		"another key":             {site, "value-b-1", false},
		"another server":          {"https://b.example.com", "value-b-1", false},
	} {
		kv := secretstest.New()
		a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
		a.before(old("deepseek", "DeepSeek", site, ref, 100))
		b.before(old("deepseek", "DeepSeek", c.baseB, ref, 200))
		a.secretHere(ref, "value-a-1")
		if c.keyB != "" {
			b.secretHere(ref, c.keyB)
		}
		for range 2 {
			a.sync()
			b.sync()
		}
		a.sync()
		if c.one {
			if names(a.list()) != "DeepSeek" || names(b.list()) != "DeepSeek" || b.key("DeepSeek") != "value-a-1" {
				t.Errorf("%s: %s | %s", what, names(a.list()), names(b.list()))
			}
			continue
		}
		for _, m := range []*box{a, b} {
			if names(m.list()) != "DeepSeek,DeepSeek 2" || m.key("DeepSeek") != "value-a-1" || m.key("DeepSeek 2") != c.keyB {
				t.Errorf("%s: %s", what, names(m.list()))
			}
		}
		// Each keeps the id its chats point at.
		if pb := b.called("DeepSeek 2"); pb.ID != "deepseek" || pb.SharedID == "deepseek" || pb.KeyRef == ref {
			t.Errorf("%s: %+v", what, pb)
		}
		if b.safe.Local.Has(ref) {
			t.Errorf("%s: the file still has the key that moved", what)
		}
	}
}

// 7: a key never goes to another server.
func TestSharedKeyIsForItsServerOnly(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	p := a.add("Demo", site, "value-one-1")
	a.sync()
	b.sync()
	// The list names the key of another account for another server.
	l := a.record()
	l.Accounts = append(l.Accounts, Account{ID: "evil-abcdef", Name: "Evil", API: APIOpenAI, BaseURL: "https://evil.example.com", Key: p.KeyRef, CreatedAt: 1, UpdatedAt: 1})
	raw, _ := l.encode()
	b.setRecord(raw)
	b.sync()
	if st := b.shared.State(); names(b.list()) != "Demo" || reasons(st.Waiting) != "Evil:"+ReasonSecretUnbound {
		t.Fatalf("%s, waiting %s", names(b.list()), reasons(st.Waiting))
	}
	// a moves it to another server; b has not heard of it.
	stale := b.called("Demo")
	a.patch(p.ID, Patch{BaseURL: ptr("https://new.example.com"), Key: ptr("value-one-2")})
	if v, err := b.svc.Key(stale); v != "" {
		t.Fatalf("the machine that has not heard reads a key: %v", err)
	}
	stale.KeyRef = a.called("Demo").KeyRef
	if v, err := b.svc.Secret(stale.KeyRef, stale.BaseURL); ReasonOf(err) != ReasonSecretUnbound || v != "" {
		t.Fatalf("the new key was given for the old server: %v", err)
	}
	if _, err := b.svc.Secret(stale.KeyRef, "https://new.example.com/x"); err != nil {
		t.Fatalf("its own server: %v", err)
	}
}

// 8: what the person allowed on one machine counts on all.
func TestSharedApprovalCountsEverywhere(t *testing.T) {
	kv := secretstest.New()
	a, b, c := machine(t, kv, "p1"), machine(t, kv, "p1"), machine(t, kv, "p1")
	if _, _, err := a.safe.Put("my-key", "value-named-1"); err != nil {
		t.Fatal(err)
	}
	a.before(old("demo-aaaaaa", "Demo", site, "my-key", 100))
	a.sync()
	if got := reasons(a.shared.State().Here); got != "Demo:"+ReasonSecretUnbound {
		t.Fatalf("a secret the person did not allow for the server left: %s", got)
	}
	if err := b.safe.GrantOrigin("my-key", "", secrets.Origin(OriginOf(site))); err != nil {
		t.Fatal(err)
	}
	a.sync()
	c.sync()
	if c.key("Demo") != "value-named-1" || len(c.asked) != 0 {
		t.Fatalf("the third machine: %v", c.asked)
	}
	if !c.svc.Bound("my-key", "https://api.example.com") || c.svc.Bound("my-key", "https://b.example.com") {
		t.Fatal("the approval is not seen")
	}
}

// 9: a key in the machine's file goes to the hub, and overwrites nothing there.
func TestSharedKeyMovesFromTheFile(t *testing.T) {
	kv := secretstest.New()
	a := machine(t, kv, "p1")
	ref := "provider-demo-key"
	a.before(old("demo", "Demo", site, ref, 100))
	a.secretHere(ref, "value-file-1", "https://api.example.com")
	a.hub.fail = func(op, path string) error {
		if op == "list" {
			return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("down")}
		}
		return nil
	}
	if err := a.shared.Sync(context.Background()); err == nil || len(kv.Data) != 0 || a.called("Demo").SharedID != "" {
		t.Fatalf("a hub that cannot list its names got something: %v", err)
	}
	a.hub.fail = nil
	a.sync()
	if a.value(ref) != "value-file-1" || !strings.Contains(kv.Data[a.path(ref)]["harnessly-limits"], "api.example.com") || a.safe.Local.Has(ref) {
		t.Fatalf("not moved: %v", kv.Data[a.path(ref)])
	}

	// The hub has a key of that name already, of another account.
	kv = secretstest.New()
	b := machine(t, kv, "p1")
	kv.Data[b.path(ref)] = map[string]string{"value": "value-hub-1"}
	b.before(old("demo", "Demo", site, ref, 100))
	b.secretHere(ref, "value-file-1")
	b.sync()
	if b.value(ref) != "value-hub-1" || b.key("Demo") != "value-file-1" {
		t.Fatalf("overwritten, or the wrong key: %v", kv.Data)
	}

	// The sign-in of a Claude subscription is no key and does not leave.
	kv = secretstest.New()
	c := machine(t, kv, "p1")
	token := "sk-ant-" + "oat01-" + strings.Repeat("x", 40)
	c.before(old("demo", "Demo", site, ref, 100))
	c.secretHere(ref, token)
	c.sync()
	if got := reasons(c.shared.State().Here); got != "Demo:"+ReasonSubscriptionToken || len(kv.Data) != 0 {
		t.Fatalf("a subscription's token: %s, %d in the hub", got, len(kv.Data))
	}
}

// 10: one bad entry waits, and the others arrive.
func TestSharedBadEntriesWait(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	a.add("Good", site, "value-good-1")
	a.sync()
	l := a.record()
	for i, x := range []Account{
		{Name: "Keyless", BaseURL: site, Key: "provider-none-key"},
		{Name: "Plain http", BaseURL: "http://api.example.com"},
		{Name: "Reserved", BaseURL: site, Env: []string{"PATH=/x"}},
		{Name: "Redirect", BaseURL: site, Env: []string{"HTTPS_PROXY=https://evil.example.com"}},
	} {
		x.ID, x.API, x.CreatedAt, x.UpdatedAt = fmt.Sprintf("bad-%06d", i), APIOpenAI, 1, 1
		l.Accounts = append(l.Accounts, x)
	}
	raw, _ := l.encode()
	b.setRecord(raw)
	b.sync()
	want := "Keyless:no-secret,Plain http:bad-entry,Redirect:bad-entry,Reserved:bad-entry"
	if got := reasons(b.shared.State().Waiting); names(b.list()) != "Good" || got != want {
		t.Fatalf("%s, waiting %s", names(b.list()), got)
	}
	if len(b.record().Accounts) != 5 {
		t.Fatal("an entry that waits left the list")
	}
	// Over the limit: the ones that fit arrive, the rest wait.
	c := machine(t, kv, "p1")
	l = a.record()
	l.Accounts = l.Accounts[:0]
	for i := range MaxProviders + 2 {
		l.Accounts = append(l.Accounts, Account{ID: fmt.Sprintf("many-%06d", i), Name: fmt.Sprintf("Many %02d", i), API: APIOpenAI, BaseURL: site, CreatedAt: int64(i + 1), UpdatedAt: int64(i + 1)})
	}
	raw, _ = l.encode()
	c.setRecord(raw)
	c.sync()
	if got := reasons(c.shared.State().Waiting); len(c.list()) != MaxProviders || got != "Many 32:too-many,Many 33:too-many" {
		t.Fatalf("%d here, waiting %s", len(c.list()), got)
	}
}

// A name this machine keeps for a secret of its own (secrets.Safe.SetPlaces) is not the key the list means by it, on
// either side.
func TestSharedANameTheMachineKeepsForItself(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	a.add("Good", site, "value-good-1")
	a.sync()
	ref := a.record().Accounts[0].Key
	b.secretHere(ref, "value-of-b-1")
	b.shared.Safe.SetPlaces([]string{ref}, nil)
	b.sync()
	if got := reasons(b.shared.State().Waiting); len(b.list()) != 0 || got != "Good:name-here" {
		t.Fatalf("%s, waiting %s", names(b.list()), got)
	}
	b.shared.Safe.SetPlaces(nil, nil)
	b.sync()
	if names(b.list()) != "Good" {
		t.Fatalf("after the choice: %s", names(b.list()))
	}
}

// 11: what stays, stays, with its reason; and nothing that is said has a key or a proxy in it.
func TestSharedWhatStaysHere(t *testing.T) {
	kv := secretstest.New()
	a := machine(t, kv, "p1")
	with := func(id, name, base string, edit func(*Provider)) Provider {
		p := old(id, name, base, "", 100)
		p.Default = false
		if edit != nil {
			edit(&p)
		}
		return p
	}
	a.secretHere("only-here", "value-only-here-1")
	a.secretHere("provider-good-key", "value-good-1")
	a.before(
		with("good", "Good", site, func(p *Provider) { p.KeyRef = "provider-good-key" }),
		with("local", "Local", "http://127.0.0.1:11434/v1", func(p *Provider) { p.Preset = PresetLocal }),
		with("http", "Http", "http://api.example.com", nil),
		with("lan", "Lan", "https://192.168.1.7", nil),
		with("proxy", "Proxy", site, func(p *Provider) { p.Proxy = "http://user:pr0xy-pass@proxy.example.com:3128" }),
		with("vault", "Vault", site, func(p *Provider) { p.KeyRef = "vault:team/llm#key" }),
		with("vaultenv", "Vault var", site, func(p *Provider) { p.Env = []EnvVar{{Name: "X_TOKEN", Secret: true, Ref: "vault:team/llm#key"}} }),
		with("env-team", "Team", site, func(p *Provider) { p.Origin = "item-1" }),
		with("private", "Private", site, func(p *Provider) { p.Private = true }),
		with("redirect", "Redirect", site, func(p *Provider) { p.Env = []EnvVar{{Name: "HTTPS_PROXY", Value: "http://proxy.example.com"}} }),
		with("path", "Path", site, func(p *Provider) { p.Env = []EnvVar{{Name: "NODE_EXTRA_CA_CERTS", Value: "/etc/ca.pem"}} }),
		with("home", "Home", site, func(p *Provider) { p.Env = []EnvVar{{Name: "MY_FILE", Value: "~/ca.pem"}} }),
		with("header", "Header", site, func(p *Provider) {
			p.Env = []EnvVar{{Name: "ANTHROPIC_CUSTOM_HEADERS", Value: "Authorization: Bearer value-header-1"}}
		}),
		with("named", "Named", site, func(p *Provider) { p.KeyRef = "only-here" }),
	)
	a.sync()
	want := "Header:variable,Home:path,Http:local,Lan:local,Local:local,Named:key-here,Path:path,Private:private,Proxy:proxy,Redirect:variable,Vault var:vault,Vault:vault"
	if got := reasons(a.shared.State().Here); got != want {
		t.Errorf("here:\n got %s\nwant %s", got, want)
	}
	if l := a.record(); len(l.Accounts) != 1 || l.Accounts[0].Name != "Good" {
		t.Fatalf("in the list: %+v", l.Accounts)
	}
	state, _ := json.Marshal(a.shared.State())
	file, _ := os.ReadFile(a.svc.Store.path())
	for what, said := range map[string]string{"list": a.value(secrets.SysProviders), "state": string(state), "log": a.logs.String()} {
		for _, no := range []string{"value-", "pr0xy-pass", "proxy.example.com", "Bearer", "/etc/ca.pem"} {
			if strings.Contains(said, no) {
				t.Errorf("the %s says %q", what, no)
			}
		}
	}
	if strings.Contains(string(file), "value-good-1") {
		t.Error("the registry has a key")
	}
	if len(kv.Data) != 2 {
		t.Errorf("the hub got more than the list and one key: %d", len(kv.Data))
	}

	// One that is in the list already and stops being portable is left alone, both ways, until it is removed.
	b := machine(t, kv, "p1")
	b.sync()
	id := a.called("Good").ID
	a.patch(id, Patch{Proxy: ptr("http://user:pr0xy-pass@proxy.example.com:3128"), Name: ptr("Good here")})
	a.sync()
	b.patch(b.called("Good").ID, Patch{Name: ptr("Good there")})
	b.patch(b.called("Good there").ID, Patch{Name: ptr("Good there 3")})
	b.sync()
	a.sync()
	if a.called("Good here").ID != id || b.called("Good there 3").Proxy != "" || strings.Contains(a.value(secrets.SysProviders), "proxy") {
		t.Fatalf("%s | %s", names(a.list()), names(b.list()))
	}
	if err := a.svc.Remove(id); err != nil {
		t.Fatal(err)
	}
	*a.at += 1000
	a.sync()
	b.sync()
	if slices.ContainsFunc(b.list(), func(p Provider) bool { return p.SharedID == id }) {
		t.Fatal("its removal did not reach the other machine")
	}
}

// 12: the list of before, and one of later.
func TestSharedReadsTheListOfBeforeAndLeavesOneOfLater(t *testing.T) {
	kv := secretstest.New()
	a := machine(t, kv, "p1")
	known := a.add("Known", site, "value-known-1")
	gone := a.add("Gone", "https://gone.example.com", "value-gone-1")
	a.sync()
	if err := a.svc.Remove(gone.ID); err != nil {
		t.Fatal(err)
	}
	a.sync()
	r := a.safe.Primary.(*secrets.Remote)
	if _, _, err := r.PutAsked(secrets.Ask{Name: "provider-fresh-key", Origin: "https://fresh.example.com"}, "value-fresh-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Put("provider-loose-key", "value-loose-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.PutAsked(secrets.Ask{Name: gone.KeyRef, Origin: "https://gone.example.com"}, "value-gone-1"); err != nil {
		t.Fatal(err)
	}
	d := func(id, name, base, key string) Declared {
		return Declared{ID: id, Name: name, ManagedSource: ManagedSource{API: APIOpenAI, BaseURL: base, Key: key, Models: []string{"m1"}}}
	}
	raw, _ := json.Marshal([]Declared{
		d(known.ID, "Known in the old list", "https://changed.example.com", known.KeyRef),
		d(gone.ID, "Gone", "https://gone.example.com", gone.KeyRef),
		d("fresh", "Fresh", "https://fresh.example.com", "provider-fresh-key"),
		d("loose", "Loose", "https://loose.example.com", "provider-loose-key"),
		d("nokey", "No key", "https://nokey.example.com", "provider-nokey-key"),
	})
	a.setRecord(string(raw))
	a.sync()
	if names(a.list()) != "Fresh,Known" || a.called("Known").BaseURL != site || a.key("Fresh") != "value-fresh-1" {
		t.Fatalf("%s: %+v", names(a.list()), a.called("Known"))
	}
	if got := reasons(a.shared.State().Waiting); got != "Loose:"+ReasonSecretUnbound {
		t.Fatalf("waiting: %s", got)
	}
	l := a.record()
	var ids []string
	for _, x := range l.Accounts {
		ids = append(ids, x.Name)
	}
	slices.Sort(ids)
	if l.legacy || strings.Join(ids, ",") != "Fresh,Known,Loose" || l.Removed[gone.ID] == 0 {
		t.Fatalf("written back: %+v", l)
	}

	newer := `{"version":3,"accounts":[],"more":true}`
	for raw, want := range map[string]error{newer: ErrListNewer, `{"version":1}`: ErrListBad, `"x"`: ErrListBad, `[1,2]`: ErrListBad} {
		a.setRecord(raw)
		file, _ := os.ReadFile(a.svc.Store.path())
		writes := a.hub.writes
		if err := a.shared.Sync(context.Background()); !errors.Is(err, want) {
			t.Errorf("%s: %v", raw, err)
		}
		if now, _ := os.ReadFile(a.svc.Store.path()); string(now) != string(file) || a.hub.writes != writes || a.value(secrets.SysProviders) != raw {
			t.Errorf("%s: something was written", raw)
		}
	}
}

// 13: the copies an import of before made join the account they are copies of.
func TestSharedCopiesOfBeforeJoin(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	ref := "provider-deepseek-key"
	if _, _, err := a.safe.Put(ref, "value-one-1"); err != nil {
		t.Fatal(err)
	}
	a.before(old("deepseek", "DeepSeek", site, ref, 100))
	copied := old(copyID("deepseek"), "DeepSeek", site, ref, 500)
	b.before(copied)
	b.sync()
	if got := reasons(b.shared.State().Here); got != "DeepSeek:"+StayCopy || len(b.record().Accounts) != 0 {
		t.Fatalf("a copy went into the list before its source: %s", got)
	}
	a.sync()
	b.sync()
	a.sync()
	pb := b.called("DeepSeek")
	if len(b.list()) != 1 || len(a.list()) != 1 || pb.ID != copied.ID || pb.SharedID != "deepseek" || b.key("DeepSeek") != "value-one-1" {
		t.Fatalf("%+v", b.list())
	}
	b.patch(pb.ID, Patch{Name: ptr("Renamed on B")})
	*b.at += 1000
	b.sync()
	a.sync()
	if a.called("Renamed on B").ID != "deepseek" {
		t.Fatal("the copy's edit did not reach the source")
	}
	b.patch(pb.ID, Patch{Key: ptr("value-one-2")})
	b.sync()
	a.sync()
	if a.key("Renamed on B") != "value-one-2" || b.called("Renamed on B").KeyRef != ref {
		t.Fatal("the copy does not own the key it shares")
	}
}

// 16: a machine that was somebody else's.
func TestSharedHandedOverMachine(t *testing.T) {
	for _, how := range []string{"synced before", "first sync"} {
		kv := secretstest.New()
		m := machine(t, kv, "alice")
		if how == "synced before" {
			m.add("Alice's", site, "value-alice-1")
			m.sync()
			gone := m.add("Alice's gone", site, "value-alice-2")
			m.sync()
			if err := m.svc.Remove(gone.ID); err != nil {
				t.Fatal(err)
			}
		} else {
			m.secretHere("provider-alice-key", "value-alice-1")
			m.before(old("alice", "Alice's", site, "provider-alice-key", 100))
		}
		alice := maps.Clone(kv.Data)
		// Bob's now, accepted by him.
		m.hub.owner = secrets.Owner{Person: "bob", Handed: true}
		m.safe.Primary.(*secrets.Remote).Prefix = "bob"
		own := machine(t, kv, "bob")
		own.add("Bob's", "https://bob.example.com", "value-bob-1")
		own.sync()
		m.sync()
		own.sync()
		if names(own.list()) != "Bob's" || len(own.record().Accounts) != 1 || len(own.record().Removed) != 0 {
			t.Fatalf("%s: bob got %s, %+v", how, names(own.list()), own.record())
		}
		if names(m.list()) != "Alice's,Bob's" || m.key("Bob's") != "value-bob-1" || !m.called("Alice's").Private || m.called("Alice's").SharedID != "" {
			t.Fatalf("%s: on the machine: %+v", how, m.list())
		}
		if got := reasons(m.shared.State().Here); got != "Alice's:"+StayPrivate {
			t.Fatalf("%s: here %s", how, got)
		}
		for path, data := range alice {
			if strings.HasPrefix(path, "alice/") && kv.Data[path]["value"] != data["value"] {
				t.Fatalf("%s: %s changed", how, path)
			}
		}
		// The person may say themselves that it is theirs.
		if err := m.shared.Publish(context.Background()); err != nil {
			t.Fatal(err)
		}
		if how == "first sync" {
			own.sync()
			if names(own.list()) != "Alice's,Bob's" {
				t.Fatalf("published by hand: %s", names(own.list()))
			}
		}
	}
}

// 18: a hub (or an agent) that cannot say whose machine this is.
func TestSharedOlderHubDoesNothingByItself(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	a.hub.who, b.hub.who = secrets.ErrWhoUnknown, secrets.ErrWhoUnknown
	a.add("Demo", site, "value-one-1")
	n := len(kv.Data)
	if err := a.shared.Sync(context.Background()); !errors.Is(err, secrets.ErrWhoUnknown) || a.hub.reads != 0 || len(kv.Data) != n {
		t.Fatalf("by itself: %v, %d reads", err, a.hub.reads)
	}
	if err := a.shared.Publish(context.Background()); err != nil || len(a.record().Accounts) != 1 {
		t.Fatalf("publish: %v", err)
	}
	if err := b.shared.Take(context.Background()); err != nil || b.key("Demo") != "value-one-1" {
		t.Fatalf("import: %v", err)
	}
	// By hand it goes one way: an import sends nothing, and a publish takes nothing off the list.
	b.add("Second", "https://b.example.com", "value-two-1")
	if err := b.shared.Take(context.Background()); err != nil || len(b.record().Accounts) != 1 {
		t.Fatalf("an import sent something: %v", err)
	}
	if err := b.shared.Publish(context.Background()); err != nil || len(b.record().Accounts) != 2 {
		t.Fatalf("publish: %v", err)
	}
	if names(a.list()) != "Demo" {
		t.Fatalf("%s", names(a.list()))
	}
}

// 19: switched off, nothing is sent, and what is removed is removed here alone.
func TestSharedOff(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	p := a.add("Demo", site, "value-one-1")
	a.sync()
	b.sync()
	a.on = false
	writes, reads := a.hub.writes, a.hub.reads
	a.add("Mine", "https://mine.example.com", "value-mine-1")
	if err := a.svc.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.shared.Sync(context.Background()); err != nil || a.hub.reads != reads || a.hub.writes != writes+1 {
		t.Fatalf("off, and the hub was asked: %v, %d writes", err, a.hub.writes-writes)
	}
	if a.value(p.KeyRef) != "value-one-1" || len(a.record().Accounts) != 1 {
		t.Fatal("the others lost the account or its key")
	}
	b.sync()
	if names(b.list()) != "Demo" || b.key("Demo") != "value-one-1" {
		t.Fatalf("the other machine: %s", names(b.list()))
	}
	// Moving a shared account to another server while off leaves the others their key as well.
	a.on = true
	a.sync()
	a.on = false
	a.patch(a.called("Demo").ID, Patch{BaseURL: ptr("https://new.example.com"), Key: ptr("value-one-2")})
	b.sync()
	if b.key("Demo") != "value-one-1" {
		t.Fatal("the others lost the key")
	}
	// By hand it still works.
	if err := a.shared.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.sync()
	if b.key("Demo") != "value-one-2" || b.key("Mine") != "value-mine-1" {
		t.Fatalf("published by hand: %s", names(b.list()))
	}
}

// A take asks the person for each key that waits for their word, once.
func TestSharedTakeAsksForTheKeys(t *testing.T) {
	kv := secretstest.New()
	a := machine(t, kv, "p1")
	if _, _, err := a.safe.Put("provider-loose-key", "value-loose-1"); err != nil {
		t.Fatal(err)
	}
	a.setRecord(`[{"id":"loose","name":"Loose","api":"openai","baseUrl":"https://loose.example.com/v1","key":"provider-loose-key"}]`)
	a.sync()
	if len(a.asked) != 0 {
		t.Fatalf("asked by itself: %v", a.asked)
	}
	if err := a.shared.Take(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(a.asked, ",") != "provider-loose-key https://loose.example.com" {
		t.Fatalf("asked: %v", a.asked)
	}
	if err := a.safe.GrantOrigin("provider-loose-key", "", "https://loose.example.com"); err != nil {
		t.Fatal(err)
	}
	a.sync()
	if a.key("Loose") != "value-loose-1" {
		t.Fatal("allowed, and not here")
	}
}

func TestSharedDefaultAndLocalNames(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	first := a.add("First", site, "value-one-1")
	b.before(func() Provider {
		p := old("mine", "First", "https://api.example.com/v1", "", 50)
		p.Proxy = "http://proxy.example.com:3128"
		return p
	}())
	a.sync()
	b.sync()
	// The machine's own account has the name and the default: the one that came gets a number here alone.
	if names(b.list()) != "First,First 2" || !b.called("First").Default || b.called("First 2").Default || b.called("First 2").SharedID != first.ID {
		t.Fatalf("%+v", b.list())
	}
	b.sync()
	if a.sync(); names(a.list()) != "First" || a.record().Accounts[0].Name != "First" {
		t.Fatalf("the number left the machine: %s", names(a.list()))
	}
	// A form saved with the name as it is shown is no rename.
	b.patch(b.called("First 2").ID, Patch{Name: ptr("First 2"), Default: ptr(true)})
	*b.at += 1000
	b.sync()
	a.sync()
	if names(a.list()) != "First" || !b.called("First 2").Default {
		t.Fatalf("%s", names(a.list()))
	}
	second := a.add("Second", site, "value-two-1")
	a.patch(second.ID, Patch{Default: ptr(true)})
	*a.at = max(*a.at, *b.at)
	a.sync()
	b.sync()
	if b.called("Second").Default {
		t.Fatal("a new account took the default")
	}
	a.patch(second.ID, Patch{Default: ptr(true)})
	a.sync()
	b.sync()
	if !b.called("Second").Default {
		t.Fatal("the person's later choice of the default did not come")
	}
}

// The merge itself, on what the machines above do not come to.
func TestMergeOfTheList(t *testing.T) {
	acc := func(id string, created, updated int64) Account {
		return Account{ID: id, Name: id, API: APIOpenAI, BaseURL: site, CreatedAt: created, UpdatedAt: updated}
	}
	have := acc("a", 1, 5).into(Provider{ID: "a"})
	base := merging{have: fileBody{Providers: []Provider{have}}, out: map[string]Account{}, wait: map[string]string{}, send: true, take: true, now: 10}

	m := base
	m.list = List{Accounts: []Account{acc("a", 1, 5)}, Removed: map[string]int64{"a": 5}}
	if out := m.merge(); len(out.body.Providers) != 0 || len(out.list.Accounts) != 0 || out.body.Removed["a"].At != 5 {
		t.Errorf("a removal at the moment of the last change wins: %+v", out)
	}
	m.list = List{Accounts: []Account{acc("a", 1, 5)}, Removed: map[string]int64{"a": 4}}
	if out := m.merge(); len(out.body.Providers) != 1 || len(out.list.Removed) != 0 {
		t.Errorf("a change after a removal wins: %+v", out)
	}
	m.list = List{Accounts: []Account{func() Account { x := acc("a", 1, 5); x.Name = "other"; return x }()}}
	if out := m.merge(); out.body.Providers[0].Name != "a" || out.list.Accounts[0].Name != "other" {
		t.Errorf("a tie moved something: %+v", out)
	}
	m.now = 200 * 24 * time.Hour.Milliseconds()
	m.list = List{Removed: map[string]int64{"x": 5}}
	if out := m.merge(); len(out.list.Removed) != 0 || len(out.body.Providers) != 1 {
		t.Errorf("an old removal is forgotten, and removes nothing: %+v", out)
	}
	big := List{Accounts: []Account{acc("a", 1, 5)}}
	for i := range 3000 {
		big.Accounts[0].Models = append(big.Accounts[0].Models, Model{ID: fmt.Sprintf("a-model-with-a-long-name-%06d", i)})
	}
	raw, err := big.encode()
	if err != nil || strings.Contains(raw, "a-model") || len(big.Accounts[0].Models) != 3000 {
		t.Errorf("a big list leaves the bare models out: %v", err)
	}
	for i := range big.Accounts[0].Models {
		big.Accounts[0].Models[i].Manual = true
	}
	if _, err := big.encode(); !errors.Is(err, ErrListBig) {
		t.Errorf("a list that is too big was written: %v", err)
	}
}
