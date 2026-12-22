package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/agentbrowser/provision"
	"github.com/ly-solutions/harnessly/internal/agentlogin"
	"github.com/ly-solutions/harnessly/internal/agentnet"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/cliupdate"
	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/basepkg"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/heavy"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/preview"
	"github.com/ly-solutions/harnessly/internal/selfupdate"
	"github.com/ly-solutions/harnessly/internal/voice/engine"
)

// Settings → General → «Проверка машины»: what may quietly not work on this machine, and how to put it right.
//
//	GET  <platform>/machine/checks       {checks: [{id, ok, title, detail, fix_command, fixable, …}]}
//	POST <platform>/machine/checks/fix   {id, explicit?}: the fix of that check, then the checks again
//
// Every check and every fix is in the table below; the page names a check by its id and nothing else, so it can make
// the runtime run no command of its own. A fix the button may do needs no root and touches only the account's own
// files: a line in the shell's profile that puts ~/.local/bin on PATH, and the hub's update of this machine's programs.
// The rest is a command for the person to run (fix_command). The only addresses asked are the public download hosts
// of the voice model and server, and only when the model is still to be downloaded.

type machineCheck struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Title string `json:"title"`
	// Detail is what was seen (a version, a path, the error): the page's own text says what the check is about.
	Detail     string `json:"detail"`
	FixCommand string `json:"fix_command"`
	// Fixable: POST …/fix with this id does it.
	Fixable bool `json:"fixable"`

	// The rest is there only when the installation document says it (machine_checks_custom.go). Description and Button are
	// in the runtime's language, Texts in both; Source is sourceInstallation for a check of the installation's own.
	Description string      `json:"description,omitempty"`
	Button      string      `json:"button,omitempty"`
	Texts       *checkTexts `json:"texts,omitempty"`
	Source      string      `json:"source,omitempty"`
}

// machineProbe is what the checks look at; a test puts its own in.
type machineProbe struct {
	// AgentBrowser inspects local readiness without starting a download.
	AgentBrowser func(context.Context) machineCheck
	GOOS         string
	Home         string
	DataDir      string
	// BinDir is the folder of the runtime's binary.
	BinDir string
	Tools  func() preflight.Result
	// ShellPath is the PATH of the person's login shell.
	ShellPath func() string
	// Shell is the person's login shell.
	Shell string
	// HasDecoder: ffmpeg is there.
	HasDecoder func() bool
	// Voice is the runtime's own recognition when it is the one this machine uses or may use; nil otherwise.
	Voice func() *engine.Engine
	// Update keeps a hub machine's programs; nil for another runtime.
	Update *selfupdate.Updater
	// Free is the room left on the disk of a path, in bytes.
	Free func(path string) (uint64, bool)
	// Reach is nil when an address answers.
	Reach func(ctx context.Context, url string) error
	// GitIdentity reads the account's configured Git author.
	GitIdentity func() gitPerson
	// SetGitIdentity writes git's global user.name and user.email for the account.
	SetGitIdentity func(name, email string) error
	// LookPath finds a program on the runtime's PATH.
	LookPath func(string) (string, error)
	// Exists says a file is there.
	Exists func(string) bool
	User   string
	// Invalidate drops what the tool check keeps, after a fix.
	Invalidate func()
	// AppsBoundary probes the wall around the agents of chats with apps (internal/apps/boundary.go); applies false on
	// a machine with no apps, where there is nothing to wall.
	AppsBoundary func() (applies bool, err error)
	// ReadFile reads a file of the machine (a sysctl under /proc/sys).
	ReadFile func(string) ([]byte, error)
	// PreviewOrigins are the preview slots' public origins (RUNTIME_PREVIEW_PUBLIC_ORIGINS or RUNTIME_PREVIEW_DOMAIN);
	// nil when the preview goes by ports or by path, where there is no name to resolve.
	PreviewOrigins func() []string
	// PreviewDNS resolves the slots' names (preview.CheckOrigins).
	PreviewDNS func(ctx context.Context, origins []string) []preview.OriginCheck
	// CLIs is what the updater of the agent CLIs saw (agent_clis.go); nil shows nothing. UpdateCLIs runs it now.
	CLIs       func() []cliupdate.Status
	UpdateCLIs func(ctx context.Context)
	// LaunchEnvUndeclared: the machine is a hub's and its deployment has not said which variables of its own a
	// provider's launch may not set (extproviders.ReservedPrefixesEnv; set and empty says "none").
	LaunchEnvUndeclared func() bool
	// Connected says the person has a connection of their own beside the agents' accounts (agent_checks.go).
	Connected func() bool
	// Answered says an agent finished a turn since then: its way to the model is open.
	Answered func(cli string, since time.Time) bool
	// Net looks whether a model's address answers through a proxy (nil for direct); nil leaves the network unchecked.
	Net func(ctx context.Context, cli, host string, light bool, proxy *agentnet.ProxyURL) hubproto.ProviderCheck
	// Defaults is what the machine took of the installation's settings (hub_defaults.go); nil shows nothing of them.
	Defaults func() *defaultsState
	// RunLogin runs a shell script in the account's login shell (used by install:* fixes).
	RunLogin func(ctx context.Context, script string, extraEnv ...string) (preflight.LoginResult, error)
	// EnvDir holds per-agent env files (proxy, keys) sourced before running agent installers.
	EnvDir string
	// LookTool finds a program on the runtime's PATH and takes no launcher of harnessly's for it.
	LookTool func(string) (string, error)
	// BringNode puts the publishers' Node.js in the runtime's own folder, on the runtime's PATH.
	BringNode func(context.Context) error
	// RefreshMachine pushes updated agent/tool state to the hub after an install.
	RefreshMachine func()
	// AskBasepkg asks the machine's root basepkg service (or voice downloader) to install an item.
	// handled is true when the request was accepted by the service/voice downloader.
	AskBasepkg func(id string) (handled bool, err error)
}

