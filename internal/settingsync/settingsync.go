// Package settingsync keeps the settings of harnessly itself the same on every machine of a person. A machine keeps its
// settings in files of its own, as before; the hub keeps, for each person, the last value of each setting they chose with
// the time of the choice (internal/hubproto/settings.go), and this package brings the two together:
//
//   - each setting goes by itself, and of two changes of one the later wins; a setting nobody ever chose is not sent, so
//     it never replaces a choice;
//   - a value stays on this machine alone when the person says so; until their next choice, when it did not come as their
//     own word (somebody else or an agent changed it here, or it lets agents do more and nobody is known to have said it),
//     and when it was here before the settings followed anybody and lets agents do more than they may by default;
//   - a value this machine cannot take (its provider is not here) leaves the default in force here and the choice whole
//     for the other machines, and is tried again;
//   - a machine that got another owner drops what the owner before chose and takes nothing of it along.
//
// docs/hub/settings-sync.md says it for people.
package settingsync

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/appstore"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// ErrNotYet is what Fits says when this machine cannot tell yet: nothing is changed until it can.
var ErrNotYet = errors.New("settingsync: not known yet")

// ErrPersonChanged is a Link's answer that the machine is another person's than the one the request was for.
var ErrPersonChanged = errors.New("settingsync: the machine is another person's")

// Item is one setting that follows the person.
type Item struct {
	Key string
	// Default is the value when nobody chose one.
	Default string
	Get     func() (string, error)
	// Take puts in force what the person chose on another machine.
	Take func(value string) error
	// Fits says, in words for the person, why this machine cannot take a value; nil, it can. ErrNotYet: ask again later.
	Fits func(value string) error
	// Widens says that a value lets agents do more, asks the person less or tells others more than the person may want: it
	// goes to the other machines by the owner's own word only.
	Widens func(value string) bool
	// Pinned says, in words, what of this machine has the last word over the person's choice; "" is nothing.
	Pinned func() string
}

func (it Item) widens(v string) bool { return it.Widens != nil && it.Widens(v) }

func (it Item) pinned() string {
	if it.Pinned == nil {
		return ""
	}
	return it.Pinned()
}

func (it Item) fits(v string) error {
	if it.Fits == nil {
		return nil
	}
	return it.Fits(v)
}

// Link carries a request to the hub.
type Link interface {
	Sync(ctx context.Context, in hubproto.SettingsSync) (hubproto.SettingsKept, error)
}

// Why the value of a setting is this machine's alone.
const (
	// stayOnly: the person said so.
	stayOnly = "only"
	// stayOther: somebody else than the machine's owner chose it here. A choice of the owner that this machine has not
	// heard of yet replaces it.
	stayOther = "other"
	// stayWord: it was changed here without the owner's own word for all their machines (Changed). It is replaced as
	// stayOther is, so tightening elsewhere reaches this machine too.
	stayWord = "word"
	// stayHeld: it was there before the settings followed the person, and is not sent without their word. A choice the
	// person makes on any machine replaces it.
	stayHeld = "held"
)

type entry struct {
	// Value, At and Machine are the person's choice for all their machines as this one knows it; At 0 is none.
	Value   string `json:"value,omitempty"`
	At      int64  `json:"at,omitempty"`
	Machine string `json:"machine,omitempty"`
	// Pending: the choice was made here and the hub has not confirmed it; By is the account whose page made it, when known.
	Pending bool   `json:"pending,omitempty"`
	By      string `json:"by,omitempty"`
	Stay    string `json:"stay,omitempty"`
	// Other is the account that put the value in force here when it is not the owner's as this machine knows the owner, and
	// OtherAt when: should the machine turn out to be theirs, the value is their choice.
	Other   string `json:"other,omitempty"`
	OtherAt int64  `json:"otherAt,omitempty"`
	// Lacks is why the choice is not in force here, and Instead what this machine went over to by itself in place of it.
	Lacks   string `json:"lacks,omitempty"`
	Instead string `json:"instead,omitempty"`
}

// passing says that the value stays here only until the owner's next choice.
func (e *entry) passing() bool { return e.Stay == stayOther || e.Stay == stayWord }

func (e *entry) stay(why string) { e.Stay, e.Other, e.OtherAt = why, "", 0 }

