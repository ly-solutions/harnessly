package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
)

// What the move of a machine's file to the server and back (cmd/runtime/safe_move.go, docs/safe.md) needs of the two
// places. Unlike Raise, it copies: the file keeps every secret it had, and nothing it finds under a name is written over
// unless the person said so.

// ReasonNoLimits: the server keeps a value without its limits (a hub of before), so a secret that has some would be open
// to more there than it is here.
const ReasonNoLimits = "no-limits"

// SameLimits says whether two secrets are for the same projects and sites.
func SameLimits(a, b View) bool {
	return sameSet(a.Projects, b.Projects) && sameSet(a.Origins, b.Origins)
}

func sameSet(a, b []string) bool {
	in := func(x, y []string) bool {
		return !slices.ContainsFunc(x, func(v string) bool { return !slices.Contains(y, v) })
	}
	return in(a, b) && in(b, a)
}

// Entries is everything the file keeps but the credentials of the built-in integrations, which are of the machine
// alone: the person's secrets and the apps' (app/<id>/<name>). No value.
func (s *Store) Entries() ([]View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(f.Secrets))
	for _, e := range f.Secrets {
		if !IsIntegrationName(e.Name) {
			out = append(out, viewOf(e))
		}
	}
	return out, nil
}

// Copy keeps a secret of the file on the server under the same name, its limits in the same write, and refuses a name
// that is taken (ReasonExists) and a server that would drop the limits (ReasonNoLimits). person is whose safe it goes
// into (Owner).
func (r *Remote) Copy(person, name, value string, v View) error {
	names, err := r.Names()
	if err != nil {
		return err
	}
	if names[name] {
		return refuse(ReasonExists, nil)
	}
	return r.store(person, name, value, v, true)
}

// Replace writes a secret with its limits over what the server has under the name: the person's own choice.
func (r *Remote) Replace(person, name, value string, v View) error {
	return r.store(person, name, value, v, false)
}

func (r *Remote) store(person, name, value string, v View, fresh bool) error {
	if !ValidName(name) {
		return refuse(ReasonBadName, nil)
	}
	limited := len(v.Projects) > 0 || len(v.Origins) > 0
	data := map[string]string{ValueKey: value}
	if limited || !fresh {
		// No limits are said too when the name had some: a server keeps the old ones for a value that comes alone.
		raw, err := json.Marshal(limits{Projects: v.Projects, Origins: v.Origins})
		if err != nil {
			return err
		}
		data[LimitsKey] = string(raw)
	}
	ctx, cancel := ctxCall()
	defer cancel()
	ctx = withPerson(ctx, person)
	if fresh {
		ctx = WithNew(ctx)
	}
	err := r.KV.Write(ctx, r.path(name), data)
	if ReasonOf(err) == ReasonEmpty && len(data) > 1 {
		if limited {
			return refuse(ReasonNoLimits, nil)
		}
		err = r.KV.Write(ctx, r.path(name), map[string]string{ValueKey: value})
	}
	if err != nil {
		return err
	}
	r.forgetList()
	r.mu.Lock()
	defer r.mu.Unlock()
	led := r.readLedger()
	// When it was put and who used it go along: they lie in this machine's ledger.
	e := v
	e.Name, e.Where = name, ""
	e.UsedBy = append([]Use{}, v.UsedBy...)
	led.Secrets[name] = &e
	r.writeLedger(led)
	return nil
}

// CopyApp is Copy for an app's secret, ReplaceApp is Replace for one.
func (r *Remote) CopyApp(person, full, value string) error {
	return r.storeApp(WithNew(context.Background()), person, full, value)
}

func (r *Remote) ReplaceApp(person, full, value string) error {
	return r.storeApp(context.Background(), person, full, value)
}

func (r *Remote) storeApp(ctx context.Context, person, full, value string) error {
	if !ValidAppName(full) {
		return refuse(ReasonBadName, nil)
	}
	if value == "" {
		return refuse(ReasonEmpty, nil)
	}
	ctx, cancel := context.WithTimeout(withPerson(ctx, person), remoteTimeout)
	defer cancel()
	return r.KV.Write(ctx, r.path(full), map[string]string{ValueKey: value})
}

// Restore keeps a secret of the server in the file with the limits it has there, over a copy the file may have.
func (s *Store) Restore(name, value string, v View) error {
	if !ValidName(name) {
		return refuse(ReasonBadName, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	nonce, box, err := s.seal(name, value)
	if err != nil {
		return err
	}
	now := s.now()
	e := find(f, name)
	if e == nil {
		e = &entry{View: View{Name: name, CreatedAt: now, UsedBy: append([]Use{}, v.UsedBy...), LastUsedAt: v.LastUsedAt}}
		f.Secrets = append(f.Secrets, e)
	}
	e.Projects, e.Origins = slices.Clone(v.Projects), slices.Clone(v.Origins)
	e.UpdatedAt, e.Nonce, e.Box = now, nonce, box
	return s.write(f)
}

// PartApp keeps one app's secret of the file apart from the shared safe (KeepApart), or, with apart false, says that the
// shared safe has the same value.
func (s *Store) PartApp(full string, apart bool) error {
	s.mu.Lock()
	names := map[string]bool{}
	if raw, err := os.ReadFile(s.apartFile()); err == nil {
		var list []string
		_ = json.Unmarshal(raw, &list)
		for _, n := range list {
			names[n] = true
		}
	}
	if apart {
		names[full] = true
	} else {
		delete(names, full)
	}
	s.apart = names
	err := s.writeApart()
	s.mu.Unlock()
	s.mark(full, !apart)
	return err
}

// TakeApp puts the shared safe's value of an app's secret into the file: the person's own choice.
func (s *Store) TakeApp(full, value string) error {
	if !ValidAppName(full) {
		return refuse(ReasonBadName, nil)
	}
	if _, _, err := s.put(full, value, nil); err != nil {
		return err
	}
	return s.PartApp(full, false)
}

// SharedApps are the app's secrets of the file that the shared safe has too.
func (s *Store) SharedApps() []string {
	var names []string
	if raw, err := os.ReadFile(s.sharedMarks()); err == nil {
		_ = json.Unmarshal(raw, &names)
	}
	return slices.DeleteFunc(names, func(n string) bool { return !s.Has(n) })
}

// Alone forgets what the shared safe has of the apps' secrets: the file is the machine's alone from now on, and the next
// shared safe is compared with it anew.
func (s *Store) Alone() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apart = nil
	var failed error
	for _, file := range []string{s.sharedMarks(), s.apartFile()} {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			failed = err
		}
	}
	return failed
}
