package mcpconn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/ly-solutions/harnessly/internal/connections"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// The sign-in of a server that is on several machines (shared.go) is one credential in the person's safe. Many services
// give a refresh token that is good once: two machines that spend the same one lose the sign-in, and some services then
// revoke all of it. So a shared sign-in is renewed by one machine at a time:
//
//	take the secret's lease from the hub → read the credential anew → ask the service → write the answer down on this
//	machine → write it to the safe under the lease, which gives the lease up
//
// Whoever finds a newer token in the safe uses it and asks nobody. Without the hub nothing is renewed: a token that is
// still good goes on, and one that is not waits for the hub. It never becomes "sign in again".

const (
	// leaseWait and leaseTries: how long a machine waits for another one that is renewing.
	leaseWait  = time.Second
	leaseTries = 40
	// abandonedWait is how long a lease whose time ran out is still left to the machine that took it. It may have the
	// new token and no way to the hub, and a spent token sent again can cost the person the whole sign-in.
	abandonedWait = 3 * time.Minute
)

// ErrLeaseLost: somebody else took the lease, so nothing was written.
var ErrLeaseLost = errors.New("the lease of the sign-in is another machine's")

// errRenewing: the token ran out and the machine that is renewing it has not finished.
var errRenewing = fmt.Errorf("%w: another machine is renewing this sign-in", ErrUnreachable)

// problemPaused is what the page says of a service whose sign-in waits for a newer hub (errPaused).
const problemPaused = "the hub or the machine agent is of an earlier version and does not renew shared sign-ins"

// errPaused: the sign-in is on several machines, and the hub or the agent went back to a version without leases. Nobody
// may renew it then, so it stops with its present token and goes on after the update.
var errPaused = fmt.Errorf("%w: the hub or the machine agent is of an earlier version, and a sign-in that several machines share is not renewed until it is updated", ErrUnreachable)

