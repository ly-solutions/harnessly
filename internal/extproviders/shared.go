package extproviders

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// The accounts follow the person: the list of them lies in the hub's safe, and every machine of the person merges its
// registry with it. The order is the hub's word on whose machine this is, the list, the keys, the registry here, the
// list again, and last the keys of what was removed; a step that fails ends the round, and the next one goes on from
// there. A key goes only from this machine's file into the same safe, and its value is in no list, log or answer.

const (
	// SyncEvery is how often the list is looked at when nothing happens here.
	SyncEvery = 5 * time.Minute
	// syncAfterEdit lets the edits of one form become one round.
	syncAfterEdit = 2 * time.Second
	// syncOnList is how fresh the list is when somebody looks at the accounts.
	syncOnList = 30 * time.Second
	// syncRetry is the first wait for a hub that is away; each next one is twice as long, up to SyncEvery.
	syncRetry = 5 * time.Second
	// syncRefused is how long a hub (or this machine's policy) that said no is not asked again.
	syncRefused = 10 * time.Minute
)

// Shared keeps a registry in step with its person's list in the hub.
type Shared struct {
	Svc *Service
	// Safe is the machine's safe; the list lies in its Primary.
	Safe *secrets.Safe
	// On says whether the accounts follow the person on their own.
	On func() bool
	// Ask opens the safe's card of a secret that waits for the person's word that it is for a server.
	Ask func(name, site string)
	// Log gets what happened, by ids and reasons only.
	Log func(level, msg string, kv ...string)
	Now func() time.Time

	round sync.Mutex // one round at a time
	once  sync.Once
	wake  chan struct{}

	mu    sync.Mutex
	state SyncState
	last  time.Time // the last round began
	keys  map[string]bool
	life  context.Context // Run's
	asks  sync.WaitGroup  // askModels
}

// SyncState is what the last round came to.
type SyncState struct {
	// Err is why it failed; nil when it did not, or when there was none yet.
	Err error
	// At is the last round that went through (ms); 0 for none.
	At int64
	// Here are the accounts of this machine that stay on it, Waiting the ones of the list that are not here.
	Here, Waiting []Left
}

// How a round goes.
type direction int

const (
	both direction = iota
	// publish also puts the accounts into the list that the sync leaves alone by itself: private ones, copies.
	publish
	take
)

func (s *Shared) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Shared) log(level, msg string, kv ...string) {
	if s.Log != nil {
		s.Log(level, msg, kv...)
	}
}

func (s *Shared) remote() *secrets.Remote {
	if s.Safe == nil {
		return nil
	}
	r, _ := s.Safe.Server().(*secrets.Remote)
	return r
}

// Following says whether the accounts follow the person now.
func (s *Shared) Following() bool { return s.remote() != nil && s.On != nil && s.On() }

// Named says whether an account of the list, as it was read last, names a secret. known is false when the list was not
// read since the start, or the last round failed, or the accounts do not follow it: another machine may have changed it.
func (s *Shared) Named(ref string) (named, known bool) {
	follows := s.Following()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keys[ref], follows && s.keys != nil && s.state.Err == nil
}

// State is what the last round came to.
func (s *Shared) State() SyncState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.state
	out.Here, out.Waiting = slices.Clone(out.Here), slices.Clone(out.Waiting)
	return out
}

func (s *Shared) waker() chan struct{} {
	s.once.Do(func() { s.wake = make(chan struct{}, 1) })
	return s.wake
}

// Soon asks for a round shortly: an account changed here.
func (s *Shared) Soon() {
	select {
	case s.waker() <- struct{}{}:
	default:
	}
}

// Look asks for a round when the last one is old: somebody looks at the accounts.
func (s *Shared) Look() {
	s.mu.Lock()
	old := s.now().Sub(s.last) >= syncOnList
	s.mu.Unlock()
	if old {
		s.Soon()
	}
}

// Run syncs until ctx ends: at once, again and again, and shortly after a change here.
func (s *Shared) Run(ctx context.Context) {
	wake := s.waker()
	s.mu.Lock()
	s.life = ctx
	s.mu.Unlock()
	retry := syncRetry
	timer := time.NewTimer(0)
	defer timer.Stop()
	refused := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			// A hub that said no is not asked again for every change: the next round brings them all.
			if !refused && s.Following() {
				timer.Reset(syncAfterEdit)
			}
			continue
		case <-timer.C:
		}
		if !s.Following() {
			refused = false
			timer.Reset(syncRetry)
			continue
		}
		err := s.Sync(ctx)
		refused = secrets.ReasonOf(err) == secrets.ReasonDenied
		switch {
		case refused:
			timer.Reset(syncRefused)
		case secrets.ReasonOf(err) == secrets.ReasonUnavailable:
			timer.Reset(retry)
			retry = min(2*retry, SyncEvery)
			continue
		default:
			timer.Reset(SyncEvery)
		}
		retry = syncRetry
	}
}

