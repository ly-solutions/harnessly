package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/limits"
	"github.com/ly-solutions/harnessly/internal/machines"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/push"
	"github.com/ly-solutions/harnessly/internal/updatecheck"
)

// The machines slice: the machine snapshot the machine agent polls, the machine load panel, health and the manifest,
// and the web push subscription routes. They read files, /proc and tmux directly, so they answer with the core on or
// off; the push routes write through the process's one sender, the core's.

func portOf(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

// upstreamAlive says whether the previous runtime accepts connections, remembered for a second.
func upstreamAlive(upstream string) func() bool {
	var mu sync.Mutex
	var at time.Time
	var alive bool
	return func() bool {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(at) < time.Second {
			return alive
		}
		c, err := net.DialTimeout("tcp", upstream, 300*time.Millisecond)
		alive = err == nil
		if c != nil {
			_ = c.Close()
		}
		at = time.Now()
		return alive
	}
}

func machineSliceRoutes(d deps, listen, upstream string, sender *push.Sender, hooks hookConfig, chats func() string) []gate.JSONRoute {
	tz, _ := strconv.Atoi(os.Getenv("RUNTIME_USAGE_TZ_OFFSET_MINUTES"))
	claudeDir := env("CLAUDE_CONFIG_DIR", filepath.Join(d.Home, ".claude"))
	// Claude Code keeps its .claude.json in the home, or in its folder when the folder is set.
	claudeConfig := filepath.Join(d.Home, ".claude.json")
	if os.Getenv("CLAUDE_CONFIG_DIR") != "" {
		claudeConfig = filepath.Join(claudeDir, ".claude.json")
	}
	billing := &machines.ClaudeBilling{ConfigDir: claudeDir, ConfigFile: claudeConfig}
	usage := &machines.Usage{
		ClaudeRoot:     filepath.Join(claudeDir, "projects"),
		CodexRoot:      filepath.Join(limits.CodexHome(os.Getenv("CODEX_HOME"), d.Home), "sessions"),
		MoreCodexRoots: codexLoginSessionRoots,
		TZOffset:       float64(tz) * 60,
		CacheFile:      filepath.Join(d.DataDir, "limits-spend-cache.gob"),
		Lines:          transcriptLines("usage"),
	}
	releaseFile := os.Getenv("RUNTIME_RELEASE_FILE")
	// The vendors' limits (Kimi Code, GLM, Grok…) are asked while a page reads the snapshot, each account at most once
	// in limits.ProfileMinInterval.
	profileLimits := &limits.Profiles{
		Cache: profileCacheFor(d.DataDir),
		Accounts: func() []limits.Account {
			return append(profileLimitAccounts(voiceStore(d.DataDir)), apiLimitAccounts(extProvidersFor(d))...)
		},
		Warn: func(msg string, err error) { agent.Log("warn", "core: "+msg, agent.F{K: "err", V: err.Error()}) },
	}
	limitsAskers.other.Store(profileLimits)
	snapshot := machines.NewSnapshot(machines.SnapshotConfig{
		LimitsAsked: profileLimits.Touch,
		DataDir:     d.DataDir,
		NamePrefix:  os.Getenv("RUNTIME_MACHINE_NAME_PREFIX"),
		Codexbar:    filepath.IsAbs(os.Getenv("RUNTIME_CODEXBAR_BIN")),
		ReleaseFile: releaseFile,
		Activity:    usage.Activity,
		Spend:       usage.Spend,
		Billing:     billing.Mode,
	})
	// The economics of a conversation shows its provider's limits as the snapshot has them.
	providerLimits = func(provider string) any {
		l := snapshot.Limits(float64(time.Now().UnixMilli()) / 1000)
		switch provider {
		case "claude":
			return l.Claude
		case "codex":
			return l.Codex
		}
		return nil
	}

	hidden := map[int]bool{}
	for _, p := range splitList(os.Getenv("RUNTIME_RESERVED_PORTS")) {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			hidden[n] = true
		}
	}
	upstreamPort := portOf(upstream)
	for _, p := range []int{portOf(listen), upstreamPort} {
		if p > 0 {
			hidden[p] = true
		}
	}
	uid := os.Getuid()
	ports := &machines.OwnedPorts{UID: uid, Hidden: hidden, Probe: machines.ProbeHTTP, OwnerOf: procOwner}
	self := os.Getpid()
	panePIDs := func() []int {
		var pids []int
		for _, p := range d.Tmux.AllPanes() {
			if p.PID > 0 {
				pids = append(pids, p.PID)
			}
		}
		return pids
	}
	// The previous runtime (whoever listens on its port) and this process: theirs are the platform's processes.
	runtimePIDs := func() []int {
		if upstreamPort == 0 {
			return []int{self}
		}
		if pid := ports.ListenerPID(upstreamPort); pid > 0 && pid != self {
			return []int{pid, self}
		}
		return []int{self}
	}
	load := machines.NewLoadMonitor(machines.LoadDeps{
		UID:         uid,
		Cores:       runtime.NumCPU(),
		HomeDir:     d.Home,
		ReleaseRoot: os.Getenv("RUNTIME_RELEASE_ROOT"),
		OwnerOf:     procOwner,
		ListPorts:   ports.List,
		PanePIDs:    panePIDs,
		RuntimePIDs: runtimePIDs,
	})
	stopper := newStopper(load, runtimePIDs, panePIDs)
	if d.MachineKit != nil {
		d.MachineKit.set(newMachineKit(d, load, stopper))
	}
	appName := os.Getenv("RUNTIME_APP_NAME")
	// In front of the old runtime the machine is up while the old runtime is; alone, while this process answers.
	var alive func() bool
	if upstream != "" {
		alive = upstreamAlive(upstream)
	}
	return append(machines.Routes(machines.Config{
		PlatformAPI: platformAPI,
		DataDir:     d.DataDir,
		SessionOK:   d.SessionOK,
		APIRefusal:  d.APIRefusal,
		Snapshot:    snapshot,
		Load:        load,
		Push:        sender,
		CanSend:     hooks.PushSubject != "" && hooks.PushTagPrefix != "" && appName != "",
		AppName:     appName,
		TagPrefix:   hooks.PushTagPrefix,
		Health: machines.Health{
			App:             env("RUNTIME_HEALTH_APP", "harnessly"),
			FallbackVersion: healthFallbackVersion(),
			ReleaseFile:     releaseFile,
			Alive:           alive,
			Selftest:        selfKeeper.Selftest,
			Chats:           chats,
			Transcripts:     transcriptNumbers,
		},
		ManifestFile:     releaseStatic("RUNTIME_MANIFEST_FILE", "manifest.json"),
		MachineAgent:     d.MachineAgent,
		DocsReaderPath:   env("RUNTIME_DOCS_READER_PATH", "/agents/docs/"),
		DotPath:          appBase() + "/dot",
		DesignReaderPath: env("RUNTIME_DESIGN_READER_PATH", "/agents/design/"),
		Log:              machinesLog,
	}), stopRoute(d, stopper))
}

