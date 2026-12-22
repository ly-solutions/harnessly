package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/cliupdate"
	"github.com/ly-solutions/harnessly/internal/basepkg"
	"github.com/ly-solutions/harnessly/internal/codexaccounts"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/heavy"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/providers"
)

// CLI installs and model discovery have independent clocks. Disabling automatic installs
// leaves discovery on, and an install cannot hold up an account's list.
const modelsEvery = providers.VendorModelsEvery

var (
	cliUpdatersMu sync.Mutex
	cliUpdaters   = map[string]*cliupdate.Updater{}
)

func cliAutoUpdate() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("RUNTIME_CLI_AUTOUPDATE")))
	return v != "off" && v != "0" && v != "false"
}

// agentCLIs is the updater of the home's CLIs, one per process.
func agentCLIs(d deps) *cliupdate.Updater {
	cliUpdatersMu.Lock()
	defer cliUpdatersMu.Unlock()
	if u := cliUpdaters[d.Home]; u != nil {
		return u
	}
	tools := d.Tools
	if tools == nil {
		tools = preflight.Shared(d.Home)
	}
	u := cliupdate.New(cliupdate.Deps{
		Shell: tools, EnvDir: agentEnvDir(d.DataDir), Home: d.Home,
		Node: func() cliupdate.Node {
			n, _ := cliupdate.FindNode(basepkg.LookPast(tools.ShellPath(), heavy.Marker), lookTool)
			return n
		},
		Log: log.Printf,
		Changed: func(cli string) {
			tools.Invalidate()
			if cli == "codex" {
				go refreshCodexModels(context.Background(), d, true)
			}
		},
	})
	cliUpdaters[d.Home] = u
	return u
}

// Page opens and the timer share the same in-flight run and cooldown per source.
type modelRefresh struct {
	mu      sync.Mutex
	started time.Time
	busy    bool
	again   bool
}

func (r *modelRefresh) run(force bool, refresh func()) {
	r.mu.Lock()
	if r.busy {
		r.again = r.again || force
		r.mu.Unlock()
		return
	}
	if !force && time.Since(r.started) < modelsEvery {
		r.mu.Unlock()
		return
	}
	for {
		r.busy, r.started = true, time.Now()
		r.mu.Unlock()
		refresh()
		r.mu.Lock()
		if !r.again {
			break
		}
		r.again = false
	}
	r.busy = false
	r.mu.Unlock()
}

var codexRefresh, claudeRefresh, providerRefresh modelRefresh

// Initialize is an SDK control request, with no user turn and no saved session.
// Unsupported CLI versions fall back to aliases and the account's own cache.
func refreshClaudeModels(ctx context.Context, d deps, force bool) {
	if d.ClaudeLive == nil {
		return
	}
	claudeRefresh.run(force, func() {
		tools := d.Tools
		if tools == nil {
			tools = preflight.Shared(d.Home)
		}
		if !tools.Runtime().Claude.LoggedIn {
			d.ClaudeLive.Clear()
			return
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		const script = `printf '%s\n' '{"type":"control_request","request_id":"catalog","request":{"subtype":"initialize"}}' | claude --safe-mode --strict-mcp-config --no-session-persistence --print --verbose --input-format stream-json --output-format stream-json 2>/dev/null`
		res, err := tools.RunLogin(ctx, agents.EnvSourcePrefix(agentEnvDir(d.DataDir), "claude")+script)
		if err == nil && res.Exit == 0 && d.ClaudeLive.Update(res.Stdout) && d.RefreshMachine != nil {
			d.RefreshMachine()
		}
	})
}

// Codex owns each account's auth and model cache. Pin the home inside the login shell
// so a shell profile cannot accidentally direct every probe to the default account.
func loadCodexCatalogs(ctx context.Context, shell agents.LoginRunner, main, envDir string, st *codexaccounts.Store) {
	homes := []string{main}
	if st != nil {
		list, err := st.List()
		if err == nil {
			for _, a := range list {
				if st.SignedIn(a.ID) {
					homes = append(homes, st.Home(a.ID))
				}
			}
		}
	}
	for _, home := range homes {
		if ctx.Err() != nil {
			return
		}
		probe, cancel := context.WithTimeout(ctx, 30*time.Second)
		script := agents.EnvSourcePrefix(envDir, "codex") + "command -v codex >/dev/null 2>&1 || exit 0\nCODEX_HOME=" + agents.ShellQuote(home) + " codex debug models >/dev/null 2>&1 </dev/null"
		result, err := shell.RunLogin(probe, script)
		cancel()
		if ctx.Err() == nil && (err != nil || result.Exit != 0) {
			log.Print("codex: model list refresh failed; keeping cached models")
		}
	}
}

func refreshCodexModels(ctx context.Context, d deps, force bool) {
	codexRefresh.run(force, func() {
		tools := d.Tools
		if tools == nil {
			tools = preflight.Shared(d.Home)
		}
		loadCodexCatalogs(ctx, tools, providers.CodexHome(d.Home), agentEnvDir(d.DataDir), codexLoginStore.Load())
		if d.GPTModelsChanged != nil {
			d.GPTModelsChanged()
		}
		if d.RefreshMachine != nil {
			d.RefreshMachine()
		}
	})
}

func refreshModelLists(ctx context.Context, d deps) {
	var wg sync.WaitGroup
	wg.Go(func() { refreshCodexModels(ctx, d, false) })
	wg.Go(func() { refreshClaudeModels(ctx, d, false) })
	providerRefresh.run(false, func() {
		var providersWG sync.WaitGroup
		var vendorChanged bool
		providersWG.Go(func() { extProvidersFor(d).RefreshCatalogs(ctx) })
		providersWG.Go(func() { chatgptService(d).RefreshCatalogs(ctx) })
		providersWG.Go(func() { vendorChanged = providers.RefreshVendorModels(ctx, voiceStore(d.DataDir), nil, false) })
		providersWG.Go(func() { voiceLiveService(d).RefreshModels(ctx) })
		providersWG.Wait()
		if vendorChanged && d.RefreshMachine != nil {
			d.RefreshMachine()
		}
	})
	wg.Wait()
}

func runAgentCLIs(ctx context.Context, d deps) {
	if cliAutoUpdate() {
		go agentCLIs(d).Loop(ctx)
	}
	t := time.NewTimer(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// A login or a page open may have shifted the two cooldowns independently.
			t.Reset(time.Minute)
			refreshModelLists(ctx, d)
		}
	}
}

