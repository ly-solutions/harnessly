package connections

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// Shared is the person's record of their connections in a safe every machine of theirs reads (the hub's):
// the list without credentials, and when each forgotten one was removed. The credentials stay where they are (conn-<id>
// in the same safe), so a connection taken from the record works on the new machine at once.
type Shared interface {
	// ReadIndex is the record as it was written; "" when there is none yet. person is whose record it is to be, as Who
	// said ("" without a Keeper): a machine that is another's by then is refused.
	ReadIndex(person string) (string, error)
	WriteIndex(person, value string) error
}

// Keeper is a Shared that also knows whose machine this is and moves credentials between this machine's file and the
// person's safe. Without it the list is merged and the credentials are left where they lie.
type Keeper interface {
	Shared
	// Who is whose machine this is; ErrOlderHub when the hub cannot say.
	Who() (Owner, error)
	// Kept are the names the safe has now. A safe that does not answer is an error, not an empty answer.
	Kept() (map[string]bool, error)
	// InFile says whether this machine's own file has a secret.
	InFile(name string) bool
	// Raise moves a secret of the file into the person's safe and never overwrites: ErrTaken when the safe has the name.
	// ErrSignIn: the secret is a sign-in that does not leave the machine. ErrHeld: this one secret cannot be moved, and
	// the others can. Any other error is about the safe.
	Raise(person, name string) error
	// Forget removes a secret from the safe, DropFile from this machine's file. What is not there is no error.
	Forget(name string) error
	DropFile(name string) error
}

// Owner is the hub's word on whose machine this is: a tag that names nobody, whether somebody else had the machine
// before, and since when it is this person's (zero: not known).
type Owner struct {
	Person string
	Handed bool
	Since  time.Time
}

var (
	// ErrOlderHub: the hub or the machine's agent is of before the question of whose machine this is. Nothing goes or
	// comes then: what a previous owner left here cannot be told from the person's own.
	ErrOlderHub = errors.New("the hub cannot say whose machine this is")
	// ErrTaken: the safe has a secret of that name already.
	ErrTaken = errors.New("the safe has that name already")
	// ErrSignIn: the credentials hold a sign-in that does not leave its machine.
	ErrSignIn = errors.New("a sign-in that stays on its machine")
	// ErrHeld: the credentials of one connection cannot be moved (this machine's file does not open them, say).
	ErrHeld = errors.New("these credentials cannot be moved")
	// ErrRecord: the record in the hub is not one this version understands. It is left as it is.
	ErrRecord = errors.New("the shared list of connections is not readable")
	// ErrRecordNewer: a later version of harnessly wrote the record.
	ErrRecordNewer = errors.New("the shared list of connections is of a later version")
	// ErrUnreadable: this machine's own connections.json cannot be read.
	ErrUnreadable = errors.New("connections.json is not readable")

	// errStale: the list changed while the round talked to the hub.
	errStale = errors.New("the connections changed meanwhile")
)

const (
	// pullEvery is how often the list looks for what the person's other machines changed.
	pullEvery = 30 * time.Second
	// SyncEvery is how often it does when nobody reads it.
	SyncEvery = 5 * time.Minute
	// syncRetry is the first wait for a hub that is away; each next one is twice as long, up to SyncEvery.
	syncRetry = 5 * time.Second
	// deniedWait is how long a record the hub refuses (its switch is off for the person) is not asked for again.
	deniedWait = 10 * time.Minute
	// removedKeep is how long a removal is remembered: a machine that was off longer than that brings the connection back.
	removedKeep = 180 * 24 * time.Hour
)

// SyncState is what the last round came to.
type SyncState struct {
	// Err is why it failed; nil when it did not, or when there was none yet.
	Err error
	// At is the last round that went through; zero for none.
	At time.Time
	// Here are the connections of this machine that stay on it, Waiting the ones of the record that did not come, or
	// came without credentials.
	Here, Waiting []Left
}

// SetShared keeps the person's connections in sh as well, and takes from it the ones their other machines made, changed
// or removed. Without it (nil) the list is this machine's alone.
func (s *Service) SetShared(sh Shared) {
	s.nextMu.Lock()
	s.shared = sh
	s.nextMu.Unlock()
}

// SetFollowing gives the switch of the sync: while it says no, the record is neither read nor written.
func (s *Service) SetFollowing(on func() bool) {
	s.nextMu.Lock()
	s.on = on
	s.nextMu.Unlock()
}

