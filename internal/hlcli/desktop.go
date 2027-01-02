package hlcli

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Desktop grants and connection status come from the hub (docs/hub/devices.md).

const devicesPath = "/api/cli/devices"

const desktopHelp = `harnessly desktop list|screenshot|open|app|files|read|clipboard|call

The hub reports each paired Desktop connection, its grants and the tools it offers. Online describes the
connection, not permission to control apps. A browser grant alone does not grant screen or input.
For app control use the chat's computer_task with the linked device. Raw computer_* actions belong to
its live session. Enable «Управление компьютером» and link the intended chat in Harnessly Desktop.
Use the legacy commands below only on devices that offer them. Use --json to inspect the hub's tool list.
A computer paired with "harnessly connect" is something else (a chat's shell and files): it is not listed here.

  harnessly desktop [list]                       id, name, online, rights, shared folders
  harnessly desktop screenshot [--out FILE]      the screen as JPEG; prints the file's path (open it with Read)
  harnessly desktop open URL                     the Mac's default browser opens the address (http and https)
  harnessly desktop app NAME                     open an app by its name
  harnessly desktop files FOLDER                 what a shared folder holds
  harnessly desktop read FILE [--out F] [--max-bytes N]   a file of a shared folder (2 MiB at most)
  harnessly desktop clipboard [--set TEXT]       read the clipboard, or put text there
  harnessly desktop call TOOL [--params JSON]    a legacy device command by name
  --device NAME|ID                               which Mac, when the person has several

Errors: devices_off — devices are disabled on this hub; device_not_found — this account has no such paired
Mac (one in "harnessly connect devices" does not count);
device_offline — the selected device is disconnected from the hub; grant_missing — the person did not allow it on the Mac: say so and do not look for another way.
`

type deviceView struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	OS           string                `json:"os"`
	Online       bool                  `json:"online"`
	Rights       []string              `json:"rights"`
	Tools        []string              `json:"tools"`
	Grants       hubproto.DeviceGrants `json:"grants"`
	LastSeenAt   string                `json:"lastSeenAt"`
	ShellVersion string                `json:"shellVersion"`
}

func (c *cli) desktop(args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	f, err := parseFlags(args, map[string]string{"device": "device", "d": "device", "out": "out", "o": "out",
		"params": "params", "set": "set", "max-bytes": "max-bytes"})
	if err != nil {
		return err
	}
	arg := func(what string) (string, error) {
		if len(f.pos) == 0 {
			return "", usageErr("name %s: harnessly desktop %s <%s>", what, sub, what)
		}
		return strings.Join(f.pos, " "), nil
	}
	switch sub {
	case "list", "ls":
		return c.deviceList()
	case "screenshot", "shot":
		return c.deviceCall(f, "screenshot", map[string]any{})
	case "open", "browse":
		u, err := arg("url")
		if err != nil {
			return err
		}
		return c.deviceCall(f, "browser.open", map[string]any{"url": u})
	case "app":
		a, err := arg("app")
		if err != nil {
			return err
		}
		return c.deviceCall(f, "apps.open", map[string]any{"app": a})
	case "files", "ls-files":
		p, err := arg("folder")
		if err != nil {
			return err
		}
		return c.deviceCall(f, "files.list", map[string]any{"path": p})
	case "read":
		p, err := arg("file")
		if err != nil {
			return err
		}
		params := map[string]any{"path": p}
		if v := f.values["max-bytes"]; v != "" {
			var n int
			if _, err := fmt.Sscan(v, &n); err != nil || n <= 0 {
				return usageErr("--max-bytes is a number")
			}
			params["maxBytes"] = n
		}
		return c.deviceCall(f, "files.read", params)
	case "clipboard":
		if v, ok := f.values["set"]; ok {
			return c.deviceCall(f, "clipboard.write", map[string]any{"text": v})
		}
		return c.deviceCall(f, "clipboard.read", map[string]any{})
	case "call":
		tool, err := arg("tool")
		if err != nil {
			return err
		}
		params := map[string]any{}
		if v := f.values["params"]; v != "" && json.Unmarshal([]byte(v), &params) != nil {
			return usageErr("--params is a JSON object")
		}
		return c.deviceCall(f, tool, params)
	}
	return usageErr("unknown desktop command %q: list, screenshot, open, app, files, read, clipboard, call", sub)
}