// pkgInstall is the command that installs an item of the base package here (internal/basepkg: one list for the checks,
// the root service and the card).
func (p machineProbe) pkgInstall(id string) string {
	it, ok := basepkg.ByID(id)
	if !ok {
		return ""
	}
	m := basepkg.Detect(p.LookPath, p.GOOS)
	if m == "" {
		m = basepkg.Apt
	}
	return basepkg.Command(m, []basepkg.Item{it})
}

// localBin is ~/.local/bin, where install.sh puts the programs of an install of the person's own account and where
// Claude Code's installer puts claude.
func (p machineProbe) localBin() string { return filepath.Join(p.Home, ".local", "bin") }

// onPath says a folder is on a PATH.
func onPath(dir, path string) bool {
	for _, d := range filepath.SplitList(path) {
		if filepath.Clean(d) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

// profileFile is the start file of the person's shell that a PATH line goes into.
func (p machineProbe) profileFile() (file, line string) {
	switch filepath.Base(p.Shell) {
	case "zsh":
		return filepath.Join(p.Home, ".zshrc"), `export PATH="$HOME/.local/bin:$PATH"`
	case "bash":
		return filepath.Join(p.Home, ".bashrc"), `export PATH="$HOME/.local/bin:$PATH"`
	case "fish":
		return filepath.Join(p.Home, ".config", "fish", "conf.d", "harnessly-path.fish"), "fish_add_path -g $HOME/.local/bin"
	default:
		return filepath.Join(p.Home, ".profile"), `export PATH="$HOME/.local/bin:$PATH"`
	}
}

// pathFixCommand is the shell command of the PATH fix: one line appended to the shell's start file.
func (p machineProbe) pathFixCommand() string {
	file, line := p.profileFile()
	rel := "~/" + strings.TrimPrefix(file, p.Home+"/")
	if filepath.Base(p.Shell) == "fish" {
		return "fish_add_path -U $HOME/.local/bin"
	}
	return fmt.Sprintf("echo '%s' >> %s", line, rel)
}

// fixPath appends the PATH line to the shell's start file, unless the file names ~/.local/bin already.
func (p machineProbe) fixPath() error {
	file, line := p.profileFile()
	if raw, err := os.ReadFile(file); err == nil && strings.Contains(string(raw), ".local/bin") {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "\n# harnessly: programs in ~/.local/bin (harnessly, claude)\n%s\n", line)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// fullProfile: install.sh installed this machine into the person's own account (services of the account).
func (p machineProbe) fullProfile() bool {
	return p.Exists(filepath.Join(p.Home, ".harnessly", "install-manifest"))
}

const (
	gib = 1 << 30
	mib = 1 << 20
)

func (p machineProbe) run(ctx context.Context) []machineCheck {
	var (
		tools   preflight.Result
		reached = map[string]error{}
		author  gitPerson
		wg      sync.WaitGroup
		mu      sync.Mutex
	)
	var eng *engine.Engine
	if p.Voice != nil {
		eng = p.Voice()
	}
	var needs engine.Needs
	var eligible error
	if eng != nil {
		eligible = eng.Eligible()
		needs = eng.Needs()
	}
	probe := func(url string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := p.Reach(ctx, url)
			mu.Lock()
			reached[url] = err
			mu.Unlock()
		}()
	}
	if eng != nil && eligible == nil && !needs.Offline {
		if needs.Model != nil {
			probe(eng.ModelURL(*needs.Model))
		}
		if needs.Binary {
			probe(eng.BinaryURL())
		}
	}
	var network []machineCheck
	wg.Add(2)
	go func() {
		defer wg.Done()
		tools = p.Tools()
		network = p.networkChecks(ctx, installedAgents(tools, nativeAntigravityEnabled()))
	}()
	go func() { defer wg.Done(); author = p.GitIdentity() }()
	wg.Wait()

	var out []machineCheck
	add := func(c machineCheck) { out = append(out, c) }

	// The agents' terminal and their work.
	tmux := machineCheck{ID: "tmux", OK: tools.Tmux.Installed && tools.Tmux.Compatible, Title: "tmux 2.9+"}
	if !tmux.OK {
		tmux.FixCommand = p.pkgInstall("tmux")
		if tools.Tmux.Installed && tools.Tmux.Version != nil {
			tmux.Detail = "tmux " + *tools.Tmux.Version
		}
	}
	add(tmux)
	gitOK := tools.Git.Installed
	git := machineCheck{ID: "git", OK: gitOK, Title: "git"}
	if !gitOK {
		git.FixCommand = p.pkgInstall("git")
	}
	add(git)
	installed := installedAgents(tools, nativeAntigravityEnabled())
	agentCLI := machineCheck{ID: "agent_cli", OK: len(installed) > 0, Title: "Claude Code / Codex"}
	if !agentCLI.OK {
		agentCLI.FixCommand = "curl -fsSL https://claude.ai/install.sh | bash"
		agentCLI.Detail = "npm install -g @openai/codex"
	}
	add(agentCLI)
	out = append(out, p.loginChecks(installed)...)
	out = append(out, versionChecks(installed)...)
	out = append(out, network...)
	if p.CLIs != nil {
		for _, c := range cliChecks(p.CLIs()) {
			add(c)
		}
	}
	if gitOK {
		identity := machineCheck{ID: "git_identity", OK: author.Name != "" && author.Email != "", Title: "git user.name / user.email"}
		if !identity.OK {
			var commands []string
			if author.Name == "" {
				commands = append(commands, `git config --global user.name "Your Name"`)
			}
			if author.Email == "" {
				commands = append(commands, "git config --global user.email you@example.com")
			}
			identity.FixCommand = strings.Join(commands, " && ")
			// The person who opened the page is who commits here: their email is the one the sign-in carries.
			_, identity.Fixable = author.missingFrom(personFrom(ctx))
			identity.Fixable = identity.Fixable && p.SetGitIdentity != nil
		}
		add(identity)
	}

	// ~/.local/bin on the PATH of the person's shell: the harnessly command and claude are there.
	if dir := p.localBin(); p.Exists(filepath.Join(dir, "harnessly")) || p.Exists(filepath.Join(dir, "claude")) || p.BinDir == dir {
		path := machineCheck{ID: "local_bin_path", OK: onPath(dir, p.ShellPath()), Title: "~/.local/bin in PATH"}
		if !path.OK {
			path.FixCommand, path.Fixable = p.pathFixCommand(), true
			path.Detail, _ = p.profileFile()
		}
		add(path)
	}

	// The harnessly command beside the runtime (an install by an older hub has none).
	if p.Update != nil {
		cli := machineCheck{ID: "cli", OK: p.Exists(filepath.Join(p.BinDir, "harnessly")), Title: "harnessly"}
		if !cli.OK {
			cli.FixCommand = p.Update.Command()
			cli.Fixable = p.Update.Status().Mode == "auto"
		}
		add(cli)
	}

	// The services outlive the person's logout only with lingering (an install of the person's own account on Linux).
	if p.GOOS == "linux" && p.fullProfile() && p.User != "" {
		linger := machineCheck{ID: "linger", OK: p.Exists(filepath.Join("/var/lib/systemd/linger", p.User)), Title: "loginctl enable-linger"}
		if !linger.OK {
			linger.FixCommand = "sudo loginctl enable-linger " + p.User
		}
		add(linger)
	}

	// Voice input.
	ffmpeg := machineCheck{ID: "ffmpeg", OK: p.HasDecoder(), Title: "ffmpeg"}
	if !ffmpeg.OK {
		ffmpeg.FixCommand = p.pkgInstall("ffmpeg")
	}
	add(ffmpeg)
	if eng != nil && !eng.UsesRemote() {
		builtin := machineCheck{ID: "voice_engine", OK: eligible == nil, Title: "whisper-server"}
		if eligible != nil {
			builtin.Detail = eligible.Error()
			if p.GOOS == "darwin" {
				builtin.FixCommand = "brew install whisper-cpp"
			}
		}
		add(builtin)
		if eligible == nil {
			download := machineCheck{ID: "voice_download", OK: true, Title: "huggingface.co, github.com"}
			var failed []string
			for url, err := range reached {
				if err != nil {
					failed = append(failed, hostOf(url)+": "+err.Error())
				}
			}
			switch {
			case needs.Offline && (needs.Model != nil || needs.Binary):
				download.OK = false
				download.Detail = "RUNTIME_VOICE_DOWNLOAD=off"
			case len(failed) > 0:
				download.OK = false
				download.Detail = strings.Join(failed, "; ")
			}
			if !download.OK && needs.Model != nil {
				download.FixCommand = fmt.Sprintf("mkdir -p %s && curl -fL -o %s %s", filepath.Dir(needs.ModelPath),
					needs.ModelPath, eng.ModelURL(*needs.Model))
			}
			add(download)
		}
	}

	// The wall between the agent of a chat with apps and the apps (a Linux mount namespace): without it the chat starts
	// guarded by the hook alone.
	if p.GOOS == "linux" && p.AppsBoundary != nil {
		if applies, err := p.AppsBoundary(); applies {
			wall := machineCheck{ID: "apps_boundary", OK: err == nil, Title: "bubblewrap"}
			if err != nil {
				wall.Detail, wall.FixCommand = err.Error(), p.boundaryFix(err)
			}
			if errors.Is(err, apps.ErrKernelGap) {
				// bwrap works here: the words about installing it would send the person after the wrong thing.
				wall.ID, wall.Title = "apps_boundary_kernel", "kernel (Landlock)"
			}
			add(wall)
		}
	}

	if p.AgentBrowser != nil {
		add(p.AgentBrowser(ctx))
	}

	// Room on the disk of the data folder: 1 GiB, and the model that is still to come.
	if free, ok := p.Free(p.DataDir); ok {
		want := uint64(gib)
		if eng != nil && needs.Model != nil {
			want += uint64(needs.Model.Size)
		}
		disk := machineCheck{ID: "disk", OK: free >= want, Title: p.DataDir}
		if !disk.OK {
			disk.Detail = fmt.Sprintf("%d MB / %d MB", free/mib, want/mib)
			disk.FixCommand = "du -sh " + filepath.Join(p.DataDir, "*") + " | sort -h"
		}
		add(disk)
	}

	if c := p.previewCheck(ctx); c != nil {
		add(*c)
	}
	if p.Defaults != nil {
		out = append(out, defaultsChecks(p.Defaults())...)
	}
	if p.LaunchEnvUndeclared != nil && p.LaunchEnvUndeclared() {
		add(machineCheck{ID: "launch_env_reserved", Title: extproviders.ReservedPrefixesEnv,
			FixCommand: extproviders.ReservedPrefixesEnv + "=ACME_,WRAPPER_"})
	}
	return out
}

// defaultsChecks are where the machine differs from what the installation declared for it. Both appear only then: a machine
// with a policy or a line of its own on purpose has nothing to put right unless the installation locks the value.
func defaultsChecks(s *defaultsState) []machineCheck {
	if s == nil {
		return nil
	}
	var out []machineCheck
	// `peers = false` is the operator's answer; a file that does not know the key is one written before it.
	if s.of(hubproto.DefaultMessages).Why == whyPolicyUnset && s.PolicyFile != "" {
		out = append(out, machineCheck{ID: "installation_peers_off", Title: filepath.Base(s.PolicyFile), Detail: s.PolicyFile,
			FixCommand: appendLineCommand(s.PolicyFile, hubproto.PolicyKeyPeers+" = true")})
	}
	// The same for `setup`: without it neither the checks nor the providers of the document reach the machine.
	if s.SetupUnset && s.PolicyFile != "" {
		out = append(out, machineCheck{ID: "installation_setup_off", Title: filepath.Base(s.PolicyFile), Detail: s.PolicyFile,
			FixCommand: appendLineCommand(s.PolicyFile, hubproto.PolicyKeySetup+" = true")})
	}
	var differs []string
	for _, v := range s.Settings {
		if v.Deviation {
			by := v.Variable
			if v.Why == whyRefused {
				by = hubDefaultsEnv
			}
			differs = append(differs, fmt.Sprintf("machines.%s: %s, %s (%s)", v.Key, v.Installation.Value, v.Value, by))
		}
	}
	if len(differs) > 0 {
		out = append(out, machineCheck{ID: "installation_deviation", Title: s.Source, Detail: strings.Join(differs, "; ")})
	}
	return out
}

// appendLineCommand is the shell command that adds a line to a file, as root when this account cannot write it.
func appendLineCommand(file, line string) string {
	quoted := "'" + strings.ReplaceAll(file, "'", `'\''`) + "'"
	if syscall.Access(file, 2) == nil {
		return fmt.Sprintf(`printf '\n%s\n' >> %s`, line, quoted)
	}
	return fmt.Sprintf(`printf '\n%s\n' | sudo tee -a %s`, line, quoted)
}

// previewCheck is the preview_dns check, nil when the slots have no public names.
func (p machineProbe) previewCheck(ctx context.Context) *machineCheck {
	if p.PreviewOrigins == nil || p.PreviewDNS == nil {
		return nil
	}
	origins := p.PreviewOrigins()
	if len(origins) == 0 {
		return nil
	}
	c := previewDNSCheck(p.PreviewDNS(ctx, origins))
	return &c
}

// previewDNSCheck: the slots' names resolve. A name that does not (NXDOMAIN) leaves the panel without a view over https
// although the slots listen here. A name of another address is in order: a reverse proxy may stand there.
func previewDNSCheck(checks []preview.OriginCheck) machineCheck {
	c := machineCheck{ID: "preview_dns", OK: true, Title: "preview DNS"}
	var bad []string
	for _, o := range checks {
		if o.State == preview.OriginNotFound || o.State == preview.OriginError {
			bad = append(bad, o.Host)
		}
	}
	if len(bad) > 0 {
		c.OK = false
		c.Detail = strings.Join(bad, ", ") + ": " + preview.OriginsHint(checks)
		c.FixCommand = "harnessly doctor preview"
	}
	return c
}

// boundaryFix is the command that lets bwrap make the wall: the package, or the setting of the kernel that refuses the
// user namespace it needs; "" when none of those is the cause (the detail says what bwrap said).
func (p machineProbe) boundaryFix(err error) string {
	if errors.Is(err, apps.ErrNoBwrap) {
		return p.pkgInstall("bubblewrap")
	}
	if errors.Is(err, apps.ErrSelfSSH) {
		return apps.SelfSSHFix
	}
	if errors.Is(err, apps.ErrKernelGap) {
		return ""
	}
	sysctl := func(name string) string {
		if p.ReadFile == nil {
			return ""
		}
		raw, err := p.ReadFile("/proc/sys/" + strings.ReplaceAll(name, ".", "/"))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(raw))
	}
	switch {
	case sysctl("user.max_user_namespaces") == "0":
		return "echo user.max_user_namespaces=15000 | sudo tee /etc/sysctl.d/60-harnessly-userns.conf && sudo sysctl --system"
	case sysctl("kernel.unprivileged_userns_clone") == "0":
		return "echo kernel.unprivileged_userns_clone=1 | sudo tee /etc/sysctl.d/60-harnessly-userns.conf && sudo sysctl --system"
	case sysctl("kernel.apparmor_restrict_unprivileged_userns") == "1":
		// Ubuntu lets only programs with an AppArmor profile make one; the apparmor package carries bwrap's.
		return "sudo apparmor_parser -r /etc/apparmor.d/bwrap-userns-restrict"
	}
	return ""
}

// fix runs the fix of a check; only the checks marked fixable have one.
func (p machineProbe) fix(ctx context.Context, id string) error {
	switch id {
	case "local_bin_path":
		return p.fixPath()
	case "git_identity":
		who, ok := p.GitIdentity().missingFrom(personFrom(ctx))
		if p.SetGitIdentity == nil || !ok {
			return errNoFix
		}
		return p.SetGitIdentity(who.Name, who.Email)
	case "cli":
		if p.Update == nil || p.Update.Status().Mode != "auto" {
			return errNoFix
		}
		err := p.Update.Apply(ctx)
		if errors.Is(err, selfupdate.ErrBusy) {
			return nil
		}
		return err
	}
	if strings.HasPrefix(id, "agent_cli_version_") && p.UpdateCLIs != nil {
		p.UpdateCLIs(ctx)
		return nil
	}
	if target, ok := strings.CutPrefix(id, "agent_cli_old_"); ok && loginCommands[target] != "" {
		return p.install(ctx, target) // The vendor's installer puts the newest version in place.
	}
	if target, ok := strings.CutPrefix(id, "install:"); ok {
		return p.install(ctx, target)
	}
	return errNoFix
}

// install installs an allowlisted agent CLI (claude, codex, antigravity) or basepkg tool on this machine.
func (p machineProbe) install(ctx context.Context, target string) error {
	switch target {
	case "claude":
		return p.installUserCLI(ctx, "claude", "curl -fsSL https://claude.ai/install.sh | bash 2>&1 </dev/null")
	case "antigravity":
		return p.installUserCLI(ctx, "antigravity", "curl -fsSL https://antigravity.google/cli/install.sh | bash 2>&1 </dev/null")
	case "codex":
		// One at a time: the page's button and a sign-in that found no Codex install into the same folder.
		codexInstall.Lock()
		defer codexInstall.Unlock()
		node, err := p.nodeForCodex(ctx)
		if err != nil {
			return err
		}
		root := filepath.Join(cliupdate.Dir(p.Home), "codex")
		localBin := p.localBin()
		script := node.Before() + `set -e
root=` + agents.ShellQuote(root) + `
localbin=` + agents.ShellQuote(localBin) + `
mkdir -p "$root" "$localbin"
rm -rf "$root/install.tmp"
npm install --prefix "$root/install.tmp" --no-save --no-fund --no-audit --loglevel=error @openai/codex@latest 2>&1 </dev/null
ver=$("$root/install.tmp/node_modules/.bin/codex" --version 2>&1 </dev/null | head -n 1 | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true)
[ -n "$ver" ] || ver="latest"
rm -rf "$root/$ver"
mv "$root/install.tmp" "$root/$ver"` + node.After(`"$root/$ver"`, "codex") + `
ln -sfn "$root/$ver/node_modules/.bin/codex" "$localbin/codex"`
		return p.installUserCLI(ctx, "codex", script)
	default:
		return p.installBasepkgItem(ctx, target)
	}
}

var codexInstall sync.Mutex

var (
	msgNoNode = locale.T("Codex needs Node.js, and this machine has none: install Node.js and try again.",
		"Для Codex нужен Node.js, а на этой машине его нет: установите Node.js и попробуйте ещё раз.")
	msgNoNodeWhy = locale.T("Codex needs Node.js, and it could not be brought to this machine: ",
		"Для Codex нужен Node.js, а поставить его на эту машину не удалось: ")
	msgNoRegistry = locale.T("The machine could not download Codex: the npm registry did not answer. Check its network or proxy and try again.",
		"Не удалось скачать Codex: реестр npm не ответил. Проверьте сеть или прокси машины и попробуйте ещё раз.")
	msgNoRoom = locale.T("There is no room on the machine's disk for Codex.", "На диске машины не хватает места для Codex.")
)

// nodeForCodex finds npm and node for Codex, which comes as an npm package: the login shell's, the runtime's, or, where
// there are none, the Node.js the runtime brings.
func (p machineProbe) nodeForCodex(ctx context.Context) (cliupdate.Node, error) {
	look := p.LookTool
	if look == nil {
		look = lookTool
	}
	find := func() (cliupdate.Node, bool) {
		return cliupdate.FindNode(basepkg.LookPast(p.ShellPath(), heavy.Marker), look)
	}
	node, ok := find()
	if ok {
		return node, nil
	}
	if p.BringNode != nil {
		if err := p.BringNode(ctx); err != nil {
			return node, errors.New(msgNoNodeWhy.String() + err.Error())
		}
		if node, ok = find(); ok {
			return node, nil
		}
	}
	return node, errors.New(msgNoNode.String())
}

// npmFailure is what an npm run that failed means in the person's words; "" when only npm's own words say it.
func npmFailure(out string) string {
	for _, code := range []string{"ENOTFOUND", "EAI_AGAIN", "ECONNREFUSED", "ECONNRESET", "ETIMEDOUT", "ERR_SOCKET_TIMEOUT", "ENETUNREACH"} {
		if strings.Contains(out, code) {
			return msgNoRegistry.String()
		}
	}
	if strings.Contains(out, "ENOSPC") {
		return msgNoRoom.String()
	}
	return ""
}

func (p machineProbe) installUserCLI(ctx context.Context, provider, script string) error {
	if p.RunLogin == nil {
		return errNoFix
	}
	prefix := ""
	if p.EnvDir != "" {
		prefix = agents.EnvSourcePrefix(p.EnvDir, provider)
	}
	res, err := p.RunLogin(ctx, prefix+script)
	if err != nil {
		return err
	}
	if res.Exit != 0 {
		if words := npmFailure(res.Stdout); provider == "codex" && words != "" {
			return errors.New(words)
		}
		tail := installErrorTail(res.Stdout)
		if tail != "" {
			return fmt.Errorf("%s install failed (exit %d): %s", provider, res.Exit, tail)
		}
		return fmt.Errorf("%s install failed (exit %d)", provider, res.Exit)
	}
	_ = p.fixPath()
	if p.Invalidate != nil {
		p.Invalidate()
	}
	if p.Tools != nil {
		tools := p.Tools()
		var ok bool
		switch provider {
		case "claude":
			ok = tools.Claude.Installed
		case "antigravity":
			ok = tools.Antigravity.Installed
		case "codex":
			ok = tools.Codex.Installed
		default:
			ok = true
		}
		if !ok {
			tail := installErrorTail(res.Stdout)
			if tail != "" {
				return fmt.Errorf("%s installer finished, but %s is still not detected: %s", provider, provider, tail)
			}
			return fmt.Errorf("%s installer finished, but %s is still not detected on this machine", provider, provider)
		}
	}
	return nil
}

func (p machineProbe) installBasepkgItem(ctx context.Context, id string) error {
	it, ok := basepkg.ByID(id)
	if !ok {
		return errNoFix
	}
	if p.AskBasepkg != nil {
		handled, err := p.AskBasepkg(id)
		if err != nil {
			return err
		}
		if handled {
			if id != basepkg.VoiceID && p.LookPath != nil {
				p.waitBasepkgInstalled(ctx, it, 20*time.Second)
			}
			return nil
		}
	}
	cmd := p.pkgInstall(id)
	if p.RunLogin == nil || cmd == "" {
		if cmd != "" {
			return fmt.Errorf("run on machine: %s", cmd)
		}
		return errNoFix
	}
	m := basepkg.Detect(p.LookPath, p.GOOS)
	if m == basepkg.Brew {
		res, err := p.RunLogin(ctx, cmd+" 2>&1 </dev/null")
		if err != nil {
			return err
		}
		if res.Exit != 0 {
			return fmt.Errorf("install %s failed (exit %d): %s", id, res.Exit, installErrorTail(res.Stdout))
		}
		return nil
	}
	// On Linux without the root basepkg service, use passwordless sudo if available; otherwise return the command.
	body := strings.TrimPrefix(cmd, "sudo ")
	var script string
	if m == basepkg.Apt {
		script = "sudo -n true 2>/dev/null || exit 126\nsudo -n apt-get update -qq 2>&1 </dev/null && sudo -n DEBIAN_FRONTEND=noninteractive " + body + " 2>&1 </dev/null"
	} else {
		script = "sudo -n true 2>/dev/null || exit 126\nsudo -n " + body + " 2>&1 </dev/null"
	}
	res, err := p.RunLogin(ctx, script)
	if err != nil {
		return err
	}
	if res.Exit == 126 {
		return fmt.Errorf("run on machine: %s", cmd)
	}
	if res.Exit != 0 {
		return fmt.Errorf("install %s failed (exit %d): %s", id, res.Exit, installErrorTail(res.Stdout))
	}
	return nil
}

func (p machineProbe) waitBasepkgInstalled(ctx context.Context, it basepkg.Item, maxWait time.Duration) {
	hasBin := func() bool {
		for _, bin := range it.Bins {
			if path, err := p.LookPath(bin); err == nil && (!it.NoSnap || !basepkg.IsSnap(path)) {
				return true
			}
		}
		return false
	}
	if hasBin() {
		return
	}
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	tick := time.NewTicker(1500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-tick.C:
			if hasBin() {
				return
			}
		}
	}
}

