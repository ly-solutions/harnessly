package main

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/ly-solutions/harnessly/internal/envsetup"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// The installation's own machine checks, and its words for the built-in ones (docs/hub/installation.md, «Checks of
// your own»). They come with the environment list under the policy `setup`; the scripts are run by internal/envsetup.
// The page names a check by its id and never sends a script.

// sourceInstallation marks a check of the installation's own: «Fix all» leaves it to its own button.
const sourceInstallation = "installation"

// checkTexts are the installation's words in both languages; the page takes its own and falls back to the other.
type checkTexts struct {
	Title       hubproto.Text `json:"title,omitzero"`
	Description hubproto.Text `json:"description,omitzero"`
	Button      hubproto.Text `json:"button,omitzero"`
}

var (
	customChecksMu  sync.Mutex
	customChecksAll = map[string]*envsetup.Checks{}
)

// customChecksFor is the process's one runner of the checks of a data folder.
func customChecksFor(d deps) *envsetup.Checks {
	customChecksMu.Lock()
	defer customChecksMu.Unlock()
	if c := customChecksAll[d.DataDir]; c != nil {
		return c
	}
	c := envsetup.NewChecks(d.Home, safeSecrets{safeFor(d)}, setupLog)
	c.Off = os.Getenv("RUNTIME_ENV_SETUP") == "off" || d.Home == ""
	customChecksAll[d.DataDir] = c
	return c
}

func checksOfBlock(block *hubproto.InstallationBlock) []hubproto.InstallationCheck {
	if block == nil {
		return nil
	}
	return block.Checks
}

// followChecks gives the runner the checks of the list now and after every change of it, so that they are looked at when
// they arrive and not first when somebody opens the page.
func (h *hubDefaults) followChecks(c *envsetup.Checks) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.checks = c
	h.giveChecks()
}

// giveChecks is called with h.mu held. The same checks given again change nothing.
func (h *hubDefaults) giveChecks() {
	if h.checks == nil {
		return
	}
	hash := ""
	if h.facts.Block != nil {
		hash = h.facts.Block.DocumentHash
	}
	h.checks.Set(h.linkDir, hash, checksOfBlock(h.facts.Block), runtime.GOOS)
}

// block is the installation's part of the list in force.
func (h *hubDefaults) block() *hubproto.InstallationBlock {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.facts.Block
}

// installationChecks puts the installation's checks and words into the machine's checks. The answer is as it was when
// the document has none, or when the policy does not allow them.
type installationChecks struct {
	runner *envsetup.Checks
	list   []hubproto.InstallationCheck
}

func installationChecksOf(d deps) installationChecks {
	h, c := defaultsOf(d.DataDir), customChecksFor(d)
	list := checksOfBlock(h.block())
	h.followChecks(c)
	if len(list) == 0 || !c.Allowed() {
		return installationChecks{}
	}
	return installationChecks{runner: c, list: list}
}

// results starts looking and gives what was seen when it is asked for.
func (v installationChecks) results(ctx context.Context) func() []envsetup.CheckResult {
	if len(v.list) == 0 {
		return func() []envsetup.CheckResult { return nil }
	}
	done := make(chan []envsetup.CheckResult, 1)
	go func() { done <- v.runner.Results(ctx) }()
	return func() []envsetup.CheckResult { return <-done }
}

// merge is the list the page shows: the checks with an order first, then the installation's own, then the built-in ones
// as they always stood.
func (v installationChecks) merge(builtin []machineCheck, own []envsetup.CheckResult) []machineCheck {
	if len(v.list) == 0 {
		return builtin
	}
	type row struct {
		check       machineCheck
		group, rank int
		place       int
	}
	var rows []row
	add := func(c machineCheck, order *int, group, place int) {
		r := row{check: c, group: group, place: place}
		if order != nil {
			r.group, r.rank = 0, *order
		}
		rows = append(rows, r)
	}
	said := func(id string, custom bool) int {
		return slices.IndexFunc(v.list, func(c hubproto.InstallationCheck) bool { return c.ID == id && c.Custom() == custom })
	}
	for _, r := range own {
		if r.State == "" || r.State == envsetup.CheckAbsent {
			continue // not looked at yet, or not for this machine
		}
		add(customCheck(r), r.Check.Order, 1, said(r.Check.ID, true))
	}
	for i, c := range builtin {
		at := said(c.ID, false)
		if at < 0 {
			add(c, nil, 2, i)
			continue
		}
		say := v.list[at]
		if say.Hidden && !hubproto.LastingCheck(c.ID) {
			continue
		}
		c.say(say)
		place := i
		if say.Order != nil {
			place = at
		}
		add(c, say.Order, 2, place)
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		return cmp.Or(cmp.Compare(a.group, b.group), cmp.Compare(a.rank, b.rank), cmp.Compare(a.place, b.place))
	})
	out := make([]machineCheck, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.check)
	}
	return out
}

