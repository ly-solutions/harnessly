package main

// The agents' own MCP servers into Settings → Connections (docs/mcp-connections.md «The agents' servers"):
// at start, then once a minute when one of the agents' config files changed (or a key the person was asked for may
// have come), and on the page's «Rescan» (POST <platform>/mcp/sync), the runtime reads Claude Code's and Codex's
// configs and makes each server a connection (mcpconn.SyncAgents). It never changes the agents' files. Every outcome
// goes to the developer mode's trace (connectors.TraceSyncSeen); a key the config only refers to is asked in the safe.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connections"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// agentSyncEvery is how often the agents' files are looked at.
const (
	agentSyncEvery    = time.Minute
	agentSyncRetryMax = 15 * time.Minute
)

// ownMCPNames are the names harnessly gives its own servers in an agent's config; the runtime's own MCP config
// (preview-mcp.json) adds the names it gives there.
var ownMCPNames = []string{mcpHubName, "harnessly", "harnessly-preview"}

// ownMCPConfigNames are the server names of the runtime's own MCP config.
func ownMCPConfigNames(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var cfg struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return nil
	}
	out := make([]string, 0, len(cfg.Servers))
	for name := range cfg.Servers {
		out = append(out, name)
	}
	return out
}

type agentSyncer struct {
	// checks are the background checks still going; they write next to the connections, so tests wait for them.
	checks sync.WaitGroup
	d      deps
	ms     *mcpconn.Service
	cs     *connections.Service
	ask    func(mcpconn.AskKey)
	env    *agentEnv
	// reach probes a loopback address; nil — mcpconn's probe.
	reach func(ctx context.Context, url string) error
	// now returns the current time; nil — time.Now.
	now func() time.Time

	mu           sync.Mutex
	files        string // the signature of the files the last sync read
	retryAt      time.Time
	retryDelay   time.Duration
	last         mcpconn.SyncReport
	lastAt       time.Time
	traced       string
	checked      map[string]bool
	rechecks     map[string]recheck
	connRechecks map[string]recheck
}

// recheck is when a connection that did not answer is tried again.
type recheck struct {
	at    time.Time
	delay time.Duration
}

func (s *agentSyncer) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

var (
	agentSyncersMu sync.Mutex
	agentSyncers   = map[string]*agentSyncer{}
)

// agentSyncFor is the runtime's one syncer; it starts its loop the first time.
func agentSyncFor(d deps) *agentSyncer {
	agentSyncersMu.Lock()
	defer agentSyncersMu.Unlock()
	if s := agentSyncers[d.DataDir]; s != nil {
		return s
	}
	sf := safeFor(d)
	s := &agentSyncer{d: d, ms: mcpFor(d), cs: connectionsFor(d), env: newAgentEnv(d.Home), checked: map[string]bool{}, ask: func(k mcpconn.AskKey) {
		why := locale.Pick("The key of "+k.Server+" ("+k.Key+"): the agent's config refers to it, harnessly needs its value",
			"Ключ "+k.Server+" ("+k.Key+"): в конфиге агента на него ссылка, harnessly нужно значение")
		_, _, err := sf.asks.OpenScoped(secrets.Ask{Name: k.Secret, Why: why, Title: locale.Pick("Connections", "Подключения")})
		if err != nil {
			agent.Log("info", "mcp sync: key not asked", agent.F{K: "secret", V: k.Secret}, agent.F{K: "error", V: err.Error()})
		}
	}}
	agentSyncers[d.DataDir] = s
	go s.loop(context.Background())
	return s
}

func (s *agentSyncer) loop(ctx context.Context) {
	_, _ = s.Run(ctx, false) // a failure is logged and traced by Run
	s.check(s.dueRechecks())
	s.checkConns(s.dueConnRechecks())
	t := time.NewTicker(agentSyncEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_, _ = s.Run(ctx, false)
			s.check(s.dueRechecks())
			s.checkConns(s.dueConnRechecks())
		}
	}
}

