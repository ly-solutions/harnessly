// Package secrets is the safe: the tokens and keys the person hands to the agents of this machine, kept encrypted on
// the machine and handed to a command's environment or a short-lived file, never to a conversation. A value comes in
// only from the person's page (Settings → Safe, or the card an agent's `harnessly secret ask` puts on screen) and goes
// out only through the CLI routes a command runs with; it is never logged, never in a list, never in an answer of the
// page's routes. See docs/safe.md for the model and what it does not protect against.
package secrets

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

// Reasons a change or a read is refused with; the page and the CLI put them in words.
const (
	ReasonBadName  = "bad-name"
	ReasonEmpty    = "empty"
	ReasonTooLarge = "too-large"
	ReasonNotFound = "not-found"
	ReasonKeyLost  = "key-lost"
	ReasonFailed   = "failed"
	// ReasonOriginDenied: the secret is for other sites.
	ReasonOriginDenied = "origin-denied"
	// ReasonExists: the name is taken already, and what lies under it is not overwritten.
	ReasonExists = "exists"
	// ReasonLeaseLost: somebody else took the lease a write was to go under, so nothing was written. ReasonBusy: another
	// write of the same secret is on its way.
	ReasonLeaseLost = "lease-lost"
	ReasonBusy      = "busy"
)

// MaxValue is the largest value the safe keeps (a private key with its chain fits).
const MaxValue = 64 << 10

// maxUsedBy is how many of the latest users an entry remembers.
const maxUsedBy = 5

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidName says whether name may name a secret: letters, digits, '.', '_' and '-', 64 at most, not starting with a
// sign, so it is safe in a path, a log line and a command line.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Refusal is an error with its reason.
type Refusal struct {
	Reason string
	Err    error
}

func (r *Refusal) Error() string {
	if r.Err != nil {
		return r.Reason + ": " + r.Err.Error()
	}
	return r.Reason
}

func (r *Refusal) Unwrap() error { return r.Err }

func refuse(reason string, err error) error { return &Refusal{Reason: reason, Err: err} }

// ReasonOf is the reason of an error of this package; failed for any other error.
func ReasonOf(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Reason
	}
	return ReasonFailed
}

// Use is one command's use of a secret: the conversation it ran from (its title as it was then), when.
type Use struct {
	// Project is verified by the caller and is never taken from agent request data.
	Project string `json:"-"`
	Origin  string `json:"origin,omitempty"`
	// Server is where the value is about to be sent. A secret that has sites and not this one among them is refused
	// (ReasonOriginDenied); one with none recorded is given, unlike with Origin.
	Server string `json:"-"`
	Conv   string `json:"conv"`
	Title  string `json:"title"`
	At     int64  `json:"at"`
}

// elsewhere says whether a secret with these sites is not for the server the value would go to.
func (u Use) elsewhere(sites []string) bool {
	return u.Server != "" && len(sites) > 0 && !slices.Contains(sites, Origin(u.Server))
}

// View is a secret as anyone may see it: everything but the value.
type View struct {
	Origins    []string `json:"origins,omitempty"`
	Projects   []string `json:"projects,omitempty"`
	Name       string   `json:"name"`
	CreatedAt  int64    `json:"createdAt"`
	UpdatedAt  int64    `json:"updatedAt"`
	LastUsedAt int64    `json:"lastUsedAt"`
	UsedBy     []Use    `json:"usedBy"`
	// Where says which store holds it (WhereLocal, WhereVault) when the safe has more than one; empty otherwise.
	Where string `json:"where,omitempty"`
}

type entry struct {
	View
	// Nonce and Box are the value sealed with XChaCha20-Poly1305 under the installation's key, the name bound in.
	Nonce []byte `json:"nonce"`
	Box   []byte `json:"box"`
}

type file struct {
	Version int      `json:"version"`
	Secrets []*entry `json:"secrets"`
}

// Store is the safe's file and its key. The file (<dir>/safe.json) holds only sealed values; the key is a separate file,
// by default outside the runtime's data folder, which every agent of the machine knows (see DefaultKeyFile).
type Store struct {
	dir     string
	keyFile string
	Now     func() time.Time

	mu sync.Mutex
	// shared mirrors the app's secrets (app.go); nil keeps them here alone.
	shared     AppShared
	sharedMiss map[string]time.Time
	// apart are the app's secrets that stay out of the shared safe (KeepApart).
	apart map[string]bool
	// held are the ones of them whose new values stay out of it too (Hold).
	held map[string]bool
	// staysHere says of a value that it never leaves the machine, kept hears of a name whose new value stayed (KeepHere).
	staysHere func(value string) bool
	kept      func(name string, onServer bool) bool
	// owner says whose the shared safe is (AskOwner).
	owner func() (string, error)
}

