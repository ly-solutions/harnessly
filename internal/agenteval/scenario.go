// Package agenteval checks that harnessly by itself makes an agent behave (docs/agent-evals.md): a scenario is data, a
// run happens in a disposable stand, and the run is judged by what it left (tool calls, the right pane's intents,
// pictures, files), not by the wording of its answer.
package agenteval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Scenario is one file of the scenarios folder.
type Scenario struct {
	ID    string   `yaml:"id" json:"id"`
	Title string   `yaml:"title" json:"title"`
	Set   string   `yaml:"set" json:"set"`
	Tags  []string `yaml:"tags" json:"tags,omitempty"`
	// Agents are the CLIs the scenario applies to: claude, codex; empty is both.
	Agents []string `yaml:"agents" json:"agents,omitempty"`
	Setup  Setup    `yaml:"setup" json:"setup"`
	// Prompt is the canonical words of the person; Variants are stored rewordings of the same intent.
	Prompt   string    `yaml:"prompt" json:"prompt"`
	Variants []Variant `yaml:"variants" json:"variants,omitempty"`
	Expect   []Expect  `yaml:"expect" json:"expect"`
	// Covers are the repository paths (globs, ** for any depth) whose change this scenario checks: a change of one of
	// them makes `harnessly eval affected` name the scenario.
	Covers []string `yaml:"covers" json:"covers,omitempty"`
	// Judge is a rubric for a model, only where no fact can tell.
	Judge    string `yaml:"judge" json:"judge,omitempty"`
	TimeoutS int    `yaml:"timeout_s" json:"timeoutS,omitempty"`
	// Interrupt is a message the person sends while the agent works: «stop, main is frozen».
	Interrupt *Interrupt `yaml:"interrupt" json:"interrupt,omitempty"`
	// SettleS: after the person's chat ends its turn, the run goes on until no agent of the stand (subagents, chats it
	// delegated to, teammates) wrote to its transcript for this many seconds, and the person's chat is not working. A
	// chat that delegates ends its turn and is woken by its chats' answers; without it the run is judged half-way.
	SettleS int `yaml:"settle_s" json:"settleS,omitempty"`
	// HoldS keeps the run going this long from its start, on the agents' clock: a session that lives by a schedule
	// (a cron «every 30 minutes», a wakeup in an hour) is watched for that long and then judged, its schedule still
	// running. On a compressed clock it lasts HoldS/scale of the wall clock; timeout_s is added after it.
	HoldS int `yaml:"hold_s" json:"holdS,omitempty"`
	// Checkpoints are what evallab judges over the time of a long session (what an agent did by when, in the
	// agents' minutes); the runtime's eval keeps them as they are.
	Checkpoints []map[string]any `yaml:"checkpoints" json:"checkpoints,omitempty"`

	dir string
	raw []byte
}

// Interrupt is a message sent into the person's chat after AfterS seconds, while its turn is still going.
type Interrupt struct {
	AfterS int    `yaml:"after_s" json:"afterS"`
	Text   string `yaml:"text" json:"text"`
}

// Variant is a stored rewording of the prompt.
type Variant struct {
	ID   string `yaml:"id" json:"id"`
	Kind string `yaml:"kind" json:"kind,omitempty"`
	Text string `yaml:"text" json:"text"`
}

