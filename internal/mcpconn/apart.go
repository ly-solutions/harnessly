package mcpconn

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/secrets"
)

// A service that the person's machines share may be another one here than on the others: this machine was on its own for
// a while (its safe went back to its file, or sync.mcp was off) and its key or address was changed. Such a service is this
// machine's own until the person chooses between the two (Choose): its credentials lie in the machine's file, and neither
// they nor its address go into the record. One key and the other's address never meet.

// The marks of a service of the record that this machine has credentials of its own for (stored.Own).
const (
	// ownCopy: the way back copied the credentials of the safe into the file. Nothing in them is good only once.
	ownCopy = "copy"
	// ownApart: the person changed the service on this machine alone.
	ownApart = "apart"
	// ownFound: the file has other credentials than the safe, and nothing says how that came. A refresh token among them
	// may be spent, so it is not used before the person chose.
	ownFound = "found"
	// ownGoing: the person chose this machine's for all machines, and it may be in the safe already (choice.go). A colon and
	// the hash of what the safe had before follow it in the list.
	ownGoing = "going"
)

// problemTwo is what the page says of a service whose sign-in waits for the person's choice (errTwo).
const problemTwo = "this machine and the person's others have two different sign-ins for the service"

var (
	// ErrLeft: this machine is in no hub any more, so what lies in the hub's safe is out of its reach for good.
	ErrLeft = errors.New("this machine is in no hub any more")
	// ErrNoChoice: there is one value for the service, or it is not this person's to choose.
	ErrNoChoice = errors.New("there is nothing to choose for this service")

	errTwo = fmt.Errorf("%w: %s", ErrUnreachable, problemTwo)
	// errMoved: the credentials are for another address than this machine has for the service.
	errMoved = errors.New("the service has another address on the person's other machines")
)

// SetLeased keeps the sign-ins that are in k's safe already in use from there, renewed by one machine at a time, on a
// machine whose own safe is another one. The list does not follow the person then, and what is given here stays here.
func (s *Service) SetLeased(k Keeper) {
	s.nextMu.Lock()
	s.shared, s.leased = k, true
	s.nextMu.Unlock()
	s.Soon()
}

func (s *Service) isLeased() bool {
	s.nextMu.Lock()
	defer s.nextMu.Unlock()
	return s.shared != nil && s.leased
}

// HasShared says whether the person's safe may have credentials of this machine's services.
func (s *Service) HasShared() bool {
	f, _, err := s.snapshot()
	return err == nil && (len(f.Shared) > 0 || len(f.going()) > 0)
}

// Alone are the servers whose credentials no other machine of the person has a use for.
func (s *Service) Alone() ([]string, error) {
	f, _, err := s.snapshot()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(serverIDs(f.Servers), func(id string) bool {
		return slices.Contains(f.Shared, id) || slices.Contains(f.going(), id)
	}), nil
}

// AloneBeside is Alone against the record of the person's list as well: what it names, or says was removed, is or was on
// their other machines, whatever this one remembers. Nothing is certain of a record that cannot be read.
func (s *Service) AloneBeside(record string) ([]string, error) {
	rec, err := parseShared(record)
	if err != nil {
		return nil, nil
	}
	ids, err := s.Alone()
	return slices.DeleteFunc(ids, func(id string) bool {
		_, named := serverByID(rec.Servers, id)
		_, removed := rec.Removed[id]
		return named || removed
	}), err
}

// Lone says before a move to the person's safe that these servers' credentials are in this machine's file alone.
func (s *Service) Lone(ids []string) error {
	for _, id := range ids {
		if err := s.mark(id, ""); err != nil {
			return err
		}
	}
	return nil
}

// Still waits for the round that is going on and lets none begin until the answer is called.
func (s *Service) Still() func() {
	s.syncMu.Lock()
	return s.syncMu.Unlock
}

