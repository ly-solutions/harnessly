package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/appstore"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/memsync"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The person's Claude Code memory, the same on all of the person's machines (docs/hub/memory-sync.md). It is there when
// RUNTIME_MEMORY_SYNC_URL names the memory relay of this machine's agent (http://127.0.0.1:<agent port>/memory), or the
// installation turned it on for the machine (hub_defaults.go), and the hub keeps memory (HUB_MEMORY_SYNC=on); the person
// switches it by sync.memory. It syncs
//
//	by itself        at start, every memoryEvery and when a project's folder is added: the projects of this machine
//	                 that have notes, here or in the hub
//	after a turn     of Claude, memoryAfterTurn later, the project of its folder if its notes changed
//	before a start   of a Claude conversation, the project of its folder, memorySyncAtStart at most
//	by hand          harnessly memory sync, which works with the switch off too
type memoryService struct {
	followSwitch
	relay               *memoryLink
	syncer              *memsync.Syncer
	lister              memsync.Lister
	claudeDir, home     string
	projects            string
	report, personsFile string
	// localFolders: a folder without a git remote syncs under its path (RUNTIME_MEMORY_LOCAL_FOLDERS=on).
	localFolders bool
	// owner asks the hub whose machine this is; nil where there is no safe of a hub to ask.
	owner func(ctx context.Context) (secrets.Owner, error)
	wait  time.Duration
	wake  chan struct{}

	// rounds lets one round go at a time, owners one look at the owner.
	rounds, owners chan struct{}

	mu sync.Mutex
	// folders are the projects of harnessly's own registry as it was heard last, seen what each memory folder held at
	// its last whole sync, timers the syncs a turn's end asked for.
	folders map[string]bool
	seen    map[string]memorySeen
	timers  map[string]*time.Timer
	person  string
	asked   time.Time
	st      memoryState
}

type memorySeen struct {
	mark    string
	updated int64
}

// memoryState is what the rounds know.
type memoryState struct {
	err   error
	at    time.Time
	older bool
	// missing are the projects the hub has notes of and this machine no folder.
	missing []hubproto.MemoryProject
}

// memorySync is the service when memory sync is on; the launcher reads it before each start.
var memorySync atomic.Pointer[memoryService]

const (
	memorySyncAtStart = 5 * time.Second
	memoryEvery       = 10 * time.Minute
	// memoryEveryOlder is for a hub that does not name its projects: every one is pulled whole.
	memoryEveryOlder = 30 * time.Minute
	memoryRetry      = 5 * time.Second
	memoryAfterTurn  = 30 * time.Second
	memoryCall       = 2 * time.Minute
	// memoryOwnerFor is how long the hub's word on the owner is good.
	memoryOwnerFor = time.Minute
	// memoryFailures in a row end a round: the hub is away or asked for a pause.
	memoryFailures = 3
)

var (
	memoriesMu sync.Mutex
	memories   = map[string]*memoryService{}
)

// memoryFor is the process's one service of a data folder; nil where memory does not sync.
func memoryFor(d deps) *memoryService {
	memoriesMu.Lock()
	defer memoriesMu.Unlock()
	if m, ok := memories[d.DataDir]; ok {
		return m
	}
	m := newMemoryService(d)
	if m != nil {
		memories[d.DataDir] = m
	}
	return m
}

