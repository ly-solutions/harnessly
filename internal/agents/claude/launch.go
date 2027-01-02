package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/journal"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// ErrLauncher: the managed launcher must be an absolute path without control characters.
var ErrLauncher = errors.New("Managed Claude launcher must be an absolute path without control characters")

// LaunchConfig is what a Claude launch line is built from; the deployment fills it.
type LaunchConfig struct {
	// HooksPath is the `--settings` file (HookSettings), MCPConfigPath the `--mcp-config` file.
	HooksPath     string
	MCPConfigPath string
	// WorkspacePrompt is a workspace's system-prompt file; nil when workspaces have none.
	WorkspacePrompt func(workspaceID string) string
	// PluginDir is the folder of the plugin carrying the workspace's skills, loaded with --plugin-dir; nil, or "" from
	// it, loads none.
	PluginDir func() string
	// EnvPluginDirs are the folders of the hub's environment plugin (skills, documents, repositories and MCP servers of
	// the team, docs/hub/environment.md), each loaded with --plugin-dir after PluginDir; nil, or none, loads none.
	EnvPluginDirs func() []string
	// JoinDir is where several prompt files are joined into one for the bare CLI.
	JoinDir string
	// Launcher is the managed launcher to run instead of `claude`; "" runs `claude`.
	Launcher string
	// SkipPermissions adds --dangerously-skip-permissions when it says so.
	SkipPermissions func() bool
	// EditorScript gives (writing it if needed) the prompt editor script Claude gets as VISUAL and EDITOR; nil or an
	// error launches without it.
	EditorScript func() (string, error)
	// HumanEditorVar is the variable the editor script finds the person's own editor in.
	HumanEditorVar string
	// Profiles gives a launch on a backend profile its settings file; nil refuses such a launch.
	Profiles agents.ProfileLauncher
	// Apps gives a launch with apps their plugins, instructions and guard; nil refuses such a launch.
	Apps agents.AppLauncher
	// ExtraMCP gives, at every launch and resume, one more --mcp-config file (the person's MCP servers from Settings →
	// Connections, reached through the runtime) and the permission rules that let its tools run without asking. nil, or
	// "" from it, adds none.
	ExtraMCP func() (path string, allow []string)
	// ReadOnlyMCP gives a read-only chat its one MCP server: the hub that only finds and reads; nil or ""
	// leaves the chat with no MCP server.
	ReadOnlyMCP func() (path string, allow []string)
	// ReadGuardHook is the command line of the read step's PreToolUse hook (`harnessly hook read-guard`): with
	// it a read-only chat keeps the person's whole environment to read with, the hook allowing the calls that read and
	// refusing the writes; "" keeps the restricted mode of HRN-1915.
	ReadGuardHook string
	// ClaudeDir is Claude Code's folder, whose settings name the person's plugins: a lean start (LeanSettings) turns
	// some of them off.
	ClaudeDir            string
	DesktopMCP           string
	DesktopSandbox       string
	DesktopWritableRoots []string
}

// ErrNoProfiles: a launch names a backend profile and this deployment has none.
var ErrNoProfiles = errors.New("Backend profiles are not available on this machine")

// LaunchEnv keeps a Claude the runtime starts from updating itself mid-session: the machine installs new versions
// ahead of time, and the next session starts on them. It also keeps Claude on the terminal's own screen: in its
// fullscreen mode (the "tui": "fullscreen" setting, or a trial of it) Claude takes the alternate screen and the mouse,
// the pane has no history, and the wheel in the page's terminal scrolls Claude's own list of messages instead of the
// terminal's output.
const LaunchEnv = "DISABLE_AUTOUPDATER=1 CLAUDE_CODE_DISABLE_ALTERNATE_SCREEN=1"

// LauncherCommand is what runs Claude: `claude`, or the managed launcher single-quoted, after LaunchEnv.
// The runtime selects the scratch base for both the CLI and its output readers.
// A second assignment here would override the pane and the provider's env file.
func LauncherCommand(launcher string) (string, error) {
	if launcher == "" {
		return LaunchEnv + " " + Binary, nil
	}
	if !filepath.IsAbs(launcher) || strings.ContainsFunc(launcher, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", ErrLauncher
	}
	return LaunchEnv + " " + agents.ShellQuote(launcher), nil
}