// pokeAgentCLIs is a page open: a check of the CLIs when the last is old enough, and the lists.
func pokeAgentCLIs(d deps) {
	if cliAutoUpdate() {
		agentCLIs(d).Poke(context.Background())
	}
	go refreshModelLists(context.Background(), d)
}

func agentCLIRoutes(d deps) []gate.Route {
	return []gate.Route{{
		Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/agents/refresh") },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				peerJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
				return
			}
			if !d.SessionOK(r) {
				peerJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
				return
			}
			pokeAgentCLIs(d)
			peerJSON(w, http.StatusAccepted, map[string]any{"clis": agentCLIs(d).Status()})
		}),
	}}
}

// cliChecks are the machine checks of the CLIs' versions: what runs, the latest, the last update.
func cliChecks(list []cliupdate.Status) []machineCheck {
	var out []machineCheck
	for _, s := range list {
		if s.State == cliupdate.StateMissing {
			continue
		}
		c := machineCheck{ID: "agent_cli_version_" + s.CLI, OK: true, Title: s.Label}
		if s.Version != "" {
			c.Title += " " + s.Version
		}
		var parts []string
		switch s.State {
		case cliupdate.StateOK:
			if s.Latest != "" {
				parts = append(parts, "последняя версия")
			}
		case cliupdate.StateUpdating:
			parts = append(parts, "обновляется до "+s.Latest)
		case cliupdate.StateManaged:
			parts = append(parts, s.Detail)
			c.FixCommand = manualUpdateCommand(s.CLI)
			c.Fixable = true
		case cliupdate.StateShadowed, cliupdate.StateFailed:
			c.OK = false
			parts = append(parts, s.Detail)
			c.Fixable = true
		}
		if !s.UpdatedAt.IsZero() && s.From != s.To {
			parts = append(parts, "обновлён "+s.From+" → "+s.To+" "+s.UpdatedAt.Local().Format("02.01 15:04"))
		}
		if s.Path != "" {
			parts = append(parts, s.Path)
		}
		c.Detail = strings.Join(parts, " · ")
		if !c.OK && s.State == cliupdate.StateShadowed {
			c.FixCommand = "ln -sfn <новая копия> " + s.Path
		}
		out = append(out, c)
	}
	return out
}

func manualUpdateCommand(cli string) string {
	switch cli {
	case "claude":
		return "sudo claude update"
	case "codex":
		return "sudo npm install -g @openai/codex@latest"
	default:
		return ""
	}
}

// codexLiveModels are the «gpt-live» models of the Codex a chat starts (cliupdate.LiveModels).
func codexLiveModels(d deps) []string {
	for _, s := range agentCLIs(d).Status() {
		if s.CLI == "codex" && s.Real != "" {
			return cliupdate.LiveModels(s.Real)
		}
	}
	tools := d.Tools
	if tools == nil {
		tools = preflight.Shared(d.Home)
	}
	if p, err := lookPathIn("codex", tools.ShellPath()); err == nil {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return cliupdate.LiveModels(real)
		}
	}
	return nil
}

// lookPathIn finds a program along a PATH value.
func lookPathIn(name, path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", os.ErrNotExist
}
