package env

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// Caller sends an operation to a machine over its link (link.Registry).
type Caller interface {
	DoInto(ctx context.Context, machineID, op string, params, out any, timeout time.Duration) error
	// OnlineHere are the machines linked to this replica. One linked to another is that replica's to push to: what is
	// held of it here is what it said before it moved.
	OnlineHere() []string
	// Online are the machines linked to any replica.
	Online() []string
}

// MachineItems is the list a machine of a tenant holds: what the layers put in for the machine's team, without the
// personal switches (a machine serves a team, not one person). Sorted as the hash is taken. setup says whether the
// machine has the feature environment.setup: it gets the scripts, with their place in the run (Order), and the
// accesses; a machine without it gets neither, so that the list and its hash are exactly what an older agent
// computes from what it received. owner is the person the machine is theirs (store.Machine.CreatedBy, "" for none): an
// optional group they switched off (or that starts off and they did not switch on) is not on the machine. With a
// person's own layer (FeatureOwn) the list is the owner's: their own items are in it, and what they switched off is not.
// An installation's provider the owner switched off is not on their machines, with that layer or without it.
func MachineItems(w *world, spaceID, teamID, owner string, setup bool, ex Extra) []hubproto.EnvItem {
	person := Person{OrgID: w.org.ID, SpaceID: spaceID, Groups: w.resolverGroups(), GroupOn: w.choicesOf(spaceID, owner)}
	if w.own && owner != "" {
		person.UserID, person.Off = owner, w.offs[spaceID][owner]
	}
	person.Off = w.withProviderOffs(person.Off, owner)
	if teamID != "" {
		person.Teams = []string{teamID}
	}
	eff := w.resolve(person)
	order := scriptOrder(eff)
	out := []hubproto.EnvItem{}
	for _, e := range eff {
		if e.Off {
			continue // a group off for the owner, or (with the own layer) an item they switched off
		}
		src := json.RawMessage(e.Source)
		if e.Kind == hubproto.EnvKindApp {
			src = withInstall(src, w.install)
		}
		if e.Kind == hubproto.EnvKindProvider && !ex.ProvidersV2 {
			src = firstSource(src)
		}
		it := hubproto.EnvItem{ItemID: e.ID, Kind: e.Kind, Name: e.Name, Layer: e.Layer, Pinned: e.Pinned,
			Source: hubproto.CanonicalJSON(src)}
		if setup {
			it.Order = order[e.ID]
		} else if e.Kind == hubproto.EnvKindScript || e.Kind == hubproto.EnvKindAccess {
			continue
		}
		if !ex.Claude && hubproto.IsClaudeKind(e.Kind) {
			continue
		}
		if !ex.Apps && e.Kind == hubproto.EnvKindApp {
			continue
		}
		if !ex.Packs && e.Kind == hubproto.EnvKindPack {
			continue
		}
		if !ex.Providers && e.Kind == hubproto.EnvKindProvider {
			continue
		}
		out = append(out, it)
	}
	hubproto.SortEnvItems(out)
	return out
}

// InstallValues are the installation's values an app's package may name as ${install:<name>}: the addresses of the
// optional services of the installation. A service without an address is absent, and its app stays «не настроено» on
// the machines.
func InstallValues(boardsURL, artifactsURL string) map[string]string {
	out := map[string]string{}
	if boardsURL != "" {
		out["boardsUrl"] = boardsURL
	}
	if artifactsURL != "" {
		out["artifactsUrl"] = artifactsURL
	}
	return out
}