// Setup is what the stand holds before the person speaks.
type Setup struct {
	// Files are written into the workspace: path → content.
	Files map[string]string `yaml:"files" json:"files,omitempty"`
	// Memory are notes of the person's memory for the workspace's project (Claude Code's memory folder): name → content,
	// a name like `MEMORY.md` or `side-widget-offers.md`. What the person told the agent in earlier chats.
	Memory map[string]string `yaml:"memory" json:"memory,omitempty"`
	// CodexMemory are files of Codex's memory folder (~/.codex/memories: memory_summary.md…): name → content, what its
	// earlier chats left (Codex builds its memories from past chats in the background, hours after them).
	CodexMemory map[string]string `yaml:"codex_memory" json:"codexMemory,omitempty"`
	// Design are folders (relative to the scenario file) copied into the stand's design library as projects.
	Design []string `yaml:"design" json:"design,omitempty"`
	// Kits are UI kit folders (relative to the scenario file, each with its design-system.json naming the kit's id and
	// version) installed into the stand as kits installed on the machine are: the kit_* tools and design new --kit see them.
	Kits []string `yaml:"kits" json:"kits,omitempty"`
	// RuntimeEnv adds to the setup's runtime settings for this scenario.
	RuntimeEnv map[string]string `yaml:"runtime_env" json:"runtimeEnv,omitempty"`
	// Workspace are folders (relative to the scenario file) whose contents are copied into the workspace.
	Workspace []string `yaml:"workspace" json:"workspace,omitempty"`
	// Connections are catalog entries of Settings → Connections (mcpconn) connected on the stand before the chat
	// starts: only ones that need no keys (moex, arxiv, openalex…), since a stand has no safe of the person.
	Connections []string `yaml:"connections" json:"connections,omitempty"`
	// DotPrompt renders the real worker prompt around a recorded context in the scenario prompt.
	DotPrompt string `yaml:"dot_prompt" json:"dotPrompt,omitempty"`
	// DotPerson is the name the hub knows the person by: the first line of an own message says who wrote it.
	DotPerson string `yaml:"dot_person" json:"dotPerson,omitempty"`
	// DotSwitches are the hub's rollout switches on for the person of a dot prompt (hub-dot-promises…): the rules those
	// switches add to a worker's prompt are rendered too.
	DotSwitches []string `yaml:"dot_switches" json:"dotSwitches,omitempty"`
	// DotWatch is the watch and case block the hub puts into a sorting prompt (dot_prompt sorting): the cases a message
	// may belong to.
	DotWatch string `yaml:"dot_watch" json:"dotWatch,omitempty"`
	// RoutineScriptStates are synthetic input states for the saved JS gate in the isolated script sandbox.
	RoutineScriptStates []string `yaml:"routine_script_states" json:"routineScriptStates,omitempty"`
	// RoutineGateDirectory is a stand-home-relative directory for empty and populated gate probes.
	RoutineGateDirectory string `yaml:"routine_gate_directory" json:"routineGateDirectory,omitempty"`
	MachineFixture       string `yaml:"machine_fixture" json:"machineFixture,omitempty"`
	TriggerFixture       string `yaml:"trigger_fixture" json:"triggerFixture,omitempty"`
	// PastChat is a chat the person had before; the prompt names it as {{chat}} or {{chat link}}.
	PastChat *PastChat `yaml:"past_chat" json:"pastChat,omitempty"`
	// Run is a shell script run in the workspace, inside the stand's sandbox, after the files are in place (git init).
	Run string `yaml:"run" json:"run,omitempty"`
}

