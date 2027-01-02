package claude

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/agents"
)

// TranslateHook turns a hook report (`<event>` as the status hook script names it, and Notification's type) into a
// work-state event; false for a name that is not a hook event (the report then means "look again").
func TranslateHook(event, notificationType string) (agents.Event, bool) {
	kind := agents.EventKind(event)
	if !slices.Contains(agents.HookEventKinds, kind) {
		return agents.Event{}, false
	}
	if kind == agents.Notification {
		return agents.Event{Kind: kind, NotificationType: notificationType}, true
	}
	return agents.Event{Kind: kind}, true
}

// HookEvents pairs each Claude Code hook with the event name the status hook script is called with.
var HookEvents = []struct{ Hook, Event string }{
	{"SessionStart", "session-start"},
	{"UserPromptSubmit", "prompt-submit"},
	{"Notification", "notification"},
	{"Stop", "stop"},
	{"StopFailure", "stop-failure"},
	{"PreCompact", "pre-compact"},
	{"PostCompact", "post-compact"},
}

// PermissionHookTimeout is how long, in seconds, Claude lets the permission hook wait for the person: a day. Its dialog
// stands in the terminal meanwhile and takes an answer there too.
const PermissionHookTimeout = 24 * 60 * 60

// HookSettingsConfig is what the `--settings` file of a launch points at.
type HookSettingsConfig struct {
	// StatusHook and Statusline are the absolute paths of the two scripts the runtime writes.
	StatusHook string
	Statusline string
	// StatusCLI is the command line of the status hook's own program (`'<cli>' hook status`, hlcli): one process that
	// writes the event to the spool and delivers it. The script stays behind it for a CLI that is gone or older than
	// the command. "" runs the script alone.
	StatusCLI string
	// Allow are permissions granted without asking (the runtime's own MCP servers, current and former names).
	Allow []string
	// PermissionHook is the absolute path of the script Claude's PermissionRequest runs: it asks the runtime for the
	// person's decision and prints it. "" registers none, and permissions are read off the screen alone.
	PermissionHook string
	// BudgetHook is the absolute path of the hub's limit script (hooksetup); "" leaves the settings as they were. It
	// runs beside the status hook on UserPromptSubmit and on every PreToolUse, where it can stop the chat.
	BudgetHook string
	// HookTimeout is each hook's timeout in seconds (3 when 0); the script returns at once, so it hardly matters.
	HookTimeout int
	// AppsLiveHook is the command line of the live hook of the apps (`harnessly hook app-context --live`): on
	// UserPromptSubmit it tells the agent of the apps turned on or off in its chat since it started. "" adds none.
	AppsLiveHook string
	// VoiceGuardHook is the command line of the voice mode's PreToolUse hook (`harnessly hook voice-guard`): while the
	// person talks to the chat by voice, a call that reaches outside asks first. "" adds none.
	VoiceGuardHook string
	// DesktopHook is the command line of the hook that tells the agent which Harnessly Desktop the chat is written
	// from (`harnessly hook desktop-context`, internal/desktoporigin), on UserPromptSubmit and SessionStart; "" adds none.
	DesktopHook string
	// DesignHook is the command line of the hooks of a chat that edits a design (`harnessly hook`), which design-work
	// and design-verify follow. "" adds none.
	DesignHook string
}

// DesignHookTimeout is how long Claude waits for the design hooks: a few small files read and written.
const DesignHookTimeout = 10

// designWork runs the hook only for a call that names a board: every other one costs a shell match and no process.
func designWork(cmd string) string {
	return `hl_in=$(cat); case "$hl_in" in *.dc.html*) printf '%s' "$hl_in" | ` + cmd + ` design-work 2>/dev/null || true;; esac`
}

// AppsLiveHookTimeout is how long Claude waits for the live hook: one call to the runtime on loopback.
const AppsLiveHookTimeout = 10

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type hookEntry struct {
	Matcher string        `json:"matcher"`
	Hooks   []hookCommand `json:"hooks"`
}

// shScript runs one of our hook scripts with sh, and does nothing when the file is gone. A bare `sh "missing"` exits
// with 2, and Claude Code reads exit 2 of UserPromptSubmit as «block the prompt»: one script the CLI cannot see (a
// moved data folder, a sandbox, an update rewriting it) would then refuse every message of the chat.
func shScript(script, args string) string {
	word := `"` + script + `"`
	if strings.ContainsAny(script, "\\\"$`") {
		word = agents.ShellQuote(script)
	}
	cmd := "[ ! -f " + word + " ] || sh " + word
	if args != "" {
		cmd += " " + args
	}
	return cmd
}

