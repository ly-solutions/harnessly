package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/envsetup"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// What the installation declared for its machines (docs/hub/installation.md): the hub's safe, the memory, the messages to
// other machines and the profile, on from the start on a new machine without a line in runtime.env. The hub sends typed
// values with the environment list, the agent keeps them in environment.json of its link folder, and this runtime decides:
//
//  1. a line of its own environment is the machine operator's word and always wins;
//  2. the person's choice in the settings is next (the profile has one, and so has the safe: safe_move.go);
//  3. the installation's value, on a machine registered for the first time by a version that knows them (hubDefaults of
//     machine.json), or on any machine when the document says applyTo: all;
//  4. what the runtime does without any of them.
//
// RUNTIME_HUB_DEFAULTS=off refuses all of 3, RUNTIME_HUB_DEFAULTS=-messages,-memory some of it. Nothing here is written to
// the process's environment, and while the hub is away the last list stays in force.

const (
	// hubDefaultsEvery is how often the files are looked at while the runtime runs.
	hubDefaultsEvery = 5 * time.Second
	hubDefaultsEnv   = "RUNTIME_HUB_DEFAULTS"
	// notServedFor is how long a hub that does not keep memory is not asked again.
	notServedFor = 10 * time.Minute
)

// defaultsLines are the variables that decide a setting on the machine itself.
var defaultsLines = map[string]string{
	hubproto.DefaultSafe:     "RUNTIME_SECRETS_MODE",
	hubproto.DefaultMemory:   "RUNTIME_MEMORY_SYNC_URL",
	hubproto.DefaultMessages: "RUNTIME_PEER_RELAY_URL",
	hubproto.DefaultProfile:  "RUNTIME_PROFILE_SYNC",
}

// observeLines are what the operator of a machine run by its own cluster sets for its agent to let the hub's service
// through (docs/hub/machine.md); without them a default would only switch the runtime to a service that refuses it.
var observeLines = map[string]string{
	hubproto.DefaultSafe:     "AGENT_HUB_SAFE",
	hubproto.DefaultMemory:   "AGENT_HUB_MEMORY",
	hubproto.DefaultMessages: "AGENT_HUB_PEERS",
}

// Where a value comes from, and why the installation's is not in force: codes the CLI and the page have words for.
const (
	fromBuiltin      = "builtin"      // what the runtime does by itself
	fromAuto         = "auto"         // the hub's built-in value, no document names it
	fromInstallation = "installation" // the document
	fromMachine      = "machine"      // a line of the runtime's environment
	fromPerson       = "person"       // the person's choice in the settings

	whyLine        = "machine_line"
	whyPerson      = "person"
	whyRefused     = "refused"            // RUNTIME_HUB_DEFAULTS
	whyExisting    = "existing_machine"   // registered before, and the document does not say applyTo: all
	whyNotServed   = "not_served"         // the hub does not have it
	whyPolicyUnset = "policy_unmentioned" // the policy file does not know `peers`
	whyPolicyOff   = "policy_off"
	whyObserve     = "observe" // the operator has not let the hub's service through on an observe link
)

// machineSetting is one of the settings as it is now.
type machineSetting struct {
	Key string `json:"key"`
	// Value is what is in force: on or off; for the safe its mode.
	Value string `json:"value"`
	From  string `json:"from"`
	// Installation is what the hub sent, whether it is in force or not.
	Installation *hubproto.MachineDefault `json:"installation,omitempty"`
	// Why says what keeps the installation's value from being in force, or a note on one that is (not_served).
	Why     string `json:"why,omitempty"`
	Applied bool   `json:"applied"`
	// Variable decides the setting on the machine; Line says it is set. Its value is not shown: an address may carry a key.
	Variable string `json:"variable"`
	Line     bool   `json:"line"`
	// Deviation: the installation locks the value and the machine's operator wrote another one.
	Deviation bool `json:"deviation,omitempty"`
	// NeedsLine is the line of the agent's environment an observe link lacks (for the safe also while something else keeps
	// it off: the person cannot choose what the operator has not let through).
	NeedsLine string `json:"needsLine,omitempty"`
}

