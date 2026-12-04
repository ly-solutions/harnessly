// Package desktoptools exposes the browser, files and computer tools of a
// person's paired Mac to a trusted conversation.
package desktoptools

import (
	"context"
	_ "embed"
	"slices"
	"strings"

	browsertools "github.com/ly-solutions/harnessly/internal/agentbrowser/tools"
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
		if strings.HasPrefix(tool.String("name"), "computer_") {
			scope = "Control the person's Mac (управление Маком). "
		}
		tool.Set("description", scope+tool.String("description"))
		schema, _ := tool.Get("inputSchema")
		properties, _ := schema.(*jsvalue.Object).Get("properties")
		properties.(*jsvalue.Object).Set("device", jsvalue.NewObject(
			"type", "string", "description", "ID of the paired Mac. May be omitted when exactly one online Mac offers this tool.",
		))
		tools = append(tools, tool)
	}
	for _, tool := range browsertools.DesktopDefinitions() {
		tool.Set("name", "mac_browser_"+strings.TrimPrefix(tool.String("name"), "chrome_"))
		tool.Set("description", "The browser panel on the person's Mac (браузер на ноутбуке человека). "+tool.String("description"))
		tools = append(tools, tool)
	}
	return tools
}()

type Tools struct {
	Conversation string
	Devices      func(context.Context) ([]hubproto.DeviceInfo, string)
	CallDevice   func(ctx context.Context, device, conversation, tool string, args *jsvalue.Object) *jsvalue.Object
}

var _ mcpserver.Toolset = Tools{}

func (t Tools) Instructions() string {
	if !t.configured() {
		return ""
	}
	return "Use mac_browser_* for the browser panel on the person's Mac, computer_* for their Mac's apps and input, " +
		"and files_* for their Mac's files. With one eligible online Mac, omit device. " +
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
		return failure(hubproto.DeviceUIUnavailable, "Инструмент Mac доступен из чата агента.")
	}
	operation := name
	if suffix, isBrowser := strings.CutPrefix(name, "mac_browser_"); isBrowser {
		operation = "chrome_" + suffix
	}
	device := strings.TrimSpace(args.String("device"))
	if args.Has("device") && device == "" {
		return failure(hubproto.DeviceInvalidRequest, "Укажите непустой ID Mac.")
	}
	devices, problem := t.Devices(ctx)
	switch problem {
	case hubproto.DevicesOff:
		return t.call(ctx, device, operation, args)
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
		return t.call(ctx, device, operation, args)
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
	return t.call(ctx, device, operation, args)
}

func (t Tools) call(ctx context.Context, device, operation string, args *jsvalue.Object) *jsvalue.Object {
	input := args.Copy()
	input.Delete("device")
	return t.CallDevice(ctx, device, t.Conversation, operation, input)
}

func failure(code, message string) *jsvalue.Object {
	result := mcpserver.TextResult(code+": "+message, true)
	result.Set("structuredContent", jsvalue.NewObject("code", code))
	return result
}
