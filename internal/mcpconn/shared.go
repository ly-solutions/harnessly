package mcpconn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// The person's MCP services on every machine of theirs (docs/mcp-connections.md): the list without credentials is a
// record in the person's safe, the credentials are secrets of the same safe under the server's id. What stays on its
// machine and why is in sharedplan.go, how a sign-in on several machines is renewed in renew.go.

// Keeper is the person's safe on the hub with the record and the leases, and this machine's own file beside it.
type Keeper interface {
	// Who is whose machine this is; ErrOlderHub when the hub cannot say or keeps no leases.
	Who() (Owner, error)
	// ReadIndex is the record as it was written, "" when there is none yet. person is whose it is to be: a machine that
	// is another's by then is refused.
	ReadIndex(person string) (string, error)
	WriteIndex(person, value string) error
	// Kept are the names the safe has now. A safe that does not answer is an error, not an empty answer.
	Kept() (map[string]bool, error)
	// Fresh reads a secret from the safe past every cache; ErrNotFound when it has none.
	Fresh(name string) (string, error)
	// Raise moves a secret of the file into the safe and never overwrites: ErrTaken when the safe has the name. ErrHeld:
	// this one cannot be moved, and the others can. Any other error is about the safe.
	Raise(person, name string) error
	// Read is Fresh for every request of a service: it may answer what it read a moment ago. ErrLeft from either: this
	// machine is in no hub any more.
	Read(name string) (string, error)
	// Common says whether a secret of the person's own is one and the same on all their machines, as far as this one
	// knows: the safe has it and this machine uses that one.
	Common(name string) bool
	// Forget removes a secret from the safe; what is not there is no error.
	Forget(name string) error

	// Lease asks for the right to change a secret and answers one of hubproto's Lease words. Swap writes the secret and
	// gives the lease up; ErrLeaseLost when holder has it no more, and nothing is written then.
	Lease(person, name, holder string, force bool) (string, error)
	Swap(person, name, holder, value string) error
	Release(person, name, holder string) error

	// InFile, ReadFile, PutFile and DropFile are about this machine's own file.
	InFile(name string) bool
	ReadFile(name string) (string, error)
	PutFile(name, value string) error
	DropFile(name string) error
	// Hold writes a renewed sign-in of a server down on this machine, Held reads it ("" for none), Unhold drops it.
	Hold(id, value string) error
	Held(id string) (string, error)
	Unhold(id string) error
}

// Owner is the hub's word on whose machine this is: a tag that names nobody, whether somebody else had the machine
// before, and since when it is this person's (zero: not known).
type Owner struct {
	Person string
	Handed bool
	Since  time.Time
}

var (
	// ErrOlderHub: the hub or the machine's agent is of before the leases. Nothing goes or comes then: two machines
	// would spend each other's refresh tokens.
	ErrOlderHub = errors.New("the hub keeps no leases of sign-ins")
	// ErrRefused: the hub does not keep the list for this machine.
	ErrRefused = errors.New("the hub refuses the list")
	// ErrTaken: the safe has a secret of that name already.
	ErrTaken = errors.New("the safe has that name already")
	// ErrHeld: the credentials of one server cannot be moved.
	ErrHeld = errors.New("these credentials cannot be moved")
	// ErrRecord: the record in the hub is not one this version understands. It is left as it is.
	ErrRecord = errors.New("the shared list of MCP services is not readable")
	// ErrRecordNewer: a later version of harnessly wrote the record.
	ErrRecordNewer = errors.New("the shared list of MCP services is of a later version")
	// ErrRecordFull: the list is larger than a secret of the safe may be.
	ErrRecordFull = errors.New("the shared list of MCP services is too large")
	// ErrUnreadable: this machine's own mcp-connections.json cannot be read.
	ErrUnreadable = errors.New("mcp-connections.json is not readable")

	// errStale: the list changed while the round talked to the hub.
	errStale = errors.New("the services changed meanwhile")
)