func (s *Service) sharedSafe() Shared {
	s.nextMu.Lock()
	defer s.nextMu.Unlock()
	return s.shared
}

// Following says whether the connections follow the person now.
func (s *Service) Following() bool {
	s.nextMu.Lock()
	sh, on := s.shared, s.on
	s.nextMu.Unlock()
	return sh != nil && (on == nil || on())
}

// SyncState is what the last round came to.
func (s *Service) SyncState() SyncState {
	s.nextMu.Lock()
	defer s.nextMu.Unlock()
	out := s.state
	out.Here, out.Waiting = slices.Clone(out.Here), slices.Clone(out.Waiting)
	return out
}

// Run keeps the list in step until ctx ends, whether or not somebody reads it.
func (s *Service) Run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	retry := syncRetry
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if !s.Following() {
			timer.Reset(syncRetry)
			continue
		}
		wait := SyncEvery
		switch err := s.Sync(); {
		case errors.Is(err, ErrDenied):
			wait = deniedWait
		case err != nil:
			wait = retry
			retry = min(2*retry, SyncEvery)
		default:
			retry = syncRetry
		}
		timer.Reset(wait)
	}
}

// pullSoon syncs when the last sync is old enough: in the background, so the list answers at once, unless wait (a
// machine with no list of its own yet waits for the person's).
func (s *Service) pullSoon(wait bool) {
	if !s.Following() {
		return
	}
	s.nextMu.Lock()
	due := !s.now().Before(s.next)
	if due {
		s.next = s.now().Add(pullEvery)
	}
	s.nextMu.Unlock()
	switch {
	case !due:
	case wait:
		_ = s.Sync()
	default:
		s.kick(func() { _ = s.Sync() })
	}
}

// refusedLately: the hub said no to the record, and it is not time to ask again.
func (s *Service) refusedLately() bool {
	s.nextMu.Lock()
	defer s.nextMu.Unlock()
	return s.now().Before(s.deniedUntil)
}

// push gives a change of this machine to the record, in the background; a hub that refused the record lately is not
// asked again for each change, the next pull brings it.
func (s *Service) push() {
	if s.Following() && !s.refusedLately() {
		s.kick(func() { _ = s.Sync() })
	}
}