// mark says whose a server's credentials are; "" makes it one with the others' again.
func (s *Service) mark(id, own string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil || f.Own[id] == own {
		return err
	}
	f.Own = withOwn(f.Own, id, own)
	return s.writeFile(f)
}

func withOwn(own map[string]string, id, mark string) map[string]string {
	out := maps.Clone(own)
	if out == nil {
		out = map[string]string{}
	}
	if out[id] = mark; mark == "" {
		delete(out, id)
	}
	return orNil(out)
}

// boundTo writes down which address the credentials were given for. Only the address of a service of the person's own is
// theirs to change; a catalog's differs between versions of harnessly.
func (c cred) boundTo(srv Server) cred {
	if srv.Custom != nil && c.For == "" && !sameJSON(c, cred{}) {
		c.For = srv.URL
	}
	return c
}

// sameCred compares two credentials; which address they are for counts only when both say it.
func sameCred(a, b cred) bool {
	if a.For == "" || b.For == "" {
		a.For, b.For = "", ""
	}
	return sameJSON(a, b)
}

// renewedSince says whether these are a later token than the other ones.
func (c cred) renewedSince(old cred) bool {
	return c.OAuth != nil && old.OAuth != nil && !old.OAuth.ExpiresAt.IsZero() && c.OAuth.ExpiresAt.After(old.OAuth.ExpiresAt)
}

// fits refuses credentials of the safe that were given for another address than this machine has: the service was moved on
// one machine, and the other has not heard of it, or does not follow the list.
func (s *Service) fits(id string, c cred) error {
	if c.For == "" {
		return nil
	}
	srv, err := s.GetExact(id)
	if err != nil || srv.Custom == nil || srv.URL == c.For {
		return nil
	}
	if s.Following() {
		s.Look()
		return fmt.Errorf("%w: %w", ErrUnreachable, errMoved)
	}
	if srv.State != StateSignIn {
		s.setState(id, StateSignIn)
	}
	return fmt.Errorf("%w: %w", ErrSignInRequired, errMoved)
}

// named are the secrets of the person's safe the credentials refer to by name.
func (c cred) named() []string {
	out := slices.Collect(maps.Values(c.EnvSafe))
	out = append(out, c.HeaderSafe)
	slices.Sort(out)
	return slices.DeleteFunc(slices.Compact(out), func(n string) bool { return n == "" || secrets.IntegrationCredential(n) })
}

// uncommon is a secret the credentials name that is not the same one on all the person's machines; "" when all are.
func uncommon(k Keeper, c cred) (string, error) {
	names := c.named()
	if len(names) == 0 {
		return "", nil
	}
	if _, err := k.Kept(); err != nil {
		return "", err
	}
	for _, n := range names {
		if !k.Common(n) {
			return n, nil
		}
	}
	return "", nil
}

// valueOf is the value of a secret a server names. ok is false when there is none, or when the credentials came from the
// person's safe and the name is another secret on this machine: the copy that lies with them is used then.
func (s *Service) valueOf(id, name string) (value string, ok bool) {
	if name == "" || secrets.IntegrationCredential(name) {
		return "", false
	}
	if k := s.keeper(); k != nil {
		if m := s.marksOf(id); m.shared && (!m.private || m.own == ownCopy) && !k.Common(name) {
			return "", false
		}
	}
	raw, err := s.secrets.Reveal(name)
	value = strings.TrimSpace(raw)
	return value, err == nil && value != ""
}

// putApart keeps credentials the person gave for a shared service on this machine alone. A renewal the safe has not got
// yet still goes there: the others wait for it.
func (s *Service) putApart(k Keeper, id string, c cred) error {
	if err := s.choiceWaits(id); err != nil {
		return err
	}
	name := secretName(id)
	c.Choice = ""
	if sameJSON(c, cred{}) {
		if err := k.DropFile(name); err != nil {
			return err
		}
	} else {
		raw, err := json.Marshal(c)
		if err != nil {
			return err
		}
		if err := k.PutFile(name, string(raw)); err != nil {
			return err
		}
	}
	s.forgetMemory(id)
	return s.mark(id, ownApart)
}