func installErrorTail(out string) string {
	out = agentlogin.StripANSI(out)
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	s := strings.Join(lines, " / ")
	if r := []rune(s); len(r) > 280 {
		s = "…" + string(r[len(r)-280:])
	}
	return s
}

var errNoFix = errors.New("this check has no fix the runtime may make")

type personKey struct{}

// withPerson tells the checks who has the page open: the name and the email of the sign-in.
func withPerson(ctx context.Context, name, email string) context.Context {
	return context.WithValue(ctx, personKey{}, gitPerson{Name: name, Email: email})
}

// withSessionPerson puts the page session's person into the context of a check; nobody when the session names no one.
func withSessionPerson(ctx context.Context, d deps, r *http.Request) context.Context {
	if d.Claims == nil {
		return ctx
	}
	claims := d.Claims(r)
	if claims == nil {
		return ctx
	}
	str := func(k string) string { s, _ := claims[k].(string); return strings.TrimSpace(s) }
	email := str("email")
	if email == "" && strings.Contains(str("sub"), "@") {
		email = str("sub")
	}
	return withPerson(ctx, str("name"), email)
}

type gitPerson struct{ Name, Email string }

func (p gitPerson) missingFrom(who gitPerson) (gitPerson, bool) {
	if who.Email == "" || (p.Name == "" && who.Name == "") {
		return gitPerson{}, false
	}
	if p.Name != "" {
		who.Name = ""
	}
	if p.Email != "" {
		who.Email = ""
	}
	return who, who.Name != "" || who.Email != ""
}