// dueRechecks is the connections that are not ok (unreachable, signin or denied) and are due another check: without it
// a server that failed once — network blip, token refresh hiccup or delayed secret sync — stays broken until the person
// checks it by hand. Each waits twice as long after every failure, up to agentSyncRetryMax; one
// that answers ok is forgotten.
func (s *agentSyncer) dueRechecks() []string {
	list, err := s.ms.List()
	if err != nil {
		return nil
	}
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := map[string]recheck{}
	var due []string
	for _, x := range list {
		if x.State == mcpconn.StateOK || !x.Enabled || x.Agent != nil && !x.Agent.Present {
			continue
		}
		r, ok := s.rechecks[x.ID]
		switch {
		case !ok:
			r = recheck{at: now.Add(agentSyncEvery), delay: agentSyncEvery} // the sync's own first check comes before
		case !now.Before(r.at):
			due = append(due, x.ID)
			r.delay = min(r.delay*2, agentSyncRetryMax)
			r.at = now.Add(r.delay)
		}
		next[x.ID] = r
	}
	s.rechecks = next
	return due
}

// dueConnRechecks is tracker/wiki connections whose state is not ok and are due another background check.
func (s *agentSyncer) dueConnRechecks() []string {
	if s.cs == nil {
		return nil
	}
	list, err := s.cs.List()
	if err != nil {
		return nil
	}
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := map[string]recheck{}
	var due []string
	for _, c := range list {
		if c.State == "" || c.State == "ok" {
			continue
		}
		r, ok := s.connRechecks[c.ID]
		switch {
		case !ok:
			r = recheck{at: now.Add(agentSyncEvery), delay: agentSyncEvery}
		case !now.Before(r.at):
			due = append(due, c.ID)
			r.delay = min(r.delay*2, agentSyncRetryMax)
			r.at = now.Add(r.delay)
		}
		next[c.ID] = r
	}
	s.connRechecks = next
	return due
}

func (s *agentSyncer) checkConns(ids []string) {
	if s.cs == nil {
		return
	}
	for _, id := range ids {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		_, err := s.cs.Check(ctx, id)
		cancel()
		if err != nil {
			agent.Log("info", "connections: background recheck failed", agent.F{K: "id", V: id}, agent.F{K: "error", V: err.Error()})
		}
	}
}

func (s *agentSyncer) scanOptions(syncedURLs map[string]bool) mcpconn.ScanOptions {
	own := filepath.Join(s.d.DataDir, "preview-mcp.json")
	base, _, _ := runtimeMCPEndpoint(own)
	getenv := os.LookupEnv
	if s.env != nil {
		getenv = s.env.Getenv
	}
	extraPlugins := hubEnvPluginDirs(s.d.DataDir, os.Getenv("AGENT_HUB_OBSERVE_FILE"))()
	return mcpconn.ScanOptions{Home: s.d.Home, ExtraPluginDirs: extraPlugins, Getenv: getenv, Own: ownMCP(base, ownMCPConfigNames(own)), Reach: s.reachableFor(syncedURLs)}
}

// reachLimit is how long a loopback address has to answer MCP: a local bridge may start its upstream on the first call.
const reachLimit = 20 * time.Second

// syncedURLs returns the loopback URLs of agent-synced servers already present in the store.
func (s *agentSyncer) syncedURLs() map[string]bool {
	list, err := s.ms.List()
	if err != nil {
		return nil
	}
	out := make(map[string]bool, len(list))
	for _, x := range list {
		if x.Agent != nil && x.URL != "" {
			out[x.URL] = true
		}
	}
	return out
}

// reachableFor skips probing loopback servers that are already synced (unless force cleared syncedURLs).
func (s *agentSyncer) reachableFor(syncedURLs map[string]bool) func(mcpconn.Found) string {
	return func(f mcpconn.Found) string {
		if syncedURLs[f.URL] {
			return ""
		}
		return s.reachable(f)
	}
}

// reachable says why a server on this machine's loopback is not taken: nothing answers there, or not MCP — a port a
// default pointed at may be an old process, or someone else's.
func (s *agentSyncer) reachable(f mcpconn.Found) string {
	ctx, cancel := context.WithTimeout(context.Background(), reachLimit)
	defer cancel()
	probe := s.reach
	if probe == nil {
		probe = func(ctx context.Context, u string) error { _, err := s.ms.Probe(ctx, u); return err }
	}
	if err := probe(ctx, f.URL); err != nil {
		why := "nothing on this machine answers MCP at " + f.URL + " (" + mcpconn.Reason(err) + ")"
		if len(f.Defaulted) > 0 {
			why += "; the address was expanded by default: $" + strings.Join(f.Defaulted, ", $") + " is not in the agent's environment"
		}
		return why
	}
	return ""
}

