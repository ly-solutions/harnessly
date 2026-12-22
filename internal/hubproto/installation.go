package hubproto

import (
	"fmt"
	"regexp"
	"slices"
)

// FeatureEnvInstallation is in `hello` when the agent keeps EnvSet.Installation and hands it to its runtime.
const FeatureEnvInstallation = "environment.installation"

// The parts of a machine the installation has a default for (InstallationBlock.Defaults).
const (
	DefaultSafe     = "safe"     // where the machine keeps its secrets: SafeHub or SafeLocal
	DefaultMemory   = "memory"   // the agents' memory on all of the person's machines: On or Off
	DefaultMessages = "messages" // messages between the agents of different machines: On or Off
	DefaultProfile  = "profile"  // the agents' profile on all of the person's machines: On or Off
)

// MachineDefaultKeys are the keys of InstallationBlock.Defaults, in the order they are shown.
var MachineDefaultKeys = []string{DefaultSafe, DefaultMemory, DefaultMessages, DefaultProfile}

// Values of a MachineDefault. The document's `auto` never travels: the hub makes one of these of it.
const (
	ValueOn    = "on"
	ValueOff   = "off"
	ValueHub   = "hub"
	ValueLocal = "local"

	FromBuiltin      = "builtin"
	FromInstallation = "installation"

	ApplyNew = "new" // only a machine that registered with a version that knows the defaults
	ApplyAll = "all"

	ApproveOthers = "others"
	ApproveNone   = "none"

	// ReasonNotServed: the hub does not serve this now (no safe, HUB_PEERS or HUB_MEMORY_SYNC off).
	ReasonNotServed = "not_served"
)

// InstallationBlock is what the operator of the hub declared for the machines (docs/hub/installation.md). It is typed:
// it names no variable of a machine, and a machine refuses a key or a value it does not know.
type InstallationBlock struct {
	// Source and DocumentHash name the document for the person who asks where a value came from; both are empty when
	// the hub has none and the values are the built-in ones.
	Source       string `json:"source,omitempty"`
	DocumentHash string `json:"documentHash,omitempty"`
	// Defaults are what a machine without a word of its own does, by the keys of MachineDefaultKeys.
	Defaults map[string]MachineDefault `json:"defaults,omitempty"`
}

// MachineDefault is one of the installation's defaults for the machines.
type MachineDefault struct {
	Value   string `json:"value"`
	From    string `json:"from"`
	Locked  bool   `json:"locked,omitempty"`
	ApplyTo string `json:"applyTo"`
	// Approve is for messages: whether what other people's agents write waits for the machine's owner.
	Approve string `json:"approve,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Empty says there is nothing for a machine in the block.
func (b *InstallationBlock) Empty() bool { return b == nil || len(b.Defaults) == 0 }

var (
	installSource = regexp.MustCompile(`^[^\x00-\x1f\x7f]{0,200}$`)
	installHash   = regexp.MustCompile(`^([0-9a-f]{8,64})?$`)
)

// Validate says what is wrong with the block: an unknown key, an unknown value. nil is a valid block.
func (b *InstallationBlock) Validate() error {
	if b == nil {
		return nil
	}
	if !installSource.MatchString(b.Source) || !installHash.MatchString(b.DocumentHash) {
		return fmt.Errorf("installation: the source or the hash is not one")
	}
	for key, d := range b.Defaults {
		values := []string{ValueOn, ValueOff}
		switch key {
		case DefaultSafe:
			values = []string{ValueHub, ValueLocal}
		case DefaultMemory, DefaultMessages, DefaultProfile:
		default:
			return fmt.Errorf("installation: unknown default %.40q", key)
		}
		switch {
		case !slices.Contains(values, d.Value):
			return fmt.Errorf("installation: %s: unknown value", key)
		case d.From != FromBuiltin && d.From != FromInstallation:
			return fmt.Errorf("installation: %s: unknown source", key)
		case d.ApplyTo != ApplyNew && d.ApplyTo != ApplyAll:
			return fmt.Errorf("installation: %s: applyTo is new or all", key)
		case d.Reason != "" && d.Reason != ReasonNotServed:
			return fmt.Errorf("installation: %s: unknown reason", key)
		case d.Approve != "" && (key != DefaultMessages || d.Approve != ApproveOthers && d.Approve != ApproveNone):
			return fmt.Errorf("installation: %s: unknown approve", key)
		case key == DefaultProfile && d.Locked && d.Value == ValueOn:
			return fmt.Errorf("installation: profile: on cannot be locked")
		}
	}
	return nil
}