func personFrom(ctx context.Context) gitPerson {
	p, _ := ctx.Value(personKey{}).(gitPerson)
	return p
}

// --- the machine as it is ------------------------------------------------------------------------------------------

// reachTimeout bounds one look at a download host.
const reachTimeout = 6 * time.Second

// reachCache keeps a host's answer for ten minutes: the page asks often, the hosts are not asked as often.
var reachCache = struct {
	sync.Mutex
	m map[string]reachAnswer
}{m: map[string]reachAnswer{}}

type reachAnswer struct {
	err error
	at  time.Time
}

// reach asks an address for its headers (a redirect is followed, nothing is downloaded).
func reach(ctx context.Context, url string) error {
	reachCache.Lock()
	if a, ok := reachCache.m[url]; ok && time.Since(a.at) < 10*time.Minute {
		reachCache.Unlock()
		return a.err
	}
	reachCache.Unlock()
	ctx, cancel := context.WithTimeout(ctx, reachTimeout)
	defer cancel()
	err := func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			var uerr interface{ Unwrap() error }
			if errors.As(err, &uerr) && uerr.Unwrap() != nil {
				return uerr.Unwrap()
			}
			return err
		}
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			return errors.New(resp.Status)
		}
		return nil
	}()
	reachCache.Lock()
	reachCache.m[url] = reachAnswer{err, time.Now()}
	reachCache.Unlock()
	return err
}

