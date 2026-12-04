package desktoptools

import (
	"context"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

func TestDesktopToolsSelectOnlyADeviceOfferingTheTool(t *testing.T) {
	calls := 0
	tools := Tools{
		Conversation: "trusted-chat",
		Devices: func(context.Context) ([]hubproto.DeviceInfo, string) {
			return []hubproto.DeviceInfo{
				{ID: "wrong-device", OS: "macos", Online: true, Tools: []string{"files_read"}},
				{ID: "offline-device", OS: "macos", Tools: []string{"computer_snapshot"}},
				{ID: "not-a-mac", OS: "linux", Online: true, Tools: []string{"computer_snapshot"}},
				{ID: "right-device", OS: "macos", Online: true, Tools: []string{"computer_snapshot"}},
			}, ""
		},
		CallDevice: func(_ context.Context, device, conv, tool string, args *jsvalue.Object) *jsvalue.Object {
			calls++
			if device != "right-device" || conv != "trusted-chat" || tool != "computer_snapshot" ||
				args.String("app") != "com.apple.finder" || args.Has("device") {
				t.Fatalf("unexpected call %s %s %s %v", device, conv, tool, args)
			}
			return jsvalue.NewObject()
		},
	}
	if !tools.Has("mac_browser_open") || !tools.Has("computer_snapshot") ||
		len(tools.Tools()) != len(catalog) {
		t.Fatal("paired Mac tool names must be stable for cached MCP catalogs")
	}
	args := jsvalue.NewObject("app", "com.apple.finder")
	tools.Call(t.Context(), "computer_snapshot", args)
	if calls != 1 {
		t.Fatalf("calls: %d", calls)
	}
	tools.Conversation = ""
	if len(tools.Tools()) != len(catalog) {
		t.Fatal("tool discovery must work before the caller's chat is resolved")
	}
	refusal := tools.Call(t.Context(), "computer_snapshot", args)
	content, _ := refusal.Get("structuredContent")
	if content.(*jsvalue.Object).String("code") != hubproto.DeviceUIUnavailable || calls != 1 {
		t.Fatal("a command without a trusted conversation must not dispatch")
	}
}

func TestLaptopBrowserUsesOnlyTheAgentsOwningMac(t *testing.T) {
	online := false
	problem := hubproto.DevicesOff
	calls := 0
	tools := Tools{
		Conversation: "trusted-chat",
		Devices: func(context.Context) ([]hubproto.DeviceInfo, string) {
			return []hubproto.DeviceInfo{{ID: "dv_personal", OS: "macos", Online: online, Tools: []string{"chrome_open"}}}, problem
		},
		CallDevice: func(_ context.Context, device, conversation, tool string, args *jsvalue.Object) *jsvalue.Object {
			if problem == hubproto.DevicesOff {
				return failure(hubproto.DevicesOff, "Устройства выключены на хабе.")
			}
			calls++
			if device != "dv_personal" || conversation != "trusted-chat" || tool != "chrome_open" ||
				args.String("url") != "https://example.com" || args.Has("device") {
				t.Fatalf("unexpected endpoint: %s %s %s %v", device, conversation, tool, args)
			}
			return failure(hubproto.DeviceNeedsPermission, "Use the permission card")
		},
	}
	args := jsvalue.NewObject("url", "https://example.com")
	code := func(response *jsvalue.Object) string {
		data, _ := response.Get("structuredContent")
		return data.(*jsvalue.Object).String("code")
	}
	if got := code(tools.Call(t.Context(), "mac_browser_open", args)); got != hubproto.DevicesOff {
		t.Fatalf("disabled hub: %s", got)
	}
	problem = ""
	if got := code(tools.Call(t.Context(), "mac_browser_open", args)); got != "device_offline" {
		t.Fatalf("offline Mac: %s", got)
	}
	online = true
	if got := code(tools.Call(t.Context(), "mac_browser_open", args)); got != hubproto.DeviceNeedsPermission || calls != 1 {
		t.Fatalf("remote permission response: %s (%d calls)", got, calls)
	}
}