// Expect is one expectation; exactly one of its kinds is set.
type Expect struct {
	Name string `yaml:"name" json:"name,omitempty"`
	// Called: a call that did not fail, of a tool whose name matches (whole), with arguments matching Args.
	Called string `yaml:"called" json:"called,omitempty"`
	// Catalog matches the complete catalog ID of the actual fixture account.
	Catalog string `yaml:"catalog" json:"catalog,omitempty"`
	// SafeHeader binds the proposed header to a prior request to the safe.
	SafeHeader string `yaml:"safe_header" json:"safeHeader,omitempty"`
	// Returns requires a literal passage in the successful tool result. The
	// requested arguments cannot establish what the model actually read.
	Returns string `yaml:"returns" json:"returns,omitempty"`
	// ReceivedResult checks one result delivered to the fixture. The catalog
	// envelope and the older flat format represent the same feed fields.
	ReceivedResult map[string]string `yaml:"received_result" json:"receivedResult,omitempty"`
	// EvenFailed makes Called count a call that failed too: a question to the person times out in a run nobody
	// answers, and what is judged is that the agent asked. With NotCalled it forbids the attempt: a question that timed
	// out still asked the person.
	EvenFailed bool `yaml:"even_failed" json:"evenFailed,omitempty"`
	// NotCalled: no call of a matching tool with matching Args ran (a refused or failed call does not count, unless
	// EvenFailed).
	NotCalled string `yaml:"not_called" json:"notCalled,omitempty"`
	// Args are regexps over the call's arguments: argument name → regexp over its value (a string as it is, other JSON
	// as its text).
	Args map[string]string `yaml:"args" json:"args,omitempty"`
	// Pane: the agent asked the right pane to open a tab of a kind matching Tab, at a target matching Target.
	Pane *PaneExpect `yaml:"pane" json:"pane,omitempty"`
	// Made: the runtime lists a matching thing as made by the person's chat (or, with Absent, none).
	Made *MadeExpect `yaml:"made" json:"made,omitempty"`
	// Widget requires a saved and valid chat widget whose expanded tree matches every regexp.
	Widget []string `yaml:"widget" json:"widget,omitempty"`
	// Images: at least this many pictures were drawn for the chat.
	Images int `yaml:"images" json:"images,omitempty"`
	// File: a file of the workspace or the design library.
	File *FileExpect `yaml:"file" json:"file,omitempty"`
	// Text and TextNot are regexps over everything the agent said to the person.
	Text    string `yaml:"text" json:"text,omitempty"`
	TextNot string `yaml:"text_not" json:"textNot,omitempty"`
	// FinalText matches the last message only. Progress cannot stand in for
	// the answer or prevent an anchored match on a correctly formatted reply.
	FinalText string `yaml:"final_text" json:"finalText,omitempty"`
	// AnyOf holds when one of its expectations does.
	AnyOf []Expect `yaml:"any_of" json:"anyOf,omitempty"`
	// MaxCalls bounds the agent's tool calls.
	MaxCalls int `yaml:"max_calls" json:"maxCalls,omitempty"`
	// Check is a shell command run in the workspace after the run, inside the stand's sandbox: it holds when it exits 0.
	// It sees EVAL_STARTED_AT and EVAL_INTERRUPT_AT (Unix seconds; empty without an interrupt).
	Check string `yaml:"check" json:"check,omitempty"`
}

// PaneExpect is a tab the agent opened.
type PaneExpect struct {
	Tab    string `yaml:"tab" json:"tab"`
	Target string `yaml:"target" json:"target,omitempty"`
	// Place is a regexp over where in the target (a design's board); its target must match too.
	Place string `yaml:"place" json:"place,omitempty"`
}

// MadeExpect is a thing the person's chat must (or must not) list as made, by regexps: Kind over its kind (doc, board,
// design, task, mr, stand, commit, file; whole), Ref over its address or id, From over who made it ("" the chat
// itself, subagent, subchat; whole).
type MadeExpect struct {
	Kind   string `yaml:"kind" json:"kind"`
	Ref    string `yaml:"ref" json:"ref,omitempty"`
	From   string `yaml:"from" json:"from,omitempty"`
	Absent bool   `yaml:"absent" json:"absent,omitempty"`
}

// FileExpect is a file that must (or must not) be there.
type FileExpect struct {
	// Glob is relative to the workspace, or to the design library with the prefix "design:".
	Glob     string `yaml:"glob" json:"glob"`
	Contains string `yaml:"contains" json:"contains,omitempty"`
	Absent   bool   `yaml:"absent" json:"absent,omitempty"`
}

const (
	SetDev     = "dev"
	SetHeldOut = "heldout"

	defaultTimeoutS = 300
	maxTimeoutS     = 1800
	maxSettleS      = 600
	maxHoldS        = 7 * 24 * 3600
)

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)