const (
	// lookEvery is how often the list looks for what the person's other machines changed while somebody reads it,
	// SyncEvery when nobody does.
	lookEvery = 30 * time.Second
	SyncEvery = 5 * time.Minute
	// syncRetry is the first wait for a hub that is away; each next one is twice as long, up to SyncEvery.
	syncRetry = 5 * time.Second
	// syncSettle is how long the sync waits after a change: a sign-in makes several.
	syncSettle = 2 * time.Second
	// deniedWait is how long a record the hub refuses is not asked for again.
	deniedWait = 10 * time.Minute
	// removedKeep is how long a removal is remembered: a machine that was off longer than that brings the service back.
	removedKeep = 180 * 24 * time.Hour
	// checkMax bounds the first try of a service that came: a local program may download its package.
	checkMax = 3 * time.Minute
)

// SyncState is what the last round came to.
type SyncState struct {
	// Err is why it failed; nil when it did not, or when there was none yet.
	Err error
	// At is the last round that went through; zero for none.
	At time.Time
	// Here are the services of this machine that stay on it. Waiting did not come to it or do not work on it, and what
	// the person's other machines keep to themselves is there too (Left.Machine).
	Here, Waiting []Left
}

type marks struct {
	person                 string
	shared, taken, private bool
	// own is why the credentials in the file are this machine's although the server is shared; private is true then.
	own string
}

func (f stored) marks(id string) marks {
	own, _, _ := strings.Cut(f.Own[id], ":")
	return marks{person: f.Person, shared: slices.Contains(f.Shared, id), taken: slices.Contains(f.Taken, id),
		private: slices.Contains(f.Private, id) || own != "", own: own}
}

func (s *Service) marksOf(id string) marks {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil {
		return marks{}
	}
	return f.marks(id)
}

// Marked says whether a server came from the person's record (taken) or was here before the machine became this
// person's (private): neither is this machine's to offer to the others.
func (s *Service) Marked(id string) (taken, private bool) {
	m := s.marksOf(id)
	return m.taken, m.private
}

// SetShared keeps the person's services in k as well; nil keeps the list on this machine alone.
func (s *Service) SetShared(k Keeper) {
	s.nextMu.Lock()
	s.shared, s.leased = k, false
	s.nextMu.Unlock()
	s.Soon()
}

// SetFollowing gives the switch of the sync: while it says no, the record is neither read nor written. The sign-ins that
// are on several machines already are still renewed by one at a time.
func (s *Service) SetFollowing(on func() bool) {
	s.nextMu.Lock()
	s.on = on
	s.nextMu.Unlock()
}

func (s *Service) keeper() Keeper {
	s.nextMu.Lock()
	defer s.nextMu.Unlock()
	return s.shared
}

// Following says whether the services follow the person now.
func (s *Service) Following() bool {
	s.nextMu.Lock()
	k, on, leased := s.shared, s.on, s.leased
	s.nextMu.Unlock()
	return k != nil && !leased && (on == nil || on())
}

// SyncState is what the last round came to.
func (s *Service) SyncState() SyncState {
	s.nextMu.Lock()
	defer s.nextMu.Unlock()
	out := s.state
	out.Here, out.Waiting = slices.Clone(out.Here), slices.Clone(out.Waiting)
	return out
}

// SharedIDs are the servers the person's other machines have too: a removal here takes them there as well.
func (s *Service) SharedIDs() []string {
	if !s.Following() {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(serverIDs(f.Servers), func(id string) bool { return !slices.Contains(f.Shared, id) })
}

func (s *Service) logf(level, msg string, kv ...string) {
	if s.Log != nil {
		s.Log(level, msg, kv...)
	}
}

// Soon asks Run for a round.
func (s *Service) Soon() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Look asks for a round when the last one is old enough: somebody is reading the list.
func (s *Service) Look() {
	if !s.Following() {
		return
	}
	s.nextMu.Lock()
	due := !s.now().Before(s.next)
	if due {
		s.next = s.now().Add(lookEvery)
	}
	s.nextMu.Unlock()
	if due {
		s.Soon()
	}
}

// Run keeps the list in step until ctx ends, whether or not somebody reads it, and tries what came.
func (s *Service) Run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	retry := syncRetry
	var tend time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			if s.refusedLately() || pauseFor(ctx, syncSettle) != nil {
				continue
			}
		case <-timer.C:
		}
		if !s.Following() {
			if time.Now().After(tend) {
				tend = time.Now().Add(lookEvery)
				if s.Tend() == nil {
					tend = time.Now().Add(SyncEvery)
				}
			}
			timer.Reset(syncRetry)
			continue
		}
		wait := SyncEvery
		switch err := s.Sync(); {
		case errors.Is(err, ErrRefused):
			wait = deniedWait
		case err != nil:
			wait = retry
			retry = min(2*retry, SyncEvery)
		default:
			retry = syncRetry
		}
		s.checkArrived(ctx)
		timer.Reset(wait)
	}
}