// wrappedLauncher is LauncherCommand with the CLI under wrap (shell words), after the environment: `VAR=1 <wrap> claude`.
func wrappedLauncher(launcher, wrap string) (string, error) {
	command, err := LauncherCommand(launcher)
	if err != nil || wrap == "" {
		return command, err
	}
	return strings.Replace(command, LaunchEnv+" ", LaunchEnv+" "+wrap+" ", 1), nil
}

// LaunchFlags are `--model '<m>'` and `--effort <e>` of a choice, checked again first.
func LaunchFlags(l *agents.Launch) ([]string, error) {
	if l == nil {
		return nil, nil
	}
	if err := agents.CheckLaunch(l); err != nil {
		return nil, err
	}
	var flags []string
	if l.Model != nil && *l.Model != "" {
		flags = append(flags, "--model "+agents.ShellQuote(*l.Model))
	}
	if l.Effort != nil && *l.Effort != "" {
		flags = append(flags, "--effort "+*l.Effort)
	}
	return flags, nil
}

// EditorEnv is the environment that gives Claude the prompt editor. The person's editor is read by the pane's shell
// before VISUAL is replaced: assignments before a command expand left to right.
func EditorEnv(humanEditorVar, script string) string {
	return humanEditorVar + `="${VISUAL:-$EDITOR}" VISUAL=` + agents.ShellQuote(script) + " EDITOR=" + agents.ShellQuote(script)
}

// UltracodeSettings writes, next to the hooks settings file, a copy of it with `"ultracode": true` (rewritten only when
// its content changes) and gives its path. Claude Code takes ultracode for the session from this key and never saves
// it: a session started on it is the only way to start in the mode.
func UltracodeSettings(hooksPath string) (string, error) {
	raw, err := readSettingsFile(hooksPath)
	if err != nil {
		return "", err
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return "", err
	}
	settings["ultracode"] = true
	body, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", err
	}
	target := strings.TrimSuffix(hooksPath, ".json") + ".ultracode.json"
	return publishSettings(target, body)
}

// FastSettings writes, next to a settings file, a copy of it with `"fastMode"` set to on (rewritten only when its
// content changes) and gives its path: Claude Code reads one --settings.
func FastSettings(settingsPath string, on bool) (string, error) {
	raw, err := readSettingsFile(settingsPath)
	if err != nil {
		return "", err
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return "", err
	}
	settings["fastMode"] = on
	body, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", err
	}
	suffix := ".fast-off.json"
	if on {
		suffix = ".fast-on.json"
	}
	target := strings.TrimSuffix(settingsPath, ".json") + suffix
	return publishSettings(target, body)
}

// ClaudePermissionModes are Claude Code's names of the picker's permission modes (`--permission-mode`); `default` is
// the one that asks, named so by every version (2.1.319 calls it `manual` too).
var ClaudePermissionModes = map[wire.PermissionMode]string{
	wire.PermissionPlan:   "plan",
	wire.PermissionAsk:    "default",
	wire.PermissionBypass: "bypassPermissions",
}

// permissionFlags are how the launch's Claude asks before it acts. A launch that names a permission mode
// starts in it with --permission-mode, whatever the person's settings say (a `defaultMode` of theirs used to start a
// chat in plan mode). Never with --allow-dangerously-skip-permissions: Claude Code counts such a session as started
// with bypass, and its plan mode then «won't ask before most edits or commands». Without a mode the machine's default
// stands.
func (c LaunchConfig) permissionFlags(launch *agents.Launch) []string {
	if launch != nil && launch.Permission != "" {
		if mode, ok := ClaudePermissionModes[launch.Permission]; ok {
			return []string{"--permission-mode " + mode}
		}
		return nil
	}
	if c.SkipPermissions != nil && c.SkipPermissions() {
		return []string{"--dangerously-skip-permissions"}
	}
	return nil
}

// AllowSettings writes, next to a settings file, a copy of it with the rules added to permissions.allow (rewritten only
// when its content changes) and gives its path: Claude Code reads one --settings, so rules that change between launches
// go into a copy of the one the launch has.
func AllowSettings(settingsPath string, rules []string) (string, error) {
	return ruleSettings(settingsPath, "allow", rules)
}