// withInstall adds the installation's values to an app item's source as "install". Without values the source is as
// the catalog has it, so an installation with no optional service sends the same list as before.
func withInstall(src json.RawMessage, values map[string]string) json.RawMessage {
	if len(values) == 0 {
		return src
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(src, &obj); err != nil || obj == nil {
		return src
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return src
	}
	obj["install"] = raw
	out, err := json.Marshal(obj)
	if err != nil {
		return src
	}
	return out
}

// scriptOrder numbers the scripts of a list 1, 2, …: the organization's first, then the tenant's, then the team's,
// each layer in the order of its entries (position), ties by name.
func scriptOrder(eff []Effective) map[string]int {
	var scripts []Effective
	for _, e := range eff {
		if e.Kind == hubproto.EnvKindScript {
			scripts = append(scripts, e)
		}
	}
	slices.SortFunc(scripts, func(a, b Effective) int {
		return cmp.Or(cmp.Compare(LayerRank(a.Layer), LayerRank(b.Layer)), cmp.Compare(a.Position, b.Position),
			cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	out := make(map[string]int, len(scripts))
	for i, e := range scripts {
		out[e.ID] = i + 1
	}
	return out
}

// PushDeps are what the pusher is built from.
type PushDeps struct {
	DB       *store.DB
	Reg      Caller
	Features FeatureGate // nil: off for everybody, nothing is sent
	Log      *slog.Logger
	Now      func() time.Time
	// Publisher tells the people watching an organization that a run changed (env.run.changed); nil: nobody.
	Publisher Publisher
	// Every is how often a machine that does not hold the list is told again; 0 means 60 s.
	Every time.Duration
	// Recommended: the platform's group is in every organization (Deps.Recommended).
	Recommended bool
	// Install: the installation's values for the apps (Deps.Install).
	Install map[string]string
	// Apps: the platform's apps (Deps.Apps).
	Apps []BuiltInApp
	// Installation: what the installation declared for the machines (Deps.Installation).
	Installation InstallationFunc
	// Providers: the installation document's model providers (Deps.Providers).
	Providers []InstallationProvider
}

// InstallationFunc is what the installation declared for the machines of an organization (its id, or "space:<id>" for a
// space that is in none), with `auto` resolved to what the hub serves there now. An error means it cannot be told now:
// nothing is sent, and the machines keep what they hold.
type InstallationFunc func(ctx context.Context, orgKey string) (*hubproto.InstallationBlock, error)

// OrgKey names the organization of a space for the flags and the installation's settings.
func OrgKey(sp store.Space) string {
	if sp.OrgID == "" {
		return "space:" + sp.ID
	}
	return sp.OrgID
}

// blockFor is the installation's block for a machine: nil when it does not keep one (hubproto.FeatureEnvInstallation).
func (f InstallationFunc) blockFor(ctx context.Context, orgKey string, ex Extra) (*hubproto.InstallationBlock, error) {
	if f == nil || !ex.Installation {
		return nil, nil
	}
	b, err := f(ctx, orgKey)
	if err == nil && b != nil {
		one := *b
		if !ex.InstallationPresets {
			one.ProviderPresets, one.Providers = nil, nil
		}
		one.Checks, one.NeedsSetup = nil, nil
		for _, c := range b.Checks {
			if c.For(ex.OS) {
				one.Checks = append(one.Checks, c)
			}
		}
		if len(one.Checks) > 0 {
			one.NeedsSetup = []string{hubproto.NeedsChecks}
		}
		if !ex.InstallationChecks {
			one.Checks = nil // no script leaves the hub for a machine that did not say it may run one
		}
		b = &one
	}
	if err != nil || b.Empty() {
		return nil, err
	}
	return b, nil
}

// Pusher keeps the environment lists of the machines current: it computes each machine's list, sends env.set when the
// list changed, and sends it again every pass while the machine reports another hash.
type Pusher struct {
	// afterHello is told of a machine that can do setup runs coming online («При следующем запуске»).
	// It runs in the pusher's wait group with the pusher's context: Close ends it and waits for it.
	afterHello func(ctx context.Context, machineID string)
	db         *store.DB
	reg        Caller
	feat       FeatureGate
	log        *slog.Logger
	now        func() time.Time
	every      time.Duration
	pub        Publisher
	inst       InstallationFunc

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	kick   chan struct{}

	mu   sync.Mutex
	held map[string]string // machine with the environment feature → the hash it holds
	// setup is whether a machine, at its last hello, had the feature environment.setup; a machine absent has not said yet.
	setup   map[string]bool
	builtIn builtIns
	// extra: the kinds beyond the setup the machine does (environment.claude, environment.apps).
	extra map[string]Extra
	// newRuns are the times a machine started runs of its own, for the hourly bound.
	newRuns map[string][]time.Time
	run     sync.Mutex // one pass at a time
}

// NewPusher starts the pusher.
func NewPusher(d PushDeps) *Pusher {
	p := &Pusher{builtIn: builtIns{recommended: d.Recommended, apps: d.Apps, install: d.Install, providers: d.Providers, feat: d.Features}, db: d.DB, reg: d.Reg, feat: d.Features, log: d.Log, now: d.Now, every: d.Every, pub: d.Publisher, inst: d.Installation, kick: make(chan struct{}, 1), held: map[string]string{}, setup: map[string]bool{}, extra: map[string]Extra{}, newRuns: map[string][]time.Time{}}
	if p.log == nil {
		p.log = slog.Default()
	}
	if p.now == nil {
		p.now = time.Now
	}
	if p.every == 0 {
		p.every = 60 * time.Second
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.wg.Add(1)
	safego.Go("env loop", func() { p.loop() })
	return p
}

// Close stops the pusher and waits for the pass running and for the runs asked at a connection.
func (p *Pusher) Close() {
	p.mu.Lock()
	p.cancel()
	p.mu.Unlock()
	p.wg.Wait()
}

// Connected is called after a machine's hello: an agent that keeps the environment gets its list now if it is behind.
func (p *Pusher) Connected(machineID string, hello hubproto.Hello) {
	p.mu.Lock()
	p.setup[machineID] = slices.Contains(hello.Features, hubproto.FeatureEnvSetup)
	p.extra[machineID] = Extra{
		Claude:    p.setup[machineID] && slices.Contains(hello.Features, hubproto.FeatureEnvClaude),
		Apps:      p.setup[machineID] && slices.Contains(hello.Features, hubproto.FeatureEnvApps),
		Packs:     p.setup[machineID] && slices.Contains(hello.Features, hubproto.FeatureEnvPacks),
		Providers: p.setup[machineID] && slices.Contains(hello.Features, hubproto.FeatureEnvProviders),
		// The rule for apps does not need the setup: the runtime reads it from the list's file.
		AppsConsent: slices.Contains(hello.Features, hubproto.FeatureEnvAppsConsent),
		// The links, like the rule, are read by the runtime from the list's file.
		Links: slices.Contains(hello.Features, hubproto.FeatureEnvLinks),
		Mark:  slices.Contains(hello.Features, hubproto.FeatureEnvMark),
		// The installation's settings too.
		Installation: slices.Contains(hello.Features, hubproto.FeatureEnvInstallation),
	}
	ex := p.extra[machineID]
	ex.ProvidersV2 = ex.Providers && slices.Contains(hello.Features, hubproto.FeatureEnvProvidersV2)
	ex.InstallationPresets = ex.Installation && slices.Contains(hello.Features, hubproto.FeatureEnvInstallPresets)
	ex.InstallationChecks = ex.Installation && p.setup[machineID] && slices.Contains(hello.Features, hubproto.FeatureEnvInstallChecks)
	ex.OS = hello.OS
	p.extra[machineID] = ex
	if slices.Contains(hello.Features, hubproto.FeatureEnvironment) {
		p.held[machineID] = hello.EnvHash
	} else {
		delete(p.held, machineID)
	}
	_, ok := p.held[machineID]
	// Counted under mu, the way Close cancels: a pusher closing starts nothing more.
	after := p.setup[machineID] && p.afterHello != nil && p.ctx.Err() == nil
	if after {
		p.wg.Add(1)
	}
	p.mu.Unlock()
	if ok {
		p.Kick()
	}
	if after {
		safego.Go("env Connected", func() {
			defer p.wg.Done()
			p.afterHello(p.ctx, machineID)
		})
	}
}

// Reported is called with what an agent says it holds (the env.state event): it is kept and the machine is looked at
// again, in case it holds an older list.
func (p *Pusher) Reported(machineID string, st hubproto.EnvState) {
	p.mu.Lock()
	_, ok := p.held[machineID]
	if ok {
		p.held[machineID] = st.Hash
	}
	p.mu.Unlock()
	if err := p.save(machineID, st); err != nil {
		p.log.Warn("environment state not saved", "machine", machineID, "error", err)
	}
}

func (p *Pusher) save(machineID string, st hubproto.EnvState) error {
	applied := st.Applied
	if applied == nil {
		applied = []hubproto.EnvApplied{}
	}
	raw, err := json.Marshal(applied)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	return p.db.S().SaveEnvReported(ctx, machineID, st.Rev, st.Hash, string(raw), p.now())
}

// Kick asks for a pass soon (an entry changed, a machine came).
func (p *Pusher) Kick() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

func (p *Pusher) loop() {
	defer p.wg.Done()
	t := time.NewTicker(p.every)
	defer t.Stop()
	sweep := time.NewTicker(sweepEvery)
	defer sweep.Stop()
	p.Sweep(p.ctx)
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-sweep.C:
			p.Sweep(p.ctx)
			continue
		case <-t.C:
		case <-p.kick:
		}
		if err := p.Push(p.ctx); err != nil && p.ctx.Err() == nil {
			p.log.Warn("environment not pushed", "error", err)
		}
	}
}

// Push checks every online machine that keeps the environment and sends the lists that differ from what it holds.
func (p *Pusher) Push(ctx context.Context) error {
	p.run.Lock()
	defer p.run.Unlock()
	p.mu.Lock()
	var ids []string
	for _, id := range p.reg.OnlineHere() {
		if _, ok := p.held[id]; ok {
			ids = append(ids, id)
		}
	}
	p.mu.Unlock()
	if len(ids) == 0 {
		return nil
	}
	st := p.db.S()
	worlds := map[string]*world{} // by organization; nil: nothing to send there
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := p.pushOne(ctx, st, id, worlds); err != nil {
			p.log.Warn("environment not pushed", "machine", id, "error", err)
		}
	}
	return nil
}

func (p *Pusher) world(ctx context.Context, st store.Store, spaceOrg string, worlds map[string]*world) (*world, error) {
	if w, ok := worlds[spaceOrg]; ok {
		return w, nil
	}
	var w *world
	switch {
	case p.feat != nil && p.feat.On(ctx, spaceOrg, FeatureEnv):
		o, err := st.OrgByID(ctx, spaceOrg)
		if err != nil {
			return nil, err
		}
		if w, err = loadWorld(ctx, st, o, p.builtIn); err != nil {
			return nil, err
		}
	case p.builtIn.hasApps() || len(p.builtIn.providers) > 0:
		// «Окружение» is off for the organization: its machines still get the platform's apps and the installation's
		// providers, and nothing else.
		o, err := st.OrgByID(ctx, spaceOrg)
		if err != nil {
			return nil, err
		}
		if w, err = bareWorld(ctx, st, o, p.builtIn); err != nil {
			return nil, err
		}
	}
	worlds[spaceOrg] = w
	return w, nil
}

func (p *Pusher) pushOne(ctx context.Context, st store.Store, machineID string, worlds map[string]*world) error {
	m, err := st.MachineByID(ctx, machineID)
	if err != nil {
		return err
	}
	if m.RevokedAt != nil {
		return nil
	}
	sp, err := st.SpaceByID(ctx, m.SpaceID)
	if err != nil {
		return err
	}
	p.mu.Lock()
	held, ok := p.held[machineID]
	setup, ex := p.setup[machineID], p.extra[machineID]
	p.mu.Unlock()
	ex.OS = cmp.Or(ex.OS, m.OS)
	inst, err := p.inst.blockFor(ctx, OrgKey(sp), ex)
	if err != nil {
		return err
	}
	var w *world
	owner := ""
	switch {
	case sp.OrgID != "":
		if w, err = p.world(ctx, st, sp.OrgID, worlds); err != nil {
			return err
		}
	case len(p.builtIn.providers) > 0:
		owner = st.AsPerson(ctx, m).CreatedBy
		if w, err = looseWorld(ctx, st, sp, owner, p.builtIn); err != nil {
			return err
		}
	}
	// The installation's settings and providers reach every machine; other items only those of an organization that has any.
	items, consent, links := []hubproto.EnvItem{}, "", (*hubproto.LinkSettings)(nil)
	switch {
	case w != nil:
		if owner == "" {
			owner = st.AsPerson(ctx, m).CreatedBy
		}
		items = MachineItems(w, sp.ID, m.TeamID, owner, setup, ex)
		inst = blockOf(inst, w, owner, items, ex)
		consent, links = AppsConsentFor(w.org, ex), LinksFor(w.org, ex)
	case inst == nil && (!ok || held == ""):
		return nil
	}
	hash := hubproto.EnvSetHashWith(hubproto.EnvHash(items), consent, links, inst)
	if !ok || held == hash {
		return nil
	}
	last, err := st.EnvStateByMachine(ctx, machineID)
	if err != nil && !store.IsNotFound(err) {
		return err
	}
	if last.SentRev == 0 && held == "" && len(items) == 0 && consent == "" && links.Empty() && inst.Empty() {
		return nil // nothing was ever put in, and the machine holds nothing
	}
	installed, other := appliedKinds(last.Applied)
	if (w == nil || w.installationOnly) && other {
		// «Окружение» was turned off, or the space left its organization: the machine keeps the items it has, as it always
		// did. A list with the installation's settings and providers alone would take them away.
		return nil
	}
	if w == nil && inst == nil && !installed {
		return nil // nothing to say; a machine that holds a provider the document dropped is told to let it go
	}
	if w != nil && w.installationOnly && len(items) == 0 && inst.Empty() && !installed {
		return nil // the providers are not for this machine
	}
	rev := last.SentRev
	if last.SentHash != hash || rev == 0 {
		rev++
	}
	var res hubproto.EnvState
	if err := p.reg.DoInto(ctx, machineID, hubproto.OpEnvSet, hubproto.EnvSet{Rev: rev, Hash: hash, Items: items, AppsConsent: consent, Links: links, Installation: inst}, &res, 30*time.Second); err != nil {
		return err
	}
	if err := st.SaveEnvSent(ctx, machineID, rev, hash, p.now()); err != nil {
		return err
	}
	p.mu.Lock()
	if _, still := p.held[machineID]; still {
		p.held[machineID] = res.Hash
	}
	p.mu.Unlock()
	return p.save(machineID, res)
}

// Extra are the kinds a machine does beyond the setup: environment.claude (plugin, claude-settings) and environment.apps.
type Extra struct {
	Claude bool
	Apps   bool
	// Packs: the machine installs environment packs (hubproto.FeatureEnvPacks).
	Packs bool
	// AppsConsent: the machine keeps the organization's rule for apps (hubproto.FeatureEnvAppsConsent).
	AppsConsent bool
	// Providers: the machine keeps the environment's model providers (hubproto.FeatureEnvProviders).
	Providers bool
	// Links: the machine keeps the organization's integrations for the chat's links (hubproto.FeatureEnvLinks).
	Links bool
	// Mark: the machine keeps the organization's logo among them (hubproto.FeatureEnvMark).
	Mark bool
	// Installation: the machine keeps the installation's settings (hubproto.FeatureEnvInstallation).
	Installation bool
	// ProvidersV2: the machine reads what a provider's source says of its models (hubproto.FeatureEnvProvidersV2).
	ProvidersV2 bool
	// InstallationPresets: the machine keeps the providers' parts of the installation's settings
	// (hubproto.FeatureEnvInstallPresets).
	InstallationPresets bool
	// InstallationChecks: the machine keeps the installation's machine checks and may run their scripts
	// (hubproto.FeatureEnvInstallChecks).
	InstallationChecks bool
	// OS is the machine's system, "" while it is not known: a check for another system is not sent.
	OS string
}

// All is every kind: a list as the newest agent would hold it.
var All = Extra{Claude: true, Apps: true, Packs: true, AppsConsent: true, Providers: true, Links: true, Mark: true, Installation: true, ProvidersV2: true,
	InstallationPresets: true, InstallationChecks: true}

// noSetup are the parts a machine of this version keeps whose policy does not allow `setup`.
var noSetup = Extra{AppsConsent: true, Links: true, Mark: true, Installation: true, InstallationPresets: true}

// earlier are the lists as the agents of the versions before hold them: without the installation's providers told in
// full and without its checks, without the installation's settings and the logo, and each of the two without model providers.
func (e Extra) earlier() []Extra {
	first := e
	first.ProvidersV2, first.InstallationPresets, first.InstallationChecks = false, false, false
	bare := first
	bare.Installation, bare.Mark = false, false
	out := []Extra{first, bare}
	for _, x := range out {
		x.Providers = false
		out = append(out, x)
	}
	return out
}

// AppsConsentFor is the rule for apps a machine is sent: hubproto.AppsConsentAuto when the organization gives apps their
// rights without asking and the machine keeps the rule, else "" (ask: the field is not sent, and the hash is the
// items' alone, as an older agent checks it).
func AppsConsentFor(o store.Org, ex Extra) string {
	if ex.AppsConsent && o.AppsConsent == store.AppsConsentAuto {
		return hubproto.AppsConsentAuto
	}
	return ""
}

// LinksFor are the integrations a machine is sent: the organization's, when it named any and the machine keeps them
// (hubproto.FeatureEnvLinks), else nil (the field is not sent, and the hash is as an older agent checks it).
func LinksFor(o store.Org, ex Extra) *hubproto.LinkSettings {
	l := o.Links
	if !ex.Mark {
		l.MarkURL = ""
	}
	if !ex.Links || l.Empty() {
		return nil
	}
	return &l
}

// ExtraOf says which extra kinds a machine does.
func (p *Pusher) ExtraOf(machineID string) Extra {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.extra[machineID]
}

// SetupOf says whether a machine has the feature environment.setup. known is false until the machine has said hello to
// this hub process: its features are not kept anywhere else.
func (p *Pusher) SetupOf(machineID string) (setup, known bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	setup, known = p.setup[machineID]
	return setup, known
}

const (
	// sweepEvery is how often the runs are looked at: the old ones removed, the stuck ones ended.
	sweepEvery = 5 * time.Minute
	// stuckAfter is how long a run may say «running» without a word from its machine.
	stuckAfter = 30 * time.Minute
)

// Sweep ends the runs that stayed «running» with no word from the machine for stuckAfter (the machine went away, or its
// runtime died) and removes the runs older than hubproto.EnvRunKeepDays.
func (p *Pusher) Sweep(ctx context.Context) {
	p.endStuckRuns(ctx)
	cut := p.now().AddDate(0, 0, -hubproto.EnvRunKeepDays)
	n, err := p.db.S().DeleteEnvRunsBefore(ctx, cut)
	if err != nil {
		if ctx.Err() == nil {
			p.log.Warn("old environment runs not removed", "error", err)
		}
		return
	}
	if n > 0 {
		p.log.Info("old environment runs removed", "runs", n)
	}
}

func (p *Pusher) endStuckRuns(ctx context.Context) {
	st := p.db.S()
	stuck, err := st.StuckEnvRuns(ctx, p.now().Add(-stuckAfter))
	if err != nil {
		if ctx.Err() == nil {
			p.log.Warn("stuck environment runs not read", "error", err)
		}
		return
	}
	for _, r := range stuck {
		var steps []hubproto.EnvStep
		if json.Unmarshal([]byte(r.Steps), &steps) != nil {
			steps = nil
		}
		for i := range steps {
			if steps[i].Status == hubproto.EnvRunning {
				steps[i].Status, steps[i].Message = hubproto.EnvError, "машина не ответила"
			}
		}
		steps = append(steps, hubproto.EnvStep{Name: "Запуск", Status: hubproto.EnvError, Message: "машина не ответила"})
		raw, err := json.Marshal(steps)
		if err != nil {
			continue
		}
		now := p.now()
		r.Status, r.FinishedAt, r.UpdatedAt, r.Steps = hubproto.EnvError, now, now, string(raw)
		if _, err := st.UpsertEnvRun(ctx, r); err != nil {
			p.log.Warn("stuck environment run not ended", "run", r.ID, "error", err)
			continue
		}
		if p.pub != nil {
			p.pub.Publish(r.OrgID, "env.run.changed", map[string]any{"runId": r.ID, "status": hubproto.EnvError, "machineId": r.MachineID})
		}
	}
}

// The most steps and bytes of steps one stored run may have: a run is a few kilobytes of statuses and at most
// hubproto.EnvLogMax of log per step, and the hub does not keep what a misbehaving machine makes up.
const (
	maxRunSteps = 200
	maxRunBytes = 512 << 10
	// maxNewRunsPerHour bounds the run ids one machine may invent (apply runs it starts itself).
	maxNewRunsPerHour = 30
)

// allowNewRun says whether a machine may start one more run of its own now.
func (p *Pusher) allowNewRun(machineID string) bool {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	recent := slices.DeleteFunc(p.newRuns[machineID], func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	if len(recent) >= maxNewRunsPerHour {
		p.newRuns[machineID] = recent
		return false
	}
	p.newRuns[machineID] = append(recent, now)
	return true
}

// fitSteps marshals the steps within maxRunBytes by emptying the logs from the oldest step on; false when even the
// steps without logs do not fit. It empties as few logs as that takes, marshalling the run once or twice: what emptying
// a log saves is reckoned from the log alone (an upper bound, the key and comma included), and the run is marshalled
// again only when the reckoning says it fits.
func fitSteps(steps []hubproto.EnvStep) ([]byte, bool) {
	raw, err := json.Marshal(steps)
	if err != nil {
		return nil, false
	}
	over := len(raw) - maxRunBytes
	for i := 0; over > 0; i++ {
		for i < len(steps) && steps[i].Log == "" {
			i++
		}
		if i >= len(steps) {
			return nil, false
		}
		enc, err := json.Marshal(steps[i].Log)
		if err != nil {
			return nil, false
		}
		steps[i].Log = ""
		over -= len(enc) + len(`,"log":`)
		if over <= 0 {
			if raw, err = json.Marshal(steps); err != nil {
				return nil, false
			}
			over = len(raw) - maxRunBytes
		}
	}
	return raw, true
}

// Run keeps a run a machine reported (the env.run event): the same run id replaces the earlier frame. The run belongs
// to the machine's organization and owner; a run id that another machine already used is refused.
func (p *Pusher) Run(machineID string, run hubproto.EnvRun) {
	if err := p.saveRun(machineID, run); err != nil {
		p.log.Warn("environment run not saved", "machine", machineID, "run", run.RunID, "error", err)
	}
}

func (p *Pusher) saveRun(machineID string, run hubproto.EnvRun) error {
	if !hubproto.EnvRunIDRe.MatchString(run.RunID) || !hubproto.ValidRunMode(run.Mode) {
		return fmt.Errorf("unusable run id or mode")
	}
	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	st := p.db.S()
	m, err := st.MachineByID(ctx, machineID)
	if err != nil {
		return err
	}
	sp, err := st.SpaceByID(ctx, m.SpaceID)
	if err != nil {
		return err
	}
	if sp.OrgID == "" {
		return nil // no organization: nobody lists the runs
	}
	// A run the hub asked for (update, check, sandbox) is a row the hub inserted for this machine; only a run the machine
	// started itself (apply) may be new.
	prev, err := st.EnvRunByID(ctx, sp.OrgID, run.RunID)
	switch {
	case err == nil && prev.MachineID != machineID:
		return fmt.Errorf("run id of another machine")
	case store.IsNotFound(err) && run.Mode != hubproto.RunApply:
		return fmt.Errorf("a %s run the hub did not ask this machine for", run.Mode)
	case err != nil && !store.IsNotFound(err):
		return err
	case store.IsNotFound(err) && !p.allowNewRun(machineID):
		return fmt.Errorf("more than %d runs of its own in an hour", maxNewRunsPerHour)
	}
	if len(run.Steps) > maxRunSteps {
		run.Steps = run.Steps[:maxRunSteps]
	}
	for i := range run.Steps {
		if l := run.Steps[i].Log; len(l) > hubproto.EnvLogMax {
			run.Steps[i].Log = l[len(l)-hubproto.EnvLogMax:]
		}
	}
	if run.Steps == nil {
		run.Steps = []hubproto.EnvStep{}
	}
	raw, fits := fitSteps(run.Steps)
	if !fits {
		return fmt.Errorf("run is too big")
	}
	row := store.EnvRun{ID: run.RunID, OrgID: sp.OrgID, MachineID: machineID, UserID: m.CreatedBy, SpaceID: m.SpaceID, TeamID: m.TeamID,
		Mode: run.Mode, Status: run.Status, Hash: run.Hash, ByName: run.By, Steps: string(raw), UpdatedAt: p.now()}
	row.StartedAt = time.UnixMilli(run.StartedAt)
	if run.StartedAt <= 0 {
		row.StartedAt = p.now()
	}
	if run.FinishedAt > 0 {
		row.FinishedAt = time.UnixMilli(run.FinishedAt)
	}
	if ok, err := st.UpsertEnvRun(ctx, row); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("run id held by another machine or organization")
	}
	if p.pub != nil {
		p.pub.Publish(sp.OrgID, "env.run.changed", map[string]any{"runId": run.RunID, "status": run.Status, "machineId": machineID})
	}
	return nil
}