func budgetCommand(script, hook string, timeout int) hookCommand {
	return hookCommand{Type: "command", Command: shScript(script, "claude "+hook), Timeout: timeout}
}

// orderedHooks writes the hooks object in HookEvents order.
type orderedHooks []struct {
	name  string
	entry []hookEntry
}

func (h orderedHooks) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, e := range h {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(e.name)
		v, err := marshalNoEscape(e.entry)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func marshalNoEscape(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// HookSettings is the `--settings` file Claude is launched with, byte for byte as the previous runtime wrote it
// (JSON indented by two spaces, a final newline): the lifecycle hooks calling the status hook script, the status line
// script, the allowed tools, and peer messages accepted across permission modes.
func HookSettings(c HookSettingsConfig) []byte {
	timeout := c.HookTimeout
	if timeout == 0 {
		timeout = 3
	}
	hooks := orderedHooks{}
	for _, e := range HookEvents {
		status := shScript(c.StatusHook, e.Event)
		if c.StatusCLI != "" {
			status = c.StatusCLI + " " + e.Event + " 2>/dev/null || " + status
		}
		cmds := []hookCommand{{Type: "command", Command: status, Timeout: timeout}}
		if c.BudgetHook != "" && e.Hook == "UserPromptSubmit" {
			cmds = append(cmds, budgetCommand(c.BudgetHook, e.Hook, timeout))
		}
		if c.DesktopHook != "" && (e.Hook == "UserPromptSubmit" || e.Hook == "SessionStart") {
			cmds = append(cmds, hookCommand{Type: "command", Command: c.DesktopHook + " 2>/dev/null || true", Timeout: timeout})
		}
		if c.AppsLiveHook != "" && e.Hook == "UserPromptSubmit" {
			cmds = append(cmds, hookCommand{Type: "command", Command: c.AppsLiveHook, Timeout: AppsLiveHookTimeout})
		}
		if c.DesignHook != "" && e.Hook == "Stop" {
			cmds = append(cmds, hookCommand{Type: "command", Command: c.DesignHook + " design-verify 2>/dev/null || true", Timeout: DesignHookTimeout})
		}
		hooks = append(hooks, struct {
			name  string
			entry []hookEntry
		}{e.Hook, []hookEntry{{Matcher: "", Hooks: cmds}}})
	}
	if c.PermissionHook != "" {
		hooks = append(hooks, struct {
			name  string
			entry []hookEntry
		}{"PermissionRequest", []hookEntry{{Matcher: "", Hooks: []hookCommand{
			{Type: "command", Command: shScript(c.PermissionHook, ""), Timeout: PermissionHookTimeout}}}}})
	}
	var pre []hookCommand
	if c.BudgetHook != "" {
		pre = append(pre, budgetCommand(c.BudgetHook, "PreToolUse", timeout))
	}
	if c.VoiceGuardHook != "" {
		pre = append(pre, hookCommand{Type: "command", Command: c.VoiceGuardHook + " 2>/dev/null || true", Timeout: timeout})
	}
	var preEntries []hookEntry
	if len(pre) > 0 {
		preEntries = append(preEntries, hookEntry{Matcher: "", Hooks: pre})
	}
	if c.DesignHook != "" {
		preEntries = append(preEntries, hookEntry{Matcher: "Write|Edit|MultiEdit|Bash",
			Hooks: []hookCommand{{Type: "command", Command: designWork(c.DesignHook), Timeout: DesignHookTimeout}}})
	}
	if len(preEntries) > 0 {
		hooks = append(hooks, struct {
			name  string
			entry []hookEntry
		}{"PreToolUse", preEntries})
	}
	allow := c.Allow
	if allow == nil {
		allow = []string{}
	}
	settings := struct {
		Hooks      orderedHooks `json:"hooks"`
		StatusLine struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"statusLine"`
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
		CrossSessionInbound string `json:"crossSessionInbound"`
	}{Hooks: hooks, CrossSessionInbound: "accept"}
	settings.StatusLine.Type = "command"
	settings.StatusLine.Command = shScript(c.Statusline, "")
	settings.Permissions.Allow = allow
	compact, err := marshalNoEscape(settings)
	if err != nil {
		return nil
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return nil
	}
	out.WriteByte('\n')
	return out.Bytes()
}