// Sync is one round, when the accounts follow the person.
func (s *Shared) Sync(ctx context.Context) error {
	if !s.Following() {
		return nil
	}
	return s.run(ctx, both)
}

// Publish puts the accounts of this machine into the list now, the ones the sync leaves alone among them, and takes
// nothing off it. It works while the sync is off, and with a hub that cannot say whose machine this is.
func (s *Shared) Publish(ctx context.Context) error { return s.run(ctx, publish) }

// Take brings the accounts of the list here now, and asks the person about the keys that wait for their word. It works
// while the sync is off, and with a hub that cannot say whose machine this is.
func (s *Shared) Take(ctx context.Context) error {
	err := s.run(ctx, take)
	if err != nil || s.Ask == nil {
		return err
	}
	asked := map[string]bool{}
	for _, w := range s.State().Waiting {
		if w.Reason == ReasonSecretUnbound && w.Secret != "" && !asked[w.Secret+" "+w.Site] {
			asked[w.Secret+" "+w.Site] = true
			s.Ask(w.Secret, w.Site)
		}
	}
	return nil
}

// errStale: the registry changed while the keys were on their way.
var errStale = errors.New("extproviders: the accounts changed meanwhile")

func (s *Shared) run(ctx context.Context, way direction) error {
	s.round.Lock()
	defer s.round.Unlock()
	s.mu.Lock()
	s.last = s.now()
	s.mu.Unlock()
	var err error
	var here, waiting []Left
	for range 3 {
		if here, waiting, err = s.attempt(ctx, way); !errors.Is(err, errStale) {
			break
		}
	}
	if errors.Is(err, errStale) {
		// Somebody is editing: the edit has asked for the next round.
		return nil
	}
	s.mu.Lock()
	was := s.state.Err
	s.state.Err = err
	if err == nil {
		s.state = SyncState{At: s.now().UnixMilli(), Here: here, Waiting: waiting}
	}
	s.mu.Unlock()
	switch {
	case err != nil && (was == nil || was.Error() != err.Error()):
		s.log("warn", "accounts: not synced", "reason", secrets.ReasonOf(err), "error", err.Error())
	case err == nil && was != nil:
		s.log("info", "accounts: synced again")
	}
	return err
}

// turn is one round's view of the safe.
type turn struct {
	s   *Shared
	hub *secrets.Remote
	// person is whose list and safe it is, "" when the hub cannot say.
	person string
	names  map[string]bool
	views  map[string]secrets.View
	// raised are the secrets of this machine's file that the hub has now, by their names in the file.
	raised []string
}

// sites are the servers a secret of the hub is for.
func (t *turn) sites(name string) ([]string, error) {
	if v, ok := t.views[name]; ok {
		return v.Origins, nil
	}
	_, v, err := t.hub.Peek(name)
	if err != nil {
		return nil, err
	}
	t.views[name] = v
	return v.Origins, nil
}

func (t *turn) inFile(name string) bool { return name != "" && t.s.Safe.Local.Has(name) }

