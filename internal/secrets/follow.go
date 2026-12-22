package secrets

import (
	"context"
	"errors"
	"slices"
)

// What the lists that follow a person between their machines (internal/extproviders/shared.go) need of the safe: whose
// machine this is, the server's names with an error when they cannot be told, a look at a secret that is no use of it,
// and the move of one secret from the machine's file to the server.

// Owner is whose machine this is, as the hub says it: a stable tag that names nobody, whether somebody else had the
// machine before, and since when it is this person's (ms, 0: not known). Leases: the hub and the agent know Leaser.
type Owner struct {
	Person string
	Handed bool
	Since  int64
	Leases bool
}

type personKey struct{}

// withPerson marks a call of the server as made for a person: a machine that is another's by then is refused.
func withPerson(ctx context.Context, person string) context.Context {
	return context.WithValue(ctx, personKey{}, person)
}

// PersonOf is the person a call was marked with, "" for none.
func PersonOf(ctx context.Context) string {
	p, _ := ctx.Value(personKey{}).(string)
	return p
}

type newKey struct{}

// WithNew marks a write of the server as one of a new name: one that is taken is to be refused with ReasonExists.
func WithNew(ctx context.Context) context.Context { return context.WithValue(ctx, newKey{}, true) }

// OnlyNew says whether a write was marked as one of a new name.
func OnlyNew(ctx context.Context) bool {
	on, _ := ctx.Value(newKey{}).(bool)
	return on
}

// ErrWhoUnknown: the hub (or the machine's agent) is of before the question and cannot say whose machine this is.
var ErrWhoUnknown = errors.New("the hub cannot say whose machine this is")

// OfOne says whether an error is about the one secret that was asked for: the others are not touched by it. A server
// that is away or refuses the machine is about them all.
func OfOne(err error) bool {
	r := ReasonOf(err)
	return err != nil && r != ReasonUnavailable && r != ReasonDenied
}

// Knower is a KV that knows whose machine asks: the hub's safe.
type Knower interface {
	Who(ctx context.Context) (Owner, error)
}

// Who asks the server whose machine this is.
func (r *Remote) Who() (Owner, error) {
	k, ok := r.KV.(Knower)
	if !ok {
		return Owner{}, ErrWhoUnknown
	}
	ctx, cancel := ctxCall()
	defer cancel()
	return k.Who(ctx)
}

// Names are the names the server keeps now, asked for anew. Unlike Has, a server that is away is an error and not «no».
func (r *Remote) Names() (map[string]bool, error) {
	names, err := r.listNames(true)
	if err != nil && ReasonOf(err) == ReasonNotFound {
		// A folder nobody put anything into yet: the server answered, and there is nothing.
		return map[string]bool{}, nil
	}
	return names, err
}

// Peek reads a secret with its limits and records no use: for a check of the runtime's own, never for a command.
func (r *Remote) Peek(name string) (string, View, error) {
	if !ValidName(name) {
		return "", View{}, refuse(ReasonBadName, nil)
	}
	data, err := r.read(name)
	if err != nil {
		return "", View{}, err
	}
	value, ok := valueOf(data, ValueKey)
	if !ok {
		return "", View{}, refuse(ReasonNotFound, nil)
	}
	v := View{Name: name, UsedBy: []Use{}}
	r.mu.Lock()
	if e := r.readLedger().Secrets[name]; e != nil {
		v = *e
		v.Name = name
	}
	r.mu.Unlock()
	if l, ok := limitsOf(data); ok {
		l.apply(&v)
	}
	return value, v, nil
}

func (r *Remote) read(name string) (map[string]string, error) {
	ctx, cancel := ctxCall()
	defer cancel()
	return r.KV.Read(ctx, r.path(name))
}

// Peek reads a secret of the machine's file with its limits and records no use, like Remote.Peek.
func (s *Store) Peek(name string) (string, View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return "", View{}, err
	}
	e := find(f, name)
	if e == nil {
		return "", View{}, refuse(ReasonNotFound, nil)
	}
	value, err := s.open(e)
	return value, viewOf(e), err
}

