package connections

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Secrets is where credentials are kept: the safe, by name.
type Secrets interface {
	Put(name, value string) error
	Reveal(name string) (string, error)
	Remove(name string) error
}

// EnvConn is a connection the deployment configures in its environment (the tracker of RUNTIME_TRACKER_URL): listed and
// used like the others, never written or removed from the page.
type EnvConn struct {
	Conn Conn
	// Cred reads its credentials on every use, so a rotated token is taken at once.
	Cred func() Credentials
}

// Service keeps the connections of one runtime.
type Service struct {
	file    string
	secrets Secrets
	http    *HTTP
	env     []EnvConn
	now     func() time.Time
	// Log gets what the sync did, by ids and reasons only; nil: nobody is told.
	Log func(level, msg string, kv ...string)

	mu sync.Mutex

	// The person's record on their other machines (shared.go): syncMu keeps one sync at a time, nextMu the rest.
	syncMu      sync.Mutex
	nextMu      sync.Mutex
	shared      Shared
	on          func() bool // the switch; nil: always
	next        time.Time
	deniedUntil time.Time
	state       SyncState
	kick        func(func())
}

// ErrReadOnly: the connection is the deployment's.
var ErrReadOnly = errors.New("read-only")

// New keeps connections in dir/connections.json and their credentials in secrets.
func New(dir string, secrets Secrets, h *HTTP, env ...EnvConn) *Service {
	if h == nil {
		h = NewHTTP(nil)
	}
	return &Service{file: filepath.Join(dir, "connections.json"), secrets: secrets, http: h, env: env, now: time.Now,
		kick: func(f func()) { go f() }}
}

// HTTP is the client connections call through.
func (s *Service) HTTP() *HTTP { return s.http }

type stored struct {
	Version     int    `json:"version"`
	Connections []Conn `json:"connections"`
	// EnvPrimary are the deployment's connections the person made primary (they are not kept, their mark is).
	EnvPrimary []string `json:"envPrimary,omitempty"`
	// Removed is when each connection the person removed was removed, while the list is shared with their other
	// machines (shared.go): so a machine that still has it removes it too instead of bringing it back.
	Removed map[string]time.Time `json:"removed,omitempty"`

	// What this machine knows of the person's record; none of it goes there. Person is whose machine it was at the last
	// sync (the hub's tag), Synced says there was one, Shared are the connections the record named then.
	Person string   `json:"person,omitempty"`
	Synced bool     `json:"synced,omitempty"`
	Shared []string `json:"shared,omitempty"`
	// Private were here before the machine became this person's and are not published; Taken came from the record;
	// Missing are the ones whose credentials are nowhere.
	Private []string `json:"private,omitempty"`
	Taken   []string `json:"taken,omitempty"`
	Missing []string `json:"missing,omitempty"`
	// Drop are the removed ones whose credentials the person's safe may still have.
	Drop []string `json:"drop,omitempty"`
}

// forget takes a connection out of the list and of the marks about it.
func (f *stored) forget(id string) {
	is := func(x string) bool { return x == id }
	f.Connections = slices.DeleteFunc(f.Connections, func(c Conn) bool { return c.ID == id })
	f.Private, f.Taken, f.Missing = slices.DeleteFunc(f.Private, is), slices.DeleteFunc(f.Taken, is), slices.DeleteFunc(f.Missing, is)
}

func (s *Service) readAll() (stored, error) {
	raw, err := os.ReadFile(s.file)
	if errors.Is(err, os.ErrNotExist) {
		return stored{}, nil
	}
	if err != nil {
		return stored{}, err
	}
	var f stored
	if err := json.Unmarshal(raw, &f); err != nil {
		return stored{}, fmt.Errorf("connections.json: %w", err)
	}
	return f, nil
}

func (s *Service) read() ([]Conn, error) {
	f, err := s.readAll()
	return f.Connections, err
}

// write keeps list as the person's connections; the other marks of the file stay.
func (s *Service) write(list []Conn) error {
	f, err := s.readAll()
	if err != nil {
		return err
	}
	f.Connections = list
	return s.writeAll(f)
}