type state struct {
	// Person and Account are the tags of the machine's owner as the hub last named them; "" before the first answer.
	Person  string            `json:"person,omitempty"`
	Account string            `json:"account,omitempty"`
	Entries map[string]*entry `json:"entries"`
	// Seen are the values that were in force here when this file was written: one that is another at the start was
	// changed by a version of harnessly that knew nothing of this file.
	Seen map[string]string `json:"seen"`
}

// Config is what a Sync works with. Path, Items, Link and On are needed.
type Config struct {
	// Path is the file of what this machine knows of the person's choices.
	Path  string
	Items []Item
	Link  Link
	// On says whether this machine takes part.
	On func() bool
	// ChosenAt is when the value in force was chosen on this machine by its own journal, Unix ms; 0 is not known.
	ChosenAt func(key string) int64
	// Applied is told of a choice of another machine that came into force here.
	Applied func(key, old, value, machine string)
	// Refuse says why a value may not leave the machine at all; nil refuses nothing.
	Refuse func(value string) error
	Log    func(msg string, kv ...string)
	Now    func() time.Time
	// Rest is how long to wait after a failure of this kind; 0 leaves it to the doubling.
	Rest func(err error) time.Duration
}

// Sync is the settings of one data folder.
type Sync struct {
	cfg   Config
	items map[string]Item
	kick  chan struct{}
	turn  chan struct{}

	mu sync.Mutex
	st state
	// fresh are the settings whose value here was not chosen through this package (before it, or past it).
	fresh   map[string]bool
	lastOK  time.Time
	lastTry time.Time
	err     error

	movedMu sync.Mutex
	moved   map[string]bool
}

const (
	every     = 2 * time.Minute
	retryMin  = 5 * time.Second
	askAgain  = 15 * time.Second
	callLimit = 45 * time.Second
)

// New is the settings of a data folder. It asks nobody: the first round does.
func New(cfg Config) *Sync {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = func(string, ...string) {}
	}
	s := &Sync{cfg: cfg, items: map[string]Item{}, kick: make(chan struct{}, 1), turn: make(chan struct{}, 1),
		fresh: map[string]bool{}, moved: map[string]bool{}}
	if raw, err := os.ReadFile(cfg.Path); err == nil {
		_ = json.Unmarshal(raw, &s.st)
	}
	if s.st.Entries == nil {
		s.st.Entries = map[string]*entry{}
	}
	for k, e := range s.st.Entries {
		if e == nil {
			delete(s.st.Entries, k)
		}
	}
	for _, it := range cfg.Items {
		s.items[it.Key] = it
		if seen, ok := s.st.Seen[it.Key]; !ok || s.value(it) != seen {
			s.fresh[it.Key] = true
		}
	}
	return s
}

func (s *Sync) value(it Item) string {
	v, err := it.Get()
	if err != nil {
		return it.Default
	}
	return v
}

func (s *Sync) entry(key string) *entry {
	e := s.st.Entries[key]
	if e == nil {
		e = &entry{}
		s.st.Entries[key] = e
	}
	return e
}

// save writes the state; the caller holds mu.
func (s *Sync) save() {
	s.st.Seen = map[string]string{}
	for key, it := range s.items {
		if !s.fresh[key] && it.pinned() == "" {
			s.st.Seen[key] = s.value(it)
		}
	}
	raw, err := json.Marshal(s.st)
	if err == nil {
		err = appstore.WriteFileAtomic(s.cfg.Path, raw)
	}
	if err != nil {
		s.cfg.Log("settings: what follows the person was not written down", "error", err.Error())
	}
}

// Who made a change.
type Who struct {
	// Account is the tag (hubproto.AccountTag) of the address the page session is signed in with; "" is not known, which
	// is the machine's own page.
	Account string
	// AtOnce: an agent made it without a yes of the person to this very change. Whoever may write in its chat may have
	// asked for it.
	AtOnce bool
}

// foreign says that a change came from the page of somebody else than the machine's owner; the caller holds mu.
func (s *Sync) foreign(by Who) bool {
	return by.Account != "" && s.st.Account != "" && by.Account != s.st.Account
}

// Follows says whether a setting is one of those that follow the person.
func (s *Sync) Follows(key string) bool {
	_, ok := s.items[key]
	return ok
}