// ownMCP says why a server is harnessly's own: the runtime's address, its proxy or hub, its own names and commands.
func ownMCP(runtimeBase string, names []string) func(mcpconn.Found) string {
	names = append(slices.Clone(ownMCPNames), names...)
	var host string
	if u, err := url.Parse(runtimeBase); err == nil {
		host = u.Host
	}
	return func(f mcpconn.Found) string {
		if slices.Contains(names, f.Name) {
			return "harnessly's own server (" + f.Name + ")"
		}
		if f.URL != "" {
			u, err := url.Parse(f.URL)
			if err == nil && host != "" && strings.EqualFold(u.Host, host) {
				return "points at this runtime"
			}
			if err == nil && (strings.HasPrefix(u.Path, "/api/cli/") || strings.HasPrefix(u.Path, "/agents/api/cli/")) {
				return "a harnessly runtime's proxy"
			}
		}
		if len(f.Command) > 0 {
			switch filepath.Base(f.Command[0]) {
			case "harnessly", "harnessly-runtime":
				return "a harnessly command"
			}
		}
		return ""
	}
}

// claudeJSONSignature hashes only the MCP server definitions in ~/.claude.json so Claude Code's frequent
// writes to unrelated fields (history, stats, costs) do not trigger rescans.
func claudeJSONSignature(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var doc struct {
		Servers  map[string]json.RawMessage `json:"mcpServers"`
		Projects map[string]struct {
			Servers map[string]json.RawMessage `json:"mcpServers"`
		} `json:"projects"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		if fi, statErr := os.Stat(path); statErr == nil {
			return path + ":" + fi.ModTime().UTC().Format(time.RFC3339Nano) + ":" + strconv.FormatInt(fi.Size(), 10) + ";"
		}
		return ""
	}
	projects := map[string]map[string]json.RawMessage{}
	for k, p := range doc.Projects {
		if len(p.Servers) > 0 {
			projects[k] = p.Servers
		}
	}
	canon, err := json.Marshal(struct {
		S map[string]json.RawMessage            `json:"s,omitempty"`
		P map[string]map[string]json.RawMessage `json:"p,omitempty"`
	}{S: doc.Servers, P: projects})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(canon)
	return path + ":sha256:" + hex.EncodeToString(sum[:]) + ";"
}

// signature is what the agents' files look like now: MCP sections for ~/.claude.json, and paths, sizes and times for the rest.
func signature(home string) string {
	var b strings.Builder
	b.WriteString(claudeJSONSignature(filepath.Join(home, ".claude.json")))
	paths := []string{filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".claude", "plugins", "installed_plugins.json"), filepath.Join(home, ".codex", "config.toml"),
		filepath.Join(home, ".gemini", "config", "mcp_config.json")}
	if v := os.Getenv("CODEX_HOME"); v != "" {
		paths = append(paths, filepath.Join(v, "config.toml"))
	}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			b.WriteString(p + ":" + fi.ModTime().UTC().Format(time.RFC3339Nano) + ":" + strconv.FormatInt(fi.Size(), 10) + ";")
		}
	}
	return b.String()
}

// Run syncs when the files changed, when a key is awaited, when a backoff retry is due, or always when forced (the page's «Rescan»).
func (s *agentSyncer) Run(ctx context.Context, force bool) (mcpconn.SyncReport, error) {
	if strings.TrimSpace(s.d.Home) == "" {
		return mcpconn.SyncReport{}, nil
	}
	sig := signature(s.d.Home)
	if s.env != nil {
		sig += s.env.signature() // the agent's environment may give a variable another value
	}
	now := s.clock()
	s.mu.Lock()
	waiting := s.awaitsKeys()
	filesChanged := sig != s.files
	retryDue := !s.retryAt.IsZero() && !now.Before(s.retryAt)
	if !force && !filesChanged && !waiting && !retryDue {
		rep := s.last
		s.mu.Unlock()
		return rep, nil
	}
	var synced map[string]bool
	if !force {
		synced = s.syncedURLs()
	}
	found, skipped := mcpconn.ScanAgents(s.scanOptions(synced))
	rep, err := s.ms.SyncAgents(found, skipped)
	if err != nil {
		s.mu.Unlock()
		agent.Log("warn", "mcp sync: failed", agent.F{K: "error", V: err.Error()})
		connectors.Trace.Add(connectors.TraceSync, "sync", connectors.TraceError, "sync failed: "+err.Error(), nil)
		return rep, err
	}
	// A local server that did not answer is retried with exponential backoff, probing only servers not already synced.
	if slices.ContainsFunc(skipped, func(x mcpconn.Skipped) bool { return x.Key != "" }) {
		if filesChanged || force || s.retryDelay == 0 {
			s.retryDelay = agentSyncEvery
		} else {
			s.retryDelay = min(s.retryDelay*2, agentSyncRetryMax)
		}
		s.retryAt = now.Add(s.retryDelay)
	} else {
		s.retryAt = time.Time{}
		s.retryDelay = 0
	}
	s.files, s.last, s.lastAt = sig, rep, now
	var toCheck []string
	for _, id := range rep.New {
		if !s.checked[id] {
			s.checked[id] = true
			toCheck = append(toCheck, id)
		}
	}
	s.mu.Unlock()
	for _, k := range rep.Ask {
		s.ask(k)
	}
	for _, o := range rep.Outcomes {
		if o.Outcome == mcpconn.SyncKeyFilled {
			toCheck = append(toCheck, o.ID)
		}
	}
	s.trace(rep, force)
	if len(rep.New) > 0 {
		agent.Log("info", "mcp sync: servers taken from the agents", agent.F{K: "new", V: len(rep.New)})
	}
	if len(toCheck) > 0 {
		s.checks.Go(func() { s.check(toCheck) })
	}
	return rep, nil
}

// awaitsKeys says whether a connection waits for a key the person was asked for (the safe may have it now).
func (s *agentSyncer) awaitsKeys() bool {
	list, err := s.ms.List()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(list, func(x mcpconn.Server) bool { return x.Agent != nil && len(x.Agent.Missing) > 0 })
}

// check tries the new connections one after another: their state and tools on the page.
func (s *agentSyncer) check(ids []string) {
	for _, id := range ids {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		_, err := s.ms.Check(ctx, id)
		cancel()
		if err != nil {
			agent.Log("info", "mcp sync: check failed", agent.F{K: "id", V: id}, agent.F{K: "reason", V: mcpconn.Reason(err)})
		}
	}
}

// trace writes the outcomes to the developer mode's trace when they differ from the last written (or when asked).
func (s *agentSyncer) trace(rep mcpconn.SyncReport, force bool) {
	if !connectors.Trace.On() {
		return
	}
	items := make([]connectors.SyncItem, 0, len(rep.Outcomes))
	var key strings.Builder
	for _, o := range rep.Outcomes {
		taken := o.Outcome == mcpconn.SyncTaken || o.Outcome == mcpconn.SyncNeedsKey || o.Outcome == mcpconn.SyncKeyFilled || o.Outcome == mcpconn.SyncAlready
		items = append(items, connectors.SyncItem{ID: o.ID, Name: o.Name, Kind: o.Outcome, From: o.From, Taken: taken, Why: o.Why})
		key.WriteString(o.Name + "|" + o.From + "|" + o.Outcome + "|" + o.Why + ";")
	}
	s.mu.Lock()
	same := key.String() == s.traced
	s.traced = key.String()
	s.mu.Unlock()
	if same && !force {
		return
	}
	connectors.TraceSyncSeen("agents' configs", items)
}

// agentSyncerOf is the runtime's syncer when it runs; nil before.
func agentSyncerOf(d deps) *agentSyncer {
	agentSyncersMu.Lock()
	defer agentSyncersMu.Unlock()
	return agentSyncers[d.DataDir]
}

// Replay writes the last sync to the trace again (the developer mode was turned on after it).
func (s *agentSyncer) Replay() {
	s.mu.Lock()
	rep := s.last
	s.mu.Unlock()
	s.trace(rep, true)
}