// say puts the installation's words on a check.
func (c *machineCheck) say(from hubproto.InstallationCheck) {
	c.Description, c.Button = inLocale(from.Description), inLocale(from.Button)
	if t := (checkTexts{Title: from.Title, Description: from.Description, Button: from.Button}); t != (checkTexts{}) {
		c.Texts = &t
	}
}

func inLocale(t hubproto.Text) string { return locale.Pick(t.In("en"), t.In("ru")) }

func customCheck(r envsetup.CheckResult) machineCheck {
	c := machineCheck{ID: hubproto.CustomCheckPrefix + r.Check.ID, OK: r.State == envsetup.CheckOK, Title: inLocale(r.Check.Title), Detail: r.Detail,
		Source: sourceInstallation}
	c.Fixable = !c.OK && r.Check.Fix != nil
	c.say(r.Check)
	return c
}

// fixInstallationCheck runs the fix of one of the installation's checks. explicit is a press of that very button.
func fixInstallationCheck(d deps, id string, explicit bool) (status int, err error) {
	if !explicit {
		return http.StatusBadRequest, errors.New(locale.Pick("A check of the installation is fixed only by its own button",
			"Проверку установки исправляет только её собственная кнопка"))
	}
	h, c := defaultsOf(d.DataDir), customChecksFor(d)
	h.apply() // the script of the list as it is now, not of one that was replaced a moment ago
	h.followChecks(c)
	err = c.Fix(strings.TrimPrefix(id, hubproto.CustomCheckPrefix))
	switch {
	case err == nil:
		return http.StatusOK, nil
	case errors.Is(err, envsetup.ErrNoCheck):
		return http.StatusNotFound, errors.New(locale.Pick("The installation has no such check any more", "В установке больше нет такой проверки"))
	case errors.Is(err, envsetup.ErrNoFix):
		return http.StatusBadRequest, errors.New(locale.Pick("This check has no fix", "У этой проверки нет исправления"))
	case errors.Is(err, envsetup.ErrChecksDenied):
		return http.StatusForbidden, errors.New(locale.Pick("The policy file of this machine does not allow setup", "Файл политики этой машины не разрешает настройку (setup)"))
	case errors.Is(err, envsetup.ErrFixBusy):
		return http.StatusConflict, errors.New(locale.Pick("Another fix or the machine's setup is running: try again when it ends", "Идёт другое исправление или настройка машины: повторите, когда закончится"))
	}
	return http.StatusInternalServerError, err
}

// What became of an entry of the document's checks here: codes `harnessly doctor config checks` has words for. The
// states of the ones that ran are envsetup's.
const (
	checkUnfinished = "unfinished" // it has not finished since the list came or the runtime started
	checkPolicy     = "policy"     // policy.toml does not allow setup
	checkOffHere    = "off"        // RUNTIME_ENV_SETUP=off
	checkWords      = "words"      // a built-in check with other words or another place
	checkHidden     = "hidden"
	checkUnknown    = "unknown" // a built-in id this version does not have
)

// installationCheck is an entry of the document's checks as it is on this machine.
type installationCheck struct {
	ID    string        `json:"id"`
	Title hubproto.Text `json:"title,omitzero"`
	State string        `json:"state"`
	// Detail is what the check said last, masked; At when, in ms.
	Detail  string `json:"detail,omitempty"`
	At      int64  `json:"at,omitempty"`
	Running bool   `json:"running,omitempty"`
	Fix     bool   `json:"fix,omitempty"`
}

// checksHere says what became of the checks, and runs none.
func checksHere(block *hubproto.InstallationBlock, allow *hubproto.EnvAllow, c *envsetup.Checks) []installationCheck {
	var out []installationCheck
	seen := c.Peek()
	for _, say := range checksOfBlock(block) {
		v := installationCheck{ID: say.ID, Title: say.Title, Fix: say.Fix != nil}
		at := slices.IndexFunc(seen, func(r envsetup.CheckResult) bool { return r.Check.ID == say.ID })
		switch {
		case c.Off:
			v.State = checkOffHere
		case allow == nil || !allow.Setup:
			v.State = checkPolicy
		case !say.Custom() && !slices.Contains(hubproto.BuiltinChecks, say.ID):
			v.State = checkUnknown
		case !say.Custom() && say.Hidden && !hubproto.LastingCheck(say.ID):
			v.State = checkHidden
		case !say.Custom():
			v.State = checkWords
		case !say.For(runtime.GOOS):
			v.State = envsetup.CheckAbsent
		case at < 0 || seen[at].State == "":
			v.State = checkUnfinished
		default:
			v.State, v.Detail, v.At, v.Running = seen[at].State, seen[at].Detail, seen[at].At.UnixMilli(), seen[at].Running
		}
		out = append(out, v)
	}
	return out
}
