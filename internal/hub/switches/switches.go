// Package switches is the rollout switches: a feature turned on or off for a person on a machine without a release
// (docs/hub/rollout-switches.md). A row names a feature, a person's email and a machine id; "*" in either matches anyone.
// The most specific row wins (both named, then the person, then the machine, then both "*"); no row means off, so a
// new feature ships dark and is turned on pair by pair, then with a "*" row for everyone. The exceptions are DefaultOn,
// a feature that has needed nothing but the hub since it shipped is on until a row says it is off, and the installation
// document (docs/hub/installation.md), whose switches answer when no row speaks.
package switches

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// CacheTTL is how long an answer is kept; a change made by this process is seen at once, one made by another replica
// within this time.
const CacheTTL = 5 * time.Second

// DefaultOn are the features that are on when no row speaks: what asks for no service, secret or domain and only needs
// the hub to run. A row with enabled = false turns one off again, for anyone or for a person.
// «automation-triggers» is the schedule and the waiting of the automations and the routines (docs/hub/routines.md);
// «hub-design-home» is Sinopia's home in one answer and the library's long poll (docs/hub/rollout-switches.md): it falls
// back to the machine, or to the page's own reads, whenever the hub has no answer.
// «connections-shared», «providers-shared» and «mcp-shared» need the hub's safe, and are harmless without it: a machine asks for the
// lists only through the safe's route, which answers not_enabled before any switch is read. For a machine too old to
// say whose lists it wants they are off until a row turns them on (RowOn).
var DefaultOn = map[string]bool{"automation-triggers": true, "hub-design-home": true, ConnectionsShared: true, ProvidersShared: true, MCPShared: true}

// Gate answers whether a feature is on for a person on a machine.
// The switches of the hub-first plan: what the person's pages read from the hub instead of from a machine.
const (
	// HubStats: the statistics page reads the hub's report, and the machine's own /stats leaves the navigation.
	HubStats = "hub-stats"
	// HubProjects: the sidebar «Projects» reads the hub's registry of the people's projects.
	HubProjects = "hub-projects"
	// ConnectionsShared: a machine keeps the list of its owner's connections in the hub's safe, so every machine of the
	// person has them.
	ConnectionsShared = "connections-shared"
	// ProvidersShared: the same for the list of its owner's API accounts (Settings → Providers). It lies behind
	// ConnectionsShared as well: a row that turned both lists off before this switch existed still does.
	ProvidersShared = "providers-shared"
	// MCPShared: the same for the list of its owner's MCP services with their sign-ins (Settings → Connections), behind
	// ConnectionsShared too.
	MCPShared = "mcp-shared"
	// ConnectionsLocalTools: a machine publishes its own MCP servers, APIs, trackers and wikis to the hub with their keys
	// left on it, and the agents of the person's other machines call them through it.
	ConnectionsLocalTools = "connections-local-tools"
	// HubDot: proactive agent «Dot» in the hub.
	HubDot = "hub-dot"
	// HubDotCodeWork: allow Dot's start_task coding chats to run in full write mode for this person.
	HubDotCodeWork = "hub-dot-code-work"
	// HubDotAutoSend: Metis sends a critical message to a chat the person writes in by itself.
	HubDotAutoSend = "hub-dot-auto-send"
	// HubDotIncidents: Metis takes up a breakage of the person's production by itself.
	HubDotIncidents = "hub-dot-incidents"
	// HubDotPromises: Metis does by itself what the person's team promised in a chat and settled.
	HubDotPromises = "hub-dot-promises"
	// HubDotShip: the chats Metis starts for this person merge and roll out their work by themselves.
	HubDotShip = "hub-dot-ship"
)

type Gate interface {
	On(ctx context.Context, feature, person, machine string) bool
}

type entry struct {
	on    bool
	names []string
	at    time.Time
}

// Store is the Gate over the rollout_switches table.
type Store struct {
	db  *store.DB
	now func() time.Time
	// defaults are the installation document's switches: over DefaultOn, under every row.
	defaults map[string]bool
	mu       sync.Mutex
	cache    map[string]entry
}

// New makes the gate; now is the clock, nil means time.Now.
func New(db *store.DB, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{db: db, now: now, cache: map[string]entry{}}
}

// WithDefaults gives the store the installation's answers for when no row speaks. It is called before the store is used.
func (s *Store) WithDefaults(defaults map[string]bool) *Store {
	s.defaults = defaults
	return s
}

// unsaid is the answer for a feature no row speaks of.
func (s *Store) unsaid(feature string) bool {
	if on, ok := s.defaults[feature]; ok {
		return on
	}
	return DefaultOn[feature]
}

