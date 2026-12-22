package hubproto

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// FeatureEnvInstallation is in `hello` when the agent keeps EnvSet.Installation and hands it to its runtime.
	FeatureEnvInstallation = "environment.installation"
	// FeatureEnvInstallPresets: it keeps the providers' parts of the block too (ProviderPresets and Providers).
	FeatureEnvInstallPresets = "environment.installation.presets"
	// FeatureEnvInstallChecks: it keeps the machine checks (Checks), which carry scripts. An agent names it only while the
	// policy of the machine allows `setup` and a runtime is there to run them.
	FeatureEnvInstallChecks = "environment.installation.checks"
)

// InstallationItemPrefix starts the id of an item made of the installation document, not of a catalog; the rest is the
// entry's id in the document. InstallationEntryPrefix is the same for its entry.
const (
	InstallationItemPrefix  = BuiltInEnvItemPrefix + "installation-"
	InstallationEntryPrefix = "builtin-entry-installation-"
)

// IsInstallationItem says whether an item is made of the installation document.
func IsInstallationItem(id string) bool { return strings.HasPrefix(id, InstallationItemPrefix) }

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
	// ProviderPresets change the templates of the «add a provider» form: new ones, and built-in ones renamed, moved or
	// hidden (FeatureEnvInstallPresets).
	ProviderPresets []InstallationPreset `json:"providerPresets,omitempty"`
	// Providers say what became of the installation's model providers for this machine: the ones that are sent come as
	// items of the set, the rest are named here so that the machine can say why it has not got them
	// (FeatureEnvInstallPresets).
	Providers []InstallationProvider `json:"providers,omitempty"`
	// Checks are the installation's own machine checks, and what it says of the built-in ones (FeatureEnvInstallChecks).
	Checks []InstallationCheck `json:"checks,omitempty"`
	// NeedsSetup names what the document has for this machine that comes only with the policy `setup` (NeedsChecks,
	// NeedsProviders), whether it was sent or not: a machine that does not allow it can say what it misses.
	NeedsSetup []string `json:"needsSetup,omitempty"`
}

// Text is what a person reads, in the two languages of the product.
type Text struct {
	En string `json:"en,omitempty"`
	Ru string `json:"ru,omitempty"`
}

// In is the text in a language ("ru", anything else is English); a missing one falls back to the other.
func (t Text) In(lang string) string {
	if lang == "ru" && t.Ru != "" || t.En == "" {
		return t.Ru
	}
	return t.En
}

// Empty says there is no text in either language.
func (t Text) Empty() bool { return t.En == "" && t.Ru == "" }

// Fits says whether both texts are one line of at most max characters, without control characters.
func (t Text) Fits(max int) bool {
	for _, s := range []string{t.En, t.Ru} {
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max || strings.TrimSpace(s) != s ||
			strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }) {
			return false
		}
	}
	return true
}

// Limits of the texts, in characters, and of the lists.
const (
	MaxTitle                 = 60
	MaxDescription           = 300
	MaxInstallationPresets   = 32
	MaxInstallationProviders = 16
	MaxDescribedModels       = 64
)

// ModelInfo is what is said about a model beyond its id. An empty field is not said: the provider's own answer stands.
type ModelInfo struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	// Window is the context window in tokens.
	Window  int      `json:"window,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
	// EffortKnown: Efforts are said, also when there are none of them.
	EffortKnown   bool    `json:"effortKnown,omitempty"`
	DefaultEffort string  `json:"defaultEffort,omitempty"`
	InPrice       float64 `json:"inPrice,omitempty"`
	OutPrice      float64 `json:"outPrice,omitempty"`
}

// Equal says whether two descriptions are the same.
func (m ModelInfo) Equal(o ModelInfo) bool {
	return m.ID == o.ID && m.Label == o.Label && m.Window == o.Window && slices.Equal(m.Efforts, o.Efforts) && m.EffortKnown == o.EffortKnown &&
		m.DefaultEffort == o.DefaultEffort && m.InPrice == o.InPrice && m.OutPrice == o.OutPrice
}

// InstallationPreset is a template of the «add a provider» form as the document has it. One with the id of a built-in
// template changes only its title, description, order and whether it is there.
type InstallationPreset struct {
	ID          string `json:"id"`
	Hidden      bool   `json:"hidden,omitempty"`
	Title       Text   `json:"title,omitzero"`
	Description Text   `json:"description,omitzero"`
	// Order: a lower one comes first; nil keeps the place the entry has without it.
	Order        *int        `json:"order,omitempty"`
	API          string      `json:"api,omitempty"`
	BaseURL      string      `json:"baseUrl,omitempty"`
	KeyURL       string      `json:"keyUrl,omitempty"`
	DefaultModel string      `json:"defaultModel,omitempty"`
	Models       []ModelInfo `json:"models,omitempty"`
}

// What became of a provider of the installation for a machine (InstallationProvider.State).
const (
	ProviderSent    = "sent"    // it is an item of this set
	ProviderOff     = "off"     // the machine's owner switched it off
	ProviderNotSent = "notSent" // the machine does not take providers: its policy or its version
)

// InstallationProvider is one of the installation's model providers and what became of it for the machine.
type InstallationProvider struct {
	ID     string `json:"id"`
	Title  Text   `json:"title,omitzero"`
	Locked bool   `json:"locked,omitempty"`
	State  string `json:"state"`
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
func (b *InstallationBlock) Empty() bool {
	return b == nil || len(b.Defaults) == 0 && len(b.ProviderPresets) == 0 && len(b.Providers) == 0 && len(b.Checks) == 0 && len(b.NeedsSetup) == 0
}

// InstallationID is an id of the document: a preset's or a provider's.
var InstallationID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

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
	if err := b.validateProviders(); err != nil {
		return err
	}
	return b.validateChecks()
}

// validateProviders looks at the shape alone: whether an address or a model is one is the runtime's to say
// (internal/extproviders), which keeps the templates it had when it refuses the new ones.
func (b *InstallationBlock) validateProviders() error {
	if len(b.ProviderPresets) > MaxInstallationPresets || len(b.Providers) > MaxInstallationProviders {
		return fmt.Errorf("installation: too many presets or providers")
	}
	seen := map[string]bool{}
	for _, p := range b.ProviderPresets {
		switch {
		case !InstallationID.MatchString(p.ID) || seen[p.ID]:
			return fmt.Errorf("installation: preset %.40q: the id is not one or is there twice", p.ID)
		case !p.Title.Fits(MaxTitle) || !p.Description.Fits(MaxDescription):
			return fmt.Errorf("installation: preset %s: a text is too long or not one line", p.ID)
		case len(p.Models) > MaxDescribedModels:
			return fmt.Errorf("installation: preset %s: too many models", p.ID)
		}
		seen[p.ID] = true
	}
	seen = map[string]bool{}
	for _, p := range b.Providers {
		switch {
		case !InstallationID.MatchString(p.ID) || seen[p.ID]:
			return fmt.Errorf("installation: provider %.40q: the id is not one or is there twice", p.ID)
		case !p.Title.Fits(MaxTitle):
			return fmt.Errorf("installation: provider %s: the title is too long or not one line", p.ID)
		case p.State != ProviderSent && p.State != ProviderOff && p.State != ProviderNotSent:
			return fmt.Errorf("installation: provider %s: unknown state", p.ID)
		}
		seen[p.ID] = true
	}
	return nil
}
