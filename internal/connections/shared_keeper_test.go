package connections

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// kept is one machine's view of the hub: its own file of secrets and the safe of whoever the machine belongs to now.
type kept struct {
	owner  *person
	tag    string
	handed bool
	since  time.Time
	older  bool
	// handOver happens just before the record is written.
	handOver func()
	file     map[string]string
	asked    int
}

func (k *kept) ReadIndex(p string) (string, error) {
	k.asked++
	if p != k.tag {
		return "", errors.New("the machine is another's")
	}
	return k.owner.ReadIndex(p)
}
func (k *kept) WriteIndex(p, v string) error {
	k.asked++
	if k.handOver != nil {
		k.handOver()
	}
	if p != k.tag {
		return errors.New("the machine is another's")
	}
	return k.owner.WriteIndex(p, v)
}
func (k *kept) InFile(name string) bool      { _, ok := k.file[name]; return ok }
func (k *kept) DropFile(name string) error   { delete(k.file, name); return nil }
func (k *kept) Put(name, value string) error { return k.owner.Put(name, value) }

func (k *kept) Who() (Owner, error) {
	k.asked++
	switch {
	case k.older:
		return Owner{}, ErrOlderHub
	case k.owner.down:
		return Owner{}, errors.New("the hub is away")
	}
	return Owner{Person: k.tag, Handed: k.handed, Since: k.since}, nil
}

func (k *kept) Kept() (map[string]bool, error) {
	if k.owner.down {
		return nil, errors.New("the hub is away")
	}
	out := map[string]bool{}
	for name := range k.owner.secrets {
		out[name] = true
	}
	return out, nil
}

func (k *kept) Raise(_, name string) error {
	switch _, there := k.owner.secrets[name]; {
	case k.owner.down:
		return errors.New("the hub is away")
	case there:
		return ErrTaken
	case strings.Contains(k.file[name], "does-not-open"):
		return ErrHeld
	case strings.Contains(k.file[name], "sign-in-of-claude"):
		return ErrSignIn
	}
	k.owner.secrets[name] = k.file[name]
	delete(k.file, name)
	return nil
}

func (k *kept) Reveal(name string) (string, error) {
	if v, err := k.owner.Reveal(name); err == nil {
		return v, nil
	}
	if v, ok := k.file[name]; ok {
		return v, nil
	}
	return "", ErrNotFound
}

func (k *kept) Forget(name string) error {
	if k.owner.down {
		return errors.New("the hub is away")
	}
	return k.owner.Remove(name)
}

func (k *kept) Remove(name string) error {
	if _, ok := k.owner.secrets[name]; ok || k.owner.down {
		return k.Forget(name)
	}
	return k.DropFile(name)
}

// keptMachine is a machine whose safe can say whose it is and move credentials.
func keptMachine(t *testing.T, p *person, tag string, clk *clock) (*Service, *kept) {
	t.Helper()
	k := &kept{owner: p, tag: tag, file: map[string]string{}}
	s := New(t.TempDir(), k, nil)
	s.now, s.kick = clk.now, func(f func()) { f() }
	s.SetShared(k)
	return s, k
}

func newClock() *clock { return &clock{t: time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)} }

// put writes a list as a runtime of before left it: no marks, credentials in the machine's own file.
func putBefore(t *testing.T, s *Service, k *kept, list ...Conn) {
	t.Helper()
	if err := s.writeAll(stored{Connections: list}); err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		k.file[secretName(c.ID)] = `{"token":"tok-` + c.ID + `"}`
	}
}

func conn(id, base, login string, at time.Time) Conn {
	return Conn{ID: id, Kind: syncKind, Name: id, BaseURL: base, Login: login, State: "ok", CreatedAt: at, UpdatedAt: at}
}

