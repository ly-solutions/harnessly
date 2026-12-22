package secrets

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// sharedMissFresh is how long a secret the shared safe did not have is not asked for again by HasApp.
const sharedMissFresh = 30 * time.Second

// An app's secrets (internal/apps/setup.go) live in the same safe under app/<id>/<name>. The slash keeps them out of
// every route that takes a plain name (ValidName refuses it): the page's safe list, the agent's `harnessly secret run`
// and `file` never see one. Only the app's own calls below put, ask about and reveal them, and the runtime reveals one
// only to fill a header or an environment of the app's MCP server on the machine.

const appPrefix = "app/"

var appPartRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// IsAppName says whether name is the safe's name of an app's secret.
func IsAppName(name string) bool { return strings.HasPrefix(name, appPrefix) }

// ValidAppName says whether name is a whole, valid app/<id>/<name>: the only name with slashes a shared safe keeps
// always two parts below app/, so it cannot leave the owner's folder.
func ValidAppName(name string) bool {
	rest, ok := strings.CutPrefix(name, appPrefix)
	if !ok {
		return false
	}
	app, n, ok := strings.Cut(rest, "/")
	return ok && AppName(app, n) == name
}

// ValidSharedName is a name a shared safe (the hub's, a server's) keeps: a person's plain name, an app's secret or one of
// harnessly's own records of the person.
func ValidSharedName(name string) bool {
	return ValidName(name) || ValidAppName(name) || ValidSysName(name)
}

// SysConnections is harnessly's record of the person's connections (Settings → Connections) in their shared safe: the
// list without credentials, so a new machine of the person has them. Like an app's secret it has a slash, so
// no route that takes a plain name (the page's safe list, `harnessly secret run`) ever sees it.
const SysConnections = "sys/connections"

// SysProviders holds portable provider descriptors without keys or login sessions.
const SysProviders = "sys/providers"

// SysMCP is the list of the person's MCP services (Settings → Connections), without credentials.
const SysMCP = "sys/mcp"

// ValidSysName says whether name is one of harnessly's own records a shared safe keeps.
func ValidSysName(name string) bool {
	return name == SysConnections || name == SysProviders || name == SysMCP
}

// AppShared is the shared safe an app's secrets are mirrored to, so every machine of the person has them:
// a VM is only a runner, an app's token put on one is there on the next. person is whose it is to be (Owner): a machine
// that is another's by then is refused. CopyApp writes over nothing (ReasonExists).
type AppShared interface {
	ReadApp(person, full string) (string, error)
	WriteApp(person, full, value string) error
	CopyApp(person, full, value string) error
	DeleteApp(person, full string) error
}

// SetShared mirrors the app's secrets of this file to a shared safe; nil keeps them in the file alone.
func (s *Store) SetShared(sh AppShared) {
	s.mu.Lock()
	s.shared = sh
	s.mu.Unlock()
}

// The names of the app's secrets that stay with this machine alone: it had them before it was given a shared safe it did
// not ask for (the installation's default, docs/hub/installation.md), and its secrets are not copied anywhere by themselves.
// A new value put here is shared like any other, once it is known that the machine is not somebody else's by now (AskOwner).
func (s *Store) apartFile() string { return filepath.Join(s.dir, "app-apart.json") }

// KeepApart keeps the app's secrets the file has now, and has not shared, out of the shared safe. Call it before
// SetShared. now is a switch while the runtime works; without it the names are those of the first time, so that a
// secret put while the shared safe was away still goes up after a restart.
func (s *Store) KeepApart(now bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	raw, err := os.ReadFile(s.apartFile())
	first := err != nil
	if !first {
		_ = json.Unmarshal(raw, &names)
	}
	if first || now {
		f, err := s.read()
		if err != nil {
			return err
		}
		for _, e := range f.Secrets {
			if ValidAppName(e.Name) && !slices.Contains(names, e.Name) && !s.marked(e.Name) {
				names = append(names, e.Name)
			}
		}
	}
	s.apart = map[string]bool{}
	for _, n := range names {
		s.apart[n] = true
	}
	return s.writeApart(s.apart)
}

// KeepHeld is KeepApart on a machine whose operator chose the shared safe for everything: of the names that stayed apart
// only those that wait for the person (Hold) go on so.
func (s *Store) KeepHeld() {
	names := s.listed(s.apartFile())
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apart = map[string]bool{}
	for _, n := range names {
		if s.held[n] {
			s.apart[n] = true
		}
	}
}

// ShareAll takes KeepApart back: the machine's operator chose the shared safe for everything.
func (s *Store) ShareAll() {
	s.mu.Lock()
	s.apart = nil
	s.mu.Unlock()
}