// Changed is told that a setting was changed on this machine: the choice goes to the person's other machines, unless
// the setting stays here.
func (s *Sync) Changed(key string, by Who) {
	it, ok := s.items[key]
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, v := s.entry(key), s.value(it)
	delete(s.fresh, key)
	switch {
	case it.pinned() != "":
		// What a pin makes of the setting is the machine's value, not a choice of the person.
	case s.foreign(by):
		if e.Stay != stayOnly {
			e.Stay = stayOther
		}
		e.Other, e.OtherAt = by.Account, s.cfg.Now().UnixMilli()
	case e.Stay == stayOnly:
		e.stay(stayOnly)
	case by.AtOnce, it.widens(v) && (by.Account == "" || !s.cfg.On()):
		// An agent does not speak for all the machines, a page that names nobody does not loosen them, and a machine that
		// is out of the sync does not do it the day it comes back. The person can still say it (Put).
		e.stay(stayWord)
	default:
		s.choose(e, v, by.Account)
	}
	s.save()
}

// choose makes v the person's choice for all their machines from now; the caller holds mu.
func (s *Sync) choose(e *entry, v, by string) {
	*e = entry{Value: v, At: max(s.cfg.Now().UnixMilli(), e.At+1), Pending: true, By: by}
	s.Soon()
}

// Where a setting's value is to hold (Sync.Put).
const (
	// PutHere: the value in force here stays, whatever is chosen elsewhere, and goes nowhere.
	PutHere = "machine"
	// PutEverywhere: the value in force here becomes the person's choice for all their machines.
	PutEverywhere = "all"
	// PutBack: the person's choice for all their machines comes back into force here.
	PutBack = "follow"
)

// ErrNotOwner: a value goes to all the machines of a person by that person's word only.
var ErrNotOwner = errors.New("settingsync: not the machine's owner")

// ErrUnknown: no such setting, or no such place.
var ErrUnknown = errors.New("settingsync: no such setting or place")

// Put says where the value of a setting is to hold.
func (s *Sync) Put(key, where string, by Who) error {
	it, ok := s.items[key]
	if !ok || where != PutHere && where != PutEverywhere && where != PutBack {
		return ErrUnknown
	}
	var told []applied
	s.mu.Lock()
	if where == PutEverywhere && (by.AtOnce || s.foreign(by)) {
		s.mu.Unlock()
		return ErrNotOwner
	}
	if where == PutEverywhere && it.pinned() != "" {
		s.mu.Unlock()
		return ErrUnknown
	}
	e := s.entry(key)
	delete(s.fresh, key)
	switch where {
	case PutHere:
		if s.foreign(by) || by.AtOnce {
			// Only the owner takes a setting of their machine out of what they choose elsewhere.
			if e.Stay == "" || e.Stay == stayHeld {
				e.stay(stayOther)
			}
			break
		}
		if e.Pending {
			// Not sent, so it was never anybody's but this machine's: the hub's choice, if any, is read again.
			*e = entry{}
		}
		e.stay(stayOnly)
		e.Lacks, e.Instead = "", ""
	case PutEverywhere:
		s.choose(e, s.value(it), by.Account)
	case PutBack:
		if e.stay(""); e.At > 0 {
			told = s.apply(it, e, told)
		} else if s.value(it) != it.Default {
			e.Stay = stayHeld
		}
	}
	s.save()
	s.mu.Unlock()
	s.tell(told)
	s.Soon()
	return nil
}

// Moved is told that the values of these settings may have been changed past the person (an account they name was
// removed or replaced). It takes no lock of a round, so it may be called from anywhere.
func (s *Sync) Moved(keys ...string) {
	s.movedMu.Lock()
	for _, k := range keys {
		s.moved[k] = true
	}
	s.movedMu.Unlock()
	s.Soon()
}

// takeMoved notes what this machine went over to by itself when what a choice names went away here; the caller holds mu.
// It is no choice of the person: theirs stays for the machines that can take it, and comes back here once this one can.
func (s *Sync) takeMoved() {
	s.movedMu.Lock()
	keys := s.moved
	s.moved = map[string]bool{}
	s.movedMu.Unlock()
	for key := range keys {
		it, ok := s.items[key]
		e := s.st.Entries[key]
		if !ok || e == nil || e.At == 0 || e.Stay != "" {
			continue
		}
		v := s.value(it)
		if v == e.Value {
			continue
		}
		if e.Instead = v; v == it.Default {
			e.Instead = ""
		}
		if err := it.fits(e.Value); err != nil && !errors.Is(err, ErrNotYet) {
			e.Lacks = err.Error()
		}
	}
	if len(keys) > 0 {
		s.save()
	}
}

