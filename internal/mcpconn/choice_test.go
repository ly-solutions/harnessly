package mcpconn

import (
	"errors"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/secrets"
)

// The choice «this machine's on all machines», cut short at any of its steps.

// twoSignIns is a pair where this machine signed in anew while it was on its own: two sign-ins, both good.
func twoSignIns(t *testing.T) (*world, *machine, *machine, string) {
	t.Helper()
	w, a, b, id := pair(t)
	a.goesBack()
	w.mu.Lock()
	w.n++
	w.refresh, w.access = "rt-2", "at-2"
	w.mu.Unlock()
	if err := a.svc.writeCred(id, *w.signedIn()); err != nil {
		t.Fatal(err)
	}
	a.joins()
	if two := a.svc.Twos("ann"); len(two) != 1 || !two[0].Here || two[0].Going {
		t.Fatalf("the choice: %+v", two)
	}
	return w, a, b, id
}

// cutAfter lets the write under the lease through and loses the hub before it answers; cutBefore loses the write too.
func (m *machine) cutAfter() {
	m.swap = func(do func() error) error { err := do(); m.setAway(true); return cut(err) }
}
func (m *machine) cutBefore() { m.swap = func(func() error) error { m.setAway(true); return cut(nil) } }

func cut(err error) error {
	if err != nil {
		return err
	}
	return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("cut")}
}

func (m *machine) answers() { m.swap = nil; m.setAway(false) }

func (m *machine) cutShort(id string) {
	m.w.t.Helper()
	if err := m.svc.Choose(id, true); !errors.Is(err, ErrChoiceWaits) {
		m.w.t.Fatalf("the choice was cut: %v", err)
	}
	if two := m.svc.Twos("ann"); len(two) != 1 || !two[0].Going {
		m.w.t.Fatalf("it is not told of: %+v", two)
	}
	if m.svc.marksOf(id).own != ownGoing {
		m.w.t.Fatal("nothing is written down")
	}
}

// Nobody spends the refresh token twice, wherever the choice was cut, with the list followed or not, and also when the
// runtime was started anew.
func TestChoiceCutShortKeepsTheSignIn(t *testing.T) {
	for _, c := range []struct {
		name                      string
		before, off, restart, one bool
	}{{name: "arrived"}, {name: "arrived, sync off", off: true}, {name: "arrived, restarted", restart: true}, {name: "lost", before: true},
		{name: "lost, sync off", before: true, off: true}, {name: "arrived, the other renews first", one: true},
		{name: "arrived, sync off, the other renews first", off: true, one: true}} {
		t.Run(c.name, func(t *testing.T) {
			w, a, b, id := twoSignIns(t)
			follow := func() { a.svc.SetFollowing(func() bool { return !c.off }) }
			follow()
			if c.before {
				a.cutBefore()
			} else {
				a.cutAfter()
			}
			a.cutShort(id)
			if c.restart {
				a.restart()
				follow()
			}
			if got := token(t, a, id); got != "at-2" {
				t.Fatalf("a token that is good: %s", got)
			}
			w.pass(2 * time.Hour)
			// The hub is still away: nothing is spent and nobody is asked to sign in.
			if _, err := a.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrSignInRequired) || state(t, a, id) == StateSignIn {
				t.Fatalf("the hub away: %v", err)
			}
			if spends, _ := w.counts(); spends != 0 {
				t.Fatal("a token that may be in the safe was spent without the lease")
			}
			if c.one {
				if got := token(t, b, id); got != "at-3" {
					t.Fatalf("the other machine: %s", got)
				}
			}
			a.answers()
			if got := token(t, a, id); got != "at-3" {
				t.Fatalf("this machine: %s", got)
			}
			b.sync()
			if got := token(t, b, id); got != "at-3" {
				t.Fatalf("the other machine: %s", got)
			}
			if spends, revoked := w.counts(); spends != 1 || revoked {
				t.Fatalf("spent %d times, revoked %v", spends, revoked)
			}
			if len(a.svc.Twos("ann")) != 0 || a.InFile(secretName(id)) || a.svc.marksOf(id).private {
				t.Fatalf("not finished: %+v", a.svc.Twos("ann"))
			}
		})
	}
}

// The key and its address reach the others together, also when one of them changed something on the service between the
// change here and the choice, and when the hub was lost between the two writes.
func TestChoiceCutShortKeepsTheAddress(t *testing.T) {
	for _, off := range []bool{false, true} {
		for _, before := range []bool{false, true} {
			w, a, b, x := keyPair(t)
			a.goesBack()
			a.moves(x, "other")
			w.pass(time.Minute)
			if _, err := b.svc.Rename(x.ID, "Renamed"); err != nil {
				t.Fatal(err)
			}
			b.sync()
			a.joins()
			a.svc.SetFollowing(func() bool { return !off })
			w.pass(time.Minute)
			if before {
				a.cutBefore()
			} else {
				a.cutAfter()
			}
			a.cutShort(x.ID)
			a.signs(x.ID, "other")
			a.answers()
			for range 3 {
				if off {
					if err := a.svc.Tend(); err != nil {
						t.Fatal(err)
					}
				} else {
					a.sync()
				}
				b.sync()
			}
			for _, m := range []*machine{a, b} {
				m.signs(x.ID, "other")
				if m.address(x.ID) != movedURL {
					t.Fatalf("the address is %s", m.address(x.ID))
				}
			}
			if len(a.svc.Twos("ann")) != 0 {
				t.Fatal("not finished")
			}
		}
	}
}