// attempt is one attempt of a round.
func (s *Shared) attempt(ctx context.Context, way direction) (here, waiting []Left, err error) {
	hub := s.remote()
	if hub == nil {
		return nil, nil, &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("the machine keeps no safe in a hub")}
	}
	auto := s.Following()
	owner, err := hub.Who()
	switch {
	case errors.Is(err, secrets.ErrWhoUnknown) && way != both:
		// The person asked for this one round. A hub of before gives the list to the machine's owner as it always did.
		auto = false
	case err != nil:
		return nil, nil, err
	}
	raw, err := hub.ReadSys(owner.Person, secrets.SysProviders)
	if err != nil && secrets.ReasonOf(err) != secrets.ReasonNotFound {
		return nil, nil, err
	}
	list, err := ParseList(raw)
	if err != nil {
		return nil, nil, err
	}
	body, file, err := s.Svc.Store.snapshot()
	if err != nil {
		return nil, nil, errors.Join(ErrUnreadable, err)
	}
	was := body
	body.Providers = slices.Clone(body.Providers)
	if owner.Person != "" {
		body.become(owner, list)
	}
	names, err := hub.Names()
	if err != nil {
		return nil, nil, err
	}
	t := &turn{s: s, hub: hub, person: owner.Person, names: names, views: map[string]secrets.View{}}
	m := merging{list: list, wait: map[string]string{}, still: map[string]bool{}, out: map[string]Account{}, now: s.now().UnixMilli(),
		send: auto || way == publish, take: auto || way == take}
	if list.legacy {
		m.list.Accounts = t.usable(list.Accounts)
	}
	if here, err = t.prepare(&body, &m, way == publish); err != nil {
		return nil, nil, err
	}
	m.have = body
	left := map[string]Left{}
	if m.take {
		for _, a := range m.list.Accounts {
			l, err := t.arriving(body, a)
			if err != nil {
				return nil, nil, err
			}
			if l.Reason != "" {
				m.wait[a.ID], left[a.ID] = l.Reason, l
			}
		}
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	out := m.merge()
	for _, w := range out.waiting {
		if l, ok := left[w.ID]; ok {
			w = l
		}
		waiting = append(waiting, w)
	}

	// The registry here.
	if !sameJSON(was, out.body) {
		if err := s.Svc.Store.swap(file, out.body); err != nil {
			return nil, nil, err
		}
		s.tell(was.Providers, out.body.Providers)
	}
	for _, ref := range t.raised {
		_ = s.Safe.Local.Remove(ref)
	}
	s.mu.Lock()
	s.keys = map[string]bool{}
	for _, a := range out.list.Accounts {
		for _, ref := range a.source().SecretRefs() {
			s.keys[ref] = true
		}
	}
	s.mu.Unlock()

	// The list.
	if m.send {
		list.Accounts = slices.Clone(list.Accounts)
		slices.SortFunc(list.Accounts, byAge)
		for id, at := range list.Removed {
			if at <= m.now-removedKeep.Milliseconds() {
				delete(list.Removed, id)
			}
		}
		if len(list.Removed) == 0 {
			list.Removed = nil
		}
		if len(out.list.Removed) == 0 {
			out.list.Removed = nil
		}
		if list.legacy && len(list.Accounts) > 0 || !sameJSON(list, out.list) {
			value, err := out.list.encode()
			if err != nil {
				return nil, nil, err
			}
			if err := hub.WriteSys(owner.Person, secrets.SysProviders, value); err != nil {
				return nil, nil, err
			}
			s.log("info", "accounts: the person's list written")
		}
		if err := s.clean(out); err != nil {
			return nil, nil, err
		}
	}
	return here, waiting, nil
}

func sameJSON(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}

// become makes the registry that of the hub's owner of this machine. The accounts that were here before the machine was
// this person's are not theirs to publish: they stay, on this machine alone. Two kinds are theirs: one their list has,
// from when the machine was theirs before (the list says what it is now, whatever was done to it here meanwhile), and one
// added since the machine is theirs.
func (b *fileBody) become(o secrets.Owner, list List) {
	if b.Person == o.Person {
		return
	}
	if b.Person != "" || o.Handed {
		back := map[string]bool{}
		for i := range b.Providers {
			p := &b.Providers[i]
			if p.Origin != "" {
				continue
			}
			if a := list.entryOf(*p); a != nil && !back[a.ID] {
				back[a.ID] = true
				p.Private, p.SharedID, p.SharedName, p.Proxy, p.UpdatedAt = false, a.ID, "", "", 0
				continue
			}
			if since := o.Since > 0 && p.CreatedAt > o.Since; since && !p.Private && p.SharedID == "" {
				continue
			}
			p.Private, p.SharedID, p.SharedName = true, "", ""
		}
		b.Removed = nil
	}
	b.Person = o.Person
}

// usable are the entries of the list of before whose key is in the safe; the rest are as good as not there.
func (t *turn) usable(in []Account) []Account {
	var out []Account
	for _, a := range in {
		if a.Key != "" && !t.names[a.Key] {
			continue
		}
		out = append(out, a)
	}
	return out
}