type applied struct{ key, old, value, machine string }

func (s *Sync) tell(list []applied) {
	for _, a := range list {
		if s.cfg.Applied != nil {
			s.cfg.Applied(a.key, a.old, a.value, a.machine)
		}
	}
}

// apply puts the person's choice in force here, or the default where this machine cannot take it and has not gone over to
// something else by itself; the caller holds mu.
func (s *Sync) apply(it Item, e *entry, told []applied) []applied {
	if it.pinned() != "" {
		return told
	}
	now := s.value(it)
	if now == e.Value {
		// In force already: what runs on it says itself when it stops working, and it is not taken away behind its back.
		e.Lacks, e.Instead = "", ""
		return told
	}
	err := it.fits(e.Value)
	switch {
	case errors.Is(err, ErrNotYet):
		return told
	case err != nil:
		if e.Lacks = err.Error(); now != it.Default && now != e.Instead {
			if err := it.Take(it.Default); err != nil {
				s.cfg.Log("settings: the default was not put back", "setting", it.Key, "error", err.Error())
			}
		}
		return told
	}
	if err = it.Take(e.Value); err == nil && s.value(it) != e.Value {
		err = errors.New(locale.Pick("this machine did not keep the value", "эта машина не сохранила значение"))
	}
	if err != nil {
		e.Lacks = err.Error()
		s.cfg.Log("settings: a choice of another machine was not taken", "setting", it.Key, "error", err.Error())
		return told
	}
	e.Lacks, e.Instead = "", ""
	return append(told, applied{it.Key, now, e.Value, e.Machine})
}

