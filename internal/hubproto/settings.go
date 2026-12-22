package hubproto

import (
	"crypto/ed25519"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// The settings of harnessly a person set on one of their machines, kept by the hub so that all of their machines have
// them (docs/hub/settings-sync.md). They are no secrets and lie outside the safe: a hub without one keeps them too. The
// machine signs each request with its key over the body under SettingsDomain; whose settings they are the hub alone says.

const (
	// SettingsDomain is the first line of the message signed for a request to SettingsPath.
	SettingsDomain = "harnessly-agent-settings-v1"
	// SettingsPath takes a SettingsSync and answers with SettingsKept. A hub of before answers 404 without words.
	SettingsPath = "/agent/settings"
	// MaxSettings is how many settings the hub keeps for a person, MaxSettingValue the longest value in bytes and
	// MaxSettingsBody the largest request.
	MaxSettings     = 300
	MaxSettingValue = 16 << 10
	MaxSettingsBody = 1 << 20
	// CodeSettingsNoOwner is the hub's refusal of a machine that has no owner, or whose owner left its space.
	CodeSettingsNoOwner = "settings_no_owner"
)

// SettingValue is a setting by its key in the machine's catalog, its value, and when the person set it (Unix ms). At 1 is
// «some time before the settings were kept»: such a value loses to any other.
type SettingValue struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	At    int64  `json:"at"`
	// Machine is the name of the machine it was set on; the hub fills it in.
	Machine string `json:"machine,omitempty"`
}

// SettingsSync is the body of POST /agent/settings: what the machine's person set there since the last time. Of two
// values of one setting the later stays. Person is the tag (SecretsWho) of the person the machine means: when it is
// another's by now the hub refuses with CodePersonChanged and writes nothing. Without it nothing may be written: the
// machine only asks whose it is and what they have.
type SettingsSync struct {
	Person string         `json:"for,omitempty"`
	Set    []SettingValue `json:"set,omitempty"`
}

// SettingsKept is the answer: every setting the person has, after the request, and whose machine it is.
type SettingsKept struct {
	// Person, Handed and Since are as in SecretsAnswer.
	Person string `json:"person"`
	Handed bool   `json:"handed,omitempty"`
	Since  int64  `json:"since,omitempty"`
	// Account is the tag (AccountTag) of the address the person signs in with: a page session on the machine names its
	// person by that address, so the machine can tell its owner's change from a guest's.
	Account  string         `json:"account"`
	Settings []SettingValue `json:"settings"`
}

// AccountTag is a stable tag of an e-mail address.
func AccountTag(email string) string {
	return PersonTag("account:" + strings.ToLower(strings.TrimSpace(email)))
}

var settingKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*(\.[A-Za-z0-9_-]+)*$`)

// OK says whether the hub keeps such a setting. What the values mean only the machines know: one of a later version may
// have settings this hub has not heard of.
func (s SettingValue) OK() bool {
	return len(s.Key) <= 100 && settingKey.MatchString(s.Key) && len(s.Value) <= MaxSettingValue && utf8.ValidString(s.Value) &&
		!strings.ContainsRune(s.Value, 0) && s.At > 0
}

// SignSettings makes the Authorization header of a request to SettingsPath with this body.
func SignSettings(priv ed25519.PrivateKey, machineID string, now time.Time, host string, body []byte) (string, error) {
	return signHeader(SettingsDomain, priv, machineID, now, secretsHost(host, body))
}

// VerifySettings checks a header SignSettings made over body.
func VerifySettings(pub ed25519.PublicKey, a DialAuth, host string, now time.Time, body []byte) error {
	return verifyHeader(SettingsDomain, pub, a, secretsHost(host, body), now)
}