func freeBytes(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true
}

func pathExists(p string) bool { _, err := os.Stat(p); return err == nil }

func gitIdentity(path string) gitPerson {
	read := func(key string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Read the system and both global files (including XDG includes), outside any checkout.
		cmd := exec.CommandContext(ctx, "git", "config", "--get", key)
		cmd.Dir = "/"
		cmd.Env = append(os.Environ(), "PATH="+path)
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	return gitPerson{Name: read("user.name"), Email: read("user.email")}
}

// setGitIdentity writes the person's name (when the sign-in has one) and email into git's global config.
func setGitIdentity(path string) func(name, email string) error {
	return func(name, email string) error {
		set := func(key, value string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "git", "config", "--global", key, value)
			cmd.Env = append(os.Environ(), "PATH="+path)
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("git config %s: %w: %s", key, err, strings.TrimSpace(string(out)))
			}
			return nil
		}
		if name != "" {
			if err := set("user.name", name); err != nil {
				return err
			}
		}
		if email != "" {
			return set("user.email", email)
		}
		return nil
	}
}

// ownVoice is the runtime's recognition engine where this machine has no service of the operator's.
func ownVoice(dataDir string) func() *engine.Engine {
	return func() *engine.Engine {
		if externalVoice() {
			return nil
		}
		return builtinVoice(dataDir).eng
	}
}

