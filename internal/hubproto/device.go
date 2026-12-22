package hubproto

import (
	"crypto/ed25519"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A person's desktop shell as a device of the hub (docs/hub/devices.md). The shell keeps an Ed25519 key in
// the system's keychain and dials the hub with its own WebSocket (GET DeviceDialPath, signed under DeviceDialDomain),
// whether or not a window is open. An agent on one of the person's machines asks its agent process for a device's tool;
// the agent signs the request with the machine's key (POST DevicesCallPath, signed under DevicesDomain) and the hub
// carries it over the device's link (OpDeviceCall) when the device belongs to the machine's person and its right is
// granted. The link speaks protocol 2 (frames of link.go): the hub asks, the shell answers and sends events.

const (
	// DeviceDialDomain is the first line of the message a device signs to dial the hub.
	DeviceDialDomain = "harnessly-device-dial-v1"
	// DevicesDomain is the first line of the message a machine signs to list or call the devices of its person.
	DevicesDomain = "harnessly-agent-devices-v1"

	DeviceDialPath         = "/device/v1"
	DeviceRequestsDialPath = "/device/requests/v1"
	DevicesListPath        = "/agent/devices/list"
	DevicesOff             = "devices_off"
	DevicesCallPath        = "/agent/devices/call"

	// DeviceIDPrefix starts every device id.
	DeviceIDPrefix = "dv_"
)

// Operations the hub asks of a device.
const (
	// OpDeviceCall runs a tool: DeviceCall, answered with the tool's JSON result.
	OpDeviceCall = "device.call"
	// OpDeviceRevoke takes rights away on the device: {"grants": [names]}; the shell drops them from its settings and
	// answers with its rights now (DeviceGrants).
	OpDeviceRevoke = "device.revoke"
)

// Events a device sends.
const (
	// EventDeviceHello is the first frame after the dial: DeviceHello.
	EventDeviceHello = "device.hello"
	// EventDeviceGrants: the person changed the rights on the device: {"grants": DeviceGrants}.
	EventDeviceGrants = "device.grants"
)

// The rights of a device. Each is granted on the device itself, in the shell's settings; the hub can only take one away.
const (
	GrantScreen    = "screen"
	GrantBrowser   = "browser"
	GrantFiles     = "files"
	GrantApps      = "apps"
	GrantClipboard = "clipboard"
	// GrantInput: act in the apps of the computer (computer_act and its sugar). The screen right alone only observes
	// them (computer_snapshot); Harnessly Desktop's executor (Cua Driver) asks for both (docs: ARKLUAL-8).
	GrantInput = "input"
)

// AllGrants in the order the settings show them.
var AllGrants = []string{GrantScreen, GrantInput, GrantBrowser, GrantFiles, GrantApps, GrantClipboard}

// DeviceTools maps each tool to the right it needs.
var DeviceTools = map[string]string{
	"screenshot":      GrantScreen,
	"browser.open":    GrantBrowser,
	"files.list":      GrantFiles,
	"files.read":      GrantFiles,
	"apps.open":       GrantApps,
	"clipboard.read":  GrantClipboard,
	"clipboard.write": GrantClipboard,
}

// DeviceToolNames are the tools, sorted.
func DeviceToolNames() []string {
	out := make([]string, 0, len(DeviceTools))
	for t := range DeviceTools {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// DeviceGrants is what the person allowed on a device. Files is the list of folders files.* may read under.
type DeviceGrants struct {
	Screen    bool     `json:"screen,omitempty"`
	Browser   bool     `json:"browser,omitempty"`
	Files     []string `json:"files,omitempty"`
	Apps      bool     `json:"apps,omitempty"`
	Clipboard bool     `json:"clipboard,omitempty"`
	Input     bool     `json:"input,omitempty"`
}

// Has says whether the right is granted.
func (g DeviceGrants) Has(name string) bool {
	switch name {
	case GrantScreen:
		return g.Screen
	case GrantBrowser:
		return g.Browser
	case GrantFiles:
		return len(g.Files) > 0
	case GrantApps:
		return g.Apps
	case GrantClipboard:
		return g.Clipboard
	case GrantInput:
		return g.Input
	}
	return false
}

// Names are the granted rights, in AllGrants order.
func (g DeviceGrants) Names() []string {
	out := []string{}
	for _, n := range AllGrants {
		if g.Has(n) {
			out = append(out, n)
		}
	}
	return out
}

// Without is g with the named rights taken away.
func (g DeviceGrants) Without(names []string) DeviceGrants {
	for _, n := range names {
		switch n {
		case GrantScreen:
			g.Screen = false
		case GrantBrowser:
			g.Browser = false
		case GrantFiles:
			g.Files = nil
		case GrantApps:
			g.Apps = false
		case GrantClipboard:
			g.Clipboard = false
		case GrantInput:
			g.Input = false
		}
	}
	return g
}

// Tools are the tools the rights allow, sorted.
func (g DeviceGrants) Tools() []string {
	out := []string{}
	for _, t := range DeviceToolNames() {
		if g.Has(DeviceTools[t]) {
			out = append(out, t)
		}
	}
	return out
}

// ParseDeviceGrants reads the JSON the hub keeps; anything unreadable is no right at all.
func ParseDeviceGrants(s string) DeviceGrants {
	var g DeviceGrants
	if json.Unmarshal([]byte(s), &g) != nil {
		return DeviceGrants{}
	}
	return g.clean()
}

// clean keeps only absolute folders, once each.
func (g DeviceGrants) clean() DeviceGrants {
	seen := map[string]bool{}
	var files []string
	for _, f := range g.Files {
		f = filepath.Clean(strings.TrimSpace(f))
		if (filepath.IsAbs(f) || isWindowsAbs(f)) && !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	g.Files = files
	return g
}

func isWindowsAbs(p string) bool {
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// Clean is g as the hub keeps it.
func (g DeviceGrants) Clean() DeviceGrants { return g.clean() }

// DeviceHello is the first event of a device's link.
type DeviceHello struct {
	MCP          bool         `json:"mcp,omitempty"`
	ChatFeed     bool         `json:"chatFeed,omitempty"`
	ShellVersion string       `json:"shellVersion"`
	OS           string       `json:"os"`
	Arch         string       `json:"arch"`
	Grants       DeviceGrants `json:"grants"`
}

// DeviceCall is a tool call carried to a device.
type DeviceCall struct {
	Tool   string          `json:"tool"`
	Params json.RawMessage `json:"params,omitempty"`
	// By names the machine the call came from, for the shell's log and its notice.
	By string `json:"by,omitempty"`
}

// DevicesList is the body of POST DevicesListPath: the person of the runtime, as the agent's relay token names it.
type DevicesList struct {
	Person string `json:"person,omitempty"`
}

const (
	DesktopEnableDevices = "enableDevices"
	DesktopOpenMacApp    = "openMacApp"
)

// DesktopRequest is an owner action that has to happen before a Mac tool can be used.
type DesktopRequest struct {
	RequestID string                `json:"requestId"`
	Kind      string                `json:"kind"`
	Agent     DevicePermissionAgent `json:"agent"`
	StartedAt int64                 `json:"startedAt"`
	ExpiresAt int64                 `json:"expiresAt"`
}

// DevicesCall is the body of POST DevicesCallPath.
type DevicesCall struct {
	Person  string          `json:"person,omitempty"`
	Device  string          `json:"device"`
	MacOnly bool            `json:"macOnly,omitempty"`
	Tool    string          `json:"tool"`
	Params  json.RawMessage `json:"params,omitempty"`
	// These fields are required for MCP tools. The originating call keeps them across transport retries.
	Conversation   string `json:"conversationId,omitempty"`
	DeadlineUnixMS int64  `json:"deadlineUnixMs,omitempty"`
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
}

// DeviceInfo is a device as an agent sees it.
type DeviceInfo struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	OS       string       `json:"os"`
	Arch     string       `json:"arch"`
	Online   bool         `json:"online"`
	Grants   DeviceGrants `json:"grants"`
	Tools    []string     `json:"tools"`
	Executor bool         `json:"executor,omitempty"`
	LastSeen int64        `json:"lastSeen,omitempty"`
}

// DevicesAnswer is the answer of DevicesListPath.
type DevicesAnswer struct {
	Devices []DeviceInfo `json:"devices"`
}

// SignDeviceDial makes the Authorization header value of a device's dial; deviceID takes the machine's place.
func SignDeviceDial(priv ed25519.PrivateKey, deviceID string, now time.Time, host string) (string, error) {
	return signHeader(DeviceDialDomain, priv, deviceID, now, host)
}

// VerifyDeviceDial checks a header made by SignDeviceDial.
func VerifyDeviceDial(pub ed25519.PublicKey, a DialAuth, host string, now time.Time) error {
	return verifyHeader(DeviceDialDomain, pub, a, host, now)
}

// SignDevices makes the Authorization header value of a machine's request for its person's devices.
func SignDevices(priv ed25519.PrivateKey, machineID string, now time.Time, host string) (string, error) {
	return signHeader(DevicesDomain, priv, machineID, now, host)
}

// VerifyDevices checks a header made by SignDevices.
func VerifyDevices(pub ed25519.PublicKey, a DialAuth, host string, now time.Time) error {
	return verifyHeader(DevicesDomain, pub, a, host, now)
}

// DeviceRevoke is the params of OpDeviceRevoke: the rights the person took away in the hub; the shell turns them off
// in its own settings and answers with what it still allows.
type DeviceRevoke struct {
	Grants []string `json:"grants"`
}

// DeviceGrantsEvent is the frame of EventDeviceGrants: what the person allows on the device now.
type DeviceGrantsEvent struct {
	Grants DeviceGrants `json:"grants"`
}

// DevicesCallAnswer is the answer of DevicesCallPath: the tool's result as the shell gave it.
type DevicesCallAnswer struct {
	Device string          `json:"device"`
	Tool   string          `json:"tool"`
	Result json.RawMessage `json:"result"`
}

// The params and answers of the device tools, as the shell takes and gives them (docs/hub/devices.md).
//
//	screenshot       {display?}            → DeviceImage (JPEG, the long side at most 1600 px)
//	browser.open     {url}                 → {"opened": url}; only http and https
//	files.list       {path}                → DeviceDir; path inside a granted folder
//	files.read       {path, maxBytes?}     → DeviceFile (2 MiB at most)
//	apps.open        {app}                 → {"opened": app}
//	clipboard.read   {}                    → {"text": …}
//	clipboard.write  {text}                → {"written": n}
type (
	DeviceImage struct {
		Mime   string `json:"mime"`
		Data   string `json:"data"`
		Width  int    `json:"width,omitempty"`
		Height int    `json:"height,omitempty"`
	}
	DeviceDir struct {
		Path    string           `json:"path"`
		Entries []DeviceDirEntry `json:"entries"`
	}
	DeviceDirEntry struct {
		Name string `json:"name"`
		Dir  bool   `json:"dir,omitempty"`
		Size int64  `json:"size,omitempty"`
	}
	DeviceFile struct {
		Path      string `json:"path"`
		Size      int64  `json:"size"`
		Data      string `json:"data"`
		Truncated bool   `json:"truncated,omitempty"`
	}
)
