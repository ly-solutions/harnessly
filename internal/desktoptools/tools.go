// Package desktoptools exposes the paired Desktop browser and Mac file tools to a trusted conversation.
package desktoptools

import (
	"context"
	_ "embed"
	"regexp"
	"slices"
	"strings"

	browsertools "github.com/ly-solutions/harnessly/internal/agentbrowser/tools"
	"github.com/ly-solutions/harnessly/internal/desktoporigin"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
)

//go:embed tools.json
var definitions []byte

var catalog = func() []*jsvalue.Object {
	value, err := jsvalue.Parse(definitions)
	if err != nil {
		panic(err)
	}
	var tools []*jsvalue.Object
	for _, v := range value.([]any) {
		tool := v.(*jsvalue.Object)
		scope := "Files on the person's Mac (файлы на ноутбуке человека). "
		deviceHint := "ID of the paired Mac. May be omitted when exactly one online Mac offers this tool."
		tool.Set("description", scope+tool.String("description"))
		schema, _ := tool.Get("inputSchema")
		properties, _ := schema.(*jsvalue.Object).Get("properties")
		properties.(*jsvalue.Object).Set("device", jsvalue.NewObject(
			"type", "string", "description", deviceHint,
		))
		tools = append(tools, tool)
	}
	for _, tool := range browsertools.DesktopDefinitions() {
		tool.Set("name", "mac_browser_"+strings.TrimPrefix(tool.String("name"), "chrome_"))
		tool.Set("description", "The person's Desktop browser panel (браузер на компьютере человека). "+tool.String("description"))
		tools = append(tools, tool)
	}
	return append(tools,
		tabAction("mac_browser_scroll", "Scroll the Desktop page up or down. Take another snapshot afterwards."),
		tabAction("mac_browser_request_login", "Ask the person to sign in manually on the current HTTPS origin. Returns immediately. Wait for the person, then take a fresh snapshot. Never ask for a password or send a URL."),
	)
}()

// Desktop validates the snapshot's freshness, tab ownership and current origin.
// Only the opaque tab UUID crosses the bridge for a login request.
var tabID = regexp.MustCompile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

func tabAction(name, description string) *jsvalue.Object {
	props := jsvalue.NewObject(
		"device", jsvalue.NewObject("type", "string", "pattern", desktoporigin.DeviceRe.String(), "description", "Explicit ID of the paired Desktop."),
		"tab", jsvalue.NewObject("type", "string", "pattern", tabID.String(), "description", "Tab UUID from a fresh mac_browser_snapshot on this device in this chat."),
	)
	required := []string{"device", "tab"}
	if name == "mac_browser_scroll" {
		props.Set("direction", jsvalue.NewObject("type", "string", "enum", []string{"up", "down"}))
		required = append(required, "direction")
	}
	return jsvalue.NewObject("name", name, "description", description, "inputSchema", jsvalue.NewObject(
		"type", "object", "properties", props, "required", required, "additionalProperties", false))
}

func validTabAction(operation string, args *jsvalue.Object) bool {
	if !desktoporigin.DeviceRe.MatchString(args.String("device")) || !tabID.MatchString(args.String("tab")) {
		return false
	}
	if operation == "chrome_scroll" {
		dir := args.String("direction")
		return args.Len() == 3 && (dir == "up" || dir == "down")
	}
	return operation == "chrome_request_login" && args.Len() == 2
}

type deviceCall func(ctx context.Context, device, conversation, tool string, args *jsvalue.Object) *jsvalue.Object

type Tools struct {
	Conversation string
	Devices      func(context.Context) ([]hubproto.DeviceInfo, string)
	CallDevice   deviceCall
	// BrowserDevice comes from the current conversation's runtime mark only.
	BrowserDevice string
	CallBrowser   deviceCall
}

var _ mcpserver.Toolset = Tools{}

func (t Tools) Instructions() string {
	if !t.configured() {
		return ""
	}
	return "Use mac_browser_* for the person's Desktop browser panel and files_* for their Mac's files. " +
		"Always name the device specified by the chat. For mac_browser_scroll and mac_browser_request_login use explicit device and the tab UUID from a fresh mac_browser_snapshot. " +
		"For other calls without a specified device, omit device when exactly one eligible Mac is online. " +
		"If a call returns needs_permission with a requestId, tell the person to approve the card and wait; " +
		"use a new call after approval. Keep the requested device even if it is unavailable."
}

