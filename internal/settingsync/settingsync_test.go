package settingsync

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// fakeHub keeps the settings of people as the hub does; each link is one machine.
type fakeHub struct {
	now  time.Time
	kept map[string]map[string]hubproto.SettingValue
	down error
}

type link struct {
	hub            *fakeHub
	name, person   string
	handed         bool
	since          int64
	sent           []hubproto.SettingsSync
	before, during func()
	// address is the name in the address the person signs in with; "" is their own.
	address string
}

func (l *link) Sync(_ context.Context, in hubproto.SettingsSync) (hubproto.SettingsKept, error) {
	if l.before != nil {
		f := l.before
		l.before = nil
		f()
	}
	if l.hub.down != nil {
		return hubproto.SettingsKept{}, l.hub.down
	}
	l.sent = append(l.sent, in)
	if in.Person != "" && in.Person != hubproto.PersonTag(l.person) {
		return hubproto.SettingsKept{}, ErrPersonChanged
	}
	if in.Person == "" && len(in.Set) > 0 {
		return hubproto.SettingsKept{}, errors.New("nobody named")
	}
	mine := l.hub.kept[l.person]
	if mine == nil {
		mine = map[string]hubproto.SettingValue{}
		l.hub.kept[l.person] = mine
	}
	for _, v := range in.Set {
		v.At, v.Machine = min(v.At, l.hub.now.UnixMilli()), l.name
		if v.At > mine[v.Key].At {
			mine[v.Key] = v
		}
	}
	out := hubproto.SettingsKept{Person: hubproto.PersonTag(l.person), Account: account(cmp.Or(l.address, l.person)), Handed: l.handed, Since: l.since}
	for _, v := range mine {
		out.Settings = append(out.Settings, v)
	}
	if l.during != nil {
		f := l.during
		l.during = nil
		f()
	}
	return out, nil
}

func account(person string) string { return hubproto.AccountTag(person + "@example.org") }

const (
	idle  = "runtime.idleStop"
	loose = "runtime.delegation.anyChat"
	model = "background.titles"
	keep  = "telemetry"
)

var defaults = map[string]string{idle: "off", loose: "off", model: "default", keep: "on"}

type machine struct {
	t       *testing.T
	s       *Sync
	link    *link
	values  map[string]string
	lacks   map[string]bool
	chosen  map[string]int64
	pinned  string
	off     bool
	applied []string
	path    string
	hub     *fakeHub
}

func (m *machine) config() Config {
	cfg := Config{Path: m.path, Link: m.link, On: func() bool { return !m.off }, Now: func() time.Time { return m.hub.now },
		ChosenAt: func(key string) int64 { return m.chosen[key] },
		Applied:  func(key, _, value, from string) { m.applied = append(m.applied, key+"="+value+" from "+from) },
		Refuse: func(v string) error {
			if strings.Contains(v, "token-of-a-sign-in") {
				return errors.New("no")
			}
			return nil
		}}
	for _, key := range []string{idle, loose, model, keep} {
		cfg.Items = append(cfg.Items, Item{Key: key, Default: defaults[key],
			Get:  func() (string, error) { return m.values[key], nil },
			Take: func(v string) error { m.values[key] = v; return nil },
			Fits: func(v string) error {
				if m.lacks[v] {
					return errors.New("no such model here")
				}
				return nil
			},
			Widens: func(v string) bool { return (key == loose || key == keep) && v == "on" },
			Pinned: func() string {
				if key == keep {
					return m.pinned
				}
				return ""
			}})
	}
	return cfg
}

func (m *machine) restart() { m.s = New(m.config()) }

func (h *fakeHub) machine(t *testing.T, name, person string, values map[string]string) *machine {
	m := &machine{t: t, hub: h, link: &link{hub: h, name: name, person: person}, values: map[string]string{}, lacks: map[string]bool{},
		chosen: map[string]int64{}, path: filepath.Join(t.TempDir(), "v2", "settings-sync.json")}
	for k, v := range defaults {
		m.values[k] = v
	}
	for k, v := range values {
		m.values[k] = v
	}
	m.restart()
	return m
}