func newMachineProbe(d deps, self *selfupdate.Updater) machineProbe {
	tools := d.Tools
	if tools == nil {
		tools = preflight.Shared(d.Home)
	}
	binDir := ""
	if exe, err := os.Executable(); err == nil {
		if p, err := filepath.EvalSymlinks(exe); err == nil {
			exe = p
		}
		binDir = filepath.Dir(exe)
	}
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	shell := tools.LoginShell()
	dictation := newVoice(d.DataDir)
	return machineProbe{
		AgentBrowser: func(ctx context.Context) machineCheck { return checkAgentBrowser(ctx, d.DataDir) },
		GOOS:         runtime.GOOS, Home: d.Home, DataDir: d.DataDir, BinDir: binDir, User: name, Shell: shell,
		Tools: tools.Runtime, ShellPath: tools.ShellPath, HasDecoder: dictation.HasDecoder, Voice: ownVoice(d.DataDir),
		Update: self, Free: freeBytes, Reach: reach, GitIdentity: func() gitPerson { return gitIdentity(tools.ShellPath()) },
		SetGitIdentity: func(name, email string) error { return setGitIdentity(tools.ShellPath())(name, email) },
		LookPath:       exec.LookPath, Exists: pathExists, Invalidate: tools.Invalidate, ReadFile: os.ReadFile,
		LaunchEnvUndeclared: func() bool { return launchEnvUndeclared(os.Getenv, os.LookupEnv) },
		Defaults:            func() *defaultsState { return defaultsNow(d.DataDir) },
		RunLogin:            tools.RunLogin,
		Connected:           connectedModels(d),
		Answered:            answeredLately(d),
		Net:                 agentNetLook(),
		EnvDir:              agentEnvDir(d.DataDir),
		LookTool:            lookTool,
		BringNode: func(ctx context.Context) error {
			_, err := installOwnTool(ctx, d.DataDir, "node")
			return err
		},
		RefreshMachine: d.RefreshMachine,
		AskBasepkg: func(id string) (bool, error) {
			inbox := basepkgInbox(d.DataDir)
			_ = basepkg.WriteSkip(inbox, id, false)
			if id == basepkg.VoiceID {
				go prefetchVoice(d.DataDir)
				return true, nil
			}
			if os.Getenv("HARNESSLY_BASEPKG_STATE") == "" {
				return installOwnTool(context.Background(), d.DataDir, id)
			}
			return true, basepkg.Ask(inbox, time.Now())
		},
		CLIs: func() []cliupdate.Status {
			u := agentCLIs(d)
			if cliAutoUpdate() {
				u.Poke(context.Background())
			}
			return u.Status()
		},
		UpdateCLIs:     func(ctx context.Context) { agentCLIs(d).Run(ctx) },
		PreviewOrigins: standalonePreviewOrigins, PreviewDNS: previewOriginChecks,
		AppsBoundary: func() (bool, error) {
			root := apps.Open(d.DataDir).Root
			if _, err := os.Stat(root); err != nil {
				return false, nil
			}
			if err := appBoundary().Ready(root); err != nil {
				return true, err
			}
			return true, appBoundary().Gaps()
		},
	}
}