// defaultsState is all of it: what GET <platform>/machine/config answers.
type defaultsState struct {
	Source string `json:"source"`
	Hash   string `json:"hash"`
	// Linked: the machine is in a hub. New: it takes the built-in values too.
	Linked bool `json:"linked"`
	New    bool `json:"new"`
	// Refuses is RUNTIME_HUB_DEFAULTS as it was understood.
	Refuses    []string `json:"refuses"`
	PolicyFile string   `json:"policyFile,omitempty"`

	Settings []machineSetting `json:"settings"`
	// Providers are the installation's model providers here (installation_providers.go), told when they are asked for.
	Providers []installationProvider `json:"providers,omitempty"`
	// Checks are the installation's machine checks here (machine_checks_custom.go), also told when asked for.
	Checks []installationCheck `json:"checks,omitempty"`
	// NeedsSetup is what of the document needs the policy `setup`. SetupOff: there is something and the policy does not
	// allow it; SetupUnset: its file does not mention `setup`.
	NeedsSetup []string `json:"needsSetup,omitempty"`
	SetupOff   bool     `json:"setupOff,omitempty"`
	SetupUnset bool     `json:"setupUnset,omitempty"`
}

func (s *defaultsState) of(key string) machineSetting {
	if s != nil {
		for _, v := range s.Settings {
			if v.Key == key {
				return v
			}
		}
	}
	return machineSetting{Key: key}
}

// defaultsFacts is everything the decision is made of.
type defaultsFacts struct {
	Lines   map[string]string // the value of each set line, by the setting's key
	Refuses []string
	Observe bool
	// Opted are the settings whose AGENT_HUB_ line lets them through on an observe link.
	Opted map[string]bool
	Mark  bool
	Block *hubproto.InstallationBlock
	Allow *hubproto.EnvAllow
	// Person is the person's choice by key.
	Person map[string]string
}

func builtinValue(key string) string {
	if key == hubproto.DefaultSafe {
		return safeModeLocal
	}
	return hubproto.ValueOff
}

func (f defaultsFacts) decide(key string) machineSetting {
	out := machineSetting{Key: key, Value: builtinValue(key), From: fromBuiltin, Variable: defaultsLines[key]}
	var def *hubproto.MachineDefault
	if f.Block != nil {
		if d, ok := f.Block.Defaults[key]; ok {
			def = &d
		}
	}
	out.Installation = def
	reaches := def != nil && (f.Mark || def.ApplyTo == hubproto.ApplyAll)
	line, set := f.Lines[key]
	out.Line = set
	if set {
		out.Value, out.From = line, fromMachine
		if def != nil {
			out.Why = whyLine
			out.Deviation = reaches && def.Locked && line != def.Value
		}
		return out
	}
	refused := slices.Contains(f.Refuses, key)
	if need := observeLines[key]; key == hubproto.DefaultSafe && f.Observe && !f.Opted[key] {
		out.NeedsLine = need
	}
	v, chose := f.Person[key]
	if chose = chose && !(reaches && def.Locked && !refused); chose {
		out.Value, out.From = v, fromPerson
	}
	switch {
	case def == nil:
		return out
	case refused:
		out.Why = whyRefused
		out.Deviation = reaches && def.Locked && out.Value != def.Value
		return out
	case chose:
		out.Why = whyPerson
		return out
	case !reaches:
		out.Why = whyExisting
		return out
	}
	on := def.Value == hubproto.ValueOn || def.Value == hubproto.ValueHub
	if on {
		if need := observeLines[key]; f.Observe && need != "" && !f.Opted[key] {
			out.Why, out.NeedsLine = whyObserve, need
			return out
		}
		if key == hubproto.DefaultMessages && f.Allow != nil && f.Allow.Peers != nil && !*f.Allow.Peers {
			out.Why = whyPolicyOff
			if slices.Contains(f.Allow.Unmentioned, hubproto.PolicyKeyPeers) {
				out.Why = whyPolicyUnset
			}
			return out
		}
	}
	out.Value, out.Applied, out.From = def.Value, true, fromAuto
	if def.From == hubproto.FromInstallation {
		out.From = fromInstallation
	}
	if def.Reason == hubproto.ReasonNotServed {
		out.Why = whyNotServed
	}
	return out
}

// hubDefaults watches the files and holds what follows from them.
type hubDefaults struct {
	dataDir string
	files   []string // machine.json candidates (machineFiles)
	lines   map[string]string
	refuses []string
	opted   map[string]bool

	state atomic.Pointer[defaultsState]
	// follow runs after a change, when it is set.
	follow func()
	// checks runs the installation's machine checks; it is given each new list. nil until the routes are built.
	checks *envsetup.Checks

	mu      sync.Mutex
	facts   defaultsFacts // the files as they were last read whole
	mark    bool
	linked  bool
	linkDir string // the folder of the link the facts are of
	said    string // the last thing the log was told of a file that cannot be read
	lastLog string
}