func newHub() *fakeHub {
	return &fakeHub{now: time.UnixMilli(1_700_000_000_000), kept: map[string]map[string]hubproto.SettingValue{}}
}

func (m *machine) round() {
	m.t.Helper()
	m.hub.now = m.hub.now.Add(time.Second)
	if err := m.s.Round(context.Background()); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) set(key, value string, by Who) {
	m.hub.now = m.hub.now.Add(time.Second)
	m.values[key] = value
	m.s.Changed(key, by)
}

func (m *machine) want(key, value, from string) {
	m.t.Helper()
	p, _ := m.s.Place(key)
	if m.values[key] != value || p.From != from {
		m.t.Errorf("%s on %s is %q (%+v), want %q from %s", key, m.link.name, m.values[key], p, value, from)
	}
}

var ann = Who{Account: account("ann")}

// Two machines of one person: each setting goes by itself, the later change wins, what nobody chose is not sent, and a
// machine that joins later has the person's values at once.
func TestEachSettingFollowsByItself(t *testing.T) {
	h := newHub()
	a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
	a.round()
	b.round()
	if len(h.kept["ann"]) != 0 {
		t.Fatalf("defaults nobody chose were sent: %v", h.kept["ann"])
	}
	a.want(idle, "off", FromDefault)
	a.set(idle, "2h", ann)
	b.set(model, "acme/quick", ann)
	a.round()
	b.round()
	a.round()
	for _, m := range []*machine{a, b} {
		m.want(idle, "2h", FromAll)
		m.want(model, "acme/quick", FromAll)
		m.want(loose, "off", FromDefault)
	}
	if !slices.Contains(b.applied, idle+"=2h from one") || slices.ContainsFunc(b.applied, func(s string) bool { return strings.HasPrefix(s, model) }) {
		t.Errorf("told of %v", b.applied)
	}
	// Changed on both while neither saw the other: the later one, even when the earlier is sent after it.
	a.set(idle, "1h", ann)
	b.set(idle, "6h", ann)
	b.round()
	a.round()
	b.round()
	a.want(idle, "6h", FromAll)
	b.want(idle, "6h", FromAll)
	// Back to the default is a choice too.
	a.set(idle, "off", ann)
	a.round()
	b.round()
	b.want(idle, "off", FromAll)

	c := h.machine(t, "three", "ann", nil)
	c.round()
	c.want(model, "acme/quick", FromAll)
}

// Changes made while the hub does not answer go later, with the time they were made, over a restart too.
func TestOfflineChangesGoLater(t *testing.T) {
	h := newHub()
	a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
	a.round()
	b.round()
	h.down = errors.New("no route")
	a.set(idle, "1h", ann)
	if a.s.Round(context.Background()) == nil {
		t.Fatal("the hub is down")
	}
	if p, _ := a.s.Place(idle); !p.Waits {
		t.Errorf("not said to wait: %+v", p)
	}
	a.restart()
	h.down = nil
	b.set(idle, "2h", ann)
	b.set(model, "acme/quick", ann)
	b.round()
	a.round()
	b.round()
	a.want(idle, "2h", FromAll)
	b.want(idle, "2h", FromAll)
	a.want(model, "acme/quick", FromAll)
}

// A change made while the hub is being asked is neither lost nor overwritten by the answer.
func TestAChangeDuringTheRound(t *testing.T) {
	h := newHub()
	a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
	a.round()
	b.set(idle, "2h", ann)
	b.round()
	a.link.during = func() { a.set(idle, "6h", ann) }
	a.round()
	b.round()
	a.want(idle, "6h", FromAll)
	b.want(idle, "6h", FromAll)
}