func (s *Store) writeApart(apart map[string]bool) error {
	names := slices.Sorted(maps.Keys(apart))
	if names == nil {
		names = []string{}
	}
	raw, err := json.Marshal(names)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(s.apartFile(), raw, 0o600)
}

// editApart adds names to the ones that stay apart, or takes one of them back, here and in the file. The file may know
// more of them than are in force: a line of the machine shares them all (ShareAll).
func (s *Store) editApart(add []string, drop string) error {
	kept := map[string]bool{}
	if raw, err := os.ReadFile(s.apartFile()); err == nil {
		var list []string
		_ = json.Unmarshal(raw, &list)
		for _, n := range list {
			kept[n] = true
		}
	}
	if len(add) == 0 && !kept[drop] {
		delete(s.apart, drop)
		return nil
	}
	if s.apart == nil {
		s.apart = map[string]bool{}
	}
	for _, n := range add {
		kept[n], s.apart[n] = true, true
	}
	delete(kept, drop)
	delete(s.apart, drop)
	return s.writeApart(kept)
}

func (s *Store) keptApart(full string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apart[full]
}

// heldApart says whether an app's secret stays apart with every new value (Hold).
func (s *Store) heldApart(full string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apart[full] && s.held[full]
}

// joined: the person gave the secret a new value or removed it, so it is not one of those that stay apart.
func (s *Store) joined(full string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.apart[full] {
		_ = s.editApart(nil, full)
	}
	s.setListed(s.waitFile(), full, false)
}

// Hold names the app's secrets that wait for the person (docs/safe.md, the move): of those that stay apart, a new value
// of one stays too. An app refreshes its token by itself, and that is no word of the person to write over another
// machine's value or to send what a former owner left here.
func (s *Store) Hold(names []string) {
	held := map[string]bool{}
	for _, n := range names {
		if ValidAppName(n) {
			held[n] = true
		}
	}
	s.mu.Lock()
	s.held = held
	s.mu.Unlock()
}

// KeepHere gives the store the word on values that never leave the machine, whatever their name (nil: there are none).
// kept hears of each name whose new value stayed here although the safe is on a server, onServer says whether the server is
// known to have the name too; it answers whether a value that never leaves the machine has given place to one that may.
func (s *Store) KeepHere(stays func(value string) bool, kept func(name string, onServer bool) bool) {
	s.mu.Lock()
	s.staysHere, s.kept = stays, kept
	s.mu.Unlock()
}

func (s *Store) tell(name string, onServer bool) bool {
	s.mu.Lock()
	kept := s.kept
	s.mu.Unlock()
	return kept != nil && kept(name, onServer)
}

// AskOwner gives the store the word on whose the shared safe is: the person every call of it is made for. The answer
// ErrWhoUnknown is of a server of before the question, any other error says that it is not known now. nil: nobody is asked.
func (s *Store) AskOwner(owner func() (person string, err error)) {
	s.mu.Lock()
	s.owner = owner
	s.mu.Unlock()
}

func (s *Store) whose() (string, error) {
	s.mu.Lock()
	owner := s.owner
	s.mu.Unlock()
	if owner == nil {
		return "", nil
	}
	return owner()
}

// unsure: it may be known later whose the shared safe is. Until then nothing goes there and nothing is dropped here.
func unsure(err error) bool { return err != nil && !errors.Is(err, ErrWhoUnknown) }

// Stays says whether a value never leaves the machine (KeepHere).
func (s *Store) Stays(value string) bool {
	s.mu.Lock()
	stays := s.staysHere
	s.mu.Unlock()
	return stays != nil && stays(value)
}

func (s *Store) sharedSafe() AppShared {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shared
}

// AppName is the name an app's secret has in the safe; "" when the app id or the secret name is not one.
func AppName(app, name string) string {
	if !appPartRe.MatchString(app) || !appPartRe.MatchString(name) {
		return ""
	}
	return appPrefix + app + "/" + name
}

// PutApp keeps the value of an app's secret.
func (s *Store) PutApp(app, name, value string) error {
	full := AppName(app, name)
	if full == "" {
		return refuse(ReasonBadName, nil)
	}
	sh := s.sharedSafe()
	var person string
	var perr error
	if sh != nil {
		// Asked first: the first answer sorts what a former owner left here (Hold).
		person, perr = s.whose()
	}
	if _, _, err := s.put(full, value, nil, nil); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.sharedMiss, full)
	s.mu.Unlock()
	value = Clean(value)
	switch {
	case sh == nil:
		return s.putAlone(full)
	case s.Stays(value):
		if err := s.stay(full); err != nil {
			return err
		}
		if !unsure(perr) {
			if v, err := sh.ReadApp(person, full); err == nil && v != "" {
				s.tell(full, true)
			}
		}
		return nil
	case s.heldApart(full):
		// One in place of a value that never leaves the machine goes up when the name is free there.
		if s.tell(full, true) && !unsure(perr) && sh.CopyApp(person, full, value) == nil {
			_, err := s.JoinApp(full, value)
			return err
		}
		return nil
	case unsure(perr), perr != nil && s.keptApart(full):
		return s.wait(full)
	}
	s.joined(full)
	s.dropAside(full)
	// The file has it already; a shared safe that is down now gets it on the next reveal.
	if sh.WriteApp(person, full, value) == nil {
		s.mark(full, true)
	}
	return nil
}