func (s *Service) writeAll(f stored) error {
	if err := os.MkdirAll(filepath.Dir(s.file), 0o700); err != nil {
		return err
	}
	f.Version = 1
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.file + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.file)
}

// List is every connection: the person's, then the deployment's. A capability with no primary connection of the
// person's gets the first one that has it.
func (s *Service) List() ([]Conn, error) {
	s.pullSoon(s.fresh())
	s.mu.Lock()
	f, err := s.readAll()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	list := f.Connections
	for _, e := range s.env {
		c := e.Conn
		c.Env = true
		c.Primary = slices.Contains(f.EnvPrimary, c.ID)
		if c.State == "" {
			c.State = "ok"
		}
		// An instance the person connected themselves wins over the deployment's copy of it.
		if slices.ContainsFunc(list, func(x Conn) bool { return x.Kind == c.Kind && x.BaseURL == c.BaseURL }) {
			continue
		}
		list = append(list, c)
	}
	return list, nil
}

// Get is one connection by id.
func (s *Service) Get(id string) (Conn, error) {
	list, err := s.List()
	if err != nil {
		return Conn{}, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
	}
	return Conn{}, fmt.Errorf("%w: connection %s", ErrNotFound, id)
}

// Primary is the connection used for a capability when none is named: the one marked primary, else the first of the
// person's, else the deployment's. ok is false when no connection has it.
func (s *Service) Primary(cap Capability) (Conn, bool) {
	list, err := s.List()
	if err != nil {
		return Conn{}, false
	}
	var first *Conn
	for i := range list {
		c := list[i]
		if !c.Has(cap) {
			continue
		}
		if c.Primary {
			return c, true
		}
		if first == nil {
			first = &list[i]
		}
	}
	if first == nil {
		return Conn{}, false
	}
	return *first, true
}

// OwnToken is the token of the person's own connection of a kind on a host (the primary first), "" without one. It is
// for a reader that calls the host itself; the token is never shown or logged.
func (s *Service) OwnToken(kind Kind, host string) string {
	list, err := s.List()
	if err != nil {
		return ""
	}
	norm := func(h string) string { return strings.TrimPrefix(strings.ToLower(h), "www.") }
	var own []Conn
	for _, c := range list {
		u, err := url.Parse(c.BaseURL)
		if c.Env || c.Kind != kind || err != nil || norm(u.Hostname()) != norm(host) {
			continue
		}
		if c.Primary {
			own = append([]Conn{c}, own...)
		} else {
			own = append(own, c)
		}
	}
	for _, c := range own {
		if cred, err := s.credentials(c); err == nil && strings.TrimSpace(cred[FieldToken]) != "" {
			return strings.TrimSpace(cred[FieldToken])
		}
	}
	return ""
}

// Detect finds what a link is.
func (s *Service) Detect(ctx context.Context, raw string) (*Detection, error) {
	return Detect(ctx, s.http, raw)
}

// ConnectInput is what the page sends to connect: a detection (as Detect answered it, possibly edited) and the
// typed credentials.
type ConnectInput struct {
	Detection Detection   `json:"detection"`
	Method    string      `json:"method"`
	Cred      Credentials `json:"credentials"`
	Name      string      `json:"name,omitempty"`
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "c" + hex.EncodeToString(b)
}

func secretName(id string) string { return "conn-" + id }

// methodOf finds a method of a detection.
func methodOf(d Detection, id string) (Method, bool) {
	for _, m := range d.Methods {
		if m.ID == id {
			return m, true
		}
	}
	return Method{}, false
}