// What was chosen before the settings followed the person: sent with the time of the journal, or as older than any
// choice; a value that lets agents do more is not sent without the person's word.
func TestValuesFromBefore(t *testing.T) {
	h := newHub()
	early := h.now.UnixMilli() - 5000
	a := h.machine(t, "one", "ann", map[string]string{idle: "1h", model: "acme/quick", loose: "on"})
	a.chosen[idle] = early
	b := h.machine(t, "two", "ann", map[string]string{idle: "2h", model: "acme/slow"})
	b.chosen[idle] = early - 1000
	b.chosen[model] = early
	a.round()
	b.round()
	a.round()
	a.want(idle, "1h", FromAll)
	b.want(idle, "1h", FromAll)
	a.want(model, "acme/slow", FromAll)
	a.want(loose, "on", FromHeld)
	b.want(loose, "off", FromDefault)
	if _, sent := h.kept["ann"][loose]; sent {
		t.Error("a loosening from before was sent by itself")
	}
	if err := a.s.Put(loose, PutEverywhere, ann); err != nil {
		t.Fatal(err)
	}
	a.round()
	b.round()
	b.want(loose, "on", FromAll)

	// A choice on another machine replaces the one held here.
	c := h.machine(t, "three", "ann", map[string]string{loose: "on"})
	b.set(loose, "off", ann)
	b.round()
	c.round()
	c.want(loose, "off", FromAll)
}

// A version of harnessly that knows nothing of the sync changed a setting in between: the change is the person's.
func TestAChangeOfAnEarlierVersion(t *testing.T) {
	h := newHub()
	a := h.machine(t, "one", "ann", nil)
	a.set(idle, "2h", ann)
	a.set(model, "acme/quick", ann)
	a.round()
	h.now = h.now.Add(time.Minute)
	a.values[idle], a.chosen[idle] = "6h", h.now.UnixMilli()
	// An account that went away put this back by itself: no journal line, no choice.
	a.values[model] = "default"
	a.restart()
	a.round()
	a.want(idle, "6h", FromAll)
	a.want(model, "acme/quick", FromAll)
}

func TestOnlyOnThisMachine(t *testing.T) {
	h := newHub()
	a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
	a.set(idle, "2h", ann)
	a.round()
	b.round()
	if err := b.s.Put(idle, PutHere, ann); err != nil {
		t.Fatal(err)
	}
	b.set(idle, "6h", ann)
	a.set(idle, "1h", ann)
	a.round()
	b.round()
	b.restart()
	b.round()
	b.want(idle, "6h", FromHere)
	a.want(idle, "1h", FromAll)
	if p, _ := b.s.Place(idle); !p.Chosen || p.Value != "1h" || p.Machine != "one" {
		t.Errorf("what the other machines have: %+v", p)
	}
	if err := b.s.Put(idle, PutBack, ann); err != nil {
		t.Fatal(err)
	}
	b.want(idle, "1h", FromAll)
	// Said before the change went out: it goes nowhere, and the choice of the others is known again.
	b.set(idle, "off", ann)
	if err := b.s.Put(idle, PutHere, ann); err != nil {
		t.Fatal(err)
	}
	b.round()
	b.want(idle, "off", FromHere)
	if h.kept["ann"][idle].Value != "1h" {
		t.Errorf("sent all the same: %+v", h.kept["ann"][idle])
	}
	if err := b.s.Put(idle, "nowhere", ann); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
}

// A model this machine has not leaves the default in force here and the choice whole, and comes into force with the
// model.
func TestAModelThisMachineLacks(t *testing.T) {
	h := newHub()
	a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
	b.lacks["acme/quick"] = true
	a.set(model, "acme/quick", ann)
	a.round()
	b.round()
	b.want(model, "default", FromLacks)
	if p, _ := b.s.Place(model); p.Why != "no such model here" || p.Value != "acme/quick" {
		t.Errorf("%+v", p)
	}
	a.round()
	a.want(model, "acme/quick", FromAll)
	b.lacks = map[string]bool{}
	b.round()
	b.want(model, "acme/quick", FromAll)

	// What is in force is not taken away by a list that is loading.
	b.lacks["acme/quick"] = true
	b.round()
	b.want(model, "acme/quick", FromAll)
	// The account went away here and the runner fell back to the default: no choice of anybody.
	b.values[model] = "default"
	b.s.Moved(model)
	b.round()
	b.want(model, "default", FromLacks)
	b.lacks = map[string]bool{}
	b.round()
	b.want(model, "acme/quick", FromAll)
}