// prepare finds each account of this machine its place in the list and brings the keys of the ones that go there into
// the hub's safe. The answer is the accounts that stay, with the reason. An error is one that stops them all; a secret
// that cannot be read or moved holds its own account.
func (t *turn) prepare(body *fileBody, m *merging, force bool) ([]Left, error) {
	var here []Left
	used := map[string]bool{}
	for _, p := range body.Providers {
		if p.SharedID != "" {
			used[p.SharedID] = true
		}
	}
	for i := range body.Providers {
		p := &body.Providers[i]
		if p.Origin != "" {
			continue
		}
		stay := func(reason string) {
			here = append(here, Left{ID: p.ID, Name: p.Name, Reason: reason})
			if p.SharedID != "" {
				m.still[p.SharedID] = true
			}
		}
		if force && p.Private {
			p.Private = false
		}
		if reason := p.stays(); reason != "" {
			stay(reason)
			continue
		}
		q := *p
		q.Env = slices.Clone(p.Env)
		apart := false
		if q.SharedID != "" {
			// Another account under the same id: two machines made them apart, and one of the two writes was lost.
			if r := m.list.find(q.SharedID); r != nil && r.CreatedAt != 0 && r.CreatedAt != q.CreatedAt {
				same, err := q.CreatedAt == 0, error(nil)
				if !same {
					same, err = t.same(q, *r)
				}
				if secrets.OfOne(err) {
					stay(heldBy(err))
					continue
				}
				if err != nil {
					return nil, err
				}
				if same {
					q.CreatedAt = r.CreatedAt
				} else {
					q.SharedID, q.SharedName, apart = apartID(q), "", true
				}
			}
		} else {
			reason, sep, err := t.place(&q, m, body.Removed, used, force)
			if secrets.OfOne(err) {
				reason, err = heldBy(err), nil
			}
			if err != nil {
				return nil, err
			}
			if reason != "" {
				stay(reason)
				continue
			}
			apart = sep
		}
		r := m.list.find(q.SharedID)
		if !m.send {
			// Nothing leaves: only an account the list has already is known to be the same.
			if r != nil {
				*p, used[q.SharedID] = q, true
			}
			continue
		}
		if p.SharedID == "" || apart || r == nil || q.UpdatedAt > r.UpdatedAt {
			moved := len(t.raised)
			lost, reason, err := t.carry(&q, apart)
			if secrets.OfOne(err) {
				reason, err = heldBy(err), nil
			}
			if err != nil {
				return nil, err
			}
			if reason != "" {
				// The account goes on naming the secrets of this machine's file, so they stay there.
				t.raised = t.raised[:moved]
				stay(reason)
				continue
			}
			a := q.account()
			if lost {
				a.Key = ""
			}
			m.out[q.SharedID] = a
		}
		*p, used[q.SharedID] = q, true
	}
	return here, nil
}

// heldBy is why an account stays when one of its secrets failed with err.
func heldBy(err error) string {
	if secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return ReasonNoSecret
	}
	return StayKeyLost
}

// place gives an account that is not in the list its id there. apart: its own id is another account's, so its keys go
// under names of their own too.
func (t *turn) place(p *Provider, m *merging, removed map[string]Removal, used map[string]bool, force bool) (reason string, apart bool, err error) {
	ids := map[string]bool{}
	for _, a := range m.list.Accounts {
		ids[a.ID] = true
	}
	for id := range m.list.Removed {
		ids[id] = true
	}
	for id := range removed {
		ids[id] = true
	}
	if strings.HasPrefix(p.ID, "copy-") {
		for id := range ids {
			if copyID(id) != p.ID {
				continue
			}
			if used[id] {
				return StayCopy, false, nil
			}
			if p.UpdatedAt == p.CreatedAt {
				// Untouched since it was imported: what the list says is the account.
				p.UpdatedAt = 0
			}
			if r := m.list.find(id); r != nil {
				p.CreatedAt = r.CreatedAt
			}
			p.SharedID = id
			return "", false, nil
		}
		if !force {
			return StayCopy, false, nil
		}
	}
	r := m.list.find(p.ID)
	switch {
	case used[p.ID] || !validSharedID(p.ID):
		apart = true
	case r != nil:
		same, err := t.same(*p, *r)
		if err != nil {
			return "", false, err
		}
		if apart = !same; same && r.CreatedAt != 0 {
			p.CreatedAt = r.CreatedAt
		}
	case ids[p.ID]:
		// An account of that id was removed; this one never was in the list and is another.
		apart = true
	default:
		// The hub has a key of that name and the file here another one: the name is somebody else's.
		for _, ref := range p.secretRefs() {
			if !p.owns(ref) || !t.inFile(ref) || !t.names[ref] {
				continue
			}
			same, err := t.sameValue(ref, ref)
			if err != nil {
				return "", false, err
			}
			apart = apart || !same
		}
	}
	if p.SharedID = p.ID; apart {
		p.SharedID = apartID(*p)
	}
	return "", apart, nil
}