func machineCheckRoutes(d deps, self *selfupdate.Updater) []gate.Route {
	probe := newMachineProbe(d, self)
	if h := machineDefaults.Load(); h != nil {
		h.followChecks(customChecksFor(d))
	}
	answer := func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		ctx = withSessionPerson(ctx, d, r)
		installation := installationChecksOf(d)
		own := installation.results(ctx)
		checks := probe.run(ctx)
		// The self-test needs tmux: without it the tmux check already says what is wrong.
		if d.Tmux != nil && tmuxReady(checks) {
			checks = append(checks, withScreenChecks(newSelftest(d.Tmux).run(ctx))...)
		}
		peerJSON(w, http.StatusOK, map[string]any{"checks": installation.merge(checks, own())})
	}
	return []gate.Route{
		{
			Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/machine/checks") },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					w.Header().Set("Allow", "GET")
					peerJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
					return
				}
				if !d.SessionOK(r) {
					peerJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
					return
				}
				answer(w, r)
			}),
		},
		{
			Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/machine/checks/fix") },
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
				var body struct {
					ID string `json:"id"`
					// Explicit: the person pressed this check's own button.
					Explicit bool `json:"explicit"`
				}
				raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<10))
				if err == nil {
					err = json.Unmarshal(raw, &body)
				}
				if err != nil {
					peerJSON(w, http.StatusBadRequest, map[string]string{"error": "id"})
					return
				}
				if strings.HasPrefix(body.ID, hubproto.CustomCheckPrefix) {
					if status, err := fixInstallationCheck(d, body.ID, body.Explicit); err != nil {
						peerJSON(w, status, map[string]string{"error": err.Error()})
						return
					}
					answer(w, r)
					return
				}
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Minute)
				defer cancel()
				ctx = withSessionPerson(ctx, d, r)
				if err := probe.fix(ctx, body.ID); err != nil {
					status := http.StatusInternalServerError
					if errors.Is(err, errNoFix) {
						status = http.StatusBadRequest
					}
					peerJSON(w, status, map[string]string{"error": err.Error()})
					return
				}
				probe.Invalidate()
				if probe.RefreshMachine != nil && strings.HasPrefix(body.ID, "install:") {
					probe.RefreshMachine()
				}
				answer(w, r)
			}),
		},
		{
			// What the installation declared for this machine and what is in force (hub_defaults.go): no secret and no address.
			Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/machine/config") },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					w.Header().Set("Allow", "GET")
					peerJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
					return
				}
				if !d.SessionOK(r) {
					peerJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
					return
				}
				peerJSON(w, http.StatusOK, machineConfig(d))
			}),
		},
		{
			// harnessly doctor config: the same for the command on this machine.
			Match: func(r *http.Request) bool { return pathIs(r, "/api/cli/machine/config") },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if d.CLI == nil || !d.CLI.OK(r) {
					peerJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
					return
				}
				if r.Method != http.MethodGet {
					w.Header().Set("Allow", "GET")
					peerJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
					return
				}
				peerJSON(w, http.StatusOK, machineConfig(d))
			}),
		},
		{
			// harnessly doctor preview: the slots' origins this runtime uses and what DNS says of each.
			Match: func(r *http.Request) bool { return pathIs(r, "/api/cli/preview/check") },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if d.CLI == nil || !d.CLI.OK(r) {
					peerJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
					return
				}
				if r.Method != http.MethodGet {
					w.Header().Set("Allow", "GET")
					peerJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
					return
				}
				ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
				defer cancel()
				var origins []string
				if probe.PreviewOrigins != nil {
					origins = probe.PreviewOrigins()
				}
				peerJSON(w, http.StatusOK, previewCheckReport(ctx, origins))
			}),
		},
	}
}