// An account was removed on one machine and its tasks went over to another account there: nobody chose a model, so the
// choice stays whole for the machines that still have it, and is back here with the account.
func TestAModelThatMovedHere(t *testing.T) {
	h := newHub()
	a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
	a.lacks["home/quick"] = true
	a.set(model, "work/quick", ann)
	a.round()
	b.round()
	b.lacks["work/quick"], b.values[model] = true, "home/quick"
	h.down = errors.New("no route")
	b.s.Moved(model)
	if b.s.Round(context.Background()) == nil {
		t.Fatal("the hub is down")
	}
	b.want(model, "home/quick", FromLacks)
	h.down = nil
	for range 2 {
		b.round()
		a.round()
		b.want(model, "home/quick", FromLacks)
		a.want(model, "work/quick", FromAll)
		b.restart()
	}
	if p, _ := b.s.Place(model); !p.Instead || p.Value != "work/quick" || h.kept["ann"][model].Value != "work/quick" {
		t.Errorf("%+v, the hub has %+v", p, h.kept["ann"][model])
	}
	b.lacks = map[string]bool{}
	b.round()
	b.want(model, "work/quick", FromAll)

	// The person can still make it their choice.
	b.lacks["work/quick"], b.values[model] = true, "home/quick"
	b.s.Moved(model)
	b.round()
	if err := b.s.Put(model, PutEverywhere, ann); err != nil {
		t.Fatal(err)
	}
	a.lacks = map[string]bool{}
	b.round()
	a.round()
	a.want(model, "home/quick", FromAll)
}

// Loosening what agents may do goes to all the machines by the owner's own word only.
func TestWhoLoosens(t *testing.T) {
	h := newHub()
	a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
	a.round()
	b.round()
	a.set(loose, "on", Who{AtOnce: true})
	a.round()
	a.want(loose, "on", FromWord)
	if err := a.s.Put(loose, PutEverywhere, Who{AtOnce: true}); !errors.Is(err, ErrNotOwner) {
		t.Errorf("an agent spread it: %v", err)
	}
	guest := Who{Account: account("bob")}
	b.set(loose, "on", guest)
	b.set(idle, "6h", guest)
	b.round()
	b.want(loose, "on", FromOther)
	b.want(idle, "6h", FromOther)
	if err := b.s.Put(loose, PutEverywhere, guest); !errors.Is(err, ErrNotOwner) {
		t.Errorf("a guest spread it: %v", err)
	}
	if len(h.kept["ann"]) != 0 {
		t.Fatalf("sent: %v", h.kept["ann"])
	}
	a.set(idle, "2h", Who{AtOnce: true})
	a.round()
	a.want(idle, "2h", FromWord)
	if len(h.kept["ann"]) != 0 {
		t.Errorf("an agent whose chat a guest may write in changed all machines: %v", h.kept["ann"])
	}
	// Set while the machine was out of the sync, it does not go out the day it comes back.
	b.off = true
	b.s.Changed(loose, Who{})
	b.set(keep, "off", ann)
	b.off = false
	b.round()
	if _, sent := h.kept["ann"][loose]; sent || h.kept["ann"][keep].Value != "off" {
		t.Errorf("after the switch came back: %v", h.kept["ann"])
	}
	if err := b.s.Put(loose, PutEverywhere, ann); err != nil {
		t.Fatal(err)
	}
	b.round()
	a.round()
	if h.kept["ann"][loose].Value != "on" {
		t.Error("the owner's own word goes to all")
	}
	a.want(loose, "on", FromAll)
}