func machinesLog(level, msg string, kv ...any) {
	fs := make([]agent.F, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		k, _ := kv[i].(string)
		fs = append(fs, agent.F{K: k, V: kv[i+1]})
	}
	agent.Log(level, "machines: "+msg, fs...)
}

// procOwner is the owner uid of /proc/<pid>; false when the process is gone.
func procOwner(pid int) (int, bool) {
	st, err := os.Stat("/proc/" + strconv.Itoa(pid))
	if err != nil {
		return 0, false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(sys.Uid), true
}

// releaseStatic is a payload the release ships for the runtime to serve as it is (the app manifest, the CLI's API
// guide): the file the variable names, else <release>/runtime-static/<name> beside the release file.
func releaseStatic(variable, name string) string {
	if v := os.Getenv(variable); v != "" {
		return v
	}
	if rel := os.Getenv("RUNTIME_RELEASE_FILE"); rel != "" {
		return filepath.Join(filepath.Dir(rel), "runtime-static", name)
	}
	return ""
}

// healthFallbackVersion is the version the health route answers with when there is no release file: the one the build
// was linked with (a release archive, an image), or "0.0.0-development" for a build from source.
func healthFallbackVersion() string {
	if updatecheck.Comparable(agent.BuildVersion) {
		return agent.BuildVersion
	}
	return "0.0.0-development"
}

// profileLimitAccounts are the profiles whose vendor has a limits request and that have a credential now: the saved
// key, else the vendor CLI's sign-in. One account per profile today; the key of an entry carries the account, so a
// profile with several accounts lists each.
func profileLimitAccounts(store *providers.Store) []limits.Account {
	var out []limits.Account
	for _, p := range providers.Presets() {
		if _, ok := limits.VendorOf(p.ID); !ok || !store.Ready(p.ID) {
			continue
		}
		id := p.ID
		if home := p.Home; home != "" {
			// One more sign-in of Codex: the token its own home holds now, read and never renewed here.
			out = append(out, limits.Account{Profile: id, LoginUpdated: func() float64 {
				return fileChangedAt(filepath.Join(home, "auth.json"))
			}, Credential: func(context.Context) (limits.Credential, error) {
				login := limits.ReadCodexLogin(home)
				if login == nil {
					return limits.Credential{}, errors.New("the sign-in has no token")
				}
				return limits.Credential{Token: login.AccessToken, Account: login.AccountID, Login: true}, nil
			}})
			continue
		}
		out = append(out, limits.Account{Profile: id, LoginUpdated: func() float64 { return fileChangedAt(store.KeyFile(id)) }, Credential: func(ctx context.Context) (limits.Credential, error) {
			if key, err := store.Key(id); err == nil {
				return limits.Credential{Token: key}, nil
			}
			token, err := store.Credential(ctx, id)
			return limits.Credential{Token: token, Login: true}, err
		}})
	}
	return out
}

// fileChangedAt is when the file was last written (epoch seconds), 0 without one.
func fileChangedAt(path string) float64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return float64(st.ModTime().UnixMicro()) / 1e6
}

// apiLimitAccounts are the providers of the registry by API whose vendor tells the quota or balance of a key: one made
// from a preset (or a custom provider pointing at a known vendor host), with a key, still pointing at the vendor's own
// host (a key is never sent to an address the person typed).
func apiLimitAccounts(svc *extproviders.Service) []limits.Account {
	list, err := svc.Store.List()
	if err != nil {
		return nil
	}
	var out []limits.Account
	for _, p := range list {
		if p.KeyRef == "" {
			continue
		}
		preset := p.Preset
		if preset == "" {
			preset, _ = limits.APIPresetByHost(p.Host())
		}
		v, ok := limits.VendorOf(limits.APIProfile(preset))
		if !ok || preset == "" || !strings.EqualFold(p.Host(), v.Host) {
			continue
		}
		provider := p
		out = append(out, limits.Account{Profile: limits.APIProfile(preset), Account: p.ID, LoginUpdated: func() float64 { return float64(provider.UpdatedAt) / 1000 }, Credential: func(context.Context) (limits.Credential, error) {
			key, err := svc.Key(provider)
			return limits.Credential{Token: key}, err
		}})
	}
	return out
}