// Sync merges this machine's connections with the person's record: what another machine made or changed later comes
// here, what was removed there is removed here, and the record gets this machine's. When the record cannot be read (the
// hub is away, its switch is off) the list stays as it is, and the next sync tries again.
func (s *Service) Sync() error {
	sh := s.sharedSafe()
	if !s.Following() {
		return nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	var out settled
	var err error
	for range 3 {
		if out, err = s.round(sh); !errors.Is(err, errStale) {
			break
		}
	}
	if errors.Is(err, errStale) {
		// Somebody is editing: the edit asks for the next round.
		return nil
	}
	s.nextMu.Lock()
	was := s.state.Err
	s.state.Err = err
	switch {
	case err == nil:
		s.state = SyncState{At: s.now(), Here: out.here, Waiting: out.waiting}
		s.deniedUntil = time.Time{}
	case errors.Is(err, ErrDenied):
		s.deniedUntil = s.now().Add(deniedWait)
		s.next = s.deniedUntil
	}
	s.nextMu.Unlock()
	switch {
	case s.Log == nil:
	case err != nil && (was == nil || was.Error() != err.Error()):
		s.Log("warn", "connections: not synced", "error", err.Error())
	case err == nil && was != nil:
		s.Log("info", "connections: synced again")
	case err == nil && len(out.taken) > 0:
		s.Log("info", "connections: taken from the person's list", "ids", strings.Join(out.taken, " "))
	}
	return err
}

// round is one attempt, in the order that loses nothing when it is cut short: whose machine this is, the record, the
// credentials into the safe, the list here, the record, and last the credentials of what was removed.
func (s *Service) round(sh Shared) (settled, error) {
	keeper, _ := sh.(Keeper)
	var owner Owner
	if keeper != nil {
		var err error
		if owner, err = keeper.Who(); err != nil {
			return settled{}, err
		}
	}
	raw, err := sh.ReadIndex(owner.Person)
	if err != nil {
		return settled{}, err
	}
	rec := sharedRecord{Version: 1}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return settled{}, fmt.Errorf("%w: %w", ErrRecord, err)
		}
		if rec.Version > 1 {
			return settled{}, ErrRecordNewer
		}
	}
	f, file, err := s.snapshot()
	if err != nil {
		return settled{}, errors.Join(ErrUnreadable, err)
	}
	was := f
	f.Connections = slices.Clone(f.Connections)
	var kept map[string]bool
	if keeper != nil {
		if kept, err = keeper.Kept(); err != nil {
			return settled{}, err
		}
		f.become(owner, rec, kept)
	}
	out, err := s.settleKept(keeper, owner.Person, f, rec, kept)
	if err != nil {
		return settled{}, err
	}

	// The list here.
	drop := slices.Concat(f.Drop, out.dropped)
	for id := range f.Removed {
		if _, known := rec.Removed[id]; !known {
			drop = append(drop, id)
		}
	}
	slices.Sort(drop)
	drop = slices.DeleteFunc(slices.Compact(drop), func(id string) bool {
		_, here := byID(out.list, id)
		_, there := byID(out.record, id)
		return here || there
	})
	left := slices.DeleteFunc(idsOf(f.Connections), func(id string) bool { _, ok := byID(out.list, id); return ok })
	f.Connections, f.Removed, f.Drop = out.list, out.removed, drop
	f.Private, f.Taken = f.only(f.Private), f.only(slices.Concat(f.Taken, out.taken))
	f.Shared, f.Synced = idsOf(out.record), true
	if keeper != nil {
		out.waiting = append(out.waiting, f.markMissing(kept, keeper.InFile, rec)...)
	}
	if !sameJSON(was, f) {
		if err := s.swap(file, f); err != nil {
			return settled{}, err
		}
	}
	if keeper != nil {
		for _, id := range left {
			_ = keeper.DropFile(secretName(id))
		}
	}

	// The record.
	if !sameJSON(shareable(rec.Connections), shareable(out.record)) || !sameJSON(rec.Removed, out.removed) {
		value, err := json.Marshal(sharedRecord{Version: 1, Connections: f.published(out.record, rec), Removed: out.removed})
		if err != nil {
			return settled{}, err
		}
		if err := sh.WriteIndex(owner.Person, string(value)); err != nil {
			return settled{}, err
		}
	}

	// The credentials nobody needs any more. One that could not be removed is tried again: the file keeps its id.
	if len(drop) == 0 {
		return out, nil
	}
	forget := s.secrets.Remove
	if k, ok := sh.(Keeper); ok {
		forget = k.Forget
	}
	var failed error
	drop = slices.DeleteFunc(drop, func(id string) bool {
		err := forget(secretName(id))
		if err == nil || errors.Is(err, ErrNotFound) {
			return false
		}
		failed = err
		return true
	})
	if err := s.edit(func(f *stored) {
		f.Drop = slices.DeleteFunc(f.Drop, func(id string) bool { return slices.Contains(drop, id) })
	}); err != nil {
		return settled{}, err
	}
	return out, failed
}

// settleKept is settle with the credentials brought into the safe: what goes into the record goes with them. One whose
// credentials are nowhere, or may not leave, stays here, unless the record names it already.
func (s *Service) settleKept(keeper Keeper, person string, f stored, rec sharedRecord, kept map[string]bool) (settled, error) {
	stay := map[string]string{}
	for _, id := range f.Private {
		stay[id] = StayPrivate
	}
	bare := map[string]bool{}
	if keeper != nil {
		for _, c := range rec.Connections {
			bare[c.ID] = !kept[secretName(c.ID)] && !keeper.InFile(secretName(c.ID))
		}
	}
	for {
		out, err := settle(f.Connections, f.Removed, stay, bare, rec, s.now().UTC())
		if err != nil || keeper == nil {
			return out, err
		}
		again := false
		for _, c := range out.record {
			name := secretName(c.ID)
			if _, mine := byID(f.Connections, c.ID); !mine || stay[c.ID] != "" || kept[name] {
				continue
			}
			if !keeper.InFile(name) {
				if _, known := byID(rec.Connections, c.ID); !known {
					stay[c.ID], again = StayNoSecret, true
				}
				continue
			}
			switch err := keeper.Raise(person, name); {
			case errors.Is(err, ErrSignIn):
				stay[c.ID], again = StaySignIn, true
			case errors.Is(err, ErrHeld):
				stay[c.ID], again = StayHeld, true
			case err != nil && !errors.Is(err, ErrTaken):
				return settled{}, err
			default:
				kept[name] = true
			}
		}
		if !again {
			return out, nil
		}
	}
}

