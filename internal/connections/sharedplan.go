package connections

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// The merge of this machine's connections with the person's record, apart from the safe and the files: shared.go reads
// and writes, here it is decided what goes where.

// ErrSharedAccountConflict means the installed shared record format cannot safely represent both accounts.
var ErrSharedAccountConflict = errors.New("shared-account-conflict")

// Why a connection stays on this machine, or one of the record does not come to it.
const (
	// StayPrivate: it was here before the machine became this person's.
	StayPrivate = "private"
	// StayClash: another connection of the same product, address and login is in the record (or here), and nothing
	// proves that the two are one account.
	StayClash = "clash"
	// StayNoSecret: its credentials are neither in the person's safe nor on this machine.
	StayNoSecret = "no-secret"
	// StaySignIn: its credentials hold a sign-in of a Claude subscription, which never leaves its machine.
	StaySignIn = "subscription-token"
	// StayHeld: its credentials cannot be read here or are not taken by the safe.
	StayHeld = "held"
)

// Left is a connection that did not travel.
type Left struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type sharedRecord struct {
	Version     int                  `json:"version"`
	Connections []Conn               `json:"connections"`
	Removed     map[string]time.Time `json:"removed,omitempty"`
}

// changed is when the person last changed the connection (connected, renamed, made primary).
func (c Conn) changed() time.Time {
	if !c.UpdatedAt.IsZero() {
		return c.UpdatedAt
	}
	return c.CreatedAt
}

// after is the time of a change that follows one made at before: a clock that is behind does not lose it.
func after(now, before time.Time) time.Time {
	if now.After(before) {
		return now
	}
	return before.Add(time.Millisecond)
}

type legacyAccountKey struct {
	kind  Kind
	base  string
	login string
}

func legacyKey(c Conn) legacyAccountKey { return legacyAccountKey{c.Kind, c.BaseURL, c.Login} }

// clashes says whether a legacy reader would take c and another connection of the list for one account.
func clashes(list []Conn, c Conn) bool {
	return slices.ContainsFunc(list, func(x Conn) bool { return x.ID != c.ID && legacyKey(x) == legacyKey(c) })
}

// Legacy readers compare only these fields, including when Login is empty for a token-only sign-in.
func legacyIndexCanRepresent(list []Conn) bool {
	return !slices.ContainsFunc(list, func(c Conn) bool { return clashes(list, c) })
}

func sameInstance(a, b Conn) bool {
	return a.Kind == b.Kind && a.BaseURL == b.BaseURL && a.APIURL == b.APIURL
}

func sameAccount(a, b Conn) bool {
	return sameInstance(a, b) && a.AccountID != "" && a.AccountID == b.AccountID
}

func byID(list []Conn, id string) (Conn, bool) {
	i := slices.IndexFunc(list, func(c Conn) bool { return c.ID == id })
	if i < 0 {
		return Conn{}, false
	}
	return list[i], true
}

func idsOf(list []Conn) []string {
	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.ID)
	}
	return out
}

// merge keeps the later change for each connection ID, respects removal, and only collapses distinct records when
// the same provider instance verified the same subject. A missing subject or equal display login is not evidence.
// dropped contains the duplicate IDs it forgot.
func merge(a []Conn, aRemoved map[string]time.Time, b []Conn, bRemoved map[string]time.Time, now time.Time) ([]Conn, map[string]time.Time, []string) {
	removed := map[string]time.Time{}
	for _, m := range []map[string]time.Time{aRemoved, bRemoved} {
		for id, at := range m {
			if now.Sub(at) < removedKeep && at.After(removed[id]) {
				removed[id] = at
			}
		}
	}
	var list []Conn
	at := map[string]int{}
	for _, c := range slices.Concat(a, b) {
		if r, ok := removed[c.ID]; ok && !c.changed().After(r) {
			continue
		}
		if i, ok := at[c.ID]; ok {
			if c.changed().After(list[i].changed()) {
				list[i] = c
			}
			continue
		}
		at[c.ID] = len(list)
		list = append(list, c)
	}
	var out []Conn
	var dropped []string
	for _, c := range list {
		newer := slices.ContainsFunc(list, func(x Conn) bool {
			return x.ID != c.ID && sameAccount(x, c) &&
				(x.changed().After(c.changed()) || x.changed().Equal(c.changed()) && x.ID > c.ID)
		})
		if newer {
			removed[c.ID] = after(now, c.changed())
			dropped = append(dropped, c.ID)
			continue
		}
		out = append(out, c)
	}
	if len(removed) == 0 {
		removed = nil
	}
	return out, removed, dropped
}