// DenySettings is AllowSettings for permissions.deny: a denied tool is removed from the tool list the model sees.
func DenySettings(settingsPath string, rules []string) (string, error) {
	return ruleSettings(settingsPath, "deny", rules)
}

func ruleSettings(settingsPath, list string, rules []string) (string, error) {
	raw, err := readSettingsFile(settingsPath)
	if err != nil {
		return "", err
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return "", err
	}
	perms, _ := settings["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	have, _ := perms[list].([]any)
	for _, rule := range rules {
		if !slices.Contains(have, any(rule)) {
			have = append(have, rule)
		}
	}
	perms[list] = have
	settings["permissions"] = perms
	return writeSettingsVariant(settingsPath, list, settings)
}

// writeSettingsVariant writes settings beside settingsPath, named by kind and its content, and returns the path.
func writeSettingsVariant(settingsPath, kind string, settings map[string]any) (string, error) {
	body, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	target := strings.TrimSuffix(settingsPath, ".json") + "." + kind + "-" + hex.EncodeToString(sum[:8]) + ".json"
	return publishSettings(target, body)
}

// joinPromptFiles writes the files' trimmed texts, a blank line apart, into one file named by their hash: the bare
// CLI keeps only the last --append-system-prompt-file.
func (c LaunchConfig) joinPromptFiles(files []string) (string, error) {
	parts := make([]string, len(files))
	for i, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		parts[i] = jscompat.Trim(strings.ToValidUTF8(string(raw), "�"))
	}
	body := strings.Join(parts, "\n\n")
	sum := sha256.Sum256([]byte(body))
	target := filepath.Join(c.JoinDir, hex.EncodeToString(sum[:])[:16]+".md")
	if err := os.MkdirAll(c.JoinDir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(target, []byte(body+"\n"), 0o600); err != nil {
		return "", err
	}
	return target, nil
}

// Keep the familiar command for simple paths. A home or workspace name
// containing shell punctuation must still reach the CLI as a single literal.
func pathWord(path string) string {
	if path == "" || strings.IndexFunc(path, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-", r))
	}) >= 0 {
		return agents.ShellQuote(path)
	}
	return path
}

func (c LaunchConfig) promptFileFlags(workspaceID string, extra []string) ([]string, error) {
	workspacePrompt := ""
	if workspaceID != "" && c.WorkspacePrompt != nil {
		workspacePrompt = c.WorkspacePrompt(workspaceID)
	}
	if len(extra) == 0 {
		if workspacePrompt == "" {
			return nil, nil
		}
		return []string{"--append-system-prompt-file " + pathWord(workspacePrompt)}, nil
	}
	files := extra
	if workspacePrompt != "" {
		files = append([]string{workspacePrompt}, extra...)
	}
	if c.Launcher != "" {
		out := make([]string, len(files))
		for i, f := range files {
			out[i] = "--append-system-prompt-file " + agents.ShellQuote(f)
		}
		return out, nil
	}
	joined, err := c.joinPromptFiles(files)
	if err != nil {
		return nil, err
	}
	return []string{"--append-system-prompt-file " + agents.ShellQuote(joined)}, nil
}

// Flags are the launch flags in order: settings, MCP config, skills plugin, the apps' and the person's MCP configs,
// system-prompt files, permissions, model and effort.
func (c LaunchConfig) Flags(workspaceID string, launch *agents.Launch, promptFiles []string) (string, error) {
	flags, _, err := c.flagsAndWrap(workspaceID, launch, promptFiles)
	return flags, err
}