// Open is the safe in dir (created on the first write) with its key in keyFile.
func Open(dir, keyFile string) *Store {
	return &Store{dir: dir, keyFile: keyFile, Now: time.Now}
}

// DefaultKeyFile is where the key lies when RUNTIME_SECRETS_KEY_FILE names no other file: the user's state folder
// ($XDG_STATE_HOME/harnessly, else ~/.local/state/harnessly), not the runtime's data folder (which the agents' CLI reads)
// nor a workspace.
func DefaultKeyFile(getenv func(string) string, home string) string {
	if v := strings.TrimSpace(getenv("RUNTIME_SECRETS_KEY_FILE")); v != "" {
		return v
	}
	base := strings.TrimSpace(getenv("XDG_STATE_HOME"))
	if base == "" {
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "harnessly", "safe.key")
}

func (s *Store) path() string { return filepath.Join(s.dir, "safe.json") }

func (s *Store) now() int64 { return s.Now().UnixMilli() }

func (s *Store) read() (*file, error) {
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return &file{Version: 1}, nil
	}
	if err != nil {
		return nil, refuse(ReasonFailed, err)
	}
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, refuse(ReasonFailed, err)
	}
	return &f, nil
}

func (s *Store) write(f *file) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return refuse(ReasonFailed, err)
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return refuse(ReasonFailed, err)
	}
	tmp, err := os.CreateTemp(s.dir, ".safe-*.json")
	if err != nil {
		return refuse(ReasonFailed, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return refuse(ReasonFailed, err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return refuse(ReasonFailed, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return refuse(ReasonFailed, err)
	}
	if err := tmp.Close(); err != nil {
		return refuse(ReasonFailed, err)
	}
	if err := os.Rename(name, s.path()); err != nil {
		return refuse(ReasonFailed, err)
	}
	return nil
}

// key reads the installation's key; create makes one when there is none (only a write does). A key that is gone
// while sealed values remain is key-lost: those values cannot be read any more and must be put again.
func (s *Store) key(create bool) ([]byte, error) {
	raw, err := os.ReadFile(s.keyFile)
	if err == nil {
		if len(raw) != chacha20poly1305.KeySize {
			return nil, refuse(ReasonKeyLost, errors.New("the key file is not a key"))
		}
		return raw, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, refuse(ReasonFailed, err)
	}
	if !create {
		return nil, refuse(ReasonKeyLost, err)
	}
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, refuse(ReasonFailed, err)
	}
	if err := os.MkdirAll(filepath.Dir(s.keyFile), 0o700); err != nil {
		return nil, refuse(ReasonFailed, err)
	}
	// O_EXCL: two runtimes starting at once agree on one key.
	f, err := os.OpenFile(s.keyFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return s.key(false)
	}
	if err != nil {
		return nil, refuse(ReasonFailed, err)
	}
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		return nil, refuse(ReasonFailed, err)
	}
	if err := f.Close(); err != nil {
		return nil, refuse(ReasonFailed, err)
	}
	return key, nil
}

func aad(name string) []byte { return []byte("harnessly-safe/v1:" + name) }

// Clean is a value as it is kept: a one-line value (a token) without the spaces and line break a paste brings, a
// several-line one (a private key) as it was typed.
func Clean(value string) string {
	if strings.Contains(strings.TrimSpace(value), "\n") {
		return value
	}
	return strings.TrimSpace(value)
}

func find(f *file, name string) *entry {
	for _, e := range f.Secrets {
		if e.Name == name {
			return e
		}
	}
	return nil
}

func viewOf(e *entry) View {
	v := e.View
	v.Origins = slices.Clone(e.Origins)
	v.Projects = slices.Clone(e.Projects)
	v.UsedBy = append([]Use{}, e.UsedBy...)
	return v
}

// List is every secret without its value, by name.
func (s *Store) List() ([]View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(f.Secrets))
	for _, e := range f.Secrets {
		// An app's secret is the app's, an integration's the runtime's: the safe's list and the agent's CLI do not
		// show them.
		if IsAppName(e.Name) || IsIntegrationName(e.Name) {
			continue
		}
		out = append(out, viewOf(e))
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// Has says whether a secret of that name is kept.
func (s *Store) Has(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	return err == nil && find(f, name) != nil
}

// Put keeps value under name, a new secret or a new value of one (its uses stay); created says which.
func (s *Store) Put(name, value string) (v View, created bool, err error) {
	if !ValidName(name) {
		return View{}, false, refuse(ReasonBadName, nil)
	}
	return s.put(name, value, nil, nil)
}

// PutAsked stores a value from a specific card without overwriting a foreign project entry.
func (s *Store) PutAsked(a Ask, value string) (View, bool, error) {
	if !ValidName(a.Name) {
		return View{}, false, refuse(ReasonBadName, nil)
	}
	return s.put(a.Name, value, &a, nil)
}

// seal is a value sealed under a name with the installation's key, made when there is none yet.
func (s *Store) seal(name, value string) (nonce, box []byte, err error) {
	key, err := s.key(true)
	if err != nil {
		return nil, nil, err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, nil, refuse(ReasonFailed, err)
	}
	nonce = make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, refuse(ReasonFailed, err)
	}
	return nonce, aead.Seal(nil, nonce, []byte(value), aad(name)), nil
}