// stay: the file got a value that never leaves the machine.
func (s *Store) stay(full string) error {
	if err := s.PartApps(full); err != nil {
		return err
	}
	s.mu.Lock()
	held := map[string]bool{full: true}
	maps.Copy(held, s.held)
	s.held = held
	s.mu.Unlock()
	s.tell(full, false)
	return nil
}

// waitFile is the file of the app's secrets whose new value goes to the shared safe once it is known whose that is: the
// machine may have another owner by now, and the value may be the former one's.
func (s *Store) waitFile() string { return filepath.Join(s.dir, "app-waiting.json") }

func (s *Store) wait(full string) error {
	if err := s.PartApps(full); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setListed(s.waitFile(), full, true)
	return nil
}

// putAlone: a value put while the file is the machine's alone is not the one a shared safe had or was given. Without this
// the next shared safe would write its older one over it.
func (s *Store) putAlone(full string) error {
	s.dropAside(full)
	if !s.marked(full) {
		return nil
	}
	if _, err := os.Stat(s.apartFile()); err == nil {
		return s.PartApps(full)
	}
	s.mark(full, false) // the first KeepApart takes every name that is not marked
	return nil
}

// HasApp says whether an app's secret has a value.
func (s *Store) HasApp(app, name string) bool {
	full := AppName(app, name)
	if full == "" {
		return false
	}
	if s.Has(full) {
		return true
	}
	_, ok := s.pull(full)
	return ok
}

// sharedMarks is the file of the app's secrets this file has shared: one of them the shared safe no longer keeps was
// removed on another machine, and leaves this file too, instead of going up again.
func (s *Store) sharedMarks() string { return filepath.Join(s.dir, "app-shared.json") }

func (s *Store) marked(full string) bool { return slices.Contains(s.listed(s.sharedMarks()), full) }

// listed are the names in one of the small files beside the safe's.
func (s *Store) listed(file string) []string {
	var names []string
	if raw, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(raw, &names)
	}
	return names
}

func (s *Store) setListed(file, full string, on bool) {
	names := s.listed(file)
	if slices.Contains(names, full) == on {
		return
	}
	names = slices.DeleteFunc(names, func(n string) bool { return n == full })
	if on {
		names = append(names, full)
	}
	if raw, err := json.Marshal(names); err == nil && os.MkdirAll(s.dir, 0o700) == nil {
		_ = os.WriteFile(file, raw, 0o600)
	}
}

func (s *Store) mark(full string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setMark(full, on)
}

func (s *Store) setMark(full string, on bool) { s.setListed(s.sharedMarks(), full, on) }

// pull copies an app's secret the shared safe keeps into the file; ok when there was one.
func (s *Store) pull(full string) (string, bool) {
	sh := s.sharedSafe()
	if sh == nil {
		return "", false
	}
	// A page asks whether an app waits for its secret on every draw: a miss is not asked again for a while.
	s.mu.Lock()
	missed := s.Now().Sub(s.sharedMiss[full]) < sharedMissFresh
	s.mu.Unlock()
	if missed {
		return "", false
	}
	person, _ := s.whose()
	v, err := sh.ReadApp(person, full)
	if err != nil || v == "" {
		s.mu.Lock()
		if s.sharedMiss == nil {
			s.sharedMiss = map[string]time.Time{}
		}
		s.sharedMiss[full] = s.Now()
		s.mu.Unlock()
		return "", false
	}
	if _, _, err := s.put(full, v, nil, nil); err != nil {
		return "", false
	}
	s.mark(full, true)
	return v, true
}