// flagsAndWrap are Flags and the words the CLI runs under: the apps' environment and wall (agents.ClaudeApps Env and
// Wrap), in that order.
func (c LaunchConfig) flagsAndWrap(workspaceID string, launch *agents.Launch, promptFiles []string) (string, string, error) {
	if launch != nil && launch.ReadOnly {
		flags, err := c.readOnlyFlags(workspaceID, launch, promptFiles)
		return flags, "", err
	}
	settings := pathWord(c.HooksPath)
	// settingsFile is the same file unquoted, for the apps' file to extend.
	settingsFile := c.HooksPath
	// lineEnv are the profile's own words of the launch line's environment (the GPT chat's pane header).
	lineEnv := ""
	disableMCP := false
	// excluded are the built-in MCP groups the profile does not advertise (ExcludableMCP).
	var excluded []string
	if launch != nil && launch.Profile != "" {
		// The profile's settings file is the hooks file plus the vendor's address, models and key helper. Claude Code
		// reads one --settings (the last one given), so it replaces the hooks file here, and the model goes in the file's
		// environment as well as in --model.
		if c.Profiles == nil {
			return "", "", ErrNoProfiles
		}
		if err := agents.CheckLaunch(launch); err != nil {
			return "", "", err
		}
		if launch.Effort != nil {
			m, ok := c.Profiles.Model(launch.Profile, *launch.Model)
			if !ok || !slices.Contains(m.Efforts, wire.Effort(*launch.Effort)) {
				return "", "", agents.ErrLaunchEffort
			}
		}
		if policy, ok := c.Profiles.(interface{ ClaudeMCPDisabled(string) bool }); ok {
			disableMCP = policy.ClaudeMCPDisabled(launch.Profile)
		}
		if policy, ok := c.Profiles.(interface{ ClaudeMCPExcluded(string) []string }); ok && !disableMCP {
			excluded = policy.ClaudeMCPExcluded(launch.Profile)
		}
		path, err := c.profileSettings(launch, c.HooksPath)
		if err != nil {
			return "", "", err
		}
		settings, settingsFile = agents.ShellQuote(path), path
		if e, ok := c.Profiles.(profileLineEnv); ok {
			lineEnv = e.ClaudeLineEnv(launch.Profile)
		}
	} else if launch != nil && launch.Ultracode {
		// Claude Code reads one --settings (the last one given): the mode goes into a copy of the hooks settings.
		path, err := UltracodeSettings(c.HooksPath)
		if err != nil {
			return "", "", err
		}
		settings, settingsFile = pathWord(path), path
	}
	// Fast mode is a setting too: a launch that names its modes says it either way, so a `fastMode` the person's
	// own settings keep (Claude Code saves /fast there) does not decide it. A profile's model has no fast mode.
	if launch != nil && launch.Profile == "" && (launch.Fast || launch.Permission != "") {
		path, err := FastSettings(settingsFile, launch.Fast)
		if err != nil {
			return "", "", err
		}
		settings, settingsFile = agents.ShellQuote(path), path
	}
	if launch != nil && launch.Lean && launch.Profile == "" {
		if path, err := LeanSettings(settingsFile, c.ClaudeDir, leanDeny(c.MCPConfigPath)...); err == nil {
			settings, settingsFile = agents.ShellQuote(path), path
			// Without the memory index the chat still keeps the person's standing rules.
			if digest := LeanMemoryFile(c.HooksPath, c.ClaudeDir); digest != "" {
				promptFiles = append(slices.Clone(promptFiles), digest)
			}
		}
	}
	// Excluded media tools are denied in a copy of the settings: the model is not offered them, while the rest of the
	// built-in server and every other server stay. A copy that cannot be written leaves the tools offered.
	var deniedTools []string
	if slices.Contains(excluded, ExcludeMedia) {
		deniedTools = MediaDeny(c.MCPConfigPath)
		if len(deniedTools) > 0 {
			if path, err := DenySettings(settingsFile, deniedTools); err == nil {
				settings, settingsFile = agents.ShellQuote(path), path
			} else {
				deniedTools = nil
			}
		}
	}
	noRuntime, noApps := slices.Contains(excluded, ExcludeRuntime), slices.Contains(excluded, ExcludeApps)
	// The person's MCP servers: their tools are allowed in a copy of the settings chosen above, which the apps' file
	// extends in turn. A copy that cannot be written leaves the tools asking.
	extraMCP, extraAllow := "", []string(nil)
	if !disableMCP && c.ExtraMCP != nil {
		extraMCP, extraAllow = c.ExtraMCP()
	}
	if extraMCP != "" && len(extraAllow) > 0 {
		if path, err := AllowSettings(settingsFile, extraAllow); err == nil {
			settings, settingsFile = agents.ShellQuote(path), path
		}
	}
	var apps agents.ClaudeApps
	launch = agents.WithActiveApps(launch, c.Apps)
	if launch != nil && len(launch.Apps) > 0 {
		// The apps' settings file is the one chosen above plus the app-guard hook: Claude reads one --settings.
		if c.Apps == nil {
			return "", "", agents.ErrNoApps
		}
		if err := agents.CheckLaunch(launch); err != nil {
			return "", "", err
		}
		launch = agents.WithLaunchableApps(launch, c.Apps)
	}
	if launch != nil && len(launch.Apps) > 0 {
		var err error
		if apps, err = c.Apps.ClaudeFor(launch.Conversation, launch.Apps, settingsFile); err != nil {
			// The chat does not wait on its apps: it starts without them, and the reason is in the apps' logs.
			launch, apps = agents.WithoutApps(launch, c.Apps, err), agents.ClaudeApps{}
		} else {
			settings = agents.ShellQuote(apps.Settings)
		}
	}
	mcp := pathWord(c.MCPConfigPath)
	if apps.RuntimeMCPConfig != "" {
		mcp = agents.ShellQuote(apps.RuntimeMCPConfig)
	}
	if c.DesktopSandbox != "" {
		if apps.Settings != "" {
			settingsFile = apps.Settings
		}
		path, err := desktopSandboxSettings(settingsFile, c.DesktopSandbox == "on", c.DesktopWritableRoots)
		if err != nil {
			return "", "", err
		}
		settings = agents.ShellQuote(path)
	}
	if c.DesktopMCP != "" {
		if apps.Settings != "" {
			settingsFile = apps.Settings
		} else if c.DesktopSandbox != "" {
			return "", "", errors.New("Mac CLI replacements are only available from a VM runtime")
		}
		path, err := DenySettings(settingsFile, []string{"Bash", "Read", "Edit", "Write", "Glob", "Grep"})
		if err != nil {
			return "", "", err
		}
		settings = agents.ShellQuote(path)
	}
	parts := []string{"--settings " + settings}
	if c.DesktopMCP != "" {
		parts = append(parts, "--mcp-config "+agents.ShellQuote(c.DesktopMCP))
	}
	if disableMCP {
		parts = append(parts, "--strict-mcp-config")
	} else if !noRuntime {
		parts = append(parts, "--mcp-config "+mcp)
	}
	if c.PluginDir != nil {
		if dir := c.PluginDir(); dir != "" {
			parts = append(parts, "--plugin-dir "+agents.ShellQuote(dir))
		}
	}
	if c.EnvPluginDirs != nil {
		for _, dir := range c.EnvPluginDirs() {
			parts = append(parts, "--plugin-dir "+agents.ShellQuote(dir))
		}
	}
	for _, dir := range apps.PluginDirs {
		parts = append(parts, "--plugin-dir "+agents.ShellQuote(dir))
	}
	if !disableMCP && !noApps && apps.MCPConfig != "" {
		parts = append(parts, "--mcp-config "+agents.ShellQuote(apps.MCPConfig))
	} else if host, ok := c.Apps.(agents.HostMCPLauncher); ok && !disableMCP && !noApps && (launch == nil || len(launch.Apps) == 0) {
		// A chat without apps has their server too, quiet until one turns on (internal/apps live.go). One that cannot be
		// written leaves the chat without it: apps then come with the agent's next start.
		if path, err := host.HostMCP(); err == nil && path != "" {
			parts = append(parts, "--mcp-config "+agents.ShellQuote(path))
		}
	}
	if extraMCP != "" && apps.Retoken != nil {
		// Under the apps' wall the file with the person's token reads as nothing: the agent gets a copy with its own.
		var err error
		if extraMCP, err = apps.Retoken(extraMCP); err != nil {
			extraMCP = ""
		}
	}
	if extraMCP != "" {
		parts = append(parts, "--mcp-config "+agents.ShellQuote(extraMCP))
	}
	if apps.PromptFile != "" {
		promptFiles = append(slices.Clone(promptFiles), apps.PromptFile)
	}
	prompts, err := c.promptFileFlags(workspaceID, promptFiles)
	if err != nil {
		return "", "", err
	}
	parts = append(parts, prompts...)
	parts = append(parts, c.permissionFlags(launch)...)
	flags, err := LaunchFlags(launch)
	if err != nil {
		return "", "", err
	}
	// A profile whose person typed the model (ANTHROPIC_MODEL of their own provider) is launched on that model: Claude
	// Code takes --model over the variable, so the flag is not given and the variable of the settings file decides.
	if launch != nil && launch.Profile != "" {
		if p, ok := c.Profiles.(profileModelPin); ok && p.ClaudeModelPinned(launch.Profile) {
			flags = slices.DeleteFunc(flags, func(f string) bool { return strings.HasPrefix(f, "--model ") })
		}
	}
	parts = append(parts, flags...)
	if disableMCP {
		journalLaunch(launch, nil)
	} else {
		configs := []string{apps.RuntimeMCPConfig, apps.MCPConfig, extraMCP}
		if noApps {
			configs[1] = ""
		}
		if noRuntime {
			configs[0] = ""
		} else {
			configs = append(configs, c.MCPConfigPath)
		}
		journalLaunch(launch, excludedNote(excluded, deniedTools), configs...)
	}
	return strings.Join(parts, " "), strings.TrimSpace(lineEnv + " " + apps.Env + " " + apps.Wrap), nil
}