// Connect checks the credentials against the instance and keeps the connection. Reconnecting the same verified
// account rotates its token; a login supplied by the client does not establish account identity.
func (s *Service) Connect(ctx context.Context, in ConnectInput) (Conn, error) {
	d := in.Detection
	p := ProviderOf(d.Kind)
	if p == nil {
		return Conn{}, fmt.Errorf("%w: %s", ErrUnknown, d.Kind)
	}
	if _, err := url.Parse(d.BaseURL); err != nil || d.BaseURL == "" {
		return Conn{}, fmt.Errorf("%w: base address", ErrUnknown)
	}
	m, ok := methodOf(d, in.Method)
	if !ok {
		return Conn{}, fmt.Errorf("%w: sign-in method %q", ErrUnsupported, in.Method)
	}
	cred := Credentials{}
	for _, f := range m.Fields {
		v := strings.TrimSpace(in.Cred[f.ID])
		if v == "" && !f.Optional {
			return Conn{}, fmt.Errorf("%w: %s is empty", ErrDenied, f.ID)
		}
		if v != "" {
			cred[f.ID] = v
		}
	}
	now := s.now().UTC()
	c := Conn{
		ID: newID(), Kind: d.Kind, BaseURL: strings.TrimRight(d.BaseURL, "/"), APIURL: d.APIURL,
		Deployment: d.Deployment, Version: d.Version, Edition: d.Edition, Method: m.ID,
		Login: cred[FieldEmail], Capabilities: d.Capabilities, Extra: d.Extra, CreatedAt: now,
	}
	if c.Login == "" {
		c.Login = cred[FieldUsername]
	}
	c.Name = strings.TrimSpace(in.Name)
	if c.Name == "" {
		c.Name = d.Title
	}
	if c.Name == "" {
		if u, err := url.Parse(c.BaseURL); err == nil {
			c.Name = u.Host
		}
	}
	cl := p.Open(c, cred, s.http)
	me, err := cl.Me(ctx)
	if err != nil {
		return Conn{}, err
	}
	c.Extra = withFacts(ctx, cl, c.Extra)
	c.Me, c.State, c.CheckedAt, c.UpdatedAt = me, "ok", now, now
	if me != nil {
		c.AccountID = me.ID
	}
	raw, _ := json.Marshal(cred)

	shared := s.Following()
	if shared {
		// Include the person's other machines before deciding that this account is new. If the
		// hub is unavailable we still keep local changes; Sync guards their later publication.
		if err := s.Sync(); errors.Is(err, ErrSharedAccountConflict) {
			return Conn{}, err
		}
	}
	legacy, err := s.verifyLegacyAccount(ctx, c)
	if err != nil {
		return Conn{}, err
	}
	changed := false
	defer func() {
		if changed {
			s.push()
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil {
		return Conn{}, err
	}
	if !f.Synced && len(f.Connections) == 0 && len(f.Removed) == 0 {
		// Nothing was here before, so nothing here is in the record without this list's knowing.
		f.Synced = true
	}
	c.UpdatedAt = s.now().UTC()
	replaced := "" // a connection from before the machine was this person's
	for _, old := range f.Connections {
		verifiedLegacy := legacy != nil && old.ID == legacy.ID &&
			sameJSON(shareable([]Conn{old}), shareable([]Conn{*legacy}))
		if !sameAccount(old, c) && !verifiedLegacy {
			continue
		}
		if c.Primary = old.Primary; slices.Contains(f.Private, old.ID) {
			// The person signed in themselves: the connection is theirs now, a new one, and goes where theirs go.
			replaced = old.ID
			f.forget(old.ID)
			break
		}
		c.ID, c.CreatedAt, c.UpdatedAt = old.ID, old.CreatedAt, after(c.UpdatedAt, old.changed())
		if in.Name == "" {
			c.Name = old.Name
		}
		f.Connections = slices.DeleteFunc(f.Connections, func(x Conn) bool { return x.ID == old.ID })
		break
	}
	if shared && slices.ContainsFunc(f.Connections, func(x Conn) bool {
		return legacyKey(x) == legacyKey(c) && !slices.Contains(f.Private, x.ID)
	}) {
		return Conn{}, ErrSharedAccountConflict
	}
	f.Connections = append(f.Connections, c)
	f.Missing = slices.DeleteFunc(f.Missing, func(id string) bool { return id == c.ID })
	if err := s.secrets.Put(secretName(c.ID), string(raw)); err != nil {
		return Conn{}, err
	}
	if err := s.writeAll(f); err != nil {
		return Conn{}, err
	}
	if replaced != "" {
		s.forgetHere(replaced)
	}
	changed = true
	return c, nil
}

// verifyLegacyAccount lets an account connected before subject IDs keep its connection ID on rotation. The login
// only narrows the candidate; even a matching cached Me is not proof that the stored credential currently signs in
// to that subject. Do not hold mu across the safe lookup or the provider call.
func (s *Service) verifyLegacyAccount(ctx context.Context, incoming Conn) (*Conn, error) {
	if incoming.AccountID == "" {
		return nil, nil
	}
	s.mu.Lock()
	list, err := s.read()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var candidate *Conn
	for i := range list {
		old := &list[i]
		if sameAccount(*old, incoming) {
			return nil, nil
		}
		if old.AccountID != "" || !sameInstance(*old, incoming) || legacyKey(*old) != legacyKey(incoming) {
			continue
		}
		if candidate != nil {
			return nil, nil // There is no unique old ID to preserve.
		}
		candidate = old
	}
	if candidate == nil {
		return nil, nil
	}
	cl, err := s.Open(*candidate)
	if err == nil {
		me, err := cl.Me(ctx)
		if err == nil && me != nil && me.ID == incoming.AccountID {
			return candidate, ctx.Err()
		}
	}
	return nil, ctx.Err()
}

// update changes a kept connection under the lock; a change of the person's (not a check) is marked and shared.
func (s *Service) update(id string, person bool, change func(*Conn) error) (Conn, error) {
	if person {
		defer s.push()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.read()
	if err != nil {
		return Conn{}, err
	}
	for i := range list {
		if list[i].ID == id {
			was := list[i].changed()
			if err := change(&list[i]); err != nil {
				return Conn{}, err
			}
			if person {
				list[i].UpdatedAt = after(s.now().UTC(), was)
			}
			return list[i], s.write(list)
		}
	}
	for _, e := range s.env {
		if e.Conn.ID == id {
			return Conn{}, fmt.Errorf("%w: %s comes from the deployment", ErrReadOnly, id)
		}
	}
	return Conn{}, fmt.Errorf("%w: connection %s", ErrNotFound, id)
}

// Rename names a connection.
func (s *Service) Rename(id, name string) (Conn, error) {
	name = strings.TrimSpace(name)
	return s.update(id, true, func(c *Conn) error {
		if name != "" {
			c.Name = name
		}
		return nil
	})
}

// SetPrimary makes a connection the one used for its capabilities, and no other of the same capabilities. A
// deployment's connection may be made primary too: its mark is kept, the connection itself stays read-only.
func (s *Service) SetPrimary(id string) (Conn, error) {
	defer s.push()
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil {
		return Conn{}, err
	}
	var target *Conn
	for i := range f.Connections {
		if f.Connections[i].ID == id {
			target = &f.Connections[i]
		}
	}
	envTarget := false
	if target == nil {
		for _, e := range s.env {
			if e.Conn.ID == id {
				c := e.Conn
				c.Env = true
				target, envTarget = &c, true
			}
		}
	}
	if target == nil {
		return Conn{}, fmt.Errorf("%w: connection %s", ErrNotFound, id)
	}
	caps := slices.Clone(target.Capabilities)
	shares := func(c Conn) bool { return slices.ContainsFunc(caps, c.Has) }
	now := s.now().UTC()
	for i := range f.Connections {
		c := &f.Connections[i]
		was := c.Primary
		if c.ID == id {
			c.Primary = true
		} else if shares(*c) {
			c.Primary = false
		}
		if c.Primary != was {
			c.UpdatedAt = after(now, c.changed())
		}
	}
	var keep []string
	for _, envID := range f.EnvPrimary {
		for _, e := range s.env {
			if e.Conn.ID == envID && envID != id && !shares(e.Conn) {
				keep = append(keep, envID)
			}
		}
	}
	if envTarget {
		keep = append(keep, id)
	}
	f.EnvPrimary = keep
	if err := s.writeAll(f); err != nil {
		return Conn{}, err
	}
	out := *target
	out.Primary = true
	if envTarget && out.State == "" {
		out.State = "ok"
	}
	return out, nil
}

// Remove forgets a connection and its credentials. While the connections follow the person it leaves their other
// machines too; while they do not, one that the others may have leaves this machine alone, and its credentials stay for
// them.
func (s *Service) Remove(id string) error {
	defer s.push()
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil {
		return err
	}
	c, ok := byID(f.Connections, id)
	if !ok {
		for _, e := range s.env {
			if e.Conn.ID == id {
				return fmt.Errorf("%w: %s comes from the deployment", ErrReadOnly, id)
			}
		}
		return fmt.Errorf("%w: connection %s", ErrNotFound, id)
	}
	_, keeps := s.sharedSafe().(Keeper)
	private := keeps && slices.Contains(f.Private, id)
	shared := s.sharedSafe() != nil && !private
	following := shared && s.Following()
	inRecord := f.inRecord(id)
	f.forget(id)
	if following {
		if f.Removed == nil {
			f.Removed = map[string]time.Time{}
		}
		f.Removed[id] = after(s.now().UTC(), c.changed())
		f.Drop = append(f.Drop, id)
	}
	if err := s.writeAll(f); err != nil {
		return err
	}
	// The safe is the person's: what a private connection signs in with is not there. What the record may name waits
	// for the record: the sync removes the credentials once it says the connection is gone.
	if !private && (!shared || !inRecord || following && !f.Synced && s.refusedLately()) {
		// Nobody else has it. The connection is gone either way; a leftover secret is visible in the safe and can be
		// removed there, and one the sync knows of is tried again by it.
		_ = s.secrets.Remove(secretName(id))
	}
	s.forgetHere(id)
	return nil
}

// forgetHere drops this machine's own copy of a connection's credentials.
func (s *Service) forgetHere(id string) {
	if k, ok := s.sharedSafe().(Keeper); ok {
		_ = k.DropFile(secretName(id))
	}
}

// credentials of a connection.
func (s *Service) credentials(c Conn) (Credentials, error) {
	for _, e := range s.env {
		if e.Conn.ID == c.ID {
			if e.Cred == nil {
				return Credentials{}, nil
			}
			return e.Cred(), nil
		}
	}
	raw, err := s.secrets.Reveal(secretName(c.ID))
	if err != nil {
		return nil, fmt.Errorf("%w: credentials of %s: %v", ErrDenied, c.ID, err)
	}
	var cred Credentials
	if err := json.Unmarshal([]byte(raw), &cred); err != nil {
		return nil, fmt.Errorf("%w: credentials of %s are not readable", ErrDenied, c.ID)
	}
	return cred, nil
}

// Open is a client for a connection.
func (s *Service) Open(c Conn) (Client, error) {
	p := ProviderOf(c.Kind)
	if p == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnknown, c.Kind)
	}
	cred, err := s.credentials(c)
	if err != nil {
		return nil, err
	}
	return p.Open(c, cred, s.http), nil
}

// factsSource is a client that learns the connection's product facts (Conn.Extra) from the signed-in account, where the
// pasted address says nothing or something else.
type factsSource interface {
	Facts(ctx context.Context) (map[string]string, error)
}

// withFacts is extra with what the account says; extra itself when it says nothing.
func withFacts(ctx context.Context, cl Client, extra map[string]string) map[string]string {
	f, ok := cl.(factsSource)
	if !ok {
		return extra
	}
	facts, err := f.Facts(ctx)
	if err != nil || len(facts) == 0 {
		return extra
	}
	out := maps.Clone(extra)
	if out == nil {
		out = map[string]string{}
	}
	maps.Copy(out, facts)
	return out
}

// Check signs in again and keeps the result.
func (s *Service) Check(ctx context.Context, id string) (Conn, error) {
	c, err := s.Get(id)
	if err != nil {
		return Conn{}, err
	}
	cl, err := s.Open(c)
	var me *Person
	if err == nil {
		me, err = cl.Me(ctx)
	}
	state := "ok"
	if err != nil {
		state = Reason(err)
		if state != "denied" {
			state = "unreachable"
		}
	}
	extra := c.Extra
	if state == "ok" {
		extra = withFacts(ctx, cl, extra)
	}
	if c.Env {
		c.Extra, c.State, c.CheckedAt = extra, state, s.now().UTC()
		if me != nil {
			c.Me = me
		}
		return c, nil
	}
	return s.update(id, false, func(x *Conn) error {
		x.Extra, x.State, x.CheckedAt = extra, state, s.now().UTC()
		if me != nil {
			x.Me = me
		}
		return nil
	})
}

// Issues opens a connection's issue source.
func (s *Service) Issues(c Conn) (IssueSource, error) {
	cl, err := s.Open(c)
	if err != nil {
		return nil, err
	}
	src, ok := cl.(IssueSource)
	if !ok {
		return nil, fmt.Errorf("%w: %s has no issues", ErrUnsupported, c.Kind)
	}
	return src, nil
}

// IssueWrites opens a connection's issue writer.
func (s *Service) IssueWrites(c Conn) (IssueWriter, error) {
	cl, err := s.Open(c)
	if err != nil {
		return nil, err
	}
	w, ok := cl.(IssueWriter)
	if !ok {
		return nil, fmt.Errorf("%w: %s cannot write issues", ErrUnsupported, c.Kind)
	}
	return w, nil
}

// PageWrites opens a connection's page writer.
func (s *Service) PageWrites(c Conn) (PageWriter, error) {
	cl, err := s.Open(c)
	if err != nil {
		return nil, err
	}
	w, ok := cl.(PageWriter)
	if !ok {
		return nil, fmt.Errorf("%w: %s cannot write pages", ErrUnsupported, c.Kind)
	}
	return w, nil
}

// Code opens a connection's code source: it needs the code capability.
func (s *Service) Code(c Conn) (CodeSource, error) {
	if !c.Has(Code) {
		return nil, fmt.Errorf("%w: %s has no code", ErrUnsupported, c.Kind)
	}
	cl, err := s.Open(c)
	if err != nil {
		return nil, err
	}
	src, ok := cl.(CodeSource)
	if !ok {
		return nil, fmt.Errorf("%w: %s has no merge requests", ErrUnsupported, c.Kind)
	}
	return src, nil
}

// Pages opens a connection's page source.
func (s *Service) Pages(c Conn) (PageSource, error) {
	cl, err := s.Open(c)
	if err != nil {
		return nil, err
	}
	src, ok := cl.(PageSource)
	if !ok {
		return nil, fmt.Errorf("%w: %s has no pages", ErrUnsupported, c.Kind)
	}
	return src, nil
}

// LinkMatch pins a provider's interpretation of a link to the exact connection that can open it.
type LinkMatch struct {
	Connection Conn       `json:"connection"`
	Target     LinkTarget `json:"target"`
}

// MatchLink classifies a link without fetching the resource. It returns an exact match, a sole marked default on
// the same instance, or the candidates in an ambiguous case. It never falls back from a requested connection ID.
func (s *Service) MatchLink(raw, id string) (selected *LinkMatch, candidates []LinkMatch, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, nil, nil
	}
	list, err := s.List()
	if err != nil {
		return nil, nil, err
	}
	for _, c := range list {
		if id != "" && c.ID != id {
			continue
		}
		base, err := url.Parse(c.BaseURL)
		if err != nil || !strings.EqualFold(base.Host, u.Host) {
			continue
		}
		p := ProviderOf(c.Kind)
		if p == nil {
			continue
		}
		if t, ok := p.Link(c, u); ok && t.Key != "" {
			candidates = append(candidates, LinkMatch{Connection: c, Target: t})
		}
	}
	switch len(candidates) {
	case 0:
		return nil, nil, nil
	case 1:
		return &candidates[0], nil, nil
	}
	var primary *LinkMatch
	for i := range candidates {
		m := &candidates[i]
		if !sameInstance(candidates[0].Connection, m.Connection) || m.Target != candidates[0].Target {
			return nil, candidates, nil
		}
		if m.Connection.Primary {
			if primary != nil {
				return nil, candidates, nil
			}
			primary = m
		}
	}
	if primary != nil {
		return primary, nil, nil
	}
	return nil, candidates, nil
}