func (t Tools) configured() bool {
	return t.Devices != nil && t.CallDevice != nil
}

// Keep tool definitions stable for clients that cache tools/list. Discover the
// actual device at call time, including when a Mac comes online mid-chat.
func (t Tools) Tools() []any {
	if !t.configured() {
		return nil
	}
	list := make([]any, 0, len(catalog))
	for _, tool := range catalog {
		list = append(list, tool)
	}
	return list
}

func (t Tools) Has(name string) bool {
	return t.configured() && slices.ContainsFunc(catalog, func(def *jsvalue.Object) bool {
		return name == def.String("name")
	})
}

func (t Tools) Call(ctx context.Context, name string, args *jsvalue.Object) *jsvalue.Object {
	if !t.Has(name) || t.Conversation == "" {
		return failure(hubproto.DeviceUIUnavailable, "Инструмент Desktop доступен из чата агента.")
	}
	operation := name
	if suffix, isBrowser := strings.CutPrefix(name, "mac_browser_"); isBrowser {
		operation = "chrome_" + suffix
		if (operation == "chrome_scroll" || operation == "chrome_request_login") && !validTabAction(operation, args) {
			return failure(hubproto.DeviceInvalidRequest, "Use explicit device and tab from a fresh snapshot, plus direction up or down only for scroll.")
		}
		if t.BrowserDevice != "" {
			if t.CallBrowser == nil || !desktoporigin.DeviceRe.MatchString(t.BrowserDevice) || !desktoporigin.AllowedBrowserAction(suffix) ||
				hubproto.DeviceMCPGrant(operation) != hubproto.GrantBrowser || args.String("device") != t.BrowserDevice {
				return failure(hubproto.DeviceInvalidRequest, "Use only permitted browser actions on this chat's exact Desktop device.")
			}
			return t.call(ctx, t.CallBrowser, t.BrowserDevice, operation, args)
		}
	}
	device := strings.TrimSpace(args.String("device"))
	if args.Has("device") && device == "" {
		return failure(hubproto.DeviceInvalidRequest, "Укажите непустой ID Mac.")
	}
	devices, problem := t.Devices(ctx)
	switch problem {
	case hubproto.DevicesOff:
		return t.call(ctx, t.CallDevice, device, operation, args)
	case "":
	default:
		return failure(hubproto.DeviceUIUnavailable, "Не удалось получить список Mac с хаба.")
	}
	macs := make([]hubproto.DeviceInfo, 0, len(devices))
	for _, available := range devices {
		if available.OS == "macos" {
			macs = append(macs, available)
		}
	}
	if len(macs) == 0 {
		return t.call(ctx, t.CallDevice, device, operation, args)
	}
	if device == "" {
		var candidates []string
		online := false
		for _, d := range macs {
			if d.Online {
				online = true
				if slices.Contains(d.Tools, operation) {
					candidates = append(candidates, d.ID)
				}
			}
		}
		switch {
		case !online:
			return failure("device_offline", "Привязанный Mac сейчас не на связи.")
		case len(candidates) == 0:
			return failure(hubproto.DeviceNeedsPermission, "Онлайн Mac пока не предлагает этот инструмент. Проверьте разрешения Agent.")
		case len(candidates) > 1:
			return failure(hubproto.DeviceInvalidRequest, "Укажите ID нужного Mac: "+strings.Join(candidates, ", ")+".")
		}
		device = candidates[0]
	}
	return t.call(ctx, t.CallDevice, device, operation, args)
}

func (t Tools) call(ctx context.Context, call deviceCall, device, operation string, args *jsvalue.Object) *jsvalue.Object {
	input := args.Copy()
	input.Delete("device")
	return call(ctx, device, t.Conversation, operation, input)
}

func failure(code, message string) *jsvalue.Object {
	result := mcpserver.TextResult(code+": "+message, true)
	result.Set("structuredContent", jsvalue.NewObject("code", code))
	return result
}