// Restricted and subscription-only launches must validate the effective profile, not its name.
func (c LaunchConfig) profileSettings(l *agents.Launch, hooks string) (string, error) {
	if l.SubscriptionOnly || l.ReadOnly {
		p, ok := c.Profiles.(interface {
			SubscriptionSettings(string, string, string) (string, error)
		})
		if !ok {
			return "", ErrNoProfiles
		}
		return p.SubscriptionSettings(l.Profile, *l.Model, hooks)
	}
	return c.Profiles.ClaudeSettings(l.Profile, *l.Model, hooks)
}

// ReadOnlyTools are the only built-in tools of a read-only chat (agents.Launch.ReadOnly): Bash only for the commands
// of ReadOnlyAllow; whatever else it asks for is refused without a prompt.
const ReadOnlyTools = "Read,Grep,Glob,Bash"

// ReadOnlyAllow are the commands a read-only chat runs: git's reading ones, the tracker's and wiki's reads through the
// runtime, and the report of the hub's run. ReadOnlyDeny closes the ways they could write.
var (
	ReadOnlyAllow = []string{
		"Read", "Grep", "Glob",
		"Bash(git log:*)", "Bash(git show:*)", "Bash(git status:*)", "Bash(git diff:*)", "Bash(git blame:*)",
		"Bash(harnessly issue:*)", "Bash(harnessly issues:*)", "Bash(harnessly page:*)", "Bash(harnessly pages:*)",
		"Bash(harnessly connectors)", "Bash(harnessly connectors:*)", "Bash(harnessly connector read:*)",
		"Bash(harnessly connections)", "Bash(harnessly connections:*)",
		"Bash(harnessly dot report:*)", "Bash(harnessly dot search:*)", "Bash(harnessly dot chat-search:*)",
		"Bash(harnessly --help)", "Bash(harnessly dot --help)", "Bash(harnessly dot case)", "Bash(harnessly dot case --help)",
		"Bash(harnessly dot case list:*)", "Bash(harnessly dot case get:*)", "Bash(harnessly dot case focus:*)",
		"Bash(harnessly dot case questions:*)", "Bash(harnessly dot case missed:*)",
		// The filters a read pipes into: «git log | head» refused made workers think all of Bash was, and
		// end without a report.
		"Bash(head:*)", "Bash(tail:*)", "Bash(wc:*)", "Bash(grep:*)", "Bash(sort:*)", "Bash(uniq:*)", "Bash(cut:*)",
		"Bash(jq:*)", "Bash(date)", "Bash(date:*)",
	}
	ReadOnlyDeny = []string{
		"Edit", "Write", "NotebookEdit", "WebFetch", "WebSearch",
		"Bash(*--output*)", "Bash(*--ext-diff*)", "Bash(*--textconv*)", "Bash(sort:*-o*)", "Bash(tail:*-f*)", "Bash(tail:*-F*)", "Bash(date:*-s*)",
		"Bash(harnessly issue create:*)", "Bash(harnessly issue update:*)", "Bash(harnessly issue comment:*)",
		"Bash(harnessly page create:*)", "Bash(harnessly page update:*)",
		"Bash(harnessly connector act:*)", "Bash(harnessly connector trigger:*)",
	}
)