// The runtime was stopped after the choice was done and before the file's copy went: it is no second sign-in.
func TestChoiceLeavesNoSecondSignIn(t *testing.T) {
	w, a, b, id := twoSignIns(t)
	var copied string
	a.swap = func(do func() error) error {
		copied, _ = a.ReadFile(secretName(id))
		return do()
	}
	if err := a.svc.Choose(id, true); err != nil {
		t.Fatal(err)
	}
	a.swap = nil
	_ = a.PutFile(secretName(id), copied)
	b.sync()
	w.pass(2 * time.Hour)
	if token(t, b, id) != "at-3" {
		t.Fatal("the other machine does not renew it")
	}
	a.restart()
	a.sync()
	if len(a.svc.Twos("ann")) != 0 || a.InFile(secretName(id)) || token(t, a, id) != "at-3" {
		t.Fatalf("asked again: %+v", a.svc.Twos("ann"))
	}
}

// While the choice is on its way another key is not taken: the others would get neither it nor the address.
func TestChoiceOnItsWayTakesNoOtherKey(t *testing.T) {
	_, a, b, x := keyPair(t)
	a.goesBack()
	a.moves(x, "other")
	a.joins()
	a.cutAfter()
	a.cutShort(x.ID)
	if _, err := a.svc.SetHeader(ctx(t), x.ID, "Authorization", "typed"); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("another key: %v", err)
	}
	a.signs(x.ID, "other")
	a.answers()
	if _, err := a.svc.SetHeader(ctx(t), x.ID, "Authorization", "typed"); err != nil {
		t.Fatal(err)
	}
	a.sync()
	b.sync()
	for _, m := range []*machine{a, b} {
		if m.signs(x.ID, "typed"); m.address(x.ID) != movedURL {
			t.Fatalf("the address is %s", m.address(x.ID))
		}
	}
}

// The others got another sign-in while the choice was on its way: the person is asked again, and until then the file's
// token, which may be a spent one, is not sent.
func TestChoiceOvertakenIsAskedAgain(t *testing.T) {
	w, a, b, id := twoSignIns(t)
	a.cutBefore()
	a.cutShort(id)
	theirs := &cred{OAuth: &oauthCred{ClientID: "c", AccessToken: "new-at", RefreshToken: "new-rt", ExpiresAt: w.clock().Add(9 * time.Hour), TokenEndpoint: "https://as.example.com/token"}}
	if err := b.svc.writeCred(id, *theirs); err != nil {
		t.Fatal(err)
	}
	a.answers()
	a.sync()
	if two := a.svc.Twos("ann"); len(two) != 1 || two[0].Going || !two[0].Found {
		t.Fatalf("not asked: %+v", two)
	}
	if token(t, b, id) != "new-at" {
		t.Fatal("the others' sign-in was written over")
	}
	w.pass(2 * time.Hour)
	if _, err := a.svc.Authorize(ctx(t), id); !errors.Is(err, errTwo) {
		t.Fatalf("before the choice: %v", err)
	}
	if err := a.svc.Choose(id, false); err != nil {
		t.Fatal(err)
	}
	if token(t, a, id) != "new-at" {
		t.Fatal("the choice does not hold")
	}
}

// A machine that goes back to its file, leaves its hub or gets another owner with a choice on its way.
func TestChoiceOnItsWayAndTheMachineMovesOn(t *testing.T) {
	t.Run("goes back", func(t *testing.T) {
		w, a, b, id := twoSignIns(t)
		a.cutAfter()
		a.cutShort(id)
		a.local = true
		a.restart()
		w.pass(2 * time.Hour)
		if _, err := a.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("the hub away: %v", err)
		}
		a.answers()
		if token(t, a, id) != "at-3" || token(t, b, id) != "at-3" {
			t.Fatal("the machines do not share the sign-in")
		}
	})
	t.Run("leaves the hub", func(t *testing.T) {
		w, a, b, id := twoSignIns(t)
		a.cutAfter()
		a.cutShort(id)
		a.local, a.left = true, true
		a.restart()
		w.pass(2 * time.Hour)
		if _, err := a.svc.Authorize(ctx(t), id); !errors.Is(err, ErrSignInRequired) || state(t, a, id) != StateSignIn {
			t.Fatalf("in no hub: %v", err)
		}
		if token(t, b, id) != "at-3" {
			t.Fatal("the others lost the sign-in")
		}
	})
	t.Run("another owner", func(t *testing.T) {
		w, a, b, id := twoSignIns(t)
		a.cutAfter()
		a.cutShort(id)
		a.person, a.handed, a.since = "bob", true, w.clock()
		a.restart()
		a.answers()
		a.sync()
		if a.InFile(secretName(id)) {
			t.Fatal("the former owner's sign-in is on two machines")
		}
		w.pass(2 * time.Hour)
		if h, err := a.svc.Authorize(ctx(t), id); !errors.Is(err, ErrSignInRequired) {
			t.Fatalf("the new owner signs in with it: %v %v", h, err)
		}
		if token(t, b, id) != "at-3" {
			t.Fatal("the former owner lost the sign-in")
		}
	})
}

// The hub refuses the value: nothing was written, and the choice is as before.
func TestChoiceRefusedChangesNothing(t *testing.T) {
	_, a, b, x := keyPair(t)
	a.goesBack()
	a.moves(x, "other")
	a.joins()
	a.swap = func(func() error) error {
		return &secrets.Refusal{Reason: secrets.ReasonTooLarge, Err: errors.New("too large")}
	}
	if err := a.svc.Choose(x.ID, true); err == nil || errors.Is(err, ErrChoiceWaits) {
		t.Fatalf("refused: %v", err)
	}
	a.swap = nil
	if two := a.svc.Twos("ann"); len(two) != 1 || two[0].Going {
		t.Fatalf("the choice: %+v", two)
	}
	a.signs(x.ID, "other")
	b.signs(x.ID, "typed")
}