// become makes the list that of the hub's owner of this machine. What was here before the machine was this person's is
// not theirs to publish: it stays, on this machine alone, and so does nothing that is known of the other's record.
// One that the person's own record names with credentials in their safe is theirs, from when the machine was theirs
// before: the record says what it is. A name in the record alone proves nothing: a runtime of before put whatever was on
// a handed-over machine there. What was connected since the machine is theirs is theirs too.
func (f *stored) become(o Owner, rec sharedRecord, kept map[string]bool) {
	if f.Person == o.Person {
		return
	}
	if f.Person != "" || o.Handed {
		others := f.Shared
		f.Private, f.Removed, f.Drop, f.Taken, f.Missing = nil, nil, nil, nil, nil
		for i, c := range f.Connections {
			r, named := byID(rec.Connections, c.ID)
			switch {
			case named && kept[secretName(c.ID)]:
				f.Connections[i] = r
			case !o.Since.IsZero() && c.CreatedAt.After(o.Since) && !slices.Contains(others, c.ID):
			default:
				f.Private = append(f.Private, c.ID)
			}
		}
	}
	f.Person = o.Person
}

// only are the ids of the list that a mark names, once each.
func (f *stored) only(ids []string) []string {
	var out []string
	for _, c := range f.Connections {
		if slices.Contains(ids, c.ID) {
			out = append(out, c.ID)
		}
	}
	return out
}

// inRecord says whether the person's record may name a connection. A list that never went through a sync of this kind
// does not know, and unknown is yes: the credentials of the other machines are not to be lost to a guess.
func (f stored) inRecord(id string) bool { return !f.Synced || slices.Contains(f.Shared, id) }

// markMissing shows a connection whose credentials are nowhere as denied, whatever the machine it came from said of it
// last, and takes the mark back once they are there.
func (f *stored) markMissing(kept map[string]bool, inFile func(string) bool, rec sharedRecord) []Left {
	var waiting []Left
	var missing []string
	for i := range f.Connections {
		c := &f.Connections[i]
		name := secretName(c.ID)
		was := slices.Contains(f.Missing, c.ID)
		if !kept[name] && !inFile(name) {
			missing = append(missing, c.ID)
			c.State = "denied"
			if !slices.Contains(f.Private, c.ID) {
				waiting = append(waiting, Left{ID: c.ID, Name: c.Name, Reason: StayNoSecret})
			}
		} else if was {
			r, _ := byID(rec.Connections, c.ID)
			c.State = r.State
		}
	}
	f.Missing = missing
	return waiting
}

// published is the record's list with nothing of this machine's own trouble in it: that the credentials do not open
// here says nothing of the other machines.
func (f stored) published(list []Conn, rec sharedRecord) []Conn {
	out := slices.Clone(list)
	for i := range out {
		if slices.Contains(f.Missing, out[i].ID) {
			r, _ := byID(rec.Connections, out[i].ID)
			out[i].State = r.State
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
	return s.writeAll(f)
}

func (s *Service) edit(change func(*stored)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil {
		return err
	}
	change(&f)
	return s.writeAll(f)
}

// Marked says whether a connection came from the person's record (taken) or was here before the machine became this
// person's (private): neither is this machine's to offer to the others.
func (s *Service) Marked(id string) (taken, private bool) {
	s.mu.Lock()
	f, err := s.readAll()
	s.mu.Unlock()
	return err == nil && slices.Contains(f.Taken, id), err == nil && slices.Contains(f.Private, id)
}

// SharedIDs are the connections the person's other machines have too: a removal here takes them there as well.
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
	var out []string
	for _, c := range f.Connections {
		if slices.Contains(f.Shared, c.ID) {
			out = append(out, c.ID)
		}
	}
	return out
}

// Names are the connections of this machine's list by id, without a look at the hub.
func (s *Service) Names() (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(f.Connections))
	for _, c := range f.Connections {
		out[c.ID] = c.Name
	}
	return out, nil
}

// fresh says whether this machine has no list of its own yet.
func (s *Service) fresh() bool {
	_, err := os.Stat(s.file)
	return errors.Is(err, os.ErrNotExist)
}
