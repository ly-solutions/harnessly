package mcpconn

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/secrets"
)

// The person's choice between the two values of a service (apart.go). «This machine's on all machines» takes two writes on
// the hub, the credentials and the record, and either may arrive without an answer. So it is written down here before the
// first one, with what the safe had until then, and the credentials get a word of their own (cred.Choice). From then on:
//
//   - this machine renews nothing from its file: the refresh token may be in the safe as well;
//   - the next round, Tend or need of a token looks at the safe. The word is there: the credentials arrived, whoever renewed
//     them since, and what is left is the record. The safe has what it had: they did not, and are sent again. Something else:
//     the others got another sign-in meanwhile, and the person is asked again.

var (
	// ErrChoiceWaits: the choice was made and is not known to be done. It is finished without the person.
	ErrChoiceWaits = errors.New("the choice is finished when the hub answers")
	// ErrChooseAgain: the person's other machines have something else by now than when the person chose.
	ErrChooseAgain = errors.New("the other machines have another sign-in by now")
)

// choosing is what a choice for a service is made from.
type choosing struct {
	person string
	rec    sharedRecord
	kept   map[string]bool
	f      stored
	x      Server
	// was is the hash of what the safe had before this machine's was sent.
	was string
}

// going are the servers with a choice that is not finished.
func (f stored) going() []string {
	var out []string
	for id := range f.Own {
		if f.marks(id).own == ownGoing {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// leftBy says whether these are what a choice left in the file after it put them into the safe, where theirs came of them.
func (c cred) leftBy(theirs cred) bool { return c.Choice != "" && c.Choice == theirs.Choice }

// fileCred are a server's credentials in this machine's file; none is no error.
func fileCred(k Keeper, id string) (cred, error) {
	if !k.InFile(secretName(id)) {
		return cred{}, nil
	}
	raw, err := k.ReadFile(secretName(id))
	if err != nil {
		return cred{}, err
	}
	return parseCred(raw)
}

// Choose ends the difference between a service here and on the person's other machines: here puts this machine's address
// and credentials in the place of theirs, else theirs take the place of this machine's.
func (s *Service) Choose(id string, here bool) error {
	k := s.keeper()
	if k == nil || s.isLeased() {
		return ErrNoChoice
	}
	defer s.Still()()
	l, err := s.lookAtChoice(k, id)
	if err != nil {
		return err
	}
	lock := s.refreshLock(id)
	lock.Lock()
	defer lock.Unlock()
	switch going := l.f.marks(id).own == ownGoing; {
	case going && here:
		return s.goOn(k, l)
	case going:
		return ErrNoChoice // it was made
	case here:
		return s.chooseHere(k, l)
	}
	r, known := serverByID(l.rec.Servers, id)
	if !known || r.Auth != AuthNone && !l.kept[secretName(id)] {
		return ErrNotFound
	}
	// A renewal of theirs that waits on this machine goes there first.
	if err := s.settleHeld(k, l.person, id); err != nil {
		return err
	}
	x, err := chooseTheirs(l.f, l.x, r)
	if err != nil {
		return err
	}
	return s.chosen(k, l.person, x, false)
}

func (s *Service) lookAtChoice(k Keeper, id string) (l choosing, err error) {
	owner, err := k.Who()
	if err != nil {
		return l, err
	}
	raw, err := k.ReadIndex(owner.Person)
	if err != nil {
		return l, err
	}
	l.person = owner.Person
	if l.rec, err = parseShared(raw); err != nil {
		return l, err
	}
	if l.kept, err = k.Kept(); err != nil {
		return l, err
	}
	if l.f, _, err = s.snapshot(); err != nil {
		return l, errors.Join(ErrUnreadable, err)
	}
	if l.f.Person != "" && l.f.Person != owner.Person || l.f.Person == "" && owner.Handed {
		return l, ErrNoChoice // the round sorts what a former owner left first
	}
	var ok bool
	if l.x, ok = serverByID(l.f.Servers, id); !ok || l.f.Own[id] == "" || slices.Contains(l.f.Private, id) {
		return l, ErrNoChoice
	}
	_, l.was, _ = strings.Cut(l.f.Own[id], ":")
	return l, nil
}

// chooseHere begins to put this machine's service into the person's safe. The caller has the rounds still and the server's
// refresh lock, here and below.
func (s *Service) chooseHere(k Keeper, l choosing) error {
	x := l.x
	c, err := fileCred(k, x.ID)
	if err != nil {
		return err
	}
	if why := boundHere(x, c); why != "" {
		return fmt.Errorf("%w: %s", ErrStaysHere, why)
	}
	if n, err := uncommon(k, c); err != nil {
		return err
	} else if n != "" {
		return fmt.Errorf("%w: the secret %s is another one on the person's other machines", ErrStaysHere, n)
	}
	// A renewal of theirs that waits on this machine goes there first: without this machine's they still need it.
	if err := s.settleHeld(k, l.person, x.ID); err != nil {
		return err
	}
	r, _ := serverByID(l.rec.Servers, x.ID)
	x.UpdatedAt = after(s.now().UTC(), r.changed())
	if at, ok := l.rec.Removed[x.ID]; ok {
		x.UpdatedAt = after(x.UpdatedAt, at)
	}
	if !sameJSON(c, cred{}) {
		if c.Choice = randomString(9); x.Custom != nil {
			c.For = x.URL
		}
	}
	l.x = x
	if err = s.send(k, l, c, false); errors.Is(err, errStale) {
		l.was = s.wasOf(x.ID)
		return s.goOn(k, l)
	}
	return err
}

func (s *Service) wasOf(id string) string {
	f, _, _ := s.snapshot()
	_, was, _ := strings.Cut(f.Own[id], ":")
	return was
}

// send writes the credentials under their lease, and before that, the first time, what is about to happen. errStale: the
// safe has to be looked at anew.
func (s *Service) send(k Keeper, l choosing, c cred, again bool) error {
	id, name, holder := l.x.ID, secretName(l.x.ID), randomString(16)
	if err := s.take(k, l.person, id, holder, true); err != nil {
		return s.unleased(k, err)
	}
	release := func(err error) error {
		_ = k.Release(l.person, name, holder)
		return err
	}
	raw, err := k.Fresh(name)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return release(safeAway(err))
	}
	none := sameJSON(c, cred{})
	value, err := json.Marshal(c)
	if err != nil {
		return release(err)
	}
	if again {
		if tokenHash(raw) != l.was {
			return release(errStale)
		}
	} else {
		if !none {
			if err := k.PutFile(name, string(value)); err != nil {
				return release(err)
			}
		}
		if err := s.noteChoice(l.person, id, l.x.UpdatedAt, tokenHash(raw)); err != nil {
			return release(err)
		}
	}
	if none {
		if err = k.Forget(name); err == nil {
			_ = release(nil)
		}
	} else {
		err = k.Swap(l.person, name, holder, string(value))
	}
	switch {
	case err == nil:
		return s.publish(k, l, c)
	case errors.Is(err, ErrLeaseLost):
		return errStale // or the answer to a write that was sent twice
	case notWritten(err) && again:
		return errors.Join(s.askAgain(id, c), err)
	case notWritten(err):
		return errors.Join(s.mark(id, l.f.marks(id).own), err)
	}
	return fmt.Errorf("%w: %w", ErrChoiceWaits, safeAway(err))
}

// notWritten says whether the hub answered that it did not take a value: any other error may be of an answer that was lost.
func notWritten(err error) bool {
	switch secrets.ReasonOf(err) {
	case secrets.ReasonDenied, secrets.ReasonTooLarge, secrets.ReasonBadName, secrets.ReasonEmpty:
		return true
	}
	return false
}

func (s *Service) noteChoice(person, id string, at time.Time, was string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(f.Servers, func(x Server) bool { return x.ID == id })
	if i < 0 {
		return ErrNoChoice
	}
	f.Servers[i].UpdatedAt = at
	f.Person, f.Own = person, withOwn(f.Own, id, ownGoing+":"+was)
	return s.writeFile(f)
}

// goOn finishes a choice that was cut short, by what the safe has now.
func (s *Service) goOn(k Keeper, l choosing) error {
	id := l.x.ID
	c, err := fileCred(k, id)
	if err != nil {
		return err
	}
	none := sameJSON(c, cred{})
	for range 3 {
		raw, err := k.Fresh(secretName(id))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return safeAway(err)
		}
		now, _ := parseCred(raw)
		switch at, removed := l.rec.Removed[id]; {
		case removed && at.After(l.x.UpdatedAt):
			return s.askAgain(id, c) // removed after the choice
		case none && raw == "", c.leftBy(now):
			return s.publish(k, l, now)
		case tokenHash(raw) != l.was, none && l.x.Auth != AuthNone:
			return s.askAgain(id, c)
		}
		if err := s.send(k, l, c, true); !errors.Is(err, errStale) {
			return err
		}
	}
	return ErrChoiceWaits
}

// askAgain gives the choice back to the person. A refresh token of the file may be a spent one by now.
func (s *Service) askAgain(id string, c cred) error {
	own := ownApart
	if c.OAuth != nil && c.OAuth.RefreshToken != "" {
		own = ownFound
	}
	if err := s.mark(id, own); err != nil {
		return err
	}
	return ErrChooseAgain
}

// publish puts the server of a choice into the record, now that its credentials, now, are in the safe, and ends the choice
// here. A version of it that somebody made after the choice stands, when the credentials are for it.
func (s *Service) publish(k Keeper, l choosing, now cred) error {
	x := l.x
	r, known := serverByID(l.rec.Servers, x.ID)
	later := known && r.changed().After(x.UpdatedAt) && r.Auth == x.Auth && r.HeaderName == x.HeaderName && r.Transport == x.Transport &&
		(r.Custom == nil || now.For == "" || now.For == r.URL)
	if later {
		theirs, err := chooseTheirs(l.f, x, r)
		if later = err == nil; later {
			x = theirs
		}
	}
	if !later && !(known && sameService(r, x) && r.changed().Equal(x.UpdatedAt)) {
		if known && !x.UpdatedAt.After(r.changed()) {
			x.UpdatedAt = after(x.UpdatedAt, r.changed())
		}
		next := l.rec
		next.Removed = maps.Clone(l.rec.Removed)
		delete(next.Removed, x.ID)
		next.Removed = orNil(next.Removed)
		next.Servers = append(slices.DeleteFunc(slices.Clone(l.rec.Servers), func(y Server) bool { return y.ID == x.ID }), portable(x))
		value, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if err := k.WriteIndex(l.person, string(value)); err != nil {
			return fmt.Errorf("%w: %w", ErrChoiceWaits, err)
		}
	}
	return s.chosen(k, l.person, x, true)
}

// chosen ends a choice on this machine: the service is one with the others', and the file's credentials go.
func (s *Service) chosen(k Keeper, person string, x Server, here bool) error {
	id := x.ID
	s.mu.Lock()
	last, err := s.readAll()
	if err == nil {
		if i := slices.IndexFunc(last.Servers, func(y Server) bool { return y.ID == id }); i >= 0 {
			last.Servers[i] = x
		}
		last.Person, last.Own = person, withOwn(last.Own, id, "")
		if !slices.Contains(last.Shared, id) {
			last.Shared = append(last.Shared, id)
		}
		err = s.writeFile(last)
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	err = k.DropFile(secretName(id))
	s.forgetSignIn(id)
	s.dropFlows(id)
	runner.drop(id)
	s.nextMu.Lock()
	s.state.Here = slices.DeleteFunc(slices.Clone(s.state.Here), func(l Left) bool { return l.ID == id && l.Reason == StayTwo })
	if !here && !slices.Contains(s.arrived, id) {
		s.arrived = append(s.arrived, id)
	}
	s.nextMu.Unlock()
	s.Soon()
	return err
}

// chooseTheirs is the server as the person's other machines have it.
func chooseTheirs(f stored, x, r Server) (Server, error) {
	next, bad := r.settledHere()
	if bad != "" {
		return x, fmt.Errorf("%w: %s", ErrHeld, bad)
	}
	next.Agent = x.Agent
	next.Slug = uniqueSlug(cmp.Or(next.Slug, x.Slug, slugBase(next)), f.Servers, x.ID)
	next.State, next.Tools = StateUnreachable, x.Tools
	return next, nil
}

// finishChoices goes on with every choice that was cut short. The caller has the rounds still. An error is one after which
// it is tried again.
func (s *Service) finishChoices(k Keeper) error {
	f, _, err := s.snapshot()
	if err != nil {
		return nil // the round says it
	}
	var failed error
	for _, id := range f.going() {
		if err := s.finishChoice(k, id); err != nil && !errors.Is(err, ErrNoChoice) && !errors.Is(err, ErrChooseAgain) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func (s *Service) finishChoice(k Keeper, id string) error {
	lock := s.refreshLock(id)
	lock.Lock()
	defer lock.Unlock()
	l, err := s.lookAtChoice(k, id)
	if errors.Is(err, ErrLeft) {
		// Whether the hub has it nobody will know, so its refresh token is not sent any more.
		c, _ := fileCred(k, id)
		return s.askAgain(id, c)
	}
	if err != nil {
		return err
	}
	return s.goOn(k, l)
}

// endChoices is finishChoices for whoever is about to change a server.
func (s *Service) endChoices() {
	k := s.keeper()
	if f, _, err := s.snapshot(); k == nil || err != nil || len(f.going()) == 0 {
		return
	}
	defer s.Still()()
	_ = s.finishChoices(k)
}

// choiceWaits refuses a change of a server whose choice is not finished: with other credentials here the others would be
// left with a key for an address nobody told them of.
func (s *Service) choiceWaits(id string) error {
	if s.marksOf(id).own != ownGoing {
		return nil
	}
	s.Soon()
	return safeAway(ErrChoiceWaits)
}

// goingToken is the access token of a server whose choice is not finished: the file's while it is good, and once it is not,
// none before the choice is finished. Two empty answers: it is.
func (s *Service) goingToken(id string, force bool) (string, error) {
	k := s.keeper()
	if k == nil {
		return "", nil
	}
	c, err := fileCred(k, id)
	if err != nil {
		return "", err
	}
	if !force && c.OAuth.good(s.now().Add(refreshSkew)) {
		return c.OAuth.AccessToken, nil
	}
	s.endChoices()
	switch {
	case s.marksOf(id).own != ownGoing:
		return "", nil
	case !force && c.OAuth.good(s.now()):
		return c.OAuth.AccessToken, nil
	}
	return "", s.choiceWaits(id)
}

// forfeit drops the credentials of the choices the former owner of this machine did not finish: they may be in that
// person's safe.
func (s *Service) forfeit(k Keeper, was stored) error {
	var failed error
	for _, id := range was.going() {
		failed = errors.Join(failed, k.DropFile(secretName(id)))
		s.forgetMemory(id)
	}
	return failed
}