// machineDefaults is the process's one; nil in a runtime that was not started by main (tests), which then goes by its
// environment alone.
var machineDefaults atomic.Pointer[hubDefaults]

func newHubDefaults(dataDir string, files []string, lookup func(string) (string, bool)) *hubDefaults {
	h := &hubDefaults{dataDir: dataDir, files: files, lines: map[string]string{}, opted: map[string]bool{}}
	get := func(k string) string { v, _ := lookup(k); return strings.TrimSpace(v) }
	if v := get(defaultsLines[hubproto.DefaultSafe]); v != "" {
		h.lines[hubproto.DefaultSafe] = strings.ToLower(v)
	}
	for _, key := range []string{hubproto.DefaultMemory, hubproto.DefaultMessages} {
		if get(defaultsLines[key]) != "" {
			h.lines[key] = hubproto.ValueOn
		}
	}
	// This one pins the switch by being there, empty too (profile_sync.go).
	if v, ok := lookup(defaultsLines[hubproto.DefaultProfile]); ok {
		h.lines[hubproto.DefaultProfile] = hubproto.ValueOff
		if strings.EqualFold(strings.TrimSpace(v), "hub") {
			h.lines[hubproto.DefaultProfile] = hubproto.ValueOn
		}
	}
	for key, name := range observeLines {
		h.opted[key] = get(name) == "on"
	}
	var bad []string
	h.refuses, bad = parseRefuses(get(hubDefaultsEnv))
	if len(bad) > 0 {
		agent.Log("warn", hubDefaultsEnv+": not understood, so all of the installation's defaults are refused; write off, or a list like -messages,-memory",
			agent.F{K: "words", V: strings.Join(bad, ", ")})
	}
	return h
}

// parseRefuses reads RUNTIME_HUB_DEFAULTS. A word it does not know refuses everything: the operator meant to refuse
// something, and what it was cannot be guessed.
func parseRefuses(v string) (keys, bad []string) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "on":
		return []string{}, nil
	case "off":
		return slices.Clone(hubproto.MachineDefaultKeys), nil
	}
	keys = []string{}
	for _, w := range strings.Split(v, ",") {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" {
			continue
		}
		key, minus := strings.CutPrefix(w, "-")
		if !minus || !slices.Contains(hubproto.MachineDefaultKeys, key) {
			bad = append(bad, w)
			continue
		}
		keys = append(keys, key)
	}
	if len(bad) > 0 {
		return slices.Clone(hubproto.MachineDefaultKeys), bad
	}
	return keys, nil
}

// readFacts reads the link's files. A file that is there and cannot be read leaves what it said before: a damaged file is
// not a word to change where the secrets go.
func (h *hubDefaults) readFacts() {
	var problems []string
	var machine *agent.MachineFile
	file, broken := "", false
	for _, f := range h.files {
		m, err := agent.LoadMachine(f)
		if err == nil {
			machine, file = m, f
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			problems, broken = append(problems, err.Error()), true
			break
		}
	}
	switch {
	case broken:
	case machine == nil:
		h.linked, h.mark = false, false
		h.facts.Block, h.facts.Allow, h.facts.Observe = nil, nil, false
	default:
		h.linked, h.mark = true, machine.HubDefaults
		// The agent keeps its own link's files in the data folder and an observe link's beside its machine.json.
		dir := h.dataDir
		if h.facts.Observe = file != h.files[0]; h.facts.Observe {
			dir = filepath.Dir(file)
		}
		h.linkDir = dir
		var list struct {
			Installation *hubproto.InstallationBlock `json:"installation"`
		}
		switch err := readJSONFile(filepath.Join(dir, "environment.json"), &list); {
		case errors.Is(err, os.ErrNotExist):
			h.facts.Block = nil
		case err != nil:
			problems = append(problems, "environment.json: "+err.Error())
		case list.Installation.Validate() != nil:
			problems = append(problems, "environment.json: "+list.Installation.Validate().Error())
		default:
			h.facts.Block = list.Installation
		}
		var allow hubproto.EnvAllow
		switch err := readJSONFile(filepath.Join(dir, hubproto.EnvAllowFile), &allow); {
		case errors.Is(err, os.ErrNotExist):
			h.facts.Allow = nil
		case err != nil:
			problems = append(problems, hubproto.EnvAllowFile+": "+err.Error())
		default:
			h.facts.Allow = &allow
		}
	}
	if said := strings.Join(problems, "; "); said != h.said {
		h.said = said
		if said != "" {
			agent.Log("warn", "installation defaults: a file cannot be read, what it said before stays in force", agent.F{K: "error", V: said})
		}
	}
}