// same says whether an account here and an entry of its id are one: the same server and API, with the same key or with
// none of its own in this machine's file.
func (t *turn) same(p Provider, a Account) (bool, error) {
	if !sameServer(p.BaseURL, a.BaseURL) || p.API != a.API {
		return false, nil
	}
	if !t.inFile(p.KeyRef) || a.Key == p.KeyRef && !t.names[a.Key] {
		return true, nil
	}
	if a.Key == "" || !t.names[a.Key] {
		return false, nil
	}
	return t.sameValue(p.KeyRef, a.Key)
}

func (t *turn) sameValue(inFile, inHub string) (bool, error) {
	mine, _, err := t.s.Safe.Local.Peek(inFile)
	if err != nil {
		return false, err
	}
	theirs, _, err := t.hub.Peek(inHub)
	return err == nil && mine == theirs, err
}

// carry makes the secrets of an account ready for the person's other machines: its own go from this machine's file to
// the hub and are for its server alone; one that was only named has to be there, allowed for the server. lost: the key
// is nowhere any more, and the account goes without one.
func (t *turn) carry(p *Provider, apart bool) (lost bool, reason string, err error) {
	site := secrets.Origin(OriginOf(p.BaseURL))
	one := func(ref, stem string) (string, bool, string, error) {
		own := p.owns(ref)
		switch {
		case own && t.inFile(ref) && (apart || !t.names[ref]):
			to := ref
			if apart {
				to = fitName("provider-" + p.SharedID + "-" + stem)
			}
			if _, v, err := t.s.Safe.Local.Peek(ref); err != nil {
				return ref, false, "", err
			} else if len(v.Projects) > 0 {
				return ref, false, StayProjects, nil
			}
			err := t.s.Safe.Raise(t.person, ref, to, site, func(value string) error {
				if agents.ClaudeSubscriptionToken(value) || t.s.Safe.Local.Stays(value) {
					return refuse(ReasonSubscriptionToken)
				}
				return nil
			})
			if ReasonOf(err) == ReasonSubscriptionToken {
				return ref, false, ReasonSubscriptionToken, nil
			}
			if secrets.ReasonOf(err) == secrets.ReasonExists && err != nil {
				// A round that was cut short had moved it already.
				same, serr := t.sameValue(ref, to)
				if serr != nil {
					return ref, false, "", serr
				}
				if err = nil; !same {
					return ref, false, ReasonSecretUnbound, nil
				}
			}
			if err != nil {
				return ref, false, "", err
			}
			t.names[to] = true
			t.raised = append(t.raised, ref)
			ref = to
		case !t.names[ref] && t.inFile(ref), !own && t.s.Safe.Mine(ref):
			// Under the same name the hub may keep another secret than the one this machine uses.
			return ref, false, StayKeyHere, nil
		case !t.names[ref] && own:
			return ref, true, "", nil
		case !t.names[ref]:
			return ref, false, ReasonNoSecret, nil
		}
		sites, err := t.sites(ref)
		if err != nil {
			return ref, false, "", err
		}
		if len(t.views[ref].Projects) > 0 {
			return ref, false, StayProjects, nil
		}
		if own && len(sites) == 0 {
			v, err := t.hub.Metadata(ref, []string{site}, nil)
			if err != nil {
				return ref, false, "", err
			}
			t.views[ref] = v
			return ref, false, "", nil
		}
		if !slices.Contains(sites, site) {
			return ref, false, ReasonSecretUnbound, nil
		}
		return ref, false, "", nil
	}
	if p.KeyRef != "" {
		if p.KeyRef, lost, reason, err = one(p.KeyRef, "key"); err != nil || reason != "" {
			return false, reason, err
		}
	}
	vars := p.Env[:0:0]
	for _, v := range p.Env {
		if v.Secret {
			var gone bool
			if v.Ref, gone, reason, err = one(v.Ref, envStem(v.Name)); err != nil || reason != "" {
				return false, reason, err
			}
			if gone {
				return false, ReasonNoSecret, nil
			}
		}
		vars = append(vars, v)
	}
	p.Env = vars
	return lost, "", nil
}