// tmuxReady: the tmux check is there and passed.
func tmuxReady(checks []machineCheck) bool {
	for _, c := range checks {
		if c.ID == "tmux" {
			return c.OK
		}
	}
	return false
}

// chromeProbes keeps a probe's answer for a while: each probe starts a real Chrome, and the checks page is opened often.
var chromeProbes struct {
	sync.Mutex
	key  string
	at   time.Time
	info provision.Inspection
	err  error
}

const chromeProbeTTL = 5 * time.Minute

func cachedChromeProbe(ctx context.Context, path, data string) (provision.Inspection, error) {
	key := path + "\x00" + data + "\x00" + os.Getenv("RUNTIME_BROWSER_CHROME_ARGS") + "\x00" + os.Getenv("RUNTIME_BROWSER_MODE")
	if st, err := os.Stat(path); err == nil {
		key += "\x00" + st.ModTime().String()
	}
	chromeProbes.Lock()
	defer chromeProbes.Unlock()
	if chromeProbes.key == key && time.Since(chromeProbes.at) < chromeProbeTTL {
		return chromeProbes.info, chromeProbes.err
	}
	info, err := provision.Probe(ctx, path, data)
	if ctx.Err() == nil {
		chromeProbes.key, chromeProbes.at, chromeProbes.info, chromeProbes.err = key, time.Now(), info, err
	}
	return info, err
}

// agentBrowserConfig is how the check reads the browser setup: the environment, here so a test can say what the machine has.
var agentBrowserConfig = provision.FromEnv

func checkAgentBrowser(ctx context.Context, data string) machineCheck {
	check := machineCheck{ID: "agent_browser", Title: "Agent browser", OK: true}
	if strings.EqualFold(os.Getenv("RUNTIME_BROWSER"), "off") {
		check.Detail = "Disabled by RUNTIME_BROWSER=off"
		return check
	}
	if os.Getenv("RUNTIME_BROWSER_CDP") != "" {
		check.Detail = "External CDP browser; display and sandbox are managed externally"
		return check
	}
	cfg := agentBrowserConfig(data)
	path, snap, err := provision.Find(cfg)
	if err == nil && path == "" && snap != "" {
		path = snap
	}
	if err == nil && path == "" {
		check.Detail = "Chrome for Testing will be downloaded and verified on first use; mode: " + provision.Mode(os.Getenv("RUNTIME_BROWSER_MODE")) + "; sandbox: not yet checked"
		err = provision.DownloadSupport(cfg)
	}
	if err == nil && path != "" {
		var info provision.Inspection
		info, err = cachedChromeProbe(ctx, path, data)
		check.Detail = fmt.Sprintf("%s; %s; mode: %s; sandbox: %s", path, info.Version, info.Mode, info.Sandbox)
	}
	if err != nil {
		check.OK = false
		check.Detail += "; " + err.Error()
		var diagnostic *provision.Diagnostic
		if errors.As(err, &diagnostic) {
			check.FixCommand = diagnostic.Command
		}
	}
	return check
}

// launchEnvUndeclared: a hub's machine whose deployment did not set extproviders.ReservedPrefixesEnv, so a provider's
// launch variables are checked against harnessly's own families only.
func launchEnvUndeclared(get func(string) string, look func(string) (string, bool)) bool {
	if strings.TrimSpace(get("RUNTIME_HUB_URL")) == "" {
		return false
	}
	_, set := look(extproviders.ReservedPrefixesEnv)
	return !set
}