func newMemoryService(d deps) *memoryService {
	line := strings.TrimSpace(os.Getenv("RUNTIME_MEMORY_SYNC_URL"))
	if len(d.Secret) == 0 || line == "" && machineDefaults.Load() == nil {
		return nil
	}
	client := &memoryLink{line: line, dataDir: d.DataDir, secret: d.Secret, now: time.Now}
	claudeDir := env("CLAUDE_CONFIG_DIR", filepath.Join(d.Home, ".claude"))
	m := &memoryService{
		followSwitch: followSwitch{dataDir: d.DataDir, file: "memory-sync-switch", locked: client.locked},
		relay:        client,
		syncer:       &memsync.Syncer{Client: client, Refuse: refuseSignIn}, lister: client,
		claudeDir: claudeDir, home: d.Home, projects: filepath.Join(claudeDir, "projects"),
		report:      filepath.Join(d.DataDir, "v2", "memory-sync.json"),
		personsFile: filepath.Join(d.DataDir, "v2", "memory-person"),

		localFolders: env("RUNTIME_MEMORY_LOCAL_FOLDERS", "") == "on",
		wait:         memoryAfterTurn,
		wake:         make(chan struct{}, 1), rounds: make(chan struct{}, 1), owners: make(chan struct{}, 1),
		seen: map[string]memorySeen{}, timers: map[string]*time.Timer{},
	}
	if d.CLI != nil {
		who := agent.LocalSafe{DataDir: d.DataDir, TokenHeader: os.Getenv("RUNTIME_AGENT_TOKEN_HEADER")}.Who
		m.owner = func(ctx context.Context) (secrets.Owner, error) {
			if safeFor(d).at().Mode != safeModeHub {
				return secrets.Owner{}, secrets.ErrWhoUnknown
			}
			return who(ctx)
		}
	}
	return m
}

// served says whether there is a relay to sync through here now.
func (m *memoryService) served() bool { return m != nil && m.relay.url() != "" }

// wanted says whether the memory follows the person here: there is a relay, and nobody switched it off.
func (m *memoryService) wanted() bool { return m.served() && m.followSwitch.on() }

// on says whether it syncs by itself now: a hub that turned out to keep none is left alone for a while.
func (m *memoryService) on() bool { return m.wanted() && !m.relay.paused() }

// memoryLink is the client of the memory relay. The machine's line names the address for good; the installation's default
// means the agent of this machine, whose port may change, and a hub that turned out to keep no memory is left alone for a
// while instead of being asked before every conversation.
type memoryLink struct {
	line, dataDir string
	secret        []byte
	now           func() time.Time
	until         atomic.Int64 // unix ms until which the hub is taken to keep none
}

func (r *memoryLink) url() string {
	switch {
	case r.line != "":
		return r.line
	case !machineDefaults.Load().took(hubproto.DefaultMemory):
		return ""
	}
	return agent.LocalURL(r.dataDir, "/memory")
}

func (r *memoryLink) paused() bool { return r.now().UnixMilli() < r.until.Load() }

// locked: the installation turned memory on for everybody, so there is nothing to switch.
func (r *memoryLink) locked() bool {
	s := machineDefaults.Load().setting(hubproto.DefaultMemory)
	return r.line == "" && s.Applied && s.Value == hubproto.ValueOn && s.Installation.Locked
}

func (r *memoryLink) client() (*memsync.HTTPClient, error) {
	u := r.url()
	switch {
	case u == "":
		return nil, errors.New("memory sync is off on this machine")
	case r.paused():
		return nil, memsync.ErrNotKept
	}
	return &memsync.HTTPClient{URL: u, Secret: r.secret}, nil
}

func (r *memoryLink) answered(err error) {
	if r.line == "" && errors.Is(err, memsync.ErrNotKept) {
		r.until.Store(r.now().Add(notServedFor).UnixMilli())
	}
}

func (r *memoryLink) Projects(ctx context.Context, person string) ([]hubproto.MemoryProject, error) {
	c, err := r.client()
	if err != nil {
		return nil, err
	}
	return c.Projects(ctx, person)
}

func (r *memoryLink) Pull(ctx context.Context, person string, projects []string) ([]hubproto.MemoryNote, error) {
	c, err := r.client()
	if err != nil {
		return nil, err
	}
	notes, err := c.Pull(ctx, person, projects)
	r.answered(err)
	return notes, err
}

func (r *memoryLink) Put(ctx context.Context, put hubproto.MemoryPut) (hubproto.MemoryPutResult, error) {
	c, err := r.client()
	if err != nil {
		return hubproto.MemoryPutResult{}, err
	}
	res, err := c.Put(ctx, put)
	r.answered(err)
	return res, err
}