// settled is what a round makes of the two lists.
type settled struct {
	list    []Conn // this machine's: the private ones and the ones that stay among them
	record  []Conn
	removed map[string]time.Time
	dropped []string // duplicates whose credentials nobody needs
	taken   []string // came from the record now
	here    []Left
	waiting []Left
}

// settle merges mine with the record. stay names the connections of this machine that do not go into it and why;
// bare the ones of the record whose credentials the safe does not have. A clash holds only its own two connections:
// what the record has stays there, this machine keeps its own, and neither goes to the other.
func settle(mine []Conn, myRemoved map[string]time.Time, stay map[string]string, bare map[string]bool, rec sharedRecord, now time.Time) (settled, error) {
	var own []Conn
	for _, c := range mine {
		if stay[c.ID] == "" {
			own = append(own, c)
		}
	}
	// A connection without credentials is no reason to give up one of the same account that has them.
	var theirs, asleep []Conn
	for _, c := range rec.Connections {
		if bare[c.ID] && slices.ContainsFunc(own, func(x Conn) bool { return x.ID != c.ID && sameAccount(x, c) }) {
			asleep = append(asleep, c)
		} else {
			theirs = append(theirs, c)
		}
	}
	merged, removed, dropped := merge(own, myRemoved, theirs, rec.Removed, now)
	out := settled{removed: removed, dropped: dropped}

	var changed, made []Conn
	for _, c := range rec.Connections {
		if _, ok := byID(merged, c.ID); ok || slices.ContainsFunc(asleep, func(x Conn) bool { return x.ID == c.ID }) {
			out.record = append(out.record, c)
		} else if _, here := byID(mine, c.ID); here && stay[c.ID] != "" && !gone(removed, c) {
			out.record = append(out.record, c)
		}
	}
	if !legacyIndexCanRepresent(out.record) {
		// No writer makes such a record; whatever this one is, it is left alone.
		return settled{}, ErrSharedAccountConflict
	}
	for _, c := range merged {
		switch r, ok := byID(rec.Connections, c.ID); {
		case !ok:
			made = append(made, c)
		case c.changed().After(r.changed()):
			changed = append(changed, c)
		}
	}
	older := func(a, b Conn) int { return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) }
	slices.SortFunc(changed, older)
	slices.SortFunc(made, older)
	held := map[string]string{}
	for _, c := range changed {
		if clashes(out.record, c) {
			held[c.ID] = StayClash
			continue
		}
		out.record[slices.IndexFunc(out.record, func(x Conn) bool { return x.ID == c.ID })] = c
	}
	for _, c := range made {
		if clashes(out.record, c) {
			held[c.ID] = StayClash
			continue
		}
		out.record = append(out.record, c)
	}

	var kept []Conn // held by a clash
	for _, c := range mine {
		if why := cmp.Or(stay[c.ID], held[c.ID]); why != "" {
			if why != StayPrivate && gone(removed, c) {
				continue
			}
			out.list = append(out.list, c)
			out.here = append(out.here, Left{ID: c.ID, Name: c.Name, Reason: why})
			if why == StayClash {
				kept = append(kept, c)
			}
		} else if m, ok := byID(merged, c.ID); ok {
			out.list = append(out.list, m)
		}
	}
	for _, c := range merged {
		if _, ok := byID(mine, c.ID); ok {
			continue
		}
		if clashes(kept, c) {
			out.waiting = append(out.waiting, Left{ID: c.ID, Name: c.Name, Reason: StayClash})
			continue
		}
		out.list = append(out.list, c)
		out.taken = append(out.taken, c.ID)
	}
	for _, c := range asleep {
		out.waiting = append(out.waiting, Left{ID: c.ID, Name: c.Name, Reason: StayNoSecret})
	}
	return out, nil
}

func gone(removed map[string]time.Time, c Conn) bool {
	r, ok := removed[c.ID]
	return ok && !c.changed().After(r)
}

// shareable is a list without what each machine finds out for itself (the last check), so two machines that checked
// at different times do not rewrite the record in turn.
func shareable(list []Conn) []Conn {
	out := make([]Conn, len(list))
	for i, c := range list {
		c.State, c.CheckedAt, c.Me = "", time.Time{}, nil
		out[i] = c
	}
	return out
}

func sameJSON(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(x) == string(y)
}