func (c *cli) deviceList() error {
	raw, err := c.deviceRequest("GET", devicesPath, nil)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Devices []deviceView `json:"devices"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return fail("the runtime answered something else than a device list")
	}
	if len(out.Devices) == 0 {
		c.out("no desktop app paired: open Harnessly Desktop and sign in to this hub with the account that owns this machine\n")
		if names := c.connectDevices(); len(names) > 0 {
			c.out("%s: paired with Harnessly Connect (harnessly connect), which gives a chat the computer's shell and files, not its screen or apps. The desktop app is paired separately\n", strings.Join(names, ", "))
		}
		return nil
	}
	for _, d := range out.Devices {
		state := "offline"
		if d.Online {
			state = "online"
		}
		// The agent endpoint returns effective grants. Older replies may instead list rights.
		rights := strings.Join(d.Grants.Names(), ", ")
		if rights == "" {
			rights = strings.Join(d.Rights, ", ")
		}
		if rights == "" {
			rights = "no grants reported"
		}
		c.out("%s\t%s\t%s\t%s\n", d.ID, d.Name, state, rights)
		// The hub may list tools that can ask for approval, even without a grant.
		// Offline devices may still carry the last session's tools.
		if d.Online && d.Tools != nil {
			switch {
			case slices.Contains(d.Tools, "computer_snapshot") && slices.Contains(d.Tools, "computer_act"):
				c.out("\tapp control offered via computer_task (chat binding and permissions required)\n")
			case slices.Contains(d.Tools, "computer_snapshot"):
				c.out("\tsnapshot offered without computer_act, no live app control\n")
			case slices.ContainsFunc(d.Tools, func(name string) bool { return hubproto.DeviceMCPGrant(name) == hubproto.GrantBrowser }):
				c.out("\tbrowser panel offered, no live app control\n")
			default:
				c.out("\tno live app control offered\n")
			}
		}
		if len(d.Grants.Files) > 0 {
			c.out("\tfolders: %s\n", strings.Join(d.Grants.Files, ", "))
		}
	}
	return nil
}

// connectDevices are the names of the computers paired with Harnessly Connect; none when the runtime does not say.
func (c *cli) connectDevices() []string {
	st, raw, err := c.call(http.MethodGet, "/api/cli/connect/devices", nil, nil)
	var out struct{ Devices []struct{ ID, Name string } }
	if err != nil || st != http.StatusOK || json.Unmarshal(raw, &out) != nil {
		return nil
	}
	var names []string
	for _, d := range out.Devices {
		if d.Name == "" {
			d.Name = d.ID
		}
		names = append(names, d.Name)
	}
	return names
}

func (c *cli) deviceCall(f *flags, tool string, params map[string]any) error {
	if c.env.Client == nil {
		// The hub waits for the device up to a minute.
		c.env.Client = &http.Client{Timeout: 90 * time.Second}
	}
	raw, err := c.deviceRequest("POST", devicesPath+"/call", hubproto.DevicesCall{Device: f.values["device"], Tool: tool, Params: deviceParams(params)})
	if err != nil {
		return err
	}
	var ans hubproto.DevicesCallAnswer
	if json.Unmarshal(raw, &ans) != nil {
		return fail("the runtime answered something else than a device's answer")
	}
	switch tool {
	case "screenshot":
		var img hubproto.DeviceImage
		if json.Unmarshal(ans.Result, &img) != nil || img.Data == "" {
			break
		}
		ext := ".jpg"
		if img.Mime == "image/png" {
			ext = ".png"
		}
		return c.deviceSave(f, "screenshot-"+time.Now().Format("150405")+ext, img.Data, fmt.Sprintf("%dx%d", img.Width, img.Height))
	case "files.read":
		var file hubproto.DeviceFile
		if json.Unmarshal(ans.Result, &file) != nil {
			break
		}
		note := fmt.Sprintf("%d bytes", file.Size)
		if file.Truncated {
			note += ", cut to --max-bytes"
		}
		return c.deviceSave(f, filepath.Base(file.Path), file.Data, note)
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	c.printRaw(ans.Result)
	return nil
}

// deviceSave writes what a device sent (base64) to --out or to a file in the temp folder and prints its path.
func (c *cli) deviceSave(f *flags, name, data, note string) error {
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return fail("the device sent data that is not base64")
	}
	out := f.values["out"]
	if out == "" {
		dir := filepath.Join(os.TempDir(), "harnessly-device")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		out = filepath.Join(dir, name)
	}
	if err := os.WriteFile(out, b, 0o600); err != nil {
		return err
	}
	if c.json {
		j, _ := json.Marshal(map[string]any{"path": out, "note": note})
		c.out("%s\n", j)
		return nil
	}
	c.out("%s\t%s\n", out, note)
	return nil
}

func deviceParams(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// deviceRequest is request that keeps both the hub's code and its words: the agent needs the code (grant_missing,
// device_offline) to know what happened and the words to tell the person.
func (c *cli) deviceRequest(method, path string, body any) ([]byte, error) {
	status, raw, err := c.call(method, path, nil, body)
	if err != nil {
		return nil, err
	}
	if status >= 200 && status <= 299 {
		return raw, nil
	}
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error != "" && e.Message != "" && e.Error != "Forbidden" {
		return nil, fail("%s: %s (HTTP %d)", e.Error, e.Message, status)
	}
	return nil, apiError(status, raw)
}