func readJSONFile(path string, out any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// apply reads the files and puts what follows in force; it says whether anything changed.
func (h *hubDefaults) apply() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	templates := templatesOf(h.facts.Block)
	h.readFacts()
	h.giveChecks()
	if next := templatesOf(h.facts.Block); !sameJSONValue(templates, next) {
		takeTemplates(h.facts.Block)
	}
	f := h.facts
	f.Lines, f.Refuses, f.Opted, f.Mark, f.Person = h.lines, h.refuses, h.opted, h.mark, map[string]string{}
	if v, ok := personProfile(h.dataDir); ok {
		f.Person[hubproto.DefaultProfile] = v
	}
	if v, ok := personSafe(h.dataDir); ok {
		f.Person[hubproto.DefaultSafe] = v
	}
	next := &defaultsState{Linked: h.linked, New: h.mark, Refuses: h.refuses}
	if f.Block != nil {
		next.Source, next.Hash, next.NeedsSetup = f.Block.Source, f.Block.DocumentHash, f.Block.NeedsSetup
	}
	if f.Allow != nil {
		next.PolicyFile = f.Allow.PolicyFile
		next.SetupOff = len(next.NeedsSetup) > 0 && !f.Allow.Setup
		next.SetupUnset = next.SetupOff && slices.Contains(f.Allow.Unmentioned, hubproto.PolicyKeySetup)
	}
	for _, key := range hubproto.MachineDefaultKeys {
		next.Settings = append(next.Settings, f.decide(key))
	}
	old := h.state.Load()
	if old != nil && sameJSONValue(old, next) {
		return false
	}
	h.state.Store(next)
	h.log(next)
	if h.follow != nil {
		h.follow()
	}
	return true
}

// log says what the machine took from the installation, once per change; a machine that took nothing says nothing.
func (h *hubDefaults) log(s *defaultsState) {
	var took []string
	for _, v := range s.Settings {
		if v.Applied && v.Value != builtinValue(v.Key) {
			took = append(took, v.Key+"="+v.Value)
		}
	}
	line := strings.Join(took, " ")
	if line == h.lastLog {
		return
	}
	h.lastLog = line
	if line == "" {
		line = "none"
	}
	agent.Log("info", "installation defaults in force", agent.F{K: "values", V: line}, agent.F{K: "source", V: s.Source}, agent.F{K: "hash", V: s.Hash})
}

func sameJSONValue(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(x) == string(y)
}

func (h *hubDefaults) watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.apply()
		}
	}
}

// startHubDefaults puts the installation's defaults in force before the routes are built, and follows them.
func startHubDefaults(ctx context.Context, dataDir string) {
	h := newHubDefaults(dataDir, machineFiles(dataDir), os.LookupEnv)
	h.apply()
	h.follow = followDefaults // the safes made from here on read the state themselves
	machineDefaults.Store(h)
	go h.watch(ctx, hubDefaultsEvery)
}

// followDefaults puts a change in force in what already runs.
func followDefaults() {
	followSafes()
	if m := memorySync.Load(); m != nil {
		m.soon()
	}
}

// setting is one of the settings now; the zero one (not applied) without a watcher.
func (h *hubDefaults) setting(key string) machineSetting {
	if h == nil {
		return machineSetting{Key: key}
	}
	return h.state.Load().of(key)
}

// took says that a setting is on by the installation's word.
func (h *hubDefaults) took(key string) bool {
	s := h.setting(key)
	return s.Applied && (s.Value == hubproto.ValueOn || s.Value == hubproto.ValueHub)
}

// defaultsOf is the watcher of the data folder; a runtime without one reads the files once.
func defaultsOf(dataDir string) *hubDefaults {
	h := machineDefaults.Load()
	if h == nil {
		h = newHubDefaults(dataDir, machineFiles(dataDir), os.LookupEnv)
		h.apply()
	}
	return h
}

// defaultsNow is the state for the checks.
func defaultsNow(dataDir string) *defaultsState { return defaultsOf(dataDir).state.Load() }
