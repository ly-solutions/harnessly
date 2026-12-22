// Package names is the names of the organizations' flags and of the rollout switches. It imports nothing of the hub, so
// the configuration can check a name before anything that uses it is made.
package names

import "slices"

// Features are the organizations' flags (internal/hub/features has a constant with its meaning for each), in the order
// they are shown.
var Features = []string{"ui.hx", "env", "catalog", "machine.resources", "org.events", "ui.hx.live", "runtime.fleet",
	"secrets.vault", "efficiency", "chat.resume", "machine.seats", "env.packs", "env.own", "hooks.nospool"}

// EnvAppPrefix begins the flags of the platform's apps, one per app (internal/hub/env/builtinapps.go).
const EnvAppPrefix = "env.app."

// EnvApps are the flags of the platform's apps. Unlike the others they are on where nobody said anything.
var EnvApps = []string{EnvAppPrefix + "boards", EnvAppPrefix + "docs"}

// KnownFeature says that name is a flag of the hub, or of one of the platform's apps.
func KnownFeature(name string) bool {
	return slices.Contains(Features, name) || slices.Contains(EnvApps, name)
}

// Switches are the rollout switches the hub asks for (docs/hub/rollout-switches.md, «Known switches»). A row may name
// any other: it is kept and read by nobody.
var Switches = []string{"automation-triggers", "client-api", "connections-local-tools", "connections-shared",
	"fleet-stale", "hub-access", "hub-apps-catalog", "hub-board-events", "hub-design-home", "hub-devices", "hub-dot",
	"hub-dot-auto-send", "hub-dot-code-work", "hub-dot-incidents", "hub-dot-promises", "hub-dot-ship", "hub-efficiency",
	"hub-eval", "hub-notices", "hub-projects", "hub-search", "hub-stats", "inbox-triage", "mcp-shared", "own-work",
	"preview-slot-host", "prompt-launch", "providers-shared", "tbot-join"}