// RemoveApp forgets an app's secret.
func (s *Store) RemoveApp(app, name string) error {
	full := AppName(app, name)
	if full == "" {
		return refuse(ReasonBadName, nil)
	}
	sh := s.sharedSafe()
	var person string
	var perr error
	if sh != nil {
		person, perr = s.whose()
	}
	if s.keptApart(full) {
		// The shared safe may keep one of the same name, of another machine: this removes only the one here.
		s.joined(full)
		s.dropAside(full)
		return s.Remove(full)
	}
	if sh != nil {
		if unsure(perr) {
			return perr
		}
		if err := sh.DeleteApp(person, full); err != nil && ReasonOf(err) != ReasonNotFound {
			return err
		}
	}
	s.mark(full, false)
	s.dropAside(full)
	err := s.Remove(full)
	if ReasonOf(err) == ReasonNotFound && s.sharedSafe() != nil {
		return nil
	}
	return err
}

// RevealApp opens the values of an app's secrets for the machine to put into the app's MCP server config. The use is
// recorded under the app's name; names are the secrets' own names (not the safe's). A missing one is a refusal.
func (s *Store) RevealApp(app string, names []string) (map[string]string, error) {
	full := make([]string, 0, len(names))
	for _, n := range names {
		f := AppName(app, n)
		if f == "" {
			return nil, refuse(ReasonBadName, nil)
		}
		full = append(full, f)
	}
	// The shared value wins (the last one the person put, on any machine); a value only the file has goes up.
	shared := map[string]string{}
	sh := s.sharedSafe()
	var person string
	if sh != nil {
		var perr error
		person, perr = s.whose()
		for _, f := range full {
			if s.keptApart(f) {
				continue
			}
			v, err := sh.ReadApp(person, f)
			switch {
			case err == nil && v != "":
				shared[f] = v
			case ReasonOf(err) == ReasonNotFound:
				shared[f] = ""
			}
		}
		for f, v := range shared {
			switch {
			case v != "" && !s.Has(f):
				_, _, _ = s.put(f, v, nil, nil)
				s.mark(f, true)
			case unsure(perr):
				delete(shared, f) // it may be another person's: the file's goes on
			case v == "" && s.marked(f):
				// Removed on another machine: the copy here goes too.
				_ = s.Remove(f)
				s.mark(f, false)
				delete(shared, f)
			}
		}
	}
	got, err := s.Reveal(full, Use{Title: "app " + app})
	if err != nil {
		return nil, err
	}
	for f, v := range shared {
		switch {
		case v == "" && s.Stays(got[f]), s.keptApart(f): // apart: a value was put here meanwhile
		case v == "" && got[f] != "":
			// A token the file kept before it was shared goes up once.
			if sh.WriteApp(person, f, got[f]) == nil {
				s.mark(f, true)
			}
		case v != "" && got[f] != v:
			_, _, _ = s.put(f, v, nil, nil)
			s.mark(f, true)
			got[f] = v
		}
	}
	out := make(map[string]string, len(names))
	for i, n := range names {
		out[n] = got[full[i]]
	}
	return out, nil
}

// ShareApps sends up every app's secret this file keeps and has not shared yet: a token put on this machine
// before the safe was shared reaches the other machines at once, not only on its first use here. One the shared safe
// already keeps is only marked (its value wins on the next reveal). Errors leave the secret for the next start.
func (s *Store) ShareApps() int {
	sh := s.sharedSafe()
	if sh == nil {
		return 0
	}
	person, perr := s.whose()
	if unsure(perr) {
		return 0
	}
	shared := 0
	if perr == nil {
		shared = s.shareWaiting(sh, person)
	}
	s.mu.Lock()
	f, err := s.read()
	s.mu.Unlock()
	if err != nil {
		return shared
	}
	var names []string
	for _, e := range f.Secrets {
		if ValidAppName(e.Name) && !s.marked(e.Name) && !s.keptApart(e.Name) {
			names = append(names, e.Name)
		}
	}
	for _, full := range names {
		_, err := sh.ReadApp(person, full)
		switch {
		case err == nil:
			s.mark(full, true)
		case ReasonOf(err) == ReasonNotFound:
			got, rerr := s.Reveal([]string{full}, Use{Title: "shared safe"})
			if rerr == nil && !s.Stays(got[full]) && sh.WriteApp(person, full, got[full]) == nil {
				s.mark(full, true)
				shared++
			}
		}
	}
	return shared
}

// shareWaiting sends up the new values that waited to know whose the shared safe is (wait), like PutApp does.
func (s *Store) shareWaiting(sh AppShared, person string) int {
	shared := 0
	for _, full := range s.listed(s.waitFile()) {
		value, _, err := s.Peek(full)
		if err != nil || s.heldApart(full) || s.Stays(value) {
			s.mu.Lock()
			s.setListed(s.waitFile(), full, false)
			s.mu.Unlock()
			continue
		}
		if sh.WriteApp(person, full, value) != nil {
			continue
		}
		if ok, err := s.JoinApp(full, value); ok && err == nil {
			s.dropAside(full)
			shared++
		}
	}
	return shared
}