// refuseSignIn keeps a note with the token of a Claude subscription on its machine.
func refuseSignIn(body string) error {
	for _, word := range strings.FieldsFunc(body, func(r rune) bool {
		return r <= ' ' || strings.ContainsRune("\"'`=:,;()[]{}<>|", r)
	}) {
		if agents.ClaudeSubscriptionToken(word) {
			return errors.New("it has the token of a Claude subscription, which never leaves its machine")
		}
	}
	return nil
}

func (m *memoryService) save(rep memsync.Report) {
	raw, _ := json.MarshalIndent(rep, "", "  ")
	_ = appstore.WriteFileAtomic(m.report, raw)
}

func (m *memoryService) last() *memsync.Report {
	raw, err := os.ReadFile(m.report)
	if err != nil {
		return nil
	}
	var rep memsync.Report
	if json.Unmarshal(raw, &rep) != nil {
		return nil
	}
	return &rep
}

// take waits for a turn at one of the service's gates until ctx ends.
func take(ctx context.Context, gate chan struct{}) (func(), error) {
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// whose is the hub's tag of the machine's owner. "" where nothing can say it — this machine keeps its secrets itself,
// the hub has no safe or is of before — and then memory syncs as it did before the tag. When the machine became
// somebody else's, the notes in it are marked as the previous owner's first. A minute may pass before a change of the
// owner is seen here, so every request says whom it is for, and the hub refuses one that is for the owner before.
func (m *memoryService) whose(ctx context.Context) (string, error) {
	if m.owner == nil {
		return "", nil
	}
	leave, err := take(ctx, m.owners)
	if err != nil {
		return "", err
	}
	defer leave()
	m.mu.Lock()
	person, fresh := m.person, !m.asked.IsZero() && time.Since(m.asked) < memoryOwnerFor
	m.mu.Unlock()
	if fresh {
		return person, nil
	}
	o, err := m.owner(ctx)
	switch {
	case errors.Is(err, secrets.ErrWhoUnknown) || agent.SafeCode(err) == agent.SafeNotEnabled:
		o = secrets.Owner{}
	case err != nil:
		return "", fmt.Errorf("the hub did not say whose machine this is: %w", err)
	}
	if o.Person != "" {
		raw, err := os.ReadFile(m.personsFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if was := strings.TrimSpace(string(raw)); was != o.Person {
			if was != "" || o.Handed {
				if err := m.syncer.Disown(ctx, m.projects, o.Person); err != nil {
					return "", err
				}
			}
			if err := appstore.WriteFileAtomic(m.personsFile, []byte(o.Person+"\n")); err != nil {
				return "", err
			}
		}
	}
	m.mu.Lock()
	m.person, m.asked = o.Person, time.Now()
	m.mu.Unlock()
	return o.Person, nil
}

// askAgain drops the hub's word on the owner after a sync that failed: the hub may have refused it because the machine
// is another's by now.
func (m *memoryService) askAgain() {
	m.mu.Lock()
	m.asked = time.Time{}
	m.mu.Unlock()
}

// oneFolder says whether Claude keeps the memory of all projects in one folder (autoMemoryDirectory): whose notes they
// are cannot be told, so none sync by themselves.
func (m *memoryService) oneFolder() bool { return memsync.AutoMemoryDir(m.claudeDir, m.home) != "" }

func (m *memoryService) projectIn(ctx context.Context, cwd string) (memsync.Project, bool) {
	id := memsync.FolderID(ctx, cwd, m.localFolders)
	return memsync.Project{ID: id, Dir: memsync.MemoryDir(m.projects, cwd)}, id != ""
}

func failedReport(err error) memsync.Report {
	rep := memsync.NewReport(time.Now())
	rep.Errors = append(rep.Errors, err.Error())
	return rep
}

// byHand syncs the project in cwd, or every project synced before when cwd is "". Asked for in a folder, it takes the
// notes a previous owner left there too.
func (m *memoryService) byHand(ctx context.Context, cwd string) memsync.Report {
	person, err := m.whose(ctx)
	if err != nil {
		return failedReport(err)
	}
	projects := memsync.Known(m.projects)
	if cwd != "" {
		projects = nil
		if p, ok := m.projectIn(ctx, cwd); ok {
			projects = append(projects, p)
		}
	}
	rep := memsync.NewReport(time.Now())
	for len(projects) > 0 {
		n := min(len(projects), hubproto.MemoryMaxProjects)
		rep.Add(m.syncer.SyncFor(ctx, projects[:n], memsync.For{Person: person, Claim: cwd != ""}))
		projects = projects[n:]
	}
	if rep.Err() != nil {
		m.askAgain()
	}
	m.save(rep)
	m.soon()
	return rep
}

// syncFolder syncs the project of one folder by itself; with changed only if its notes did since the last sync.
func (m *memoryService) syncFolder(ctx context.Context, cwd string, changed bool) memsync.Report {
	none := memsync.NewReport(time.Now())
	if !m.on() || m.oneFolder() {
		return none
	}
	p, ok := m.projectIn(ctx, cwd)
	if !ok {
		return none
	}
	if notes, mark := memsync.Look(p.Dir); changed {
		m.mu.Lock()
		was, known := m.seen[p.Dir]
		m.mu.Unlock()
		if known && was.mark == mark || !known && notes == 0 {
			return none
		}
	}
	person, err := m.whose(ctx)
	if err != nil {
		return failedReport(err)
	}
	rep := m.syncer.SyncFor(ctx, []memsync.Project{p}, memsync.For{Person: person})
	if rep.Err() != nil {
		m.askAgain()
	} else if len(rep.Held) == 0 {
		// What the hub changed meanwhile the next round sees by its time.
		_, mark := memsync.Look(p.Dir)
		m.mu.Lock()
		m.seen[p.Dir] = memorySeen{mark: mark, updated: -1}
		m.st.at = time.Now()
		m.mu.Unlock()
	}
	if busyReport(rep) || m.last() == nil {
		m.save(rep)
	}
	return rep
}

func busyReport(r memsync.Report) bool {
	return len(r.Pulled)+len(r.Pushed)+len(r.Deleted)+len(r.Conflicts)+len(r.Errors) > 0
}

// candidates are the projects of this machine that may sync: the ones that did, the folders of harnessly's own
// registry, and, where folders sync under their path, the ones the hub names that are here.
func (m *memoryService) candidates(ctx context.Context, listed []hubproto.MemoryProject) []memsync.Project {
	out := memsync.Known(m.projects)
	have := map[string]bool{}
	for _, p := range out {
		have[p.Dir] = true
	}
	add := func(cwd, id string) {
		if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
			return
		}
		if p, ok := m.projectIn(ctx, cwd); ok && !have[p.Dir] && (id == "" || id == p.ID) {
			have[p.Dir] = true
			out = append(out, p)
		}
	}
	m.mu.Lock()
	folders := make([]string, 0, len(m.folders))
	for f := range m.folders {
		folders = append(folders, f)
	}
	m.mu.Unlock()
	slices.Sort(folders)
	for _, f := range folders {
		add(f, "")
	}
	if m.localFolders {
		for _, p := range listed {
			if path, ok := strings.CutPrefix(p.ID, "dir:"); ok && filepath.IsAbs(path) {
				add(path, p.ID)
			}
		}
	}
	return out
}

// round syncs what changed since the last one, one project a call.
func (m *memoryService) round(ctx context.Context) error {
	leave, err := take(ctx, m.rounds)
	if err != nil {
		return err
	}
	defer leave()
	if !m.on() || m.oneFolder() {
		return nil
	}
	missing, older, rep, err := m.walk(ctx)
	if err != nil {
		m.askAgain()
	}
	m.mu.Lock()
	was := m.st.err
	m.st.err = err
	if err == nil {
		m.st.at, m.st.older, m.st.missing = time.Now(), older, missing
	}
	m.mu.Unlock()
	switch {
	case err != nil && (was == nil || was.Error() != err.Error()):
		coreLog("warn", "memory: not synced", "error", err.Error())
	case err == nil && was != nil:
		coreLog("info", "memory: synced again")
	}
	if busyReport(rep) || err == nil && m.last() == nil {
		m.save(rep)
	}
	return err
}

func (m *memoryService) walk(ctx context.Context) (missing []hubproto.MemoryProject, older bool, rep memsync.Report, err error) {
	rep = memsync.NewReport(time.Now())
	person, err := m.whose(ctx)
	if err != nil {
		return nil, false, rep, err
	}
	listed, err := m.lister.Projects(ctx, person)
	if older = errors.Is(err, memsync.ErrNoList); err != nil && !older {
		return nil, false, rep, err
	}
	// A hub of before is no failure: the projects of this machine are pulled one by one.
	err = nil
	hub := map[string]hubproto.MemoryProject{}
	for _, p := range listed {
		hub[p.ID] = p
	}
	// A list cut at its end says nothing of a project it does not name.
	cut := len(listed) >= hubproto.MemoryMaxListed
	groups, order := map[string][]memsync.Project{}, []string{}
	for _, p := range m.candidates(ctx, listed) {
		if groups[p.ID] == nil {
			order = append(order, p.ID)
		}
		groups[p.ID] = append(groups[p.ID], p)
	}
	for _, p := range listed {
		if groups[p.ID] == nil && p.Notes > 0 {
			missing = append(missing, p)
		}
	}
	failures, called := 0, false
	for _, id := range order {
		if !m.on() {
			break
		}
		there := hub[id]
		marks := map[string]string{}
		notes, same := 0, !older
		m.mu.Lock()
		for _, p := range groups[id] {
			n, mark := memsync.Look(p.Dir)
			marks[p.Dir], notes = mark, notes+n
			was, ok := m.seen[p.Dir]
			same = same && ok && was.mark == mark && was.updated == there.UpdatedAt
		}
		m.mu.Unlock()
		if same || !older && !cut && there.Notes == 0 && notes == 0 {
			continue
		}
		one := m.syncer.SyncFor(ctx, groups[id], memsync.For{Person: person})
		called = called || one.Projects > 0
		rep.Add(one)
		if e := one.Err(); e != nil {
			err = e
			if failures++; failures == memoryFailures || ctx.Err() != nil || errors.Is(e, memsync.ErrNotKept) {
				break
			}
			continue
		}
		failures = 0
		if len(one.Errors) > 0 || len(one.Held) > 0 {
			continue
		}
		m.mu.Lock()
		for dir, mark := range marks {
			m.seen[dir] = memorySeen{mark: mark, updated: there.UpdatedAt}
		}
		m.mu.Unlock()
	}
	if older && !called && err == nil {
		// Nothing was asked for, so nothing told a hub of before from one that keeps no memory.
		if _, e := m.syncer.Client.Pull(ctx, person, []string{}); errors.Is(e, memsync.ErrNotKept) {
			err = e
		}
	}
	return missing, older, rep, err
}

// run is the background loop.
func (m *memoryService) run(ctx context.Context) {
	retry := memoryRetry
	for {
		round, cancel := context.WithTimeout(ctx, memoryEvery)
		err := m.round(round)
		cancel()
		m.mu.Lock()
		older := m.st.older
		m.mu.Unlock()
		next := memoryEvery
		switch {
		case err != nil:
			next, retry = retry, min(2*retry, memoryEvery)
		case older:
			next, retry = memoryEveryOlder, memoryRetry
		default:
			retry = memoryRetry
		}
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-m.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// soon wakes the loop.
func (m *memoryService) soon() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// registry is the list of harnessly's projects after it changed: a new folder is synced at once.
func (m *memoryService) registry(list []wire.Project) {
	folders := make(map[string]bool, len(list))
	for _, p := range list {
		if filepath.IsAbs(p.Path) {
			folders[p.Path] = true
		}
	}
	m.mu.Lock()
	added := false
	for f := range folders {
		added = added || !m.folders[f]
	}
	m.folders = folders
	m.mu.Unlock()
	if added {
		m.soon()
	}
}

// memoryProjects passes the registry of the projects to the service.
func memoryProjects(list []wire.Project) {
	if m := memorySync.Load(); m != nil {
		m.registry(list)
	}
}

// afterTurn syncs a folder's notes a moment after a turn in it ended; turns that end meanwhile are taken with it.
func (m *memoryService) afterTurn(cwd string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.timers[cwd] != nil {
		return
	}
	m.timers[cwd] = time.AfterFunc(m.wait, func() {
		m.mu.Lock()
		delete(m.timers, cwd)
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), memoryCall)
		defer cancel()
		logMemory(cwd, m.syncFolder(ctx, cwd, true))
	})
}

// memoryAfterAgent hears that a turn, or the chat, ended.
func memoryAfterAgent(provider, cwd string) {
	if m := memorySync.Load(); m != nil && provider == agents.Claude && cwd != "" {
		m.afterTurn(cwd)
	}
}

// memoryBeforeAgent is the launcher's BeforeAgent: a Claude conversation starts with its person's memory.
func memoryBeforeAgent(provider, cwd string) {
	m := memorySync.Load()
	if m == nil || provider != agents.Claude || cwd == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), memorySyncAtStart)
	defer cancel()
	logMemory(cwd, m.syncFolder(ctx, cwd, false))
}