// arriving says whether an entry of the list can be used here: its keys are in the safe and for its server. An entry
// this machine has as it is needs no look.
func (t *turn) arriving(body fileBody, a Account) (Left, error) {
	left := Left{ID: a.ID, Name: a.Name}
	for _, p := range body.Providers {
		if p.SharedID == a.ID && p.UpdatedAt >= a.UpdatedAt {
			return left, nil
		}
	}
	if left.Reason = a.arrives(); left.Reason != "" {
		return left, nil
	}
	site := secrets.Origin(OriginOf(a.BaseURL))
	for _, ref := range a.source().SecretRefs() {
		if !t.names[ref] {
			left.Reason, left.Secret = ReasonNoSecret, ref
			return left, nil
		}
		if t.s.Safe.Mine(ref) && !slices.Contains(t.raised, ref) {
			left.Reason, left.Secret = WaitName, ref
			return left, nil
		}
		sites, err := t.sites(ref)
		if secrets.OfOne(err) {
			left.Reason, left.Secret = heldBy(err), ref
			return left, nil
		}
		if err != nil {
			return left, err
		}
		if len(t.views[ref].Projects) > 0 {
			left.Reason, left.Secret = StayProjects, ref
			return left, nil
		}
		if !slices.Contains(sites, site) {
			left.Reason, left.Secret, left.Site = ReasonSecretUnbound, ref, site
			return left, nil
		}
	}
	return left, nil
}

// tell gives the hearers of the registry what a round changed, drops this machine's copies of keys no account names any
// more, and asks an account that came without models for them: a chat cannot start on one that has none.
func (s *Shared) tell(was, is []Provider) {
	var bare []string
	defer func() { s.askModels(bare) }()
	for _, c := range changesBetween(was, is) {
		if c.before != nil {
			for _, ref := range c.before.secretRefs() {
				if c.before.owns(ref) && !slices.ContainsFunc(is, func(p Provider) bool { return slices.Contains(p.secretRefs(), ref) }) {
					s.Svc.removeLocal(ref)
				}
			}
		}
		s.Svc.changed(c.what, c.before, c.after)
		if c.after != nil && c.after.SharedID != "" && len(c.after.Models) == 0 && !c.after.Media() {
			bare = append(bare, c.after.ID)
		}
		of := c.after
		if of == nil {
			of = c.before
		}
		s.log("info", "accounts: followed the person's list", "what", c.what, "id", of.ID)
	}
}

// askModels asks providers for their models, beside the round: they may be slow, and the list does not wait for them.
func (s *Shared) askModels(ids []string) {
	if len(ids) == 0 {
		return
	}
	s.mu.Lock()
	life := s.life
	s.mu.Unlock()
	if life == nil {
		life = context.Background()
	}
	s.asks.Go(func() {
		for _, id := range ids {
			ctx, cancel := context.WithTimeout(life, time.Minute)
			_, _ = s.Svc.check(ctx, id, false)
			cancel()
		}
	})
}

// clean deletes from the hub the secrets of the accounts that were removed here, now that the list says so. One that
// an account still names stays. A failure is tried again with the next round: the registry keeps their names till then.
func (s *Shared) clean(out merged) error {
	var done []string
	var failed error
	for id, r := range out.body.Removed {
		if len(r.Keys) == 0 {
			continue
		}
		kept := false
		for _, ref := range r.Keys {
			if out.list.names(ref) || slices.ContainsFunc(out.body.Providers, func(p Provider) bool { return slices.Contains(p.secretRefs(), ref) }) {
				continue
			}
			if err := s.remote().Remove(ref); err != nil && secrets.ReasonOf(err) != secrets.ReasonNotFound {
				failed, kept = err, true
				continue
			}
			_ = s.Safe.Local.Remove(ref)
		}
		if !kept {
			done = append(done, id)
		}
	}
	if len(done) == 0 {
		return failed
	}
	return errors.Join(failed, s.Svc.Store.change(func(body *fileBody) error {
		for _, id := range done {
			if r, ok := body.Removed[id]; ok && r.At == out.body.Removed[id].At {
				body.Removed[id] = Removal{At: r.At}
			}
		}
		return nil
	}))
}

// snapshot is the registry with the file it was read from.
func (s *Store) snapshot() (fileBody, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.path())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fileBody{}, nil, err
	}
	body, err := s.read()
	return body, raw, err
}

// swap writes the registry when the file is still the one it was made from.
func (s *Store) swap(from []byte, body fileBody) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.path())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !bytes.Equal(raw, from) {
		return errStale
	}
	return s.write(body)
}