func (s *Service) refusedLately() bool {
	s.nextMu.Lock()
	defer s.nextMu.Unlock()
	return s.now().Before(s.deniedUntil)
}

// checkArrived tries the servers that came with the last rounds, so the page and the agents know their tools.
func (s *Service) checkArrived(ctx context.Context) {
	s.nextMu.Lock()
	ids := s.arrived
	s.arrived = nil
	s.nextMu.Unlock()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		srv, err := s.GetExact(id)
		if err != nil || !srv.Enabled {
			continue
		}
		one, cancel := context.WithTimeout(ctx, checkMax)
		_, err = s.Check(one, id)
		cancel()
		if srv.Transport == Stdio {
			runner.dropUnused(id)
		}
		if err != nil {
			s.logf("info", "mcp: a service that came was not checked", "id", id, "error", err.Error())
		}
	}
}

// Sync merges this machine's servers with the person's record. When the record cannot be read (the hub is away, its
// switch is off) the list stays as it is, and the next round tries again.
func (s *Service) Sync() error {
	k := s.keeper()
	if !s.Following() {
		return nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	var out mergedLists
	cerr := s.finishChoices(k)
	var err error
	for range 3 {
		if out, err = s.round(k); !errors.Is(err, errStale) {
			break
		}
	}
	if errors.Is(err, errStale) {
		// Somebody is editing: the edit asks for the next round.
		return cerr
	}
	if err == nil {
		err = cerr
	}
	s.nextMu.Lock()
	was := s.state.Err
	s.state.Err = err
	for _, id := range out.check {
		if !slices.Contains(s.arrived, id) {
			s.arrived = append(s.arrived, id)
		}
	}
	switch {
	case err == nil:
		s.state = SyncState{At: s.now(), Here: out.here, Waiting: out.waiting}
		s.deniedUntil = time.Time{}
	case errors.Is(err, ErrRefused):
		s.deniedUntil = s.now().Add(deniedWait)
		s.next = s.deniedUntil
	}
	s.nextMu.Unlock()
	switch {
	case err != nil && (was == nil || was.Error() != err.Error()):
		s.logf("warn", "mcp: not synced", "error", err.Error())
	case err == nil && was != nil:
		s.logf("info", "mcp: synced again")
	case err == nil && len(out.taken) > 0:
		s.logf("info", "mcp: taken from the person's list", "ids", strings.Join(out.taken, " "))
	}
	return err
}

func parseShared(raw string) (sharedRecord, error) {
	rec := sharedRecord{Version: 1}
	if raw == "" {
		return rec, nil
	}
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return rec, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if rec.Version > 1 {
		return rec, ErrRecordNewer
	}
	return rec, nil
}

// round is one attempt, in the order that loses nothing when it is cut short: whose machine this is, the record, the
// credentials into the safe, the list here, the record, and last the credentials of what was removed.
func (s *Service) round(k Keeper) (mergedLists, error) {
	owner, err := k.Who()
	if err != nil {
		return mergedLists{}, err
	}
	s.dropOthersHeld(owner.Person)
	raw, err := k.ReadIndex(owner.Person)
	if err != nil {
		return mergedLists{}, err
	}
	rec, err := parseShared(raw)
	if err != nil {
		return mergedLists{}, err
	}
	f, file, err := s.snapshot()
	if err != nil {
		return mergedLists{}, errors.Join(ErrUnreadable, err)
	}
	was := f
	f.Servers, f.Own = slices.Clone(f.Servers), maps.Clone(f.Own)
	kept, err := k.Kept()
	if err != nil {
		return mergedLists{}, err
	}
	f.become(owner, rec, kept)
	if f.Person != was.Person {
		if err := s.forfeit(k, was); err != nil {
			return mergedLists{}, err
		}
	}
	if f.Machine == "" {
		f.Machine = randomString(9)
	}
	now := s.now().UTC()
	out, copies, err := s.raise(k, &f, rec, kept, now)
	if err != nil {
		return out, err
	}

	// The list here.
	drop := slices.Concat(f.Drop, out.left)
	for id := range f.Removed {
		if _, told := rec.Removed[id]; !told {
			drop = append(drop, id)
		}
	}
	slices.Sort(drop)
	drop = slices.DeleteFunc(slices.Compact(drop), func(id string) bool {
		_, mine := serverByID(out.list, id)
		_, theirs := serverByID(out.record, id)
		return mine || theirs
	})
	fresh := slices.DeleteFunc(slices.Clone(out.made), func(id string) bool { return slices.Contains(f.Shared, id) })
	f.Servers, f.Removed, f.Drop, f.Shared = out.list, out.removed, drop, serverIDs(out.record)
	f.Private, f.Taken = f.only(f.Private), f.only(slices.Concat(f.Taken, out.taken))
	for id := range f.Own {
		if _, ok := serverByID(f.Servers, id); !ok || slices.Contains(f.Private, id) {
			f.Own = withOwn(f.Own, id, "")
		}
	}
	for i := range f.Servers {
		x := &f.Servers[i]
		name := secretName(x.ID)
		if slices.Contains(f.Private, x.ID) {
			if x.Auth != AuthNone && (x.State == StateOK || x.State == StateUnreachable) && !k.InFile(name) {
				x.State = StateSignIn // its sign-in was in the safe of the previous owner
			}
			continue
		}
		if !slices.Contains(f.Shared, x.ID) || f.Own[x.ID] != "" {
			continue
		}
		if x.Auth != AuthNone && !kept[name] && !k.InFile(name) {
			if x.State == StateOK || x.State == StateUnreachable {
				x.State = StateSignIn
			}
			out.waiting = append(out.waiting, leftOf(*x, StayNoSecret))
			out.check = slices.DeleteFunc(out.check, func(id string) bool { return id == x.ID })
		} else if name := noProgram(*x); name != "" {
			l := leftOf(*x, StayNoProgram)
			l.Program = name
			out.waiting = append(out.waiting, l)
		}
	}
	if !sameJSON(was, f) {
		if err := s.swap(file, f); err != nil {
			return mergedLists{}, err
		}
	}
	if was.Person != f.Person && (was.Person != "" || owner.Handed) {
		s.forgetSeen()
	}
	for _, id := range copies {
		if err := s.dropCopy(k, id); err != nil {
			return out, err
		}
	}
	for _, id := range out.left {
		_ = k.DropFile(secretName(id))
		s.forgetSignIn(id)
		s.dropFlows(id)
		runner.drop(id)
	}
	for _, id := range fresh {
		// A renewal that began while the server was this machine's alone ends before the others hear of it.
		lock := s.refreshLock(id)
		lock.Lock()
		lock.Unlock() //nolint:staticcheck // a barrier, nothing is guarded
	}

	// The record.
	name := ""
	if s.MachineName != nil {
		name = s.MachineName()
	}
	next := sharedRecord{Version: 1, Servers: out.record, Removed: out.removed, Machines: notes(rec, f.Machine, name, out.here, now)}
	if next.Servers == nil {
		next.Servers = []Server{}
	}
	if raw == "" && len(next.Servers) == 0 && next.Machines == nil && next.Removed == nil {
		return out, nil // nothing to say yet
	}
	if !sameJSON(rec, next) {
		value, err := json.Marshal(next)
		if err != nil {
			return out, err
		}
		if err := k.WriteIndex(owner.Person, string(value)); err != nil {
			return out, err
		}
	}
	out.waiting = append(out.waiting, elsewhere(rec, f.Machine, out.list, now)...)

	// The renewals the safe has not got yet, and the credentials nobody needs any more. One that could not be removed is
	// tried again: the file keeps its id.
	var failed error
	for _, id := range f.Shared {
		if s.heldOf(id) == nil {
			continue
		}
		lock := s.refreshLock(id)
		lock.Lock()
		if err := s.settleHeld(k, owner.Person, id); err != nil {
			failed = err
		}
		lock.Unlock()
	}
	if len(drop) == 0 {
		return out, failed
	}
	drop = slices.DeleteFunc(drop, func(id string) bool {
		if err := k.Forget(secretName(id)); err != nil {
			failed = err
			return true
		}
		return false
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	last, err := s.readAll()
	if err != nil {
		return out, err
	}
	last.Drop = slices.DeleteFunc(last.Drop, func(id string) bool { return slices.Contains(drop, id) })
	if err := s.writeFile(last); err != nil {
		return out, err
	}
	return out, failed
}

// raise merges the lists with the credentials brought into the safe: what goes into the record goes with them. A server
// whose credentials may not leave, or are nowhere, stays here.
// Those it has other credentials for than the safe wait for the person's choice; copies are the servers whose credentials
// in the file are what the safe has.
func (s *Service) raise(k Keeper, f *stored, rec sharedRecord, kept map[string]bool, now time.Time) (_ mergedLists, copies []string, _ error) {
	stay, named := map[string]string{}, map[string]string{}
	for _, x := range f.Servers {
		why := stays(x)
		if _, known := serverByID(rec.Servers, x.ID); known && why == StaySignIn {
			why = "" // that the sign-in ran out here says nothing of the others
		}
		if slices.Contains(f.Private, x.ID) {
			why = StayPrivate
		} else if f.marks(x.ID).own == ownGoing {
			why = StayTwo // finishChoices could not end it
		} else if two, drop, err := s.twoValues(k, f, x, rec, kept); err != nil {
			return mergedLists{}, nil, err
		} else if two {
			why = StayTwo
		} else if drop {
			copies = append(copies, x.ID)
		}
		if why != "" {
			stay[x.ID] = why
		}
	}
	ready := map[string]bool{}
	for {
		out := mergeShared(f.Servers, f.Removed, stay, rec, now)
		again := false
		for _, x := range f.Servers {
			_, going := serverByID(out.record, x.ID)
			name := secretName(x.ID)
			made := slices.Contains(out.made, x.ID)
			if !going || stay[x.ID] != "" || ready[x.ID] || !made && (kept[name] || !k.InFile(name)) {
				continue
			}
			why, secret, err := s.raiseOne(k, f.Person, x, kept)
			if err != nil {
				return mergedLists{}, nil, err
			}
			named[x.ID] = secret
			ready[x.ID] = true
			if why != "" {
				stay[x.ID], again = why, true
				if _, known := serverByID(rec.Servers, x.ID); known && k.InFile(name) {
					f.Own = withOwn(f.Own, x.ID, ownApart) // the record names it, and what it signs in with is only here
				}
			}
		}
		if !again {
			for i := range out.here {
				out.here[i].Secret = named[out.here[i].ID]
			}
			return out, copies, nil
		}
	}
}

// raiseOne looks at the credentials of a server that is to go into the record, and moves them into the safe when they
// are in this machine's file; the reason when they do not go, with the secret they name when it is that.
func (s *Service) raiseOne(k Keeper, person string, x Server, kept map[string]bool) (why, named string, err error) {
	// A renewal may be writing them just now.
	lock := s.refreshLock(x.ID)
	lock.Lock()
	defer lock.Unlock()
	name := secretName(x.ID)
	var raw string
	inFile := k.InFile(name)
	switch {
	case kept[name]:
		if raw, err = k.Fresh(name); errors.Is(err, ErrNotFound) {
			return StaySignIn, "", nil
		} else if err != nil {
			return "", "", err
		}
	case inFile:
		if raw, err = k.ReadFile(name); err != nil {
			return StayHeld, "", nil
		}
	case x.Auth == AuthNone:
		return "", "", nil
	default:
		return StaySignIn, "", nil
	}
	c, err := parseCred(raw)
	if err != nil {
		return StayHeld, "", nil
	}
	if why := credStays(x, c); why != "" {
		if why == StayClaude && kept[name] {
			// A version of before put it there.
			if err := k.PutFile(name, raw); err != nil {
				return "", "", err
			}
			if err := k.Forget(name); err != nil {
				return "", "", err
			}
		}
		return why, "", nil
	}
	if n, err := uncommon(k, c); err != nil {
		return "", "", err
	} else if n != "" {
		return StayNamed, n, nil // the others would send another secret of that name to the service
	}
	if kept[name] {
		return "", "", nil
	}
	switch err := k.Raise(person, name); {
	case errors.Is(err, ErrHeld):
		return StayHeld, "", nil
	case err != nil && !errors.Is(err, ErrTaken):
		return "", "", err
	}
	kept[name] = true
	return "", "", nil
}

// become makes the list that of the hub's owner of this machine. What was here before the machine was this person's is
// not theirs to publish: it stays, on this machine alone, and so does nothing that is known of the other's record.
// One that the person's own record names with credentials in their safe is theirs, from when the machine was theirs
// before. What was connected since the machine is theirs is theirs too.
func (f *stored) become(o Owner, rec sharedRecord, kept map[string]bool) {
	if f.Person == o.Person {
		return
	}
	if f.Person != "" || o.Handed {
		others := f.Shared
		f.Private, f.Removed, f.Drop, f.Taken, f.Shared, f.Machine, f.Own = nil, nil, nil, nil, nil, "", nil
		for _, x := range f.Servers {
			_, named := serverByID(rec.Servers, x.ID)
			switch {
			case named && kept[secretName(x.ID)]:
			case !o.Since.IsZero() && x.CreatedAt.After(o.Since) && !slices.Contains(others, x.ID):
			default:
				f.Private = append(f.Private, x.ID)
			}
		}
	}
	f.Person = o.Person
}

// only are the ids of the list that a mark names, once each.
func (f *stored) only(ids []string) []string {
	var out []string
	for _, x := range f.Servers {
		if slices.Contains(ids, x.ID) {
			out = append(out, x.ID)
		}
	}
	return out
}

// snapshot is the list with the file it was read from.
func (s *Service) snapshot() (stored, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return stored{}, nil, err
	}
	f, err := s.readAll()
	return f, raw, err
}

// swap writes the list when the file is still the one it was made from.
func (s *Service) swap(from []byte, f stored) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !bytes.Equal(raw, from) {
		return errStale
	}
	return s.writeFile(f)
}

// stamp dates what the person (or an agent of theirs) changed since the file was written, and marks what they removed:
// the other machines take the later change, and forget what was removed. It says whether the others have to hear of it.
func (s *Service) stamp(f *stored) (told bool) {
	was, err := s.readAll()
	if err != nil {
		return false
	}
	now := s.now().UTC()
	for i := range f.Servers {
		x := &f.Servers[i]
		old, ok := serverByID(was.Servers, x.ID)
		switch {
		case !ok:
			told = true
		case !sameService(old, *x):
			x.UpdatedAt = after(now, old.changed())
			told = true
		case old.State == StateSignIn && x.State != StateSignIn:
			told = true
		}
	}
	following := s.Following()
	for _, old := range was.Servers {
		if _, ok := serverByID(f.Servers, old.ID); ok {
			continue
		}
		if following && slices.Contains(was.Shared, old.ID) {
			removed := map[string]time.Time{}
			for id, at := range f.Removed {
				removed[id] = at
			}
			removed[old.ID] = after(now, old.changed())
			f.Removed, f.Drop = removed, append(slices.Clone(f.Drop), old.ID)
		}
		told = true
	}
	return told
}