// Round brings this machine and the hub together once. Rounds do not overlap; without the sync it does nothing.
func (s *Sync) Round(ctx context.Context) error {
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if !s.cfg.On() {
		return nil
	}
	err := s.round(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastTry, s.err = s.cfg.Now(), err; err == nil {
		s.lastOK = s.lastTry
	}
	return err
}

func (s *Sync) round(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	// The first request of a machine that knows no person asks whose it is, the second sends what was chosen here; one more
	// for a machine that changed hands in between, and one for what was changed meanwhile.
	ask := false
	for range 4 {
		s.mu.Lock()
		s.takeMoved()
		in := s.request(ask)
		s.mu.Unlock()
		kept, err := s.cfg.Link.Sync(ctx, in)
		if errors.Is(err, ErrPersonChanged) && !ask {
			ask = true
			continue
		}
		if err != nil {
			return err
		}
		ask = false
		if !s.cfg.On() {
			// Switched off while the hub was asked: nothing of its answer is taken.
			return nil
		}
		s.mu.Lock()
		told := s.adopt(in, kept)
		more := len(s.request(false).Set) > 0
		s.save()
		s.mu.Unlock()
		s.tell(told)
		if !more {
			return nil
		}
	}
	return nil
}

// request is what this machine has for the hub; ask is a question alone. The caller holds mu.
func (s *Sync) request(ask bool) hubproto.SettingsSync {
	if ask || s.st.Person == "" {
		return hubproto.SettingsSync{}
	}
	in := hubproto.SettingsSync{Person: s.st.Person}
	for key, e := range s.st.Entries {
		if !e.Pending || len(in.Set) == hubproto.MaxSettings {
			continue
		}
		v := hubproto.SettingValue{Key: key, Value: e.Value, At: e.At}
		err := error(nil)
		if s.cfg.Refuse != nil {
			err = s.cfg.Refuse(e.Value)
		}
		if err != nil || !v.OK() {
			s.cfg.Log("settings: a value stays on this machine, it may not leave it", "setting", key)
			*e = entry{Stay: stayOnly}
			continue
		}
		in.Set = append(in.Set, v)
	}
	slices.SortFunc(in.Set, func(a, b hubproto.SettingValue) int { return int(a.At - b.At) })
	return in
}

// adopt takes the hub's answer to in; the caller holds mu.
func (s *Sync) adopt(in hubproto.SettingsSync, kept hubproto.SettingsKept) (told []applied) {
	chosen := map[string]hubproto.SettingValue{}
	for _, v := range kept.Settings {
		if v.OK() {
			chosen[v.Key] = v
		}
	}
	first := s.st.Person == ""
	// The person's tag is the hub's own: on another hub, or on one that was made anew, the same address is the same person,
	// and what this machine knows of their choices goes to that hub below.
	if !first && s.st.Person != kept.Person && (kept.Account != s.st.Account || kept.Account == hubproto.AccountTag("")) {
		s.handOver(kept, chosen)
	}
	s.st.Person, s.st.Account = kept.Person, kept.Account
	if first {
		for key, e := range s.st.Entries {
			// Changed here before the hub said whose machine it is.
			switch it, ok := s.items[key]; {
			case !ok || !e.Pending:
			case e.By != "" && e.By != kept.Account:
				*e = entry{Stay: stayOther, Other: e.By, OtherAt: e.At}
			case kept.Handed && e.By == "" && e.At < kept.Since:
				*e = entry{}
				s.fresh[it.Key] = true
			}
		}
	}
	for key := range s.fresh {
		s.settle(s.items[key], kept, first)
	}
	clear(s.fresh)

	sent := map[string]int64{}
	for _, v := range in.Set {
		sent[v.Key] = v.At
	}
	for key, e := range s.st.Entries {
		v, has := chosen[key]
		switch at, was := sent[key]; {
		case has && (v.At >= e.At || e.Pending && was && at == e.At):
			if e.passing() && (v.At > e.At || v.Value != e.Value) {
				// A choice of the owner this machine had not heard of, not the hub's word on the one it knew.
				e.stay("")
			}
			e.Value, e.At, e.Machine, e.Pending, e.By = v.Value, v.At, v.Machine, false, ""
		case e.At > 0:
			// The hub has an earlier choice or none (it came back from an earlier copy, or it is another hub): this machine
			// still knows the later one.
			e.Pending = true
		}
	}
	for key, it := range s.items {
		v, has := chosen[key]
		e := s.st.Entries[key]
		if e == nil && has {
			e = s.entry(key)
			e.Value, e.At, e.Machine = v.Value, v.At, v.Machine
		}
		if e == nil || e.At == 0 || e.Pending || e.Stay == stayOnly || e.passing() {
			continue
		}
		e.Stay = ""
		told = s.apply(it, e, told)
	}
	return told
}

// settle decides what a value is that was in force here before this package kept it; the caller holds mu.
func (s *Sync) settle(it Item, kept hubproto.SettingsKept, first bool) {
	e, v := s.entry(it.Key), s.value(it)
	if e.Stay == stayOnly || e.passing() || it.pinned() != "" {
		// Whose the value was is not known of the one that is here now.
		e.Other, e.OtherAt = "", 0
		return
	}
	var at int64
	if s.cfg.ChosenAt != nil {
		at = s.cfg.ChosenAt(it.Key)
	}
	// Nobody chose the default, unless the journal says when somebody did; one that needs the owner's word is not sent.
	if v == it.Default && (at <= e.At || it.widens(v)) {
		return
	}
	if first && kept.Handed && at < kept.Since {
		// The owner before may have chosen it: it is not sent as this person's, and it does not let agents do more.
		if it.widens(v) {
			if err := it.Take(it.Default); err != nil {
				s.cfg.Log("settings: the default was not put back", "setting", it.Key, "error", err.Error())
			}
			return
		}
		e.Stay = stayHeld
		return
	}
	if it.widens(v) {
		e.Stay = stayHeld
		return
	}
	if at = max(at, 1); at > e.At {
		*e = entry{Value: v, At: at, Pending: true}
	}
}

// handOver clears what the owner before chose, before the new owner's choices are taken; the caller holds mu. What a page
// session of the new owner changed here, before this machine knew it is theirs, is their choice.
func (s *Sync) handOver(kept hubproto.SettingsKept, chosen map[string]hubproto.SettingValue) {
	s.cfg.Log("settings: the machine is another person's; the settings of the one before are dropped")
	entries := map[string]*entry{}
	for key, it := range s.items {
		v := s.value(it)
		if e := s.st.Entries[key]; e != nil && e.Other != "" && e.Other == kept.Account && !s.fresh[key] && it.pinned() == "" {
			if it.widens(v) && (kept.Since == 0 || e.OtherAt < kept.Since) {
				// Said for this machine as its guest: no word for all of theirs.
				entries[key] = &entry{Stay: stayHeld}
			} else {
				entries[key] = &entry{Value: v, At: e.OtherAt, Pending: true, By: e.Other}
			}
			continue
		}
		if theirs, has := chosen[key]; has && it.pinned() == "" && it.fits(theirs.Value) == nil {
			// The new owner's own choice is put in force next; a default in between would be seen by nobody.
			continue
		}
		if v != it.Default {
			if err := it.Take(it.Default); err != nil {
				s.cfg.Log("settings: the default was not put back", "setting", key, "error", err.Error())
			}
		}
	}
	s.st.Entries = entries
	clear(s.fresh)
}

// Soon asks for a round as soon as the loop can make one.
func (s *Sync) Soon() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Read is told that somebody looks at the settings: a round follows when the last one is not of this moment.
func (s *Sync) Read() {
	s.mu.Lock()
	old := s.err == nil && s.cfg.Now().Sub(s.lastTry) > askAgain
	s.mu.Unlock()
	if old {
		s.Soon()
	}
}

// Run keeps the settings together until ctx ends.
func (s *Sync) Run(ctx context.Context) {
	wait := retryMin
	for {
		err := s.Round(ctx)
		if ctx.Err() != nil {
			return
		}
		next, rest := every, time.Duration(0)
		if err != nil {
			if s.cfg.Rest != nil {
				rest = s.cfg.Rest(err)
			}
			if next = rest; next == 0 {
				next = wait
				wait = min(2*wait, every)
			}
		} else {
			wait = retryMin
		}
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-s.kick:
			t.Stop()
		}
	}
}