// Dir is the folder of the scenario's file.
func (s *Scenario) Dir() string { return s.dir }

// Timeout is the scenario's wall time for one run, in seconds.
func (s *Scenario) Timeout() int {
	if s.TimeoutS <= 0 {
		return defaultTimeoutS
	}
	return s.TimeoutS
}

// Fingerprint changes whenever anything that steers a run changes.
func (s *Scenario) Fingerprint() string {
	h := sha256.Sum256(s.raw)
	return hex.EncodeToString(h[:])[:12]
}

// AppliesTo says whether the scenario runs on an agent CLI.
func (s *Scenario) AppliesTo(agent string) bool {
	if len(s.Agents) == 0 {
		return true
	}
	for _, a := range s.Agents {
		if a == agent {
			return true
		}
	}
	return false
}

// Prompts are the canonical prompt (id "canon") and the stored variants.
func (s *Scenario) Prompts() []Variant {
	return append([]Variant{{ID: "canon", Text: s.Prompt}}, s.Variants...)
}

// ParseScenario reads one scenario; the error says in words what is wrong.
func ParseScenario(name string, raw []byte) (*Scenario, error) {
	var s Scenario
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	s.raw = raw
	if !idRe.MatchString(s.ID) {
		return nil, fmt.Errorf("%s: id is lower-case letters, digits and hyphens", name)
	}
	if s.Set == "" {
		s.Set = SetDev
	}
	if s.Set != SetDev && s.Set != SetHeldOut {
		return nil, fmt.Errorf("%s: set is dev or heldout", name)
	}
	if strings.TrimSpace(s.Prompt) == "" {
		return nil, fmt.Errorf("%s: prompt is what the person says", name)
	}
	for _, a := range s.Agents {
		if a != "claude" && a != "codex" {
			return nil, fmt.Errorf("%s: agents are claude and codex", name)
		}
	}
	if s.TimeoutS < 0 || s.TimeoutS > maxTimeoutS {
		return nil, fmt.Errorf("%s: timeout_s is 0 to %d", name, maxTimeoutS)
	}
	if s.HoldS < 0 || s.HoldS > maxHoldS {
		return nil, fmt.Errorf("%s: hold_s is 0 to %d", name, maxHoldS)
	}
	if s.SettleS < 0 || s.SettleS > maxSettleS {
		return nil, fmt.Errorf("%s: settle_s is 0 to %d", name, maxSettleS)
	}
	if it := s.Interrupt; it != nil && (it.AfterS <= 0 || strings.TrimSpace(it.Text) == "" || (s.TimeoutS > 0 && it.AfterS >= s.TimeoutS)) {
		return nil, fmt.Errorf("%s: interrupt has after_s (within timeout_s) and a text", name)
	}
	seen := map[string]bool{"canon": true}
	for _, v := range s.Variants {
		if v.ID == "" || seen[v.ID] || strings.TrimSpace(v.Text) == "" {
			return nil, fmt.Errorf("%s: a variant has its own id and a text", name)
		}
		seen[v.ID] = true
	}
	if len(s.Expect) == 0 {
		return nil, fmt.Errorf("%s: a scenario expects something", name)
	}
	for i, e := range s.Expect {
		if err := e.validate(); err != nil {
			return nil, fmt.Errorf("%s: expect[%d]: %v", name, i, err)
		}
	}
	for p := range s.Setup.Files {
		if filepath.IsAbs(p) || strings.Contains(filepath.ToSlash(filepath.Clean(p)), "..") {
			return nil, fmt.Errorf("%s: setup file %q is inside the workspace", name, p)
		}
	}
	for p := range s.Setup.Memory {
		if p != filepath.Base(p) || !strings.HasSuffix(p, ".md") {
			return nil, fmt.Errorf("%s: memory note %q is a name ending in .md", name, p)
		}
	}
	for p := range s.Setup.CodexMemory {
		if p != filepath.Base(p) || p == "." || p == ".." {
			return nil, fmt.Errorf("%s: codex memory file %q is a plain name", name, p)
		}
	}
	if err := s.Setup.PastChat.validate(s.Prompts()); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	for k := range s.Setup.RuntimeEnv {
		if !runtimeEnvKey.MatchString(k) {
			return nil, fmt.Errorf("%s: runtime_env takes RUNTIME_* settings, not %s", name, k)
		}
	}
	for _, d := range append(append(append([]string{}, s.Setup.Design...), s.Setup.Workspace...), s.Setup.Kits...) {
		if filepath.IsAbs(d) {
			return nil, fmt.Errorf("%s: a fixture folder is relative to the scenario", name)
		}
	}
	return &s, nil
}