// Rename gives a secret of the machine's file another name, its value and limits as they were. A name that is taken
// is refused.
func (s *Store) Rename(name, to string) error {
	if !ValidName(to) {
		return refuse(ReasonBadName, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	e := find(f, name)
	if e == nil {
		return refuse(ReasonNotFound, nil)
	}
	if find(f, to) != nil {
		return refuse(ReasonExists, nil)
	}
	value, err := s.open(e)
	if err != nil {
		return err
	}
	// The name is bound into the box: the value is sealed again.
	nonce, box, err := s.seal(to, value)
	if err != nil {
		return err
	}
	e.Name, e.Nonce, e.Box = to, nonce, box
	return s.write(f)
}

// Raise moves a secret of the machine's file to the server under the name to, its limits with it; with no site
// recorded it is limited to origin (when that is a site the safe can name). Nothing is overwritten: a name the server
// has is refused with ReasonExists, and a server that cannot list its names moves nothing. refused, when given, is asked
// about the value first. The file keeps its copy: the caller drops it once nothing names it any more. person is whose
// safe it goes into (Owner), "" when the server cannot say.
func (s *Safe) Raise(person, name, to, origin string, refused func(value string) error) error {
	r, ok := s.Server().(*Remote)
	if !ok {
		return refuse(ReasonUnavailable, errors.New("the safe keeps nothing on a server"))
	}
	if !ValidName(to) {
		return refuse(ReasonBadName, nil)
	}
	value, v, err := s.Local.Peek(name)
	if err != nil {
		return err
	}
	if refused != nil {
		if err := refused(value); err != nil {
			return err
		}
	}
	if s.Local.Stays(value) {
		return refuse(ReasonStays, nil)
	}
	names, err := r.Names()
	if err != nil {
		return err
	}
	if names[to] {
		return refuse(ReasonExists, nil)
	}
	if site := Origin(origin); site != "" && len(v.Origins) == 0 {
		v.Origins = []string{site}
	}
	return r.create(person, to, value, v)
}

// create keeps a new secret with limits from the first moment. A server of before takes the value alone, and the
// limits stay in this machine's ledger, as they do for every secret there.
func (r *Remote) create(person, name, value string, v View) error {
	ctx, cancel := ctxCall()
	defer cancel()
	ctx = withPerson(ctx, person)
	data := map[string]string{ValueKey: value}
	var err error
	if len(v.Projects) > 0 || len(v.Origins) > 0 {
		err = r.storeLimited(ctx, name, value, v)
	} else {
		err = r.KV.Write(ctx, r.path(name), data)
	}
	if err != nil {
		return err
	}
	r.forgetList()
	r.mu.Lock()
	defer r.mu.Unlock()
	led := r.readLedger()
	now := r.now()
	led.Secrets[name] = &View{Name: name, CreatedAt: now, UpdatedAt: now, UsedBy: []Use{},
		Projects: slices.Clone(v.Projects), Origins: slices.Clone(v.Origins)}
	r.writeLedger(led)
	return nil
}

// Leaser is a KV that lets one machine of the person at a time change a secret: the hub's safe.
type Leaser interface {
	// Lease answers one of hubproto's Lease words.
	Lease(ctx context.Context, path, holder string, force bool) (string, error)
	// Swap writes data while holder has the lease, and gives the lease up; ReasonLeaseLost when it has it no more.
	Swap(ctx context.Context, path, holder string, data map[string]string) error
	Release(ctx context.Context, path, holder string) error
}

func (r *Remote) leaser(name string) (Leaser, error) {
	if !ValidName(name) {
		return nil, refuse(ReasonBadName, nil)
	}
	l, ok := r.KV.(Leaser)
	if !ok {
		return nil, refuse(ReasonFailed, errors.New("the server keeps no leases"))
	}
	return l, nil
}

// Lease asks for the lease of a secret for holder, person as in ReadSys.
func (r *Remote) Lease(person, name, holder string, force bool) (string, error) {
	l, err := r.leaser(name)
	if err != nil {
		return "", err
	}
	ctx, cancel := ctxCall()
	defer cancel()
	return l.Lease(withPerson(ctx, person), r.path(name), holder, force)
}

// Swap writes the value of a secret under holder's lease and gives the lease up.
func (r *Remote) Swap(person, name, holder, value string) error {
	l, err := r.leaser(name)
	if err != nil {
		return err
	}
	switch {
	case value == "":
		return refuse(ReasonEmpty, nil)
	case len(value) > MaxValue:
		return refuse(ReasonTooLarge, nil)
	}
	ctx, cancel := ctxCall()
	defer cancel()
	if err := l.Swap(withPerson(ctx, person), r.path(name), holder, map[string]string{ValueKey: value}); err != nil {
		return err
	}
	r.forgetList()
	r.mu.Lock()
	defer r.mu.Unlock()
	led := r.readLedger()
	e := led.Secrets[name]
	if e == nil {
		e = &View{Name: name, CreatedAt: r.now(), UsedBy: []Use{}}
		led.Secrets[name] = e
	}
	e.UpdatedAt = r.now()
	r.writeLedger(led)
	return nil
}

// Release gives holder's lease up.
func (r *Remote) Release(person, name, holder string) error {
	l, err := r.leaser(name)
	if err != nil {
		return err
	}
	ctx, cancel := ctxCall()
	defer cancel()
	return l.Release(withPerson(ctx, person), r.path(name), holder)
}