// ReadStepAllow are the built-in tools the read step is allowed besides ReadOnlyAllow: the skills, the
// deferred tools' search, the web search, the to-do list and subagents, whose calls the same hook watches.
var ReadStepAllow = []string{"Skill", "ToolSearch", "WebSearch", "TodoWrite", "Task", "Agent", "LS", "NotebookRead",
	"BashOutput", "ListMcpResourcesTool", "ReadMcpResourceTool"}

// readGuardDeny is what the read-guard hook answers when it could not run: the call is refused.
const readGuardDeny = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny",` +
	`"permissionDecisionReason":"The read check of this step could not run, so the call is refused to be safe."}}`

// ReadGuardSettings adds the read-guard hook to the PreToolUse hooks of settingsPath, failing closed: a hook that
// fails refuses the call.
func ReadGuardSettings(settingsPath, hook string) (string, error) {
	raw, err := readSettingsFile(settingsPath)
	if err != nil {
		return "", err
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return "", err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	line := "{ hl_out=$(" + hook + " 2>/dev/null); if [ $? -eq 0 ]; then printf '%s' \"$hl_out\"; else printf '%s' " +
		agents.ShellQuote(readGuardDeny) + "; fi; }"
	pre, _ := hooks["PreToolUse"].([]any)
	pre = append(pre, map[string]any{"matcher": "", "hooks": []any{map[string]any{"type": "command", "command": line, "timeout": 15}}})
	hooks["PreToolUse"] = pre
	settings["hooks"] = hooks
	return writeSettingsVariant(settingsPath, "readguard", settings)
}

// readOnlyFlags are the flags of a read-only chat: the CLI's restricted mode, which reads no settings file of
// the person or the project, with the built-in tools of ReadOnlyTools, no MCP server but the read-only hub
// (ReadOnlyMCP), no plugin and no app; the
// runtime's hooks settings with ReadOnlyAllow and ReadOnlyDeny; and dontAsk, so whatever the rules do not allow is
// refused, never put to a person and never skipped. A profile, the apps and the machine's skip-permissions do not
// apply. A CLI that does not know a flag fails to start: the chat does not run unrestricted.
func (c LaunchConfig) readOnlyFlags(workspaceID string, launch *agents.Launch, promptFiles []string) (string, error) {
	allow := ReadOnlyAllow
	mcpPath := ""
	if c.ReadOnlyMCP != nil {
		var extra []string
		if mcpPath, extra = c.ReadOnlyMCP(); mcpPath != "" {
			allow = append(append([]string{}, ReadOnlyAllow...), extra...)
		}
	}
	full := c.ReadGuardHook != "" && !launch.Light
	if full {
		allow = append(append([]string{}, allow...), ReadStepAllow...)
	}
	base := c.HooksPath
	if launch.Profile != "" {
		// Only the built-in subscription relay is supported in restricted mode.
		// Start from its transport settings, then add all normal read-only restrictions.
		if c.Profiles == nil {
			return "", ErrNoProfiles
		}
		if err := agents.CheckLaunch(launch); err != nil {
			return "", err
		}
		var err error
		base, err = c.profileSettings(launch, base)
		if err != nil {
			return "", err
		}
	}
	settings, err := AllowSettings(base, allow)
	if err != nil {
		return "", err
	}
	if settings, err = DenySettings(settings, ReadOnlyDeny); err != nil {
		return "", err
	}
	if c.ReadGuardHook != "" && !full {
		// A light run still pipes its reads and sends a report of many lines: the guard reads the whole command, where
		// the rules' prefixes alone would refuse it.
		if settings, err = ReadGuardSettings(settings, c.ReadGuardHook); err != nil {
			return "", err
		}
	}
	var parts []string
	if full {
		// The read step of a Metis run: the person's settings, plugins, skills, MCP servers and memory, the
		// read-guard hook allowing what reads (an MCP read too) and refusing writes, dontAsk refusing what neither allows.
		if settings, err = ReadGuardSettings(settings, c.ReadGuardHook); err != nil {
			return "", err
		}
		parts = []string{"--settings " + agents.ShellQuote(settings), "--permission-mode dontAsk"}
		if c.PluginDir != nil {
			if dir := c.PluginDir(); dir != "" {
				parts = append(parts, "--plugin-dir "+agents.ShellQuote(dir))
			}
		}
		if c.EnvPluginDirs != nil {
			for _, dir := range c.EnvPluginDirs() {
				parts = append(parts, "--plugin-dir "+agents.ShellQuote(dir))
			}
		}
	} else {
		parts = []string{"--settings " + agents.ShellQuote(settings), "--restricted", "--strict-mcp-config",
			"--tools " + agents.ShellQuote(ReadOnlyTools), "--permission-mode dontAsk"}
	}
	if mcpPath != "" {
		parts = append(parts, "--mcp-config "+agents.ShellQuote(mcpPath))
	}
	prompts, err := c.promptFileFlags(workspaceID, promptFiles)
	if err != nil {
		return "", err
	}
	parts = append(parts, prompts...)
	flags, err := LaunchFlags(&agents.Launch{Model: launch.Model, Effort: launch.Effort})
	if err != nil {
		return "", err
	}
	parts = append(parts, flags...)
	journalLaunch(launch, nil)
	return strings.Join(parts, " "), nil
}

// journalLaunch writes down an agent's launch with the MCP servers it is given, by their names: an agent
// that misses a tool reads in the journal whether it got the server at all.
func journalLaunch(launch *agents.Launch, note []string, configs ...string) {
	var names []string
	for _, p := range configs {
		p = strings.Trim(strings.TrimSpace(p), "'\"")
		if p == "" {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			names = append(names, filepath.Base(p)+"(unreadable)")
			continue
		}
		var cfg struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
		}
		if json.Unmarshal(raw, &cfg) != nil {
			continue
		}
		for name := range cfg.MCPServers {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	e := journal.Entry{Level: journal.Info, Source: journal.SourceAgent, Event: "agent.launch", Tool: "claude",
		Text: "mcp: " + strings.Join(names, ", ")}
	if len(note) > 0 {
		e.Text += "; excluded by the profile: " + strings.Join(note, ", ")
	}
	if launch != nil {
		e.Chat = launch.Conversation
		if len(launch.Apps) > 0 {
			e.Text += "; apps: " + strings.Join(launch.Apps, ", ")
		}
	}
	journal.Add(e)
}

// profileModelPin is a profile launcher that knows the profiles whose model the person set by hand.
type profileModelPin interface {
	ClaudeModelPinned(profile string) bool
}

// profileLineEnv is a profile launcher that adds words to a chat's launch-line environment: sh words, the pane's
// shell expanding them when the line runs (providers.Launcher).
type profileLineEnv interface {
	ClaudeLineEnv(profile string) string
}

func (c LaunchConfig) withEditor(command string) string {
	if c.EditorScript == nil {
		return command
	}
	script, err := c.EditorScript()
	if err != nil || script == "" {
		return command
	}
	return EditorEnv(c.HumanEditorVar, script) + " " + command
}

// LaunchCommand is the line that starts a new conversation (an initial prompt goes after it, see
// agents.WithInitialPrompt).
func (c LaunchConfig) LaunchCommand(workspaceID string, launch *agents.Launch, promptFiles []string) (string, error) {
	flags, wrap, err := c.flagsAndWrap(workspaceID, launch, promptFiles)
	if err != nil {
		return "", err
	}
	launcher, err := wrappedLauncher(c.Launcher, wrap)
	if err != nil {
		return "", err
	}
	return c.withEditor(launcher + " " + flags), nil
}

// ResumeCommand is the line that resumes a conversation; the id must be a UUID.
func (c LaunchConfig) ResumeCommand(sessionID, workspaceID string, launch *agents.Launch) (string, error) {
	return c.ResumeWithPrompts(sessionID, workspaceID, launch, nil)
}

func (c LaunchConfig) ResumeWithPrompts(sessionID, workspaceID string, launch *agents.Launch, prompts []string) (string, error) {
	if !agents.IsUUID(sessionID) {
		return "", errors.New("Invalid session ID format: " + sessionID)
	}
	flags, wrap, err := c.flagsAndWrap(workspaceID, launch, prompts)
	if err != nil {
		return "", err
	}
	launcher, err := wrappedLauncher(c.Launcher, wrap)
	if err != nil {
		return "", err
	}
	return c.withEditor(launcher + " --resume " + sessionID + " " + flags), nil
}