// What came into force on a machine without the owner's word for all lasts until their next choice: tightening reaches
// it, and their own change on its page puts the setting back on the way of all.
func TestTighteningReachesALooseMachine(t *testing.T) {
	for name, loosen := range map[string]func(b *machine){
		"an agent":              func(b *machine) { b.set(loose, "on", Who{AtOnce: true}) },
		"a page with no name":   func(b *machine) { b.set(loose, "on", Who{}) },
		"a guest":               func(b *machine) { b.set(loose, "on", Who{Account: account("bob")}) },
		"a guest who pinned it": func(b *machine) { b.set(loose, "on", Who{}); _ = b.s.Put(loose, PutHere, Who{Account: account("bob")}) },
		"the switch was off":    func(b *machine) { b.off = true; b.set(loose, "on", ann); b.off = false },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHub()
			a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
			// The choice this machine knew before is no answer to the change.
			a.set(loose, "off", ann)
			a.round()
			b.round()
			loosen(b)
			b.round()
			b.restart()
			b.round()
			if p, _ := b.s.Place(loose); b.values[loose] != "on" || p.From != FromWord && p.From != FromOther {
				t.Fatalf("it holds on that machine: %q %+v", b.values[loose], p)
			}
			a.set(loose, "off", ann)
			a.round()
			b.round()
			b.want(loose, "off", FromAll)

			loosen(b)
			b.set(loose, "off", ann)
			b.round()
			b.want(loose, "off", FromAll)
			a.set(loose, "on", ann)
			a.round()
			b.round()
			b.want(loose, "on", FromAll)
		})
	}
	// The hub's word on the choice that was on its way is not a new one.
	h := newHub()
	a := h.machine(t, "one", "ann", nil)
	a.round()
	a.set(loose, "off", ann)
	a.set(loose, "on", Who{AtOnce: true})
	a.round()
	a.round()
	a.want(loose, "on", FromWord)
	if h.kept["ann"][loose].Value != "off" {
		t.Errorf("%v", h.kept["ann"])
	}
}

// What the person switched off so that others learn less is not switched on everywhere without their word either.
func TestReportsAreNotSwitchedOnByOthers(t *testing.T) {
	h := newHub()
	a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
	a.set(keep, "off", ann)
	a.round()
	b.round()
	for _, by := range []Who{{AtOnce: true}, {}, {Account: account("bob")}} {
		b.set(keep, "on", by)
		b.round()
		a.round()
		a.want(keep, "off", FromAll)
	}
	b.set(keep, "on", ann)
	b.round()
	a.round()
	a.want(keep, "on", FromAll)
}

// A machine that got another owner: nothing of the one before goes to the new one or back, the new one's choices are in
// force at once, and what the new one changed on its page meanwhile is theirs.
func TestHandedOver(t *testing.T) {
	h := newHub()
	a, m, bobs := h.machine(t, "one", "ann", nil), h.machine(t, "moved", "ann", nil), h.machine(t, "bobs", "bob", nil)
	bob := Who{Account: account("bob")}
	bobs.set(idle, "6h", bob)
	bobs.round()
	m.set(loose, "on", ann)
	m.set(model, "acme/quick", ann)
	m.round()
	a.round()
	if err := m.s.Put(idle, PutHere, ann); err != nil {
		t.Fatal(err)
	}
	m.set(idle, "1h", ann)
	h.down = errors.New("no route")
	// Not sent before the machine changed hands.
	m.set(model, "acme/slow", ann)
	m.set(keep, "off", bob)
	h.down = nil
	m.link.person, m.link.handed, m.link.since = "bob", true, h.now.UnixMilli()
	m.round()
	m.want(loose, "off", FromDefault)
	m.want(model, "default", FromDefault)
	m.want(idle, "6h", FromAll)
	m.want(keep, "off", FromAll)
	if h.kept["bob"][keep].Value != "off" {
		t.Errorf("what bob set on his own page: %v", h.kept["bob"])
	}
	if h.kept["ann"][model].Value != "acme/quick" || len(h.kept["ann"]) != 2 {
		t.Errorf("the owner before: %v", h.kept["ann"])
	}
	if len(h.kept["bob"]) > 2 || h.kept["bob"][idle].Value != "6h" {
		t.Errorf("the new owner: %v", h.kept["bob"])
	}
	bobs.round()
	bobs.want(loose, "off", FromDefault)
	a.round()
	a.want(loose, "on", FromAll)
}