// rank orders the rows of one feature: the higher, the more specific (the person counts more than the machine).
func rank(w store.Switch) int {
	r := 0
	if w.Person != store.Wildcard {
		r += 2
	}
	if w.Machine != store.Wildcard {
		r++
	}
	return r
}

// decide is the answer of the most specific row; ok is false when no row speaks.
func decide(rows []store.Switch) (on, ok bool) {
	best := -1
	for _, w := range rows {
		if r := rank(w); r > best {
			best, on, ok = r, w.Enabled, true
		}
	}
	return on, ok
}

func (s *Store) get(key string) (entry, bool) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, hit := s.cache[key]
	if hit && now.Sub(e.at) < CacheTTL && now.After(e.at.Add(-CacheTTL)) {
		return e, true
	}
	return entry{}, false
}

func (s *Store) put(key string, e entry) {
	e.at = s.now()
	s.mu.Lock()
	s.cache[key] = e
	s.mu.Unlock()
}

// On is whether the feature is on for the person on the machine. A table that cannot be read means off.
func (s *Store) On(ctx context.Context, feature, person, machine string) bool {
	person = strings.ToLower(person)
	key := "f|" + feature + "|" + person + "|" + machine
	if e, ok := s.get(key); ok {
		return e.on
	}
	rows, err := s.db.S().SwitchesFor(ctx, feature, false, person, machine)
	if err != nil {
		return false
	}
	on, ok := decide(rows)
	if !ok {
		on = s.unsaid(feature)
	}
	s.put(key, entry{on: on})
	return on
}

// RowOn is On without DefaultOn: whether a row turned the feature on for the person on the machine.
func (s *Store) RowOn(ctx context.Context, feature, person, machine string) bool {
	person = strings.ToLower(person)
	key := "r|" + feature + "|" + person + "|" + machine
	if e, ok := s.get(key); ok {
		return e.on
	}
	rows, err := s.db.S().SwitchesFor(ctx, feature, false, person, machine)
	if err != nil {
		return false
	}
	on, _ := decide(rows)
	s.put(key, entry{on: on})
	return on
}

// ByPrefix are the features named <prefix><name> that are on for the person on the machine, as the sorted names after
// the prefix; the most specific row of each feature wins.
func (s *Store) ByPrefix(ctx context.Context, prefix, person, machine string) []string {
	person = strings.ToLower(person)
	key := "p|" + prefix + "|" + person + "|" + machine
	if e, ok := s.get(key); ok {
		return e.names
	}
	rows, err := s.db.S().SwitchesFor(ctx, prefix, true, person, machine)
	if err != nil {
		return nil
	}
	by := map[string][]store.Switch{}
	for _, w := range rows {
		by[w.Feature] = append(by[w.Feature], w)
	}
	out := []string{}
	for f, on := range s.defaults {
		if on && strings.HasPrefix(f, prefix) && by[f] == nil {
			out = append(out, strings.TrimPrefix(f, prefix))
		}
	}
	for f, rs := range by {
		if on, _ := decide(rs); on {
			out = append(out, strings.TrimPrefix(f, prefix))
		}
	}
	sort.Strings(out)
	s.put(key, entry{names: out})
	return out
}

// Set keeps a row and drops the cached answers.
func (s *Store) Set(ctx context.Context, feature, person, machine string, enabled bool, note, by string) error {
	err := s.db.S().SetSwitch(ctx, store.Switch{Feature: feature, Person: person, Machine: machine, Enabled: enabled, Note: note, UpdatedBy: by, UpdatedAt: s.now()})
	s.reset()
	return err
}

// EnablePersonal writes the person's own opt-in and its audit event together.
func (s *Store) EnablePersonal(ctx context.Context, feature string, person store.User) error {
	now := s.now()
	err := s.db.TxRetry(ctx, func(st store.Store) error {
		return st.EnablePersonalSwitch(ctx, feature, person, now)
	})
	if err == nil {
		s.reset()
	}
	return err
}

// Remove drops a row and the cached answers.
func (s *Store) Remove(ctx context.Context, feature, person, machine string) error {
	err := s.db.S().DeleteSwitch(ctx, feature, person, machine)
	s.reset()
	return err
}

// List are the rows, of the features that start with prefix ("" for all).
func (s *Store) List(ctx context.Context, prefix string) ([]store.Switch, error) {
	return s.db.S().ListSwitches(ctx, prefix)
}

// Invalidate refreshes answers after a switch was written in a separate transaction.
func (s *Store) Invalidate() { s.reset() }

func (s *Store) reset() {
	s.mu.Lock()
	s.cache = map[string]entry{}
	s.mu.Unlock()
}

// Static is a Gate with fixed answers for tests of other packages: Static{"feature": true} is on for everyone.
type Static map[string]bool

// On implements Gate.
func (g Static) On(_ context.Context, feature, _, _ string) bool { return g[feature] }