// renewed is a renewal the safe may not have yet. It lies in this machine's own file until it does.
type renewed struct {
	Person string `json:"person"`
	// Spent is the hash of the refresh token the service took for it.
	Spent string `json:"spent"`
	Cred  cred   `json:"cred"`
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// overtaken says whether the safe has something this renewal is not newer than: another machine's sign-in, a renewal of
// another token, or this very one.
func (h *renewed) overtaken(now cred) bool {
	if now.OAuth == nil || tokenHash(now.OAuth.RefreshToken) != h.Spent {
		return true
	}
	return now.OAuth.RefreshToken == h.Cred.OAuth.RefreshToken && !now.OAuth.ExpiresAt.Before(h.Cred.OAuth.ExpiresAt)
}

// signIns is what the service remembers of the credentials between calls; memMu guards it.
type signIns struct {
	// last are the credentials as they were read last, for when the safe does not answer.
	last map[string]string
	// given is the access token handed out last.
	given map[string]string
	// held are the renewals the safe may not have (nil: none); one that is not in the map was not looked for yet.
	held map[string]*renewed
	// abandoned is since when a lease was seen that its holder never gave up.
	abandoned map[string]time.Time
	// clients are the OAuth clients the person typed for a sign-in that is not finished.
	clients map[string]client
}

func newSignIns() signIns {
	return signIns{last: map[string]string{}, given: map[string]string{}, held: map[string]*renewed{}, abandoned: map[string]time.Time{}, clients: map[string]client{}}
}

func (s *Service) remember(id, raw string) {
	s.memMu.Lock()
	defer s.memMu.Unlock()
	s.mem.last[id] = raw
}

func (s *Service) lastSeen(id string) string {
	s.memMu.Lock()
	defer s.memMu.Unlock()
	return s.mem.last[id]
}

// forgetSignIn drops everything this machine remembers of a server's credentials.
func (s *Service) forgetSignIn(id string) {
	s.unhold(id)
	s.forgetMemory(id)
}

// forgetMemory is forgetSignIn without the renewal the person's safe still waits for.
func (s *Service) forgetMemory(id string) {
	s.memMu.Lock()
	defer s.memMu.Unlock()
	delete(s.mem.last, id)
	delete(s.mem.given, id)
	delete(s.mem.abandoned, id)
	delete(s.mem.clients, id)
}

// forgetSeen drops what this machine remembers of the credentials for when the safe is away: they were another person's.
func (s *Service) forgetSeen() {
	s.memMu.Lock()
	defer s.memMu.Unlock()
	clean := newSignIns()
	clean.held = s.mem.held
	s.mem = clean
}

// dropOthersHeld drops the renewals that wait for the safe of somebody else than person: the machine is not theirs any
// more, and the new owner may neither use them nor keep them.
func (s *Service) dropOthersHeld(person string) {
	list, err := s.List()
	if err != nil {
		return
	}
	for _, x := range list {
		if h := s.heldOf(x.ID); h != nil && h.Person != person {
			s.unhold(x.ID)
		}
	}
}

func (s *Service) heldOf(id string) *renewed {
	k := s.keeper()
	if k == nil {
		return nil
	}
	s.memMu.Lock()
	defer s.memMu.Unlock()
	if h, known := s.mem.held[id]; known {
		return h
	}
	raw, err := k.Held(id)
	if err != nil {
		return nil // looked for again
	}
	var h *renewed
	if raw != "" {
		var r renewed
		if json.Unmarshal([]byte(raw), &r) == nil && r.Cred.OAuth != nil {
			h = &r
		}
	}
	s.mem.held[id] = h
	return h
}

func (s *Service) hold(k Keeper, id string, h *renewed) error {
	s.memMu.Lock()
	defer s.memMu.Unlock()
	s.mem.held[id] = h
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return k.Hold(id, string(raw))
}

func (s *Service) unhold(id string) {
	k := s.keeper()
	if k == nil {
		return
	}
	s.memMu.Lock()
	defer s.memMu.Unlock()
	if h, known := s.mem.held[id]; known && h == nil {
		return
	}
	if k.Unhold(id) == nil {
		s.mem.held[id] = nil
	} else {
		delete(s.mem.held, id)
	}
}

// hubAway says whether an error of the safe is about the safe and not about the credential.
func hubAway(err error) bool {
	r := secrets.ReasonOf(err)
	return err != nil && (r == secrets.ReasonUnavailable || r == secrets.ReasonDenied)
}

// errSafeAway: the safe did not answer, so nothing is known of the credentials nor of the service.
var errSafeAway = fmt.Errorf("%w: the safe does not answer", ErrUnreachable)

func safeAway(err error) error { return fmt.Errorf("%w: %w", errSafeAway, err) }

func parseCred(raw string) (cred, error) {
	var c cred
	if raw == "" {
		return c, fmt.Errorf("%w: no credential", ErrSignInRequired)
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return cred{}, fmt.Errorf("%w: unreadable credential", ErrSignInRequired)
	}
	return c, nil
}

// readCred reads a server's credentials; none kept is ErrSignInRequired, a safe that does not answer ErrUnreachable
// when this machine has not seen them since it started.
func (s *Service) readCred(id string) (cred, error) {
	if k := s.keeper(); k != nil {
		m := s.marksOf(id)
		if h := s.heldOf(id); h != nil && h.Person == m.person && !m.private {
			return h.Cred, nil
		}
		if m.private {
			raw, err := k.ReadFile(secretName(id))
			if err != nil {
				return cred{}, fmt.Errorf("%w: no credential", ErrSignInRequired)
			}
			return parseCred(raw)
		}
	}
	// What the person's machines share is read where they share it: the file may have a copy of before, or be the safe
	// of a machine that went back to it.
	read, shared := s.secrets.Reveal, false
	if k := s.keeper(); k != nil && s.marksOf(id).shared {
		read, shared = k.Read, true
	}
	raw, err := read(secretName(id))
	left := errors.Is(err, ErrLeft)
	if left || hubAway(err) {
		if last := s.lastSeen(id); last != "" && (left || secrets.ReasonOf(err) == secrets.ReasonUnavailable) {
			return parseCred(last)
		}
	}
	switch {
	case left:
		if srv, err := s.GetExact(id); err == nil && srv.State != StateSignIn {
			s.setState(id, StateSignIn)
		}
		return cred{}, fmt.Errorf("%w: %w", ErrSignInRequired, err)
	case hubAway(err):
		return cred{}, safeAway(err)
	case err != nil:
		return cred{}, fmt.Errorf("%w: no credential", ErrSignInRequired)
	}
	c, err := parseCred(raw)
	if err == nil && shared {
		if err := s.fits(id, c); err != nil {
			return cred{}, err
		}
	}
	if err == nil {
		s.remember(id, raw)
	}
	return c, err
}

// freshCred is the credential as the person's safe has it at this moment.
func (s *Service) freshCred(k Keeper, id string) (cred, error) {
	raw, err := k.Fresh(secretName(id))
	switch {
	case errors.Is(err, ErrNotFound):
		return cred{}, fmt.Errorf("%w: no credential", ErrSignInRequired)
	case errors.Is(err, ErrLeft):
		return cred{}, fmt.Errorf("%w: %w", ErrSignInRequired, err)
	case err != nil:
		return cred{}, safeAway(err)
	}
	c, err := parseCred(raw)
	if err == nil {
		s.remember(id, raw)
	}
	return c, err
}

// writeCred keeps credentials the person gave. Those of a server their other machines have too take the place of
// whatever a renewal is bringing; those of a server that stays on this machine, and all while the list does not follow
// the person, stay in its file.
func (s *Service) writeCred(id string, c cred) error {
	if err := s.choiceWaits(id); err != nil {
		return err
	}
	srv, missing := s.GetExact(id)
	if missing == nil {
		c = c.boundTo(srv)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	name := secretName(id)
	if k := s.keeper(); k != nil {
		m := s.marksOf(id)
		if missing == nil {
			if err := s.mayShare(srv, c); err != nil {
				return err
			}
		}
		switch {
		case m.shared && (m.private || !s.Following()):
			return s.putApart(k, id, c)
		case c.claude() && !s.isLeased():
			// The file alone, and not in the shadow of what the safe had for the server.
			if err := k.Forget(name); err != nil {
				return err
			}
			err = k.PutFile(name, string(raw))
		case m.private:
			err = k.PutFile(name, string(raw))
		case m.shared:
			err = s.replaceShared(k, m.person, id, true, func() (string, error) { return string(raw), nil })
		default:
			err = s.secrets.Put(name, string(raw))
		}
	} else {
		err = s.secrets.Put(name, string(raw))
	}
	if err != nil {
		return err
	}
	s.forgetSignIn(id)
	s.remember(id, string(raw))
	return nil
}

// mayShare refuses what would send a value of this machine to the person's others over the one that works there: a
// server they have too, at an address of this machine, with a file of it or with a sign-in of Claude.
func (s *Service) mayShare(srv Server, c cred) error {
	k := s.keeper()
	if k == nil || !s.Following() {
		return nil // it stays on this machine
	}
	if m := s.marksOf(srv.ID); !m.shared || m.private {
		return nil
	}
	what := ""
	switch boundHere(srv, c) {
	case "":
		name, err := uncommon(k, c)
		if err != nil {
			return safeAway(err)
		}
		if name == "" {
			return nil
		}
		what = "the secret " + name + " is another one on the person's other machines, or none"
	case StayClaude:
		what = "a sign-in of Claude stays on its machine"
	case StayFile:
		what = "a setting names a file of this machine"
	case StayProgram:
		what = "it is a program of this machine"
	default:
		what = "the address works only on this machine"
	}
	return fmt.Errorf("%w: %s, and this service is on all of the person's machines: connect it here as a separate service", ErrStaysHere, what)
}

// editCred changes a server's credentials as change says, from what they are at this moment and not from what the
// caller read before: another machine may have renewed the sign-in since. A change that makes no difference writes
// nothing, and one that leaves nothing removes them. It says whether they changed.
func (s *Service) editCred(id string, change func(cred) cred) (changed bool, err error) {
	lock := s.refreshLock(id)
	lock.Lock()
	defer lock.Unlock()
	k, m := s.keeper(), s.marksOf(id)
	if k == nil || !m.shared || m.private || !s.Following() {
		was, err := s.readCred(id)
		if errors.Is(err, errSafeAway) {
			return false, err
		}
		next := change(was)
		switch {
		case sameJSON(was, next):
			return false, nil
		case !sameJSON(next, cred{}):
			return true, s.writeCred(id, next)
		case k != nil && m.shared:
			return true, s.putApart(k, id, next)
		case k != nil && m.private:
			err = k.DropFile(secretName(id))
		default:
			err = s.removeSecret(id)
		}
		if err == nil {
			s.forgetSignIn(id)
		}
		return true, err
	}

	if err := s.settleHeld(k, m.person, id); err != nil && s.heldOf(id) != nil {
		return false, s.unleased(k, err)
	}
	look := func() (was, next cred, err error) {
		if was, err = s.freshCred(k, id); err != nil && !errors.Is(err, ErrSignInRequired) {
			return was, next, err
		}
		return was, change(was), nil
	}
	was, next, err := look()
	if err != nil || sameJSON(was, next) {
		return false, err
	}
	// A sign-in that stays may be on its way to a new token: that machine ends first. One that goes gives way.
	stays := was.OAuth != nil && next.OAuth != nil && was.OAuth.RefreshToken == next.OAuth.RefreshToken
	written := ""
	err = s.replaceShared(k, m.person, id, !stays, func() (string, error) {
		was, next, err := look()
		if err != nil || sameJSON(was, next) {
			return "", err
		}
		changed = true
		if sameJSON(next, cred{}) {
			return "", k.Forget(secretName(id))
		}
		raw, err := json.Marshal(next)
		written = string(raw)
		return written, err
	})
	if err != nil {
		return false, err
	}
	s.forgetSignIn(id)
	if written != "" {
		s.remember(id, written)
	}
	return changed, nil
}

// writeBack keeps a renewed sign-in of a server that is on this machine alone, where the sign-in was: a renewal moves
// nothing into the person's safe. What lies only in the file may be a previous owner's.
func (s *Service) writeBack(id string, c cred) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	name := secretName(id)
	if k := s.keeper(); k != nil {
		if s.marksOf(id).private {
			return k.PutFile(name, string(raw))
		}
		if k.InFile(name) {
			if _, err := k.Fresh(name); err != nil {
				return k.PutFile(name, string(raw))
			}
		}
	}
	if err := s.secrets.Put(name, string(raw)); err != nil {
		return err
	}
	s.unhold(id)
	s.remember(id, string(raw))
	return nil
}

// take asks for the lease until it is given: by force only a write stands in the way, else another machine's lease does.
func (s *Service) take(k Keeper, person, id, holder string, force bool) error {
	for try := 0; ; try++ {
		state, err := k.Lease(person, secretName(id), holder, force)
		switch {
		case err != nil:
			return err
		case state == hubproto.LeaseGranted:
			return nil
		case try >= leaseTries:
			return errRenewing
		}
		if err := s.pause(context.Background(), leaseWait); err != nil {
			return err
		}
	}
}

// unleased is why the lease was not given: another machine has it, the hub is away, or it is of before the leases.
func (s *Service) unleased(k Keeper, err error) error {
	if errors.Is(err, ErrUnreachable) {
		return err
	}
	if _, werr := k.Who(); errors.Is(werr, ErrOlderHub) {
		return fmt.Errorf("%w: %w", errPaused, err)
	}
	return safeAway(err)
}

// replaceShared puts what the person gave for a shared server into the safe under its lease; with force over a renewal
// that is under way. value is asked once the lease is there; "" writes nothing.
func (s *Service) replaceShared(k Keeper, person, id string, force bool, value func() (string, error)) error {
	name, holder := secretName(id), randomString(16)
	err := s.take(k, person, id, holder, force)
	if err == nil {
		raw, verr := value()
		if verr != nil || raw == "" {
			_ = k.Release(person, name, holder)
			return verr
		}
		err = k.Swap(person, name, holder, raw)
	}
	if err == nil {
		return nil
	}
	if err = s.unleased(k, err); !errors.Is(err, errPaused) {
		return err
	}
	// The hub went back to a version without leases. Nobody renews there, so nothing is overwritten.
	raw, verr := value()
	if verr != nil || raw == "" {
		return verr
	}
	return s.secrets.Put(name, raw)
}

// settleHeld writes a renewal of before into the safe, unless the safe has something newer. The refresh token the safe
// still has is spent, so whoever has the lease cannot do anything with it: it is taken by force.
func (s *Service) settleHeld(k Keeper, person, id string) error {
	h := s.heldOf(id)
	if h == nil {
		return nil
	}
	if h.Person != person {
		s.unhold(id)
		return nil
	}
	done := func() (bool, error) {
		now, err := s.freshCred(k, id)
		if errors.Is(err, ErrUnreachable) || errors.Is(err, ErrLeft) {
			return false, err
		}
		if err != nil || h.overtaken(now) {
			s.unhold(id)
			return true, nil
		}
		return false, nil
	}
	if ok, err := done(); ok || err != nil {
		return err
	}
	holder := randomString(16)
	if err := s.take(k, person, id, holder, true); err != nil {
		return err
	}
	if ok, err := done(); ok || err != nil {
		_ = k.Release(person, secretName(id), holder)
		return err
	}
	raw, err := json.Marshal(h.Cred)
	if err != nil {
		return err
	}
	if err := k.Swap(person, secretName(id), holder, string(raw)); err != nil {
		return err
	}
	s.unhold(id)
	s.remember(id, string(raw))
	return nil
}

func (o *oauthCred) good(at time.Time) bool {
	return o != nil && o.AccessToken != "" && (o.ExpiresAt.IsZero() || o.ExpiresAt.After(at))
}

// sharedToken is accessToken for a server the person's other machines have too. The caller has the refresh lock of id.
func (s *Service) sharedToken(ctx context.Context, k Keeper, person, id string, force bool) (string, error) {
	give := func(o *oauthCred) (string, error) {
		s.memMu.Lock()
		s.mem.given[id] = o.AccessToken
		s.memMu.Unlock()
		return o.AccessToken, nil
	}
	signIn := func(err error) (string, error) {
		s.setState(id, StateSignIn)
		return "", err
	}
	unsettled := s.settleHeld(k, person, id)
	cr, err := s.readCred(id)
	if err != nil {
		return "", err
	}
	// With force the service has refused a token: the one handed out last. Another one in the safe is another machine's
	// renewal, and is tried before anything is spent.
	refused := ""
	if force {
		s.memMu.Lock()
		refused = s.mem.given[id]
		s.memMu.Unlock()
		if refused == "" && cr.OAuth != nil {
			refused = cr.OAuth.AccessToken
		}
	}
	fresh := func(c cred) bool {
		return c.OAuth.good(s.now().Add(refreshSkew)) && c.OAuth.AccessToken != refused
	}
	alive := func(c cred) bool { return c.OAuth.good(s.now()) && c.OAuth.AccessToken != refused }
	if fresh(cr) {
		return give(cr.OAuth)
	}
	or := func(err error) (string, error) { // a token that is still good, or why there is none
		if alive(cr) {
			return give(cr.OAuth)
		}
		return "", err
	}
	if unsettled != nil && s.heldOf(id) != nil {
		// This machine has the newest token and the safe has a spent one: it goes there before anything else.
		return or(s.unleased(k, unsettled))
	}
	look := func() (bool, error) { // the credential of the safe into cr; true when there is nothing to renew
		now, err := s.freshCred(k, id)
		if err == nil {
			err = s.fits(id, now)
		}
		if err != nil {
			return false, err
		}
		cr = now
		return fresh(cr), nil
	}
	if ok, err := look(); errors.Is(err, ErrUnreachable) {
		return or(err)
	} else if err != nil {
		return signIn(err)
	} else if ok {
		return give(cr.OAuth)
	}
	if cr.OAuth == nil || cr.OAuth.AccessToken == "" && cr.OAuth.RefreshToken == "" {
		return signIn(fmt.Errorf("%w: not signed in", ErrSignInRequired))
	}
	if cr.OAuth.RefreshToken == "" {
		if alive(cr) {
			return give(cr.OAuth)
		}
		return signIn(ErrSignInExpired)
	}

	name, holder := secretName(id), randomString(16)
	byForce := false
	for try := 0; ; try++ {
		state, err := k.Lease(person, name, holder, byForce)
		if err != nil {
			return or(s.unleased(k, err))
		}
		if state != hubproto.LeaseAbandoned {
			s.memMu.Lock()
			delete(s.mem.abandoned, id)
			s.memMu.Unlock()
		}
		if state == hubproto.LeaseGranted {
			break
		}
		byForce = false
		if alive(cr) {
			return give(cr.OAuth)
		}
		if state == hubproto.LeaseAbandoned {
			s.memMu.Lock()
			since, seen := s.mem.abandoned[id]
			if !seen {
				since = s.now()
				s.mem.abandoned[id] = since
			}
			s.memMu.Unlock()
			if s.now().Sub(since) < abandonedWait {
				return "", errRenewing
			}
			byForce = true
		}
		if try >= leaseTries {
			return "", errRenewing
		}
		if !byForce {
			if err := s.pause(ctx, leaseWait); err != nil {
				return "", fmt.Errorf("%w: %w", errRenewing, err)
			}
		}
		if ok, err := look(); errors.Is(err, ErrUnreachable) {
			return or(err)
		} else if err != nil {
			return signIn(err)
		} else if ok {
			return give(cr.OAuth)
		}
	}
	release := func() { _ = k.Release(person, name, holder) }

	// The lease is this machine's. What the safe has now is what is renewed, not what was read before.
	ok, err := look()
	switch {
	case err != nil:
		release()
		if errors.Is(err, ErrUnreachable) {
			return or(err)
		}
		return signIn(err)
	case ok:
		release()
		return give(cr.OAuth)
	case cr.OAuth == nil || cr.OAuth.RefreshToken == "":
		release()
		return signIn(ErrSignInExpired)
	case ctx.Err() != nil:
		release()
		return "", fmt.Errorf("%w: %w", ErrUnreachable, ctx.Err())
	}
	o := *cr.OAuth
	spent := tokenHash(o.RefreshToken)
	if err := s.refresh(ctx, &o); err != nil {
		if errors.Is(err, ErrUnreachable) {
			release()
			return or(err)
		}
		// Somebody may have signed in meanwhile: their sign-in is the one that counts.
		was := cr
		if _, ferr := look(); ferr == nil && cr.OAuth != nil && tokenHash(cr.OAuth.RefreshToken) != spent && fresh(cr) {
			release()
			return give(cr.OAuth)
		}
		release()
		cr = was
		if gone := s.refusedRenewal(&o, err, force); gone != nil {
			return signIn(gone)
		}
		return "", err
	}
	cr.OAuth = &o
	// From here on the old token is worth nothing, and the new one is on this machine only. It is written down before it
	// goes to the hub, so neither an outage nor a restart loses it.
	h := &renewed{Person: person, Spent: spent, Cred: cr}
	herr := s.hold(k, id, h)
	raw, err := json.Marshal(cr)
	if err != nil {
		return "", err
	}
	if err := k.Swap(person, name, holder, string(raw)); err == nil {
		s.unhold(id)
		s.remember(id, string(raw))
	} else {
		s.logf("warn", "mcp: a renewed sign-in is not in the safe yet", "id", id, "error", err.Error())
		if herr != nil {
			s.logf("warn", "mcp: a renewed sign-in could not be written down here", "id", id, "error", herr.Error())
		}
		if errors.Is(err, ErrLeaseLost) {
			_ = s.settleHeld(k, person, id)
		}
	}
	return give(&o)
}

// refresh asks the service for a new token and puts it into o.
func (s *Service) refresh(ctx context.Context, o *oauthCred) error {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {o.RefreshToken},
	}
	if o.Resource != "" {
		form.Set("resource", o.Resource)
	}
	// The caller may give up, the refresh must not: a service with one-time refresh tokens has spent the old one, and an
	// answer nobody reads loses the new one. token has a timeout of its own.
	ans, err := s.token(context.WithoutCancel(ctx), o.TokenEndpoint, client{ID: o.ClientID, Secret: o.ClientSecret, Method: o.AuthMethod}, form)
	if err != nil {
		return err
	}
	o.AccessToken = ans.AccessToken
	if ans.RefreshToken != "" {
		o.RefreshToken = ans.RefreshToken
	}
	o.ExpiresAt = s.expiry(ans.ExpiresIn)
	if ans.Scope != "" {
		o.Scope = ans.Scope
	}
	return nil
}

// refusedRenewal is what a failed refresh means for the person: ErrSignInExpired when only a sign-in helps, nil when the
// failure says nothing about the sign-in.
func (s *Service) refusedRenewal(o *oauthCred, err error, force bool) error {
	if errors.Is(err, errInvalidClient) {
		s.forgetClient(o.AuthServer, o.ClientID)
	}
	// The service refused the token and its token endpoint the refresh, in whatever words: only a sign-in helps. An
	// endpoint that is away (ErrUnreachable) says nothing about the sign-in.
	if force && errors.Is(err, ErrOAuthFailed) || errors.Is(err, errInvalidGrant) || errors.Is(err, errInvalidClient) {
		return ErrSignInExpired
	}
	return nil
}

// pauseFor waits d or until ctx ends.
func pauseFor(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// removeSecret forgets a credential; one that is not there is gone already.
func (s *Service) removeSecret(id string) error {
	err := s.secrets.Remove(secretName(id))
	if errors.Is(err, connections.ErrNotFound) || errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
