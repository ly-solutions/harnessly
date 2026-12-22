package hubproto

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The machine checks of the installation document (docs/hub/installation.md, «Machine checks»).

const (
	MaxButton             = 48
	MaxInstallationChecks = 32
	// MaxCheckScript bounds a script of a check, in bytes.
	MaxCheckScript  = 16 << 10
	MaxCheckSecrets = 16
	// The time a check and its fix may take, in seconds: the most, and what stands for nothing said.
	MaxCheckSeconds = 30
	MaxFixSeconds   = 600
	CheckSeconds    = 10
	FixSeconds      = 120

	// CustomCheckPrefix starts the id of an installation's check on the machine's page, so that it never meets a built-in
	// one, of this version or of a later one.
	CustomCheckPrefix = "custom:"

	// What a machine needs `setup` for (InstallationBlock.NeedsSetup).
	NeedsChecks    = "checks"
	NeedsProviders = "providers"
)

// InstallationCheck is an entry of the document's `checks`. One with a script is the installation's own check; one without
// changes the words and the place of a built-in check, or hides it.
type InstallationCheck struct {
	ID          string `json:"id"`
	Hidden      bool   `json:"hidden,omitempty"`
	Title       Text   `json:"title,omitzero"`
	Description Text   `json:"description,omitzero"`
	Button      Text   `json:"button,omitzero"`
	// Order: a lower one comes first; nil keeps the place the entry has without it.
	Order *int `json:"order,omitempty"`
	// Platforms are the systems it is for, as runtime.GOOS names them; none: all.
	Platforms []string `json:"platforms,omitempty"`
	// Secrets are names in the person's safe or vault: references; the scripts get them as SecretVar names them.
	Secrets []string `json:"secrets,omitempty"`
	// Check only looks: exit 0 is in order, CheckAbsent is «not for this machine», anything else is not in order.
	Check          string           `json:"check,omitempty"`
	TimeoutSeconds int              `json:"timeoutSeconds,omitempty"`
	Fix            *InstallationFix `json:"fix,omitempty"`
}

// InstallationFix is the script behind a check's button.
type InstallationFix struct {
	Script         string `json:"script"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

// CheckAbsent is the exit code of a check that has nothing to say about this machine.
const CheckAbsent = 3

// Custom says the check is the installation's own, not a built-in one with other words.
func (c InstallationCheck) Custom() bool { return c.Check != "" }

// For says whether the check is for a system; "" is one that is not known, and gets it.
func (c InstallationCheck) For(goos string) bool {
	return goos == "" || len(c.Platforms) == 0 || slices.Contains(c.Platforms, goos)
}

// BuiltinChecks are the ids of the runtime's own machine checks (cmd/runtime/machine_checks.go; a test there compares).
// The document may change their words, their place, and hide them, except LastingChecks.
var BuiltinChecks = []string{
	"tmux", "git", "agent_cli", "agent_cli_version_claude", "agent_cli_version_codex", "agent_cli_version_antigravity", "git_identity",
	"local_bin_path", "cli", "linger", "ffmpeg", "voice_engine", "voice_download", "apps_boundary", "apps_boundary_kernel", "agent_browser",
	"disk", "preview_dns", "installation_peers_off", "installation_setup_off", "installation_deviation", "launch_env_reserved",
	"pane_shell", "pane_program", "pane_keys", "screen_reading", "cli_version",
}

// LastingCheck says a built-in check cannot be hidden: it is about the walls around the person's secrets, or about the
// installation itself.
func LastingCheck(id string) bool {
	return id == "apps_boundary" || id == "apps_boundary_kernel" || id == "launch_env_reserved" || strings.HasPrefix(id, "installation_")
}

var (
	// checkID is wider than the document's: a built-in id of a later version is no reason to refuse a list.
	checkID   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	needsWord = regexp.MustCompile(`^[a-z]{1,32}$`)
	brewCall  = regexp.MustCompile(`(^|[\s;&|(])brew\s`)
)

// CallsBrew says that a script calls Homebrew, which machines on Linux do not have.
func CallsBrew(script string) bool { return brewCall.MatchString(script) }

func (b *InstallationBlock) validateChecks() error {
	if len(b.Checks) > MaxInstallationChecks || len(b.NeedsSetup) > 8 {
		return fmt.Errorf("installation: too many checks")
	}
	for _, w := range b.NeedsSetup {
		if !needsWord.MatchString(w) {
			return fmt.Errorf("installation: needsSetup: not a word")
		}
	}
	seen := map[string]bool{}
	for _, c := range b.Checks {
		if !checkID.MatchString(c.ID) || seen[c.ID] {
			return fmt.Errorf("installation: check %.40q: the id is not one or is there twice", c.ID)
		}
		seen[c.ID] = true
		if why := c.wrong(); why != "" {
			return fmt.Errorf("installation: check %s: %s", c.ID, why)
		}
	}
	return nil
}

func (c InstallationCheck) wrong() string {
	bad := func(script string) bool {
		return strings.TrimSpace(script) == "" || len(script) > MaxCheckScript || strings.ContainsRune(script, 0)
	}
	switch {
	case !c.Title.Fits(MaxTitle) || !c.Description.Fits(MaxDescription) || !c.Button.Fits(MaxButton):
		return "a text is too long or not one line"
	case !c.Custom():
		if c.Fix != nil {
			return "a fix without a check"
		}
		return ""
	case c.Title.Empty():
		return "it has no title"
	case bad(c.Check) || c.Fix != nil && bad(c.Fix.Script):
		return "a script is empty, too long or not text"
	case c.TimeoutSeconds < 1 || c.TimeoutSeconds > MaxCheckSeconds || c.Fix != nil && (c.Fix.TimeoutSeconds < 1 || c.Fix.TimeoutSeconds > MaxFixSeconds):
		return "a timeout is out of its range"
	case c.Fix != nil && c.Button.Empty():
		return "the fix has no button"
	case len(c.Secrets) > MaxCheckSecrets || slices.ContainsFunc(c.Secrets, func(s string) bool { return !SafeNameRe.MatchString(s) && !strings.HasPrefix(s, "vault:") }):
		return "a secret is not named like one"
	}
	return ""
}