// open is the value of an entry.
func (s *Store) open(e *entry) (string, error) {
	key, err := s.key(false)
	if err != nil {
		return "", err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return "", refuse(ReasonFailed, err)
	}
	plain, err := aead.Open(nil, e.Nonce, e.Box, aad(e.Name))
	if err != nil {
		return "", refuse(ReasonKeyLost, errors.New(e.Name))
	}
	return string(plain), nil
}

// put keeps a value under a name its caller checked: a person's (ValidName) or an app's (AppName, with its slash). over is
// the server's secret of the name when this one is to stand before it: its limits are the new one's from the first moment,
// and a copy of it that the file has is gone.
func (s *Store) put(name, value string, asked *Ask, over *View) (v View, created bool, err error) {
	value = Clean(value)
	if value == "" {
		return View{}, false, refuse(ReasonEmpty, nil)
	}
	if len(value) > MaxValue {
		return View{}, false, refuse(ReasonTooLarge, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return View{}, false, err
	}
	if over != nil {
		f.Secrets = slices.DeleteFunc(f.Secrets, func(e *entry) bool { return e.Name == name })
	}
	if asked != nil {
		if asked.NeedsGrant() || over != nil && !over.Allowed(asked.Project) {
			return View{}, false, refuse(ReasonNotFound, nil)
		}
		if existing := find(f, name); existing != nil && !existing.Allowed(asked.Project) {
			return View{}, false, refuse(ReasonNotFound, nil)
		}
	}
	nonce, box, err := s.seal(name, value)
	if err != nil {
		return View{}, false, err
	}
	now := s.now()
	e := find(f, name)
	if e == nil {
		e = &entry{View: View{Name: name, CreatedAt: now, UsedBy: []Use{}}}
		f.Secrets = append(f.Secrets, e)
		if created = over == nil; !created {
			e.Projects, e.Origins = slices.Clone(over.Projects), slices.Clone(over.Origins)
		}
	}
	if asked != nil {
		if created && asked.Project != "" {
			e.Projects = []string{asked.Project}
		}
		if asked.Origin != "" && !slices.Contains(e.Origins, asked.Origin) {
			e.Origins = append(e.Origins, asked.Origin)
		}
	}
	e.UpdatedAt = now
	e.Nonce = nonce
	e.Box = box
	if err := s.write(f); err != nil {
		return View{}, false, err
	}
	return viewOf(e), created, nil
}

// Remove forgets a secret.
func (s *Store) Remove(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	kept := f.Secrets[:0]
	found := false
	for _, e := range f.Secrets {
		if e.Name == name {
			found = true
			continue
		}
		kept = append(kept, e)
	}
	if !found {
		return refuse(ReasonNotFound, nil)
	}
	f.Secrets = kept
	return s.write(f)
}

// Reveal opens the values of names for one command and records the use; nothing is opened when one of them is
// missing or cannot be read.
func (s *Store) Reveal(names []string, use Use) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.read()
	if err != nil {
		return nil, err
	}
	entries := make([]*entry, 0, len(names))
	for _, name := range names {
		e := find(f, name)
		if e == nil || !e.Allowed(use.Project) {
			return nil, refuse(ReasonNotFound, errors.New(name))
		}
		if use.Origin != "" && !slices.Contains(e.Origins, use.Origin) || use.elsewhere(e.Origins) {
			return nil, refuse(ReasonOriginDenied, nil)
		}
		entries = append(entries, e)
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		plain, err := s.open(e)
		if err != nil {
			return nil, err
		}
		out[e.Name] = plain
	}
	use.At = s.now()
	for _, e := range entries {
		recordUse(&e.View, use)
	}
	if err := s.write(f); err != nil {
		return nil, err
	}
	return out, nil
}

// recordUse puts use (its At set) first among the latest users of v, one line per conversation.
func recordUse(v *View, use Use) {
	v.LastUsedAt = use.At
	users := []Use{use}
	for _, u := range v.UsedBy {
		if u.Conv != use.Conv || u.Origin != use.Origin || use.Conv == "" {
			users = append(users, u)
		}
	}
	if len(users) > maxUsedBy {
		users = users[:maxUsedBy]
	}
	v.UsedBy = users
}