// partMoved makes a service this machine's own when its address was changed while the list does not follow the person:
// the others keep the address they have, with its key. done is false when there is nothing to part.
func (s *Service) partMoved(id string, change func(cred) cred) (done, changed bool, err error) {
	k, m := s.keeper(), s.marksOf(id)
	if k == nil || !m.shared || m.private || s.Following() {
		return false, false, nil
	}
	lock := s.refreshLock(id)
	lock.Lock()
	defer lock.Unlock()
	was, err := s.readCred(id)
	if errors.Is(err, errSafeAway) {
		return false, false, err
	}
	next := change(was)
	if next.OAuth != nil {
		next.OAuth = nil // the sign-in is the others' too, and of the address of before
	}
	return true, !sameJSON(was, next), s.putApart(k, id, next)
}

// twoValues compares a server's credentials in this machine's file with the safe's. two says that the person has to
// choose; drop that the file's are a mere copy.
func (s *Service) twoValues(k Keeper, f *stored, x Server, rec sharedRecord, kept map[string]bool) (two, drop bool, err error) {
	name, own := secretName(x.ID), f.Own[x.ID]
	inFile := k.InFile(name)
	if own == "" && !(inFile && kept[name]) {
		return false, false, nil
	}
	r, known := serverByID(rec.Servers, x.ID)
	_, removed := rec.Removed[x.ID]
	var mine, theirs cred
	if inFile {
		raw, err := k.ReadFile(name)
		if err == nil {
			mine, err = parseCred(raw)
		}
		if err != nil && own == "" {
			return false, false, nil // no use to anybody
		}
	}
	if kept[name] {
		raw, err := k.Fresh(name)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return false, false, err
		}
		if err == nil {
			theirs, _ = parseCred(raw)
		}
	}
	if own == "" && known && mine.leftBy(theirs) {
		return false, true, nil
	}
	none := sameJSON(theirs, cred{})
	same := sameCred(mine, theirs) && (own == "" || !known || x.Custom == nil || x.URL == r.URL || none || mine.For == x.URL)
	switch {
	case same && (!none || known):
		f.Own = withOwn(f.Own, x.ID, "")
		return false, inFile, nil
	case !none && !known && !removed && inFile && (own != "" || mine.renewedSince(theirs)):
		// No other machine has the service: the safe's are what this one left there, before it went back to its file or in a
		// round that was cut short.
		if err := k.Forget(name); err != nil {
			return false, false, err
		}
		delete(kept, name)
		f.Own = withOwn(f.Own, x.ID, "")
		return false, false, nil
	case !none && !known && own == "":
		return false, false, nil
	case own == ownCopy && none && removed:
		f.Own = withOwn(f.Own, x.ID, "") // nothing was changed here: the removal holds as for any machine of the person
		return false, false, nil
	case none && !removed && (!known || x.Custom == nil || x.URL == r.URL):
		f.Own = withOwn(f.Own, x.ID, "") // the others have none: it goes to them like any new one
		return false, false, nil
	case own == "":
		own = ownFound
	case own == ownCopy:
		own = ownApart
	}
	f.Own = withOwn(f.Own, x.ID, own)
	return true, false, nil
}

// dropCopy removes the file's copy of what the safe has, when it still is one.
func (s *Service) dropCopy(k Keeper, id string) error {
	lock := s.refreshLock(id)
	lock.Lock()
	defer lock.Unlock()
	name := secretName(id)
	if !k.InFile(name) {
		return nil
	}
	raw, err := k.ReadFile(name)
	if err != nil {
		return err
	}
	now, err := k.Fresh(name)
	if err != nil {
		return err
	}
	mine, _ := parseCred(raw)
	theirs, _ := parseCred(now)
	if !sameCred(mine, theirs) && !mine.leftBy(theirs) {
		return s.mark(id, ownFound)
	}
	return k.DropFile(name)
}