func writeRaw(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func syncAll(t *testing.T, all ...*Service) {
	t.Helper()
	for _, s := range all {
		if err := s.Sync(); err != nil {
			t.Fatal(err)
		}
	}
}

func recordOf(t *testing.T, p *person) sharedRecord {
	t.Helper()
	var rec sharedRecord
	if err := json.Unmarshal([]byte(p.record), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Version != 1 || !legacyIndexCanRepresent(rec.Connections) {
		t.Fatalf("an old machine cannot read the record: %s", p.record)
	}
	for _, mark := range []string{"person", "private", "shared", "taken", "drop", "synced", "tok-"} {
		if strings.Contains(p.record, `"`+mark) || strings.Contains(p.record, "tok-") {
			t.Fatalf("the record has %s of the machine: %s", mark, p.record)
		}
	}
	return rec
}

func TestCredentialsOfBeforeMoveToTheHubFirst(t *testing.T) {
	clk, ann := newClock(), newPerson()
	a, ka := keptMachine(t, ann, "ann", clk)
	b, _ := keptMachine(t, ann, "ann", clk)
	putBefore(t, a, ka, conn("c1", "https://one.example", "ann", clk.t), conn("c2", "https://two.example", "ann", clk.t))
	// The safe has a value of that name already: it is not overwritten, and the file keeps its own.
	ann.secrets[secretName("c2")] = `{"token":"tok-hub"}`

	ann.down = true
	if err := a.Sync(); err == nil {
		t.Fatal("no error with the hub away")
	}
	if ann.record != "" || len(ann.secrets) != 1 || len(ids(t, a)) != 2 || len(ka.file) != 2 {
		t.Fatalf("with the hub away: %q %v %v", ann.record, ann.secrets, ka.file)
	}
	ann.down = false
	syncAll(t, a)
	if len(recordOf(t, ann).Connections) != 2 || ann.secrets[secretName("c1")] != `{"token":"tok-c1"}` || ann.secrets[secretName("c2")] != `{"token":"tok-hub"}` {
		t.Fatalf("the hub has %v", ann.secrets)
	}
	if _, left := ka.file[secretName("c1")]; left || ka.file[secretName("c2")] == "" {
		t.Fatalf("the file has %v", ka.file)
	}
	syncAll(t, b)
	if got := tokenOf(t, b, "c1"); got != "tok-c1" {
		t.Fatalf("the new machine reads %q", got)
	}
}

// A machine that signed in with something that does not leave, or whose credentials are lost, keeps the connection.
func TestConnectionsThatStay(t *testing.T) {
	clk, ann := newClock(), newPerson()
	a, k := keptMachine(t, ann, "ann", clk)
	putBefore(t, a, k, conn("c1", "https://one.example", "ann", clk.t), conn("c2", "https://two.example", "ann", clk.t), conn("c3", "https://three.example", "ann", clk.t))
	k.file[secretName("c1")] = `{"token":"sign-in-of-claude"}`
	delete(k.file, secretName("c2"))
	syncAll(t, a)
	if rec := recordOf(t, ann); len(rec.Connections) != 1 || rec.Connections[0].ID != "c3" {
		t.Fatalf("the record: %s", ann.record)
	}
	if got := a.SyncState().Here; len(got) != 2 || got[0].Reason != StaySignIn || got[1].Reason != StayNoSecret {
		t.Fatalf("here: %+v", got)
	}
	if len(ids(t, a)) != 3 || k.file[secretName("c1")] == "" || len(ann.secrets) != 1 {
		t.Fatalf("lost something: %v %v", k.file, ann.secrets)
	}
}

func TestAClashHoldsOnlyItsPair(t *testing.T) {
	clk, ann := newClock(), newPerson()
	a, ka := keptMachine(t, ann, "ann", clk)
	b, kb := keptMachine(t, ann, "ann", clk)
	putBefore(t, a, ka, conn("x", "https://same.example", "ann", clk.t), conn("onlyA", "https://a.example", "ann", clk.t))
	putBefore(t, b, kb, conn("y", "https://same.example", "ann", clk.t), conn("onlyB", "https://b.example", "ann", clk.t))
	syncAll(t, a, b, a, b)
	if got := slices.Sorted(slices.Values(idsOf(recordOf(t, ann).Connections))); !slices.Equal(got, []string{"onlyA", "onlyB", "x"}) {
		t.Fatalf("the record: %v", got)
	}
	for s, want := range map[*Service][]string{a: {"onlyA:onlyA", "onlyB:onlyB", "x:x"}, b: {"onlyA:onlyA", "onlyB:onlyB", "y:y"}} {
		got := ids(t, s)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("%v, want %v", got, want)
		}
	}
	if tokenOf(t, a, "x") != "tok-x" || tokenOf(t, b, "y") != "tok-y" {
		t.Fatal("a credential is lost")
	}
	st := b.SyncState()
	if len(st.Here) != 1 || st.Here[0] != (Left{"y", "y", StayClash}) || len(st.Waiting) != 1 || st.Waiting[0] != (Left{"x", "x", StayClash}) {
		t.Fatalf("what is held: %+v", st)
	}
	// A second round of nothing writes nothing.
	was := ann.record
	syncAll(t, a, b)
	if ann.record != was {
		t.Fatal("the record moves with nobody's change")
	}
	// One side gone, the other goes everywhere.
	clk.tick()
	if err := a.Remove("x"); err != nil {
		t.Fatal(err)
	}
	syncAll(t, b, a)
	if got := ids(t, a); !slices.Contains(got, "y:y") || slices.Contains(got, "x:x") || tokenOf(t, a, "y") != "tok-y" {
		t.Fatalf("after the clash: %v", got)
	}
	if st := b.SyncState(); len(st.Here)+len(st.Waiting) != 0 {
		t.Fatalf("still held: %+v", st)
	}
}

func TestAClashInsideOneList(t *testing.T) {
	clk, ann := newClock(), newPerson()
	a, k := keptMachine(t, ann, "ann", clk)
	putBefore(t, a, k, conn("late", "https://same.example", "ann", clk.t.Add(time.Hour)), conn("early", "https://same.example", "ann", clk.t))
	syncAll(t, a, a)
	if got := idsOf(recordOf(t, ann).Connections); !slices.Equal(got, []string{"early"}) {
		t.Fatalf("published %v", got)
	}
	if st := a.SyncState(); len(st.Here) != 1 || st.Here[0].ID != "late" || len(ids(t, a)) != 2 || tokenOf(t, a, "late") != "tok-late" {
		t.Fatalf("%+v", st)
	}
	// Another connection is made as before; one more of that login is refused.
	clk.tick()
	d := Detection{Kind: syncKind, BaseURL: "https://same.example", Methods: []Method{{ID: "pat", Fields: []Field{{ID: FieldEmail}, {ID: FieldToken}}}}}
	in := ConnectInput{Detection: d, Method: "pat", Cred: Credentials{FieldEmail: "ann", FieldToken: "tok-other-9"}}
	if _, err := a.Connect(context.Background(), in); !errors.Is(err, ErrSharedAccountConflict) {
		t.Fatalf("a third of the same login: %v", err)
	}
	connectSync(t, a, clk, "tok-1", "Another")
	if len(recordOf(t, ann).Connections) != 2 {
		t.Fatalf("the record: %s", ann.record)
	}
}

func TestAnEmptyListRemovesNothing(t *testing.T) {
	clk, ann := newClock(), newPerson()
	a, ka := keptMachine(t, ann, "ann", clk)
	b, _ := keptMachine(t, ann, "ann", clk)
	putBefore(t, a, ka, conn("c1", "https://one.example", "ann", clk.t))
	syncAll(t, a, b)
	was := ann.record
	// Missing, null and empty: the list comes back; unreadable: said, and nothing written.
	for _, body := range []string{"", "null", `{"version":1,"connections":[]}`} {
		if body == "" {
			_ = os.Remove(b.file)
		} else {
			writeRaw(t, b.file, body)
		}
		syncAll(t, b)
		if got := ids(t, b); len(got) != 1 || ann.record != was {
			t.Fatalf("%q: %v %s", body, got, ann.record)
		}
	}
	writeRaw(t, b.file, "{")
	if err := b.Sync(); !errors.Is(err, ErrUnreadable) || ann.record != was || !errors.Is(b.SyncState().Err, ErrUnreadable) {
		t.Fatalf("an unreadable list: %v", err)
	}
	// An emptied record is a hub that lost it: the machines give theirs back.
	ann.record = ""
	syncAll(t, a)
	if len(recordOf(t, ann).Connections) != 1 {
		t.Fatal("the record was not made again")
	}
	// A record of a later version is not touched.
	ann.record = `{"version":2,"connections":[]}`
	if err := a.Sync(); !errors.Is(err, ErrRecordNewer) || ann.record != `{"version":2,"connections":[]}` || len(ids(t, a)) != 1 {
		t.Fatalf("a newer record: %v", err)
	}
}

func TestARemovalMadeWhileTheHubWasAway(t *testing.T) {
	clk, ann := newClock(), newPerson()
	a, ka := keptMachine(t, ann, "ann", clk)
	b, _ := keptMachine(t, ann, "ann", clk)
	putBefore(t, a, ka, conn("c1", "https://one.example", "ann", clk.t))
	syncAll(t, a, b)
	ann.down = true
	// The clock of this machine is behind: its removal still wins over the change it follows.
	clk.t = clk.t.Add(-time.Hour)
	if err := b.Remove("c1"); err != nil {
		t.Fatal(err)
	}
	if ann.secrets[secretName("c1")] == "" {
		t.Fatal("the fake hub is not away")
	}
	ann.down = false
	syncAll(t, b)
	if _, left := ann.secrets[secretName("c1")]; left || len(recordOf(t, ann).Connections) != 0 {
		t.Fatalf("left in the hub: %v %s", ann.secrets, ann.record)
	}
	syncAll(t, a)
	if len(ids(t, a)) != 0 {
		t.Fatal("the other machine keeps it")
	}
	if f, _ := b.readAll(); len(f.Drop) != 0 {
		t.Fatalf("still to be removed: %v", f.Drop)
	}
}

func TestSwitchedOffNothingMoves(t *testing.T) {
	clk, ann := newClock(), newPerson()
	a, ka := keptMachine(t, ann, "ann", clk)
	b, kb := keptMachine(t, ann, "ann", clk)
	putBefore(t, a, ka, conn("c1", "https://one.example", "ann", clk.t))
	syncAll(t, a, b)
	on := false
	b.SetFollowing(func() bool { return on })
	was, asked := ann.record, kb.asked
	clk.t = clk.t.Add(time.Hour)
	mine := connectSync(t, b, clk, "tok-1", "Own")
	if _, err := b.Rename("c1", "Other"); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove("c1"); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove(mine.ID); err != nil {
		t.Fatal(err)
	}
	syncAll(t, b)
	if ann.record != was || kb.asked != asked || len(ids(t, b)) != 0 {
		t.Fatalf("moved while off: %s", ann.record)
	}
	if ann.secrets[secretName("c1")] == "" {
		t.Fatal("the credentials the other machines use are gone")
	}
	if _, left := ann.secrets[secretName(mine.ID)]; left {
		t.Fatal("the credentials nobody else has stay")
	}
	syncAll(t, a)
	if tokenOf(t, a, "c1") != "tok-c1" {
		t.Fatal("the other machine lost it")
	}
	on = true
	syncAll(t, b)
	if got := ids(t, b); len(got) != 1 || got[0] != "c1:c1" {
		t.Fatalf("switched on again: %v", got)
	}
}

// A machine off from its first day leaves nothing in the safe; one that ran before the marks were kept is careful.
func TestRemovalOnAMachineThatNeverSynced(t *testing.T) {
	clk, ann := newClock(), newPerson()
	off := func() bool { return false }
	s, _ := keptMachine(t, ann, "ann", clk)
	s.SetFollowing(off)
	c := connectSync(t, s, clk, "tok-1", "Own")
	if err := s.Remove(c.ID); err != nil || len(ann.secrets) != 0 {
		t.Fatalf("%v %v", err, ann.secrets)
	}
	old, k := keptMachine(t, ann, "ann", clk)
	old.SetFollowing(off)
	putBefore(t, old, k, conn("c1", "https://one.example", "ann", clk.t))
	ann.secrets[secretName("c1")] = k.file[secretName("c1")]
	if err := old.Remove("c1"); err != nil || ann.secrets[secretName("c1")] == "" || k.InFile(secretName("c1")) {
		t.Fatalf("%v %v", err, ann.secrets)
	}
	// Its hub said no to the record all along: a removal takes the credentials, as before.
	refused, kr := keptMachine(t, ann, "ann", clk)
	putBefore(t, refused, kr, conn("c2", "https://two.example", "ann", clk.t))
	ann.secrets[secretName("c2")] = "x"
	ann.denied = true
	if err := refused.Sync(); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if err := refused.Remove("c2"); err != nil || ann.secrets[secretName("c2")] != "" {
		t.Fatalf("%v %v", err, ann.secrets)
	}
}

func TestAHandedOverMachine(t *testing.T) {
	clk, ann, bob := newClock(), newPerson(), newPerson()
	bobs, _ := keptMachine(t, bob, "bob", clk)
	theirs := connectSync(t, bobs, clk, "tok-other-1", "Bob's")

	s, k := keptMachine(t, ann, "ann", clk)
	putBefore(t, s, k, conn("c1", "https://one.example", "ann", clk.t), conn("c2", "https://two.example", "ann", clk.t))
	syncAll(t, s)
	k.file[secretName("c2")] = `{"token":"tok-c2"}`
	was := ann.record

	k.owner, k.tag, k.handed = bob, "bob", true
	syncAll(t, s, bobs)
	if got := idsOf(recordOf(t, bob).Connections); !slices.Equal(got, []string{theirs.ID}) || ann.record != was {
		t.Fatalf("the new person's record: %v", got)
	}
	if got := ids(t, s); len(got) != 3 || tokenOf(t, s, theirs.ID) != "tok-other-1" {
		t.Fatalf("the machine has %v", got)
	}
	if here := s.SyncState().Here; len(here) != 2 || here[0].Reason != StayPrivate {
		t.Fatalf("what stays: %+v", here)
	}
	// Of the first person's safe this machine has nothing now; what is only gone from there is said to be.
	if c, _ := s.Get("c1"); c.State != "denied" {
		t.Fatalf("c1 is %s", c.State)
	}
	for _, id := range []string{"c1", "c2"} {
		if _, private := s.Marked(id); !private {
			t.Fatalf("%s is not marked", id)
		}
		if err := s.Remove(id); err != nil {
			t.Fatal(err)
		}
	}
	syncAll(t, s)
	if rec := recordOf(t, bob); len(rec.Removed) != 0 || len(k.file) != 0 || ann.record != was || ann.secrets[secretName("c1")] == "" {
		t.Fatalf("a removal of the first person's told the second one's machines: %s", bob.record)
	}

	// The first sync of a machine that was handed over before gives the same.
	h, kh := keptMachine(t, bob, "bob", clk)
	kh.handed = true
	putBefore(t, h, kh, conn("c9", "https://nine.example", "ann", clk.t))
	syncAll(t, h)
	if len(recordOf(t, bob).Connections) != 1 || len(ids(t, h)) != 2 || kh.file[secretName("c9")] == "" || bob.secrets[secretName("c9")] != "" {
		t.Fatalf("%s %v", bob.record, bob.secrets)
	}
}

// The new person signs in to what the previous one had connected: a connection of their own, with nothing of the other's.
func TestSigningInAgainMakesAPrivateConnectionTheirs(t *testing.T) {
	clk, ann, bob := newClock(), newPerson(), newPerson()
	s, k := keptMachine(t, ann, "ann", clk)
	old := connectSync(t, s, clk, "tok-1", "Ann's words")
	k.owner, k.tag = bob, "bob"
	syncAll(t, s)
	made := connectSync(t, s, clk, "tok-2", "")
	rec := recordOf(t, bob)
	if made.ID == old.ID || len(rec.Connections) != 1 || rec.Connections[0].ID != made.ID || strings.Contains(bob.record, "Ann's") {
		t.Fatalf("%s", bob.record)
	}
	if len(ids(t, s)) != 1 || len(s.SyncState().Here) != 0 {
		t.Fatalf("%v %+v", ids(t, s), s.SyncState())
	}
	// Back with the first person: what their record names is theirs again.
	k.owner, k.tag = ann, "ann"
	syncAll(t, s)
	if got := ids(t, s); len(got) != 2 {
		t.Fatalf("%v", got)
	}
	if _, private := s.Marked(made.ID); !private || len(recordOf(t, ann).Connections) != 1 {
		t.Fatalf("the second person's went to the first: %s", ann.record)
	}
}

func TestATakenConnectionWithoutCredentialsIsDenied(t *testing.T) {
	clk, ann := newClock(), newPerson()
	// A machine of before published it and kept the credentials in its own file.
	raw, _ := json.Marshal(sharedRecord{Version: 1, Connections: []Conn{conn("c1", "https://one.example", "ann", clk.t)}})
	ann.record = string(raw)
	b, _ := keptMachine(t, ann, "ann", clk)
	syncAll(t, b)
	c, err := b.Get("c1")
	if err != nil || c.State != "denied" {
		t.Fatalf("%+v %v", c, err)
	}
	if w := b.SyncState().Waiting; len(w) != 1 || w[0].Reason != StayNoSecret {
		t.Fatalf("%+v", w)
	}
	if taken, _ := b.Marked("c1"); !taken {
		t.Fatal("not marked as taken")
	}
	// Its trouble is its own: the record keeps what the other machine said.
	clk.tick()
	if _, err := b.Rename("c1", "Renamed"); err != nil {
		t.Fatal(err)
	}
	if got := recordOf(t, ann).Connections[0]; got.Name != "Renamed" || got.State != "ok" {
		t.Fatalf("published %+v", got)
	}
	ann.secrets[secretName("c1")] = `{"token":"tok-1"}`
	syncAll(t, b)
	if c, _ := b.Get("c1"); c.State != "ok" || len(b.SyncState().Waiting) != 0 {
		t.Fatalf("the credentials came, and it is %s", c.State)
	}
}

// One account connected on two machines, where the record's copy has no credentials anywhere: the one that works stays.
func TestAWorkingConnectionIsNotGivenUpForABareOne(t *testing.T) {
	clk, ann := newClock(), newPerson()
	bare := conn("bare", "https://one.example", "ann", clk.t.Add(time.Hour))
	bare.AccountID = "u1"
	raw, _ := json.Marshal(sharedRecord{Version: 1, Connections: []Conn{bare}})
	ann.record = string(raw)
	b, k := keptMachine(t, ann, "ann", clk)
	good := conn("good", "https://one.example", "ann", clk.t)
	good.AccountID = "u1"
	putBefore(t, b, k, good)
	syncAll(t, b)
	if got := ids(t, b); !slices.Equal(got, []string{"good:good"}) || tokenOf(t, b, "good") != "tok-good" {
		t.Fatalf("%v", got)
	}
	// The machine that has them moves them: now the later one is the account everywhere.
	ann.secrets[secretName("bare")] = `{"token":"tok-bare"}`
	syncAll(t, b)
	if got := ids(t, b); !slices.Equal(got, []string{"bare:bare"}) || tokenOf(t, b, "bare") != "tok-bare" || k.InFile(secretName("good")) {
		t.Fatalf("%v %v", got, k.file)
	}
}

// A hub, or an agent, that cannot say whose machine this is: what is a previous owner's here cannot be told, so nothing
// goes and nothing comes, and nothing the others may have is deleted.
func TestNothingMovesWithAnOlderHub(t *testing.T) {
	clk, ann := newClock(), newPerson()
	a, ka := keptMachine(t, ann, "ann", clk)
	putBefore(t, a, ka, conn("c1", "https://one.example", "ann", clk.t))
	ka.older = true
	c := connectSync(t, a, clk, "tok-1", "Tracker")
	if err := a.Sync(); !errors.Is(err, ErrOlderHub) || ann.reads != 0 || ann.record != "" || ka.file[secretName("c1")] == "" {
		t.Fatalf("%v, %d reads, %q", err, ann.reads, ann.record)
	}
	if err := a.Remove(c.ID); err != nil || ann.secrets[secretName(c.ID)] == "" {
		t.Fatalf("%v %v", err, ann.secrets)
	}
	ka.older = false
	syncAll(t, a)
	if got := idsOf(recordOf(t, ann).Connections); !slices.Equal(got, []string{"c1"}) || ann.secrets[secretName(c.ID)] != "" {
		t.Fatalf("%v %v", got, ann.secrets)
	}
}

// The new owner's record names a connection of the previous one: a runtime of before put it there. It is not theirs,
// and its credentials stay in the file of the machine.
func TestARecordOfARuntimeOfBeforeProvesNothing(t *testing.T) {
	clk, bob := newClock(), newPerson()
	s, k := keptMachine(t, bob, "bob", clk)
	k.handed = true
	alices := conn("c1", "https://one.example", "alice", clk.t)
	putBefore(t, s, k, alices)
	raw, _ := json.Marshal(sharedRecord{Version: 1, Connections: []Conn{alices}})
	bob.record = string(raw)
	other, ko := keptMachine(t, bob, "bob", clk)
	syncAll(t, s, other, s)
	if len(bob.secrets) != 0 || k.file[secretName("c1")] == "" {
		t.Fatalf("the previous owner's credentials went to the new one: %v", bob.secrets)
	}
	if _, private := s.Marked("c1"); !private {
		t.Fatal("not marked as the previous owner's")
	}
	if _, err := ko.Reveal(secretName("c1")); err == nil {
		t.Fatal("the other machine reads the credentials")
	}
}

// What was connected since the machine is its owner's is theirs, and goes where theirs go; the rest stays.
func TestConnectedSinceTheMachineIsTheirs(t *testing.T) {
	clk, bob := newClock(), newPerson()
	s, k := keptMachine(t, bob, "bob", clk)
	k.handed, k.since = true, clk.t
	putBefore(t, s, k, conn("before", "https://one.example", "alice", clk.t.Add(-time.Hour)), conn("since", "https://two.example", "bob", clk.t.Add(time.Hour)))
	syncAll(t, s)
	if got := idsOf(recordOf(t, bob).Connections); !slices.Equal(got, []string{"since"}) || bob.secrets[secretName("before")] != "" {
		t.Fatalf("%v %v", got, bob.secrets)
	}
}

// The machine becomes another's in the middle of a round: the round ends, and the new owner's record is untouched.
func TestARoundOfThePersonBefore(t *testing.T) {
	clk, ann, bob := newClock(), newPerson(), newPerson()
	s, k := keptMachine(t, ann, "ann", clk)
	putBefore(t, s, k, conn("c1", "https://one.example", "ann", clk.t))
	k.handOver = func() { k.owner, k.tag, k.handed = bob, "bob", true }
	if err := s.Sync(); err == nil || bob.record != "" {
		t.Fatalf("%v %q", err, bob.record)
	}
}

// Credentials that cannot be moved hold their own connection only.
func TestOneUnreadableSecretHoldsItsOwnConnection(t *testing.T) {
	clk, ann := newClock(), newPerson()
	s, k := keptMachine(t, ann, "ann", clk)
	putBefore(t, s, k, conn("bad", "https://one.example", "ann", clk.t), conn("good", "https://two.example", "ann", clk.t))
	k.file[secretName("bad")] = "does-not-open"
	syncAll(t, s)
	if got := idsOf(recordOf(t, ann).Connections); !slices.Equal(got, []string{"good"}) || ann.secrets[secretName("good")] == "" {
		t.Fatalf("%v", got)
	}
	if here := s.SyncState().Here; len(here) != 1 || here[0].ID != "bad" || here[0].Reason != StayHeld {
		t.Fatalf("%+v", here)
	}
}

func TestTheLoopBringsTheListWithNobodyLooking(t *testing.T) {
	clk, ann := newClock(), newPerson()
	a, ka := keptMachine(t, ann, "ann", clk)
	putBefore(t, a, ka, conn("c1", "https://one.example", "ann", clk.t))
	syncAll(t, a)
	b, _ := keptMachine(t, ann, "ann", clk)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	for end := time.Now().Add(5 * time.Second); b.SyncState().At.IsZero(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the loop made no round")
		}
	}
	cancel()
	<-done
	f, err := b.readAll()
	if err != nil || len(f.Connections) != 1 {
		t.Fatalf("%+v %v", f, err)
	}
}