func logMemory(cwd string, rep memsync.Report) {
	if len(rep.Errors) > 0 || len(rep.Conflicts) > 0 {
		coreLog("warn", "memory sync", "cwd", cwd, "conflicts", len(rep.Conflicts), "errors", rep.Errors)
	}
}

func (m *memoryService) missing() []hubproto.MemoryProject {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.st.missing)
}

// memoryName is a project as a person knows it.
func memoryName(id string) string {
	_, name, _ := strings.Cut(id, ":")
	return cmp.Or(name, id)
}

// view is the sync as the pages, the settings and the CLI are told it.
func (m *memoryService) view() *syncView {
	m.mu.Lock()
	st, person := m.st, m.person
	m.mu.Unlock()
	out := &syncView{On: m.wanted(), Here: []syncLeft{}, Waiting: []syncLeft{}}
	if !st.at.IsZero() {
		out.At = st.at.UnixMilli()
	}
	if last := m.last(); last != nil && len(last.Errors) == 0 {
		out.At = max(out.At, last.At.UnixMilli())
	}
	for _, p := range memsync.Known(m.projects) {
		for _, k := range memsync.Unmerged(p) {
			out.Here = append(out.Here, syncLeft{ID: p.ID + " " + k.Name, Name: memoryName(p.ID) + " " + k.Name, Reason: "conflict",
				Message: locale.Pick("It was changed on two machines. The other version is in "+k.Copy+" beside it: merge them and delete that copy.",
					"Её изменили на двух машинах. Другая версия лежит рядом, в "+k.Copy+": объедините их и удалите эту копию.")})
		}
		if memsync.Held(p.Dir, person) {
			out.Here = append(out.Here, syncLeft{ID: p.ID, Name: memoryName(p.ID), Reason: "previous-owner",
				Message: locale.Pick("Its notes are of the machine's previous owner. To take them into your memory, run harnessly memory sync in its folder.",
					"Его заметки остались от прежнего владельца машины. Чтобы взять их в свою память, запустите harnessly memory sync в его папке.")})
		}
	}
	switch {
	case !out.On:
		out.State, out.Message = syncOff, locale.Pick("Off: notes sync only by harnessly memory sync.", "Выключена: заметки синхронизирует только harnessly memory sync.")
		return out
	case m.oneFolder():
		out.State, out.Message = syncIdle, locale.Pick("Claude keeps the notes of all projects in one folder here (autoMemoryDirectory in its settings.json), so they do not sync by themselves.",
			"Claude здесь держит заметки всех проектов в одной папке (autoMemoryDirectory в его settings.json), поэтому сами они не синхронизируются.")
		return out
	}
	for _, p := range st.missing {
		out.Waiting = append(out.Waiting, syncLeft{ID: p.ID, Name: memoryName(p.ID), Reason: "no-folder",
			Message: locale.Pick(fmt.Sprintf("Notes in the hub: %d. They come once the project's folder is on this machine and in harnessly.", p.Notes),
				fmt.Sprintf("Заметок в хабе: %d. Они придут, когда папка проекта появится на этой машине и в harnessly.", p.Notes))})
	}
	switch {
	case st.err != nil:
		out.State, out.Message = memoryWords(st.err)
	case st.at.IsZero():
		out.State, out.Message = syncStarting, locale.Pick("Waiting for the hub: the first sync is on its way.", "Ждёт хаб: идёт первая синхронизация.")
	case st.older:
		out.State, out.Message = syncOlder, locale.Pick("The hub or the agent of this machine is of an earlier version and does not name your projects: the notes come for the projects whose folder is here.",
			"Хаб или агент этой машины более ранней версии и не называет ваши проекты: заметки приходят для проектов, чья папка есть здесь.")
	default:
		out.State, out.Message = syncOK, locale.Pick("On: the notes of your projects are the same on all your machines.", "Включена: заметки ваших проектов одинаковы на всех ваших машинах.")
	}
	return out
}