// The page of the new owner made changes before the machine heard whose it is: they are theirs, by the time they were made,
// also over what the one before kept here alone. What loosens and was said by a guest stays on this machine.
func TestHandedOverChangeOfTheNewOwner(t *testing.T) {
	h := newHub()
	bob := Who{Account: account("bob")}
	m, bobs := h.machine(t, "moved", "ann", nil), h.machine(t, "bobs", "bob", nil)
	bobs.set(model, "acme/slow", bob)
	bobs.round()
	m.set(idle, "1h", ann)
	m.set(keep, "on", ann)
	m.round()
	if err := m.s.Put(keep, PutHere, ann); err != nil {
		t.Fatal(err)
	}
	m.set(loose, "on", bob)
	h.now = h.now.Add(time.Second)
	m.link.person, m.link.handed, m.link.since = "bob", true, h.now.UnixMilli()
	m.set(idle, "6h", bob)
	m.set(keep, "off", bob)
	m.set(model, "acme/quick", bob)
	h.down = errors.New("relink")
	_ = m.s.Round(context.Background())
	m.restart()
	h.down = nil
	m.round()
	bobs.round()
	for _, x := range []*machine{m, bobs} {
		x.want(idle, "6h", FromAll)
		x.want(keep, "off", FromAll)
		x.want(model, "acme/quick", FromAll)
	}
	m.want(loose, "on", FromHeld)
	bobs.want(loose, "off", FromDefault)
	if h.kept["ann"][idle].Value != "1h" || len(h.kept["ann"]) != 2 {
		t.Errorf("the owner before: %v", h.kept["ann"])
	}

	// A value that is not the guest's any more is not theirs after the hand-over.
	n := h.machine(t, "another", "ann", nil)
	n.round()
	n.set(idle, "6h", bob)
	n.set(idle, "2h", Who{AtOnce: true})
	n.link.person, n.link.handed, n.link.since = "cid", true, h.now.UnixMilli()
	n.round()
	n.want(idle, "off", FromDefault)
}

// The machine went to another hub, or the hub was made anew: the same address is the same person, whose choices are kept
// here and told to that hub by the time they were made. Another address is another person.
func TestAnotherHubOfTheSamePerson(t *testing.T) {
	for _, address := range []string{"ann", "bob"} {
		h := newHub()
		m := h.machine(t, "one", "ann", nil)
		m.set(idle, "1h", ann)
		m.set(keep, "off", ann)
		m.set(model, "acme/quick", ann)
		m.round()
		if err := m.s.Put(model, PutHere, ann); err != nil {
			t.Fatal(err)
		}
		next := newHub()
		next.now = h.now.Add(time.Minute)
		m.hub, m.link.hub = next, next
		m.link.person, m.link.address = "ann-there", address
		next.kept["ann-there"] = map[string]hubproto.SettingValue{idle: {Key: idle, Value: "6h", At: next.now.UnixMilli()}}
		m.round()
		m.want(idle, "6h", FromAll)
		if address == "bob" {
			m.want(keep, "on", FromDefault)
			m.want(model, "default", FromDefault)
			if len(next.kept["ann-there"]) != 1 {
				t.Errorf("sent for another person: %v", next.kept["ann-there"])
			}
			continue
		}
		m.want(keep, "off", FromAll)
		m.want(model, "acme/quick", FromHere)
		if got := next.kept["ann-there"][keep].Value; got != "off" {
			t.Errorf("the new hub was told %q", got)
		}
	}
}

// The version with the sync came to a machine that had changed hands before: what may be the first owner's is not sent
// as the second's and lets agents do nothing.
func TestHandedOverBeforeTheUpgrade(t *testing.T) {
	h := newHub()
	m := h.machine(t, "moved", "bob", map[string]string{idle: "1h", loose: "on", model: "acme/quick"})
	m.link.handed, m.link.since = true, h.now.UnixMilli()
	m.chosen[idle], m.chosen[model] = m.link.since-10, m.link.since+10
	h.now = h.now.Add(time.Second)
	m.round()
	m.want(loose, "off", FromDefault)
	m.want(idle, "1h", FromHeld)
	m.want(model, "acme/quick", FromAll)
	if len(h.kept["bob"]) != 1 {
		t.Errorf("sent %v", h.kept["bob"])
	}
}

