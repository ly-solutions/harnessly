// Package desktoptools exposes the file and computer tools of a person's paired Mac to a trusted conversation.
package desktoptools

import (
	"context"
	_ "embed"
	"slices"
	"strings"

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
		schema, _ := tool.Get("inputSchema")
		properties, _ := schema.(*jsvalue.Object).Get("properties")
		properties.(*jsvalue.Object).Set("device", jsvalue.NewObject(
			"type", "string", "description", "ID of the paired Mac. May be omitted when exactly one online Mac offers this tool.",
		))
		tools = append(tools, tool)
	}
	return tools
}()

type Tools struct {
	Conversation string
	Devices      func(context.Context) []hubproto.DeviceInfo
	CallDevice   func(ctx context.Context, device, conversation, tool string, args *jsvalue.Object) *jsvalue.Object
}

var _ mcpserver.Toolset = Tools{}

func (t Tools) Instructions() string { return "" }

func (t Tools) Tools() []any {
	if t.Conversation == "" || t.Devices == nil {
		return nil
	}
	devices := t.Devices(context.Background())
	var list []any
	for _, def := range catalog {
		if slices.ContainsFunc(devices, func(d hubproto.DeviceInfo) bool {
			return d.Online && slices.Contains(d.Tools, def.String("name"))
		}) {
			list = append(list, def)
		}
	}
	return list
}

func (t Tools) Has(name string) bool {
	return t.Conversation != "" && t.CallDevice != nil && slices.ContainsFunc(catalog, func(def *jsvalue.Object) bool {
		return name == def.String("name")
	})
}

func (t Tools) Call(ctx context.Context, name string, args *jsvalue.Object) *jsvalue.Object {
	if !t.Has(name) || t.Devices == nil {
		return mcpserver.TextResult("ui_unavailable: the desktop tool is unavailable", true)
	}
	device := strings.TrimSpace(args.String("device"))
	if args.Has("device") && device == "" {
		return mcpserver.TextResult("invalid_request: a device ID must be a non-empty string", true)
	}
	if device == "" {
		var candidates []string
		for _, d := range t.Devices(ctx) {
			if d.Online && slices.Contains(d.Tools, name) {
				candidates = append(candidates, d.ID)
			}
		}
		if len(candidates) != 1 {
			return mcpserver.TextResult("ui_unavailable: set the paired Mac's device ID. Available device IDs: "+strings.Join(candidates, ", "), true)
		}
		device = candidates[0]
	}
	input := args.Copy()
	input.Delete("device")
	return t.CallDevice(ctx, device, t.Conversation, name, input)
}
