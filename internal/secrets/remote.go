package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// KV is the key/value engine of a Vault-compatible server, one mount (internal/secrets/vaultkv).
type KV interface {
	Read(ctx context.Context, path string) (map[string]string, error)
	Write(ctx context.Context, path string, data map[string]string) error
	Delete(ctx context.Context, path string) error
	List(ctx context.Context, path string) ([]string, error)
}

// ValueKey is the key a secret's value is kept under at its path.
const ValueKey = "value"

// remoteTimeout bounds one call of the safe to the server.
const remoteTimeout = 20 * time.Second

// listFresh is how long the list of names is reused (Has, the ask's check); values are never kept.
const listFresh = 10 * time.Second

// Remote keeps the person's secrets on a Vault-compatible server, one path each under Prefix (<prefix>/<name>, the
// value under the key "value"). Only the value is there; when it was put and who used it stay on this machine, in a
// ledger without values (<dir>/remote-ledger.json), as the file safe keeps them.
type Remote struct {
	KV KV
	// Prefix is the folder of the person's secrets in the mount, such as harnessly/users/alice.
	Prefix string
	// RefPrefixes are the folders vault: references may read; "*" any path the login may read; none refuses them.
	RefPrefixes []string
	Now         func() time.Time

	dir string
	mu  sync.Mutex
	// names is the last list, with when it was taken.
	names   map[string]bool
	namesAt time.Time
	// seen is the last list whatever its age (Known).
	seen map[string]bool
}

// NewRemote is a server safe under prefix, its ledger in dir.
func NewRemote(kv KV, prefix, dir string) *Remote {
	return &Remote{KV: kv, Prefix: strings.Trim(prefix, "/"), dir: dir, Now: time.Now}
}

var _ Provider = (*Remote)(nil)

func (r *Remote) path(name string) string {
	if r.Prefix == "" {
		return name
	}
	return r.Prefix + "/" + name
}

func ctxCall() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), remoteTimeout)
}

type ledgerFile struct {
	Version int              `json:"version"`
	Secrets map[string]*View `json:"secrets"`
}

func (r *Remote) ledgerPath() string { return filepath.Join(r.dir, "remote-ledger.json") }

func (r *Remote) readLedger() *ledgerFile {
	f := &ledgerFile{Version: 1, Secrets: map[string]*View{}}
	raw, err := os.ReadFile(r.ledgerPath())
	if err == nil {
		_ = json.Unmarshal(raw, f)
	}
	if f.Secrets == nil {
		f.Secrets = map[string]*View{}
	}
	return f
}

// writeLedger keeps the ledger; it holds no value, and losing it loses only dates and uses, so a failure is ignored.
func (r *Remote) writeLedger(f *ledgerFile) {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(r.dir, ".remote-ledger-*.json")
	if err != nil {
		return
	}
	name := tmp.Name()
	_, werr := tmp.Write(raw)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(name, r.ledgerPath()) != nil {
		_ = os.Remove(name)
	}
}

func (r *Remote) now() int64 { return r.Now().UnixMilli() }

// listNames asks the server for the names under Prefix (fresh: not the remembered list).
func (r *Remote) listNames(fresh bool) (map[string]bool, error) {
	r.mu.Lock()
	if !fresh && r.names != nil && r.Now().Sub(r.namesAt) < listFresh {
		names := r.names
		r.mu.Unlock()
		return names, nil
	}
	r.mu.Unlock()
	ctx, cancel := ctxCall()
	defer cancel()
	keys, err := r.KV.List(ctx, r.Prefix)
	// A person with nothing on the server yet has no folder there, and some servers say so with a refusal.
	if err != nil && ReasonOf(err) != ReasonNotFound {
		return nil, err
	}
	names := make(map[string]bool, len(keys))
	for _, k := range keys {
		// A folder (k/) or a key the safe could not name is not one of its secrets.
		if ValidName(k) {
			names[k] = true
		}
	}
	r.mu.Lock()
	r.names, r.namesAt, r.seen = names, r.Now(), names
	r.mu.Unlock()
	return names, nil
}

func (r *Remote) forgetList() {
	r.mu.Lock()
	r.names = nil
	r.mu.Unlock()
}