func TestThePinAndTheSwitch(t *testing.T) {
	h := newHub()
	a, b := h.machine(t, "one", "ann", nil), h.machine(t, "two", "ann", nil)
	b.pinned = "DO_NOT_TRACK is set"
	a.set(keep, "off", ann)
	a.set(idle, "2h", ann)
	a.round()
	b.round()
	b.want(keep, "on", FromPinned)
	b.want(idle, "2h", FromAll)
	if p, _ := b.s.Place(keep); p.Why == "" || p.Value != "off" {
		t.Errorf("%+v", p)
	}
	// What the pin makes of the value is no choice: neither found at the start nor touched on the page does it go out.
	c := h.machine(t, "three", "cid", map[string]string{keep: "off"})
	c.pinned = "DO_NOT_TRACK is set"
	c.restart()
	c.s.Changed(keep, Who{Account: account("cid")})
	c.round()
	c.restart()
	c.round()
	if err := c.s.Put(keep, PutEverywhere, Who{}); !errors.Is(err, ErrUnknown) {
		t.Errorf("a pinned value for all machines: %v", err)
	}
	if len(h.kept["cid"]) != 0 {
		t.Errorf("a pin went to the other machines: %v", h.kept["cid"])
	}

	b.off = true
	a.set(idle, "6h", ann)
	a.round()
	n := len(b.link.sent)
	b.round()
	if len(b.link.sent) != n || b.values[idle] != "2h" {
		t.Error("a machine out of the sync asked the hub")
	}
	// Switched off while the hub was asked: the answer is not taken.
	b.off = false
	b.link.during = func() { b.off = true }
	b.round()
	if b.values[idle] != "2h" {
		t.Error("taken after the switch")
	}
}

// The hub came back from an earlier copy: the machines still know the choices, and a value that may not travel never does.
func TestLostAndRefused(t *testing.T) {
	h := newHub()
	a := h.machine(t, "one", "ann", nil)
	a.set(idle, "2h", ann)
	a.round()
	h.kept["ann"] = nil
	a.round()
	if h.kept["ann"][idle].Value != "2h" {
		t.Errorf("not told again: %v", h.kept["ann"])
	}
	// An earlier copy with an earlier choice: the later one is still the person's.
	copied := h.kept["ann"][idle]
	a.set(idle, "6h", ann)
	a.round()
	b := h.machine(t, "two", "ann", nil)
	h.kept["ann"][idle] = copied
	a.round()
	a.want(idle, "6h", FromAll)
	b.round()
	b.want(idle, "6h", FromAll)
	a.set(model, "acme/token-of-a-sign-in", ann)
	a.round()
	a.want(model, "acme/token-of-a-sign-in", FromHere)
	for _, in := range a.link.sent {
		for _, v := range in.Set {
			if v.Key == model {
				t.Errorf("sent %+v", v)
			}
		}
	}
}

// The loop makes a round for a change at once and ends with its context.
func TestRun(t *testing.T) {
	h := newHub()
	a := h.machine(t, "one", "ann", nil)
	ctx, cancel := context.WithCancel(context.Background())
	done, asked := make(chan struct{}), make(chan struct{}, 8)
	rest := errors.New("no hub")
	cfg := a.config()
	cfg.Link = linkFunc(func(context.Context, hubproto.SettingsSync) (hubproto.SettingsKept, error) {
		asked <- struct{}{}
		return hubproto.SettingsKept{}, rest
	})
	cfg.Rest = func(error) time.Duration { return time.Hour }
	s := New(cfg)
	go func() { defer close(done); s.Run(ctx) }()
	<-asked
	s.Soon()
	<-asked
	cancel()
	<-done
	if _, err := s.Status(); !errors.Is(err, rest) {
		t.Errorf("status: %v", err)
	}
}

type linkFunc func(context.Context, hubproto.SettingsSync) (hubproto.SettingsKept, error)

func (f linkFunc) Sync(ctx context.Context, in hubproto.SettingsSync) (hubproto.SettingsKept, error) {
	return f(ctx, in)
}