// memoryWords is what a round that did not go through means.
func memoryWords(err error) (state, message string) {
	var said *memsync.StatusError
	switch {
	case errors.Is(err, memsync.ErrNotKept):
		return syncRefusal, locale.Pick("The hub does not keep memory (HUB_MEMORY_SYNC is off there).", "Хаб не хранит память (на нём выключено HUB_MEMORY_SYNC).")
	case secrets.ReasonOf(err) != secrets.ReasonFailed:
		return hubSyncWords(err, "")
	case errors.As(err, &said) && said.Code == http.StatusServiceUnavailable:
		return syncRefusal, locale.Pick("The agent of this machine does not carry memory: the kill switch is on, the machine is in no hub, or its link only watches (AGENT_HUB_MEMORY).",
			"Агент этой машины не передаёт память: включён аварийный выключатель, машина не в хабе или связь только наблюдает (AGENT_HUB_MEMORY).")
	case errors.As(err, &said) && said.Code == http.StatusBadGateway:
		return syncAway, locale.Pick("The hub does not answer or refused: "+said.Text+". It is tried again by itself.", "Хаб не отвечает или отказал: "+said.Text+". Попытка повторится сама.")
	}
	return syncAway, locale.Pick("The hub cannot be reached. The sync goes on by itself once it can.", "До хаба не достучаться. Синхронизация продолжится сама, когда он ответит.")
}