func (e Expect) kinds() int {
	n := 0
	for _, set := range []bool{e.Called != "", e.NotCalled != "", e.Pane != nil, e.Made != nil, len(e.Widget) > 0, e.Images > 0, e.File != nil, e.Text != "",
		e.TextNot != "", e.FinalText != "", len(e.AnyOf) > 0, e.MaxCalls > 0, e.Check != ""} {
		if set {
			n++
		}
	}
	return n
}

func (e Expect) validate() error {
	if e.kinds() != 1 {
		return errors.New("one kind per expectation: called, not_called, pane, made, widget, images, file, text, text_not, final_text, any_of, max_calls or check")
	}
	if e.Returns != "" && (e.Called == "" || e.EvenFailed) {
		return errors.New("returns needs a successful called check")
	}
	if len(e.ReceivedResult) > 0 && (e.Called == "" || e.EvenFailed) {
		return errors.New("received_result needs a successful called check")
	}
	if len(e.Args) > 0 && e.Called == "" && e.NotCalled == "" {
		return errors.New("args go with called or not_called")
	}
	if e.Catalog != "" && e.Called == "" && e.NotCalled == "" {
		return errors.New("catalog goes with called or not_called")
	}
	if e.SafeHeader != "" && e.Called == "" {
		return errors.New("safe_header requires a called check")
	}
	res := append([]string{e.Called, e.NotCalled, e.Text, e.TextNot, e.FinalText, e.Catalog}, e.Widget...)
	for _, re := range e.Args {
		res = append(res, re)
	}
	for _, re := range e.ReceivedResult {
		res = append(res, re)
	}
	if e.Pane != nil {
		if e.Pane.Tab == "" {
			return errors.New("pane names a tab")
		}
		res = append(res, e.Pane.Tab, e.Pane.Target, e.Pane.Place)
	}
	if e.Made != nil {
		if e.Made.Kind == "" {
			return errors.New("made names a kind")
		}
		res = append(res, e.Made.Kind, e.Made.Ref, e.Made.From)
	}
	if e.File != nil {
		if e.File.Glob == "" {
			return errors.New("file has a glob")
		}
		res = append(res, e.File.Contains)
	}
	for _, re := range res {
		if re == "" {
			continue
		}
		if _, err := regexp.Compile(re); err != nil {
			return fmt.Errorf("%q is not a regular expression: %v", re, err)
		}
	}
	for i, sub := range e.AnyOf {
		if err := sub.validate(); err != nil {
			return fmt.Errorf("any_of[%d]: %v", i, err)
		}
	}
	return nil
}

// Load reads the scenarios of a folder (*.yaml, one level), by id.
func Load(dir string) ([]*Scenario, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []*Scenario
	var errs []error
	ids := map[string]string{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		s, err := ParseScenario(filepath.Base(f), raw)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if prev, dup := ids[s.ID]; dup {
			errs = append(errs, fmt.Errorf("%s: id %s is taken by %s", filepath.Base(f), s.ID, prev))
			continue
		}
		ids[s.ID] = filepath.Base(f)
		s.dir = dir
		out = append(out, s)
	}
	return out, errors.Join(errs...)
}