// List is the secrets under Prefix with what the ledger knows of them.
func (r *Remote) List() ([]View, error) {
	names, err := r.listNames(true)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	led := r.readLedger()
	r.mu.Unlock()
	out := make([]View, 0, len(names))
	for name := range names {
		v := View{Name: name, UsedBy: []Use{}}
		if e := led.Secrets[name]; e != nil {
			v = *e
			v.Name = name
			v.UsedBy = append([]Use{}, e.UsedBy...)
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// Has says whether the server keeps a secret of that name (by a list at most 10 s old).
func (r *Remote) Has(name string) bool {
	names, err := r.listNames(false)
	return err == nil && names[name]
}

// Known says whether the server is known to keep a secret of that name without asking it: by the last list, however old,
// and by the ledger of what this machine put there or used.
func (r *Remote) Known(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen[name] || r.readLedger().Secrets[name] != nil
}

// theirs is what the server has under a name, with the limits as far as they are known; nil when it has nothing. While it
// does not answer, what this machine knows of it is the answer.
func (r *Remote) theirs(name string) *View {
	names, err := r.Names()
	if err == nil && !names[name] || err != nil && !r.Known(name) {
		return nil
	}
	if err == nil {
		r.syncLimits(name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.readLedger().Secrets[name]; e != nil {
		return e
	}
	return &View{Name: name}
}

// Put writes the value to the server.
func (r *Remote) Put(name, value string) (View, bool, error) {
	return r.put(name, value, nil)
}

// PutAsked writes a value a card asked for: a secret of another project is not overwritten, and a new one is limited
// to the project that asked, as in the file.
func (r *Remote) PutAsked(a Ask, value string) (View, bool, error) {
	if a.NeedsGrant() {
		return View{}, false, refuse(ReasonNotFound, nil)
	}
	return r.put(a.Name, value, &a)
}

func (r *Remote) put(name, value string, asked *Ask) (View, bool, error) {
	if !ValidName(name) {
		return View{}, false, refuse(ReasonBadName, nil)
	}
	value = Clean(value)
	if value == "" {
		return View{}, false, refuse(ReasonEmpty, nil)
	}
	if len(value) > MaxValue {
		return View{}, false, refuse(ReasonTooLarge, nil)
	}
	created := !r.Has(name)
	if !created {
		r.syncLimits(name)
	}
	if asked != nil && !created {
		r.mu.Lock()
		e := r.readLedger().Secrets[name]
		r.mu.Unlock()
		if e != nil && !e.Allowed(asked.Project) {
			return View{}, false, refuse(ReasonNotFound, nil)
		}
	}
	// The limits the new value goes with: what the secret already had, and what the card that asked adds.
	r.mu.Lock()
	next := View{}
	if e := r.readLedger().Secrets[name]; e != nil && !created {
		next = *e
	}
	r.mu.Unlock()
	if asked != nil && created && asked.Project != "" {
		next.Projects = []string{asked.Project}
	}
	if asked != nil && asked.Origin != "" && !slices.Contains(next.Origins, asked.Origin) {
		next.Origins = append(slices.Clone(next.Origins), asked.Origin)
	}
	ctx, cancel := ctxCall()
	defer cancel()
	data := map[string]string{ValueKey: value}
	if len(next.Projects) == 0 && len(next.Origins) == 0 {
		// No limits to say: the server keeps what it has (a hub does; a new secret has none).
		if err := r.KV.Write(ctx, r.path(name), data); err != nil {
			return View{}, false, err
		}
	} else {
		if err := r.storeLimited(ctx, name, value, next); err != nil {
			return View{}, false, err
		}
	}
	r.forgetList()
	r.mu.Lock()
	defer r.mu.Unlock()
	led := r.readLedger()
	now := r.now()
	e := led.Secrets[name]
	if e == nil || created {
		e = &View{Name: name, CreatedAt: now, UsedBy: []Use{}}
		led.Secrets[name] = e
		if asked != nil && asked.Project != "" {
			e.Projects = []string{asked.Project}
		}
	}
	if asked != nil && asked.Origin != "" && !slices.Contains(e.Origins, asked.Origin) {
		e.Origins = append(e.Origins, asked.Origin)
	}
	e.UpdatedAt = now
	r.writeLedger(led)
	return *e, created, nil
}

// entry is what the ledger knows of a secret the server keeps; nil when the server has no such name.
func (r *Remote) entry(name string) *View {
	if !ValidName(name) || !r.Has(name) {
		return nil
	}
	r.syncLimits(name)
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.readLedger().Secrets[name]; e != nil {
		v := *e
		v.Name = name
		return &v
	}
	return &View{Name: name, UsedBy: []Use{}}
}

// Lookup is the public view of a secret for a project's chat; a foreign one looks absent. Its limits lie on the server
// beside the value (limits.go), their copy in the ledger of this machine.
func (r *Remote) Lookup(name, project string) (View, error) {
	e := r.entry(name)
	if e == nil || !e.Allowed(project) {
		return View{}, refuse(ReasonNotFound, nil)
	}
	return *e, nil
}

// Metadata changes the limits of a secret, never its value.
func (r *Remote) Metadata(name string, origins, projects []string) (View, error) {
	sites, scopes, err := cleanAccess(origins, projects)
	if err != nil {
		return View{}, err
	}
	if r.entry(name) == nil {
		return View{}, refuse(ReasonNotFound, nil)
	}
	v := r.change(name, func(e *View) { e.Origins, e.Projects = sites, scopes })
	return v, r.pushLimits(name, v)
}

// Grant adds a project and a site after a person answered a card.
func (r *Remote) Grant(name, project, origin string) error {
	return r.grant(name, project, origin, true)
}

// GrantOrigin adds only a site; the project must already be allowed.
func (r *Remote) GrantOrigin(name, project, origin string) error {
	if origin == "" {
		return refuse("bad-origin", nil)
	}
	return r.grant(name, project, origin, false)
}

func (r *Remote) grant(name, project, origin string, projectGrant bool) error {
	if projectGrant && project == "" {
		return refuse(ReasonNotFound, nil)
	}
	if origin != "" {
		if origin = Origin(origin); origin == "" {
			return refuse("bad-origin", nil)
		}
	}
	e := r.entry(name)
	if e == nil || !projectGrant && !e.Allowed(project) {
		return refuse(ReasonNotFound, nil)
	}
	v := r.change(name, func(e *View) {
		if projectGrant && len(e.Projects) > 0 && !slices.Contains(e.Projects, project) {
			e.Projects = append(e.Projects, project)
		}
		if origin != "" && !slices.Contains(e.Origins, origin) {
			e.Origins = append(e.Origins, origin)
		}
	})
	return r.pushLimits(name, v)
}

// change edits the ledger's entry of a name and gives it back.
func (r *Remote) change(name string, edit func(*View)) View {
	r.mu.Lock()
	defer r.mu.Unlock()
	led := r.readLedger()
	e := led.Secrets[name]
	if e == nil {
		e = &View{Name: name, UsedBy: []Use{}}
		led.Secrets[name] = e
	}
	edit(e)
	e.UpdatedAt = r.now()
	r.writeLedger(led)
	return *e
}

// Remove deletes the secret on the server.
func (r *Remote) Remove(name string) error {
	if !ValidName(name) {
		return refuse(ReasonBadName, nil)
	}
	names, err := r.listNames(true)
	if err != nil {
		return err
	}
	if !names[name] {
		return refuse(ReasonNotFound, nil)
	}
	ctx, cancel := ctxCall()
	defer cancel()
	if err := r.KV.Delete(ctx, r.path(name)); err != nil {
		return err
	}
	r.forgetList()
	r.mu.Lock()
	defer r.mu.Unlock()
	led := r.readLedger()
	delete(led.Secrets, name)
	r.writeLedger(led)
	return nil
}

// valueOf is the secret at a path: its "value", or the only key there is.
func valueOf(data map[string]string, key string) (string, bool) {
	if v, ok := data[key]; ok {
		return v, v != ""
	}
	if _, ours := data[LimitsKey]; key == ValueKey && len(data) == 1 && !ours {
		for _, v := range data {
			return v, v != ""
		}
	}
	return "", false
}

// Reveal reads the values from the server and records the use in the ledger. The limits the server keeps decide; for a
// secret it keeps none of, the ledger's do, and they go to the server then.
func (r *Remote) Reveal(names []string, use Use) (map[string]string, error) {
	for _, name := range names {
		if !ValidName(name) {
			return nil, refuse(ReasonBadName, errors.New(name))
		}
	}
	r.mu.Lock()
	ledger := r.readLedger()
	r.mu.Unlock()
	out := make(map[string]string, len(names))
	shared := map[string]limits{}
	ctx, cancel := ctxCall()
	defer cancel()
	for _, name := range names {
		var known *View
		if e := ledger.Secrets[name]; e != nil {
			v := *e
			known = &v
		}
		data, err := r.KV.Read(ctx, r.path(name))
		if err != nil {
			// What the ledger already refuses is refused the same way while the server is away.
			if known != nil && !known.Allowed(use.Project) {
				return nil, refuse(ReasonNotFound, errors.New(name))
			}
			if ReasonOf(err) == ReasonNotFound {
				return nil, refuse(ReasonNotFound, errors.New(name))
			}
			return nil, err
		}
		l, onServer := limitsOf(data)
		if onServer {
			if known == nil {
				known = &View{Name: name, UsedBy: []Use{}}
			}
			l.apply(known)
			shared[name] = l
		} else if known != nil && (len(known.Projects) > 0 || len(known.Origins) > 0) {
			// A failure leaves the limits on this machine, where they are applied below all the same.
			_ = r.storeLimits(ctx, name, data, *known)
		}
		if known != nil {
			if !known.Allowed(use.Project) {
				return nil, refuse(ReasonNotFound, errors.New(name))
			}
			if use.Origin != "" && !slices.Contains(known.Origins, use.Origin) || use.elsewhere(known.Origins) {
				return nil, refuse(ReasonOriginDenied, nil)
			}
		} else if use.Origin != "" {
			return nil, refuse(ReasonOriginDenied, nil)
		}
		v, ok := valueOf(data, ValueKey)
		if !ok {
			return nil, refuse(ReasonNotFound, errors.New(name))
		}
		out[name] = v
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	led := r.readLedger()
	use.At = r.now()
	for _, name := range names {
		e := led.Secrets[name]
		if e == nil {
			e = &View{Name: name, UsedBy: []Use{}}
			led.Secrets[name] = e
		}
		if l, ok := shared[name]; ok {
			l.apply(e)
		}
		recordUse(e, use)
	}
	r.writeLedger(led)
	return out, nil
}

// ReadRef reads key at path, when path lies under one of RefPrefixes.
func (r *Remote) ReadRef(path, key string) (string, error) {
	if !r.refAllowed(path) {
		return "", refuse(ReasonDenied, errors.New("the path is outside the references this safe may read"))
	}
	ctx, cancel := ctxCall()
	defer cancel()
	data, err := r.KV.Read(ctx, path)
	if err != nil {
		return "", err
	}
	// A reference names no project and no site: it does not reach a secret that is limited to some.
	if l, ok := limitsOf(data); ok && (key == LimitsKey || len(l.Projects) > 0 || len(l.Origins) > 0) {
		return "", refuse(ReasonDenied, errors.New("this secret is limited to projects or sites: use it by its name"))
	}
	v, ok := valueOf(data, key)
	if !ok {
		return "", refuse(ReasonNotFound, errors.New("no such key"))
	}
	return v, nil
}

func (r *Remote) refAllowed(path string) bool {
	for _, p := range r.RefPrefixes {
		p = strings.Trim(strings.TrimSpace(p), "/")
		if p == "*" {
			return true
		}
		if p != "" && (path == p || strings.HasPrefix(path, p+"/")) {
			return true
		}
	}
	return false
}

var _ AppShared = (*Remote)(nil)

// ReadApp reads an app's secret (app/<id>/<name>) the server keeps; not-found when it keeps none. person is whose it is to
// be (Owner), "" when nobody can say.
func (r *Remote) ReadApp(person, full string) (string, error) {
	if !ValidAppName(full) {
		return "", refuse(ReasonBadName, nil)
	}
	ctx, cancel := ctxCall()
	defer cancel()
	data, err := r.KV.Read(withPerson(ctx, person), r.path(full))
	if err != nil {
		return "", err
	}
	v, ok := valueOf(data, ValueKey)
	if !ok || v == "" {
		return "", refuse(ReasonNotFound, nil)
	}
	return v, nil
}

// DeleteApp forgets an app's secret on the server.
func (r *Remote) DeleteApp(person, full string) error {
	if !ValidAppName(full) {
		return refuse(ReasonBadName, nil)
	}
	ctx, cancel := ctxCall()
	defer cancel()
	return r.KV.Delete(withPerson(ctx, person), r.path(full))
}

// ReadSys reads one of harnessly's own records of the person (sys/<name>); not-found when the server keeps none.
// person is whose it is to be (Owner), "" when the server cannot say.
func (r *Remote) ReadSys(person, name string) (string, error) {
	if !ValidSysName(name) {
		return "", refuse(ReasonBadName, nil)
	}
	ctx, cancel := ctxCall()
	defer cancel()
	data, err := r.KV.Read(withPerson(ctx, person), r.path(name))
	if err != nil {
		return "", err
	}
	v, ok := valueOf(data, ValueKey)
	if !ok || v == "" {
		return "", refuse(ReasonNotFound, nil)
	}
	return v, nil
}

// WriteSys keeps one of harnessly's own records of the person on the server, person as in ReadSys.
func (r *Remote) WriteSys(person, name, value string) error {
	if !ValidSysName(name) {
		return refuse(ReasonBadName, nil)
	}
	if value == "" {
		return refuse(ReasonEmpty, nil)
	}
	ctx, cancel := ctxCall()
	defer cancel()
	return r.KV.Write(withPerson(ctx, person), r.path(name), map[string]string{ValueKey: value})
}