// Differ says before a move to the person's safe that it has other credentials for these servers than this machine's
// file: each goes on with the file's until the person chooses.
func (s *Service) Differ(ids []string) error {
	for _, id := range ids {
		if _, err := s.GetExact(id); err != nil {
			continue
		}
		own := ownApart
		switch s.marksOf(id).own {
		case "", ownFound:
			own = ownFound
		case ownGoing:
			continue // chosen already
		}
		if err := s.mark(id, own); err != nil {
			return err
		}
	}
	return nil
}

// Joined says after a move to the safe of person that it has the same credentials for these servers: they are shared from
// now on, and the file's copy goes, or it would outlive the next renewal as a spent one.
func (s *Service) Joined(person string, ids []string) error {
	k := s.keeper()
	if k == nil {
		return nil
	}
	var failed error
	for _, id := range ids {
		s.mu.Lock()
		f, err := s.readAll()
		if _, ok := serverByID(f.Servers, id); err != nil || !ok || f.Person != "" && f.Person != person || f.marks(id).own == ownGoing {
			s.mu.Unlock()
			failed = errors.Join(failed, err)
			continue
		}
		f.Person, f.Own = person, withOwn(f.Own, id, "")
		if !slices.Contains(f.Shared, id) {
			f.Shared = append(f.Shared, id)
		}
		err = s.writeFile(f)
		s.mu.Unlock()
		if err == nil {
			err = s.dropCopy(k, id)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

// Two is a service with other credentials (or another address) here than on the person's other machines.
type Two struct {
	ID, Name string
	// Here says whether this machine's may go to the others; Found that its sign-in is not renewed before the choice; Going
	// that it was chosen and the hub has not said that it is there.
	Here, Found, Going bool
}

// Twos are the services that wait for a choice of person.
func (s *Service) Twos(person string) []Two {
	f, _, err := s.snapshot()
	if err != nil || f.Person != "" && person != "" && f.Person != person {
		return nil
	}
	k := s.keeper()
	var out []Two
	for _, x := range f.Servers {
		own := f.marks(x.ID).own
		if own == "" || own == ownCopy || slices.Contains(f.Private, x.ID) {
			continue
		}
		var c cred
		if k != nil {
			if raw, err := k.ReadFile(secretName(x.ID)); err == nil {
				c, _ = parseCred(raw)
			}
		}
		out = append(out, Two{ID: x.ID, Name: x.Name, Here: boundHere(x, c) == "", Found: own == ownFound && c.OAuth != nil, Going: own == ownGoing})
	}
	return out
}

// InSafe are the services whose credentials this machine uses from the person's safe although its own is another one.
func (s *Service) InSafe() []Server {
	if !s.isLeased() {
		return nil
	}
	f, _, err := s.snapshot()
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(f.Servers, func(x Server) bool {
		m := f.marks(x.ID)
		return !m.shared || m.private || x.Auth == AuthNone
	})
}

// adopt takes a renewal that no safe can get any more into this machine's own file: the machine left its hub, whose copy
// of the sign-in is spent.
func (s *Service) adopt(k Keeper, id string) error {
	h := s.heldOf(id)
	if h == nil || h.Person != s.marksOf(id).person {
		return nil
	}
	raw, err := json.Marshal(h.Cred)
	if err != nil {
		return err
	}
	if err := k.PutFile(secretName(id), string(raw)); err != nil {
		return err
	}
	if err := s.mark(id, ownApart); err != nil {
		return err
	}
	s.unhold(id)
	return nil
}

// Tend finishes the choices that were cut short, and does what no round does for the shared sign-ins while the list does not follow the person: a renewal the safe has
// not got goes there, a machine that is somebody else's by now drops what is not theirs, and on a machine that went back
// to its own safe the credentials nothing spends come into its file.
func (s *Service) Tend() error {
	defer s.Still()()
	return s.TendStill()
}

// TendStill is Tend for who holds the rounds still (Still).
func (s *Service) TendStill() error {
	k := s.keeper()
	if k == nil || s.Following() {
		return nil
	}
	return errors.Join(s.finishChoices(k), s.tend(k))
}

func (s *Service) tend(k Keeper) error {
	leased := s.isLeased()
	f, file, err := s.snapshot()
	if err != nil {
		return err
	}
	waits := slices.ContainsFunc(f.Shared, func(id string) bool { return s.heldOf(id) != nil })
	if len(f.Shared) == 0 && len(f.going()) == 0 || !leased && !waits {
		return nil
	}
	owner, err := k.Who()
	if errors.Is(err, ErrLeft) {
		return s.left(k, f)
	}
	if err == nil && owner.Person != f.Person {
		for _, id := range f.Shared {
			if h := s.heldOf(id); h != nil && h.Person != owner.Person {
				s.unhold(id)
			}
		}
		if !leased {
			return nil // the next round sorts the list
		}
		was := f
		f.become(owner, sharedRecord{}, nil)
		if err := s.forfeit(k, was); err != nil {
			return err
		}
		if err := s.swap(file, f); err != nil {
			return err
		}
		s.forgetSeen()
		return nil
	}
	if leased {
		err = errors.Join(err, s.copyKeys(k, f))
	}
	if err != nil {
		return err
	}
	for _, id := range f.Shared {
		lock := s.refreshLock(id)
		if s.heldOf(id) == nil || !lock.TryLock() {
			continue // who renews it now writes it as well
		}
		err = errors.Join(err, s.settleHeld(k, owner.Person, id))
		lock.Unlock()
	}
	return err
}

// copyKeys brings the shared credentials that are good any number of times into this machine's file. A sign-in with a
// refresh token stays in the safe alone: two machines that spend one lose it.
func (s *Service) copyKeys(k Keeper, f stored) error {
	var failed error
	for _, x := range f.Servers {
		if m := f.marks(x.ID); !m.shared || m.private || x.Auth == AuthNone {
			continue
		}
		lock := s.refreshLock(x.ID)
		if !lock.TryLock() {
			continue // somebody is changing them
		}
		err := s.copyKey(k, x)
		lock.Unlock()
		if err != nil && !errors.Is(err, ErrSignInRequired) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func (s *Service) copyKey(k Keeper, x Server) error {
	if s.marksOf(x.ID).private {
		return nil
	}
	c, err := s.freshCred(k, x.ID)
	if errors.Is(err, errSafeAway) {
		last := s.lastSeen(x.ID)
		if last == "" {
			return err
		}
		c, err = parseCred(last)
	}
	if err != nil {
		return err
	}
	if c.OAuth != nil && c.OAuth.RefreshToken != "" {
		return nil
	}
	if err := s.fits(x.ID, c); err != nil {
		return nil // the others moved it: what they have is for another address
	}
	name := secretName(x.ID)
	if k.InFile(name) {
		if raw, err := k.ReadFile(name); err == nil {
			if has, _ := parseCred(raw); !sameCred(has, c) {
				return nil // another one that the next move compares; the safe's stays the one in use
			}
		}
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := k.PutFile(name, string(raw)); err != nil {
		return err
	}
	return s.mark(x.ID, ownCopy)
}

// left is Tend on a machine that is in no hub any more.
func (s *Service) left(k Keeper, f stored) error {
	var failed error
	for _, id := range f.Shared {
		m := f.marks(id)
		x, here := serverByID(f.Servers, id)
		lock := s.refreshLock(id)
		if m.private || !here || !lock.TryLock() {
			continue
		}
		if err := s.adopt(k, id); err != nil {
			failed = errors.Join(failed, err)
		} else if !s.marksOf(id).private && s.lastSeen(id) == "" && x.Auth != AuthNone && x.State != StateSignIn {
			s.setState(id, StateSignIn)
		}
		lock.Unlock()
	}
	return failed
}