// Status is how the sync goes: when it last went through and what the last round failed with.
func (s *Sync) Status() (at time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastOK, s.err
}

// Met says whether the hub ever said whose machine this is.
func (s *Sync) Met() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Person != ""
}

// Value is what a setting is on this machine now, as the sync carries it.
func (s *Sync) Value(key string) string {
	it, ok := s.items[key]
	if !ok {
		return ""
	}
	return s.value(it)
}

// Everywhere says whether a change of the setting made here now would go to all the machines of the person.
func (s *Sync) Everywhere(key string) bool {
	it, ok := s.items[key]
	if !ok || it.pinned() != "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.st.Entries[key]
	return e == nil || e.Stay != stayOnly
}

// Where a value comes from (Place.From).
const (
	// FromDefault: nobody chose it.
	FromDefault = "default"
	// FromAll: the person's choice for all their machines.
	FromAll = "all"
	// FromHere: this machine's own; the person said so, or the machine does not take part.
	FromHere = "machine"
	// FromOther: somebody else than the machine's owner chose it here, so it stays here.
	FromOther = "guest"
	// FromHeld: it was chosen here before the settings followed the person.
	FromHeld = "before"
	// FromWord: it was changed here without the owner's own word for all their machines, so it stays here until their next
	// choice.
	FromWord = "word"
	// FromLacks: the default, or what the machine went over to by itself (Place.Instead), for it cannot take the person's
	// choice.
	FromLacks = "lacks"
	// FromPinned: this machine's environment, or the installation, has the last word.
	FromPinned = "pinned"
)

// Place is where the value of a setting comes from.
type Place struct {
	From string
	// Why are the words of FromPinned and FromLacks.
	Why string
	// Chosen says that there is a choice for all machines: Value, made on Machine at At; Waits, the hub has not heard of it.
	Chosen, Waits bool
	// Instead: this machine went over to something else than the default by itself (FromLacks).
	Instead bool
	Value   string
	Machine string
	At      int64
}

// Place says where the value of a setting comes from; ok is false for one that does not follow the person.
func (s *Sync) Place(key string) (p Place, ok bool) {
	it, ok := s.items[key]
	if !ok {
		return p, false
	}
	why, v := it.pinned(), s.value(it)
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.st.Entries[key]
	if e == nil {
		e = &entry{}
	}
	if e.At > 0 {
		p.Chosen, p.Waits, p.Value, p.Machine, p.At = true, e.Pending, e.Value, e.Machine, e.At
	}
	switch {
	case why != "":
		p.From, p.Why = FromPinned, why
	case e.Stay == stayOnly:
		p.From = FromHere
	case e.Stay == stayOther:
		p.From = FromOther
	case e.Stay == stayWord:
		p.From = FromWord
	case e.Stay == stayHeld:
		p.From = FromHeld
	case e.Lacks != "":
		p.From, p.Why, p.Instead = FromLacks, e.Lacks, e.Instead != ""
	case e.At > 0:
		p.From = FromAll
	case v == it.Default:
		p.From = FromDefault
	default:
		p.From = FromHere
	}
	return p, true
}