// turn switches the sync; when it goes on, the loop goes at once.
func (m *memoryService) turn(on bool) error {
	if err := m.set(on); err != nil {
		return err
	}
	if on {
		m.soon()
	}
	return nil
}

// memorySyncItem is the settings key sync.memory.
func memorySyncItem(d deps) settingsctl.Item {
	m := memoryFor(d)
	return settingsctl.Item{Key: "sync.memory", Section: locale.Pick("Machines", "Машины"), Kind: settingsctl.KindBool,
		Title: locale.Pick("Claude's memory on all my machines", "Память Claude на всех моих машинах"),
		Description: locale.Pick("The notes Claude keeps for a project are the same on every machine of yours that has the project. Off, they sync only by harnessly memory sync.",
			"Заметки, которые Claude ведёт о проекте, одинаковы на всех ваших машинах, где есть этот проект. Если выключить, их синхронизирует только harnessly memory sync."),
		Shown: m.served,
		State: func() []string {
			if !m.served() {
				return nil
			}
			return m.view().lines()
		},
		Get: func() (string, error) { return boolOnOff(m.wanted()), nil },
		Set: func(v string) error {
			if !m.served() {
				return &settingsctl.Said{Message: locale.Pick("Memory does not sync on this machine (RUNTIME_MEMORY_SYNC_URL is not set).", "Память на этой машине не синхронизируется (не задан RUNTIME_MEMORY_SYNC_URL).")}
			}
			return m.turn(strings.TrimSpace(v) == settingsctl.On)
		},
	}
}
