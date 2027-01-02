package desktoptools

import (
	"context"
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agentbrowser"
	browsertools "github.com/ly-solutions/harnessly/internal/agentbrowser/tools"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

const browserDevice = "dv_linux001"
const browserTab = "2bf04802-872e-447f-9ea1-a8841a70536b"

func TestDesktopBrowserCatalogAndServerLogin(t *testing.T) {
	for _, name := range []string{"scroll", "request_login"} {
		op := "chrome_" + name
		if hubproto.DeviceMCPGrant(op) != hubproto.GrantBrowser || hubproto.AnyOSDeviceTool(op) {
			t.Fatalf("wrong grant %s", op)
		}
		count := 0
		for _, tool := range catalog {
			if tool.String("name") != "mac_browser_"+name {
				continue
			}
			count++
			schema := tool.Object("inputSchema")
			keys := []string{"device", "tab"}
			if name == "scroll" {
				keys = append(keys, "direction")
			}
			extra, _ := schema.Get("additionalProperties")
			if extra != false || !slices.Equal(schema.Object("properties").Keys(), keys) || len(schema.Array("required")) != len(keys) {
				t.Fatal(tool)
			}
			for i, v := range schema.Array("required") {
				if v != keys[i] {
					t.Fatal(tool)
				}
			}
		}
		if count != 1 {
			t.Fatalf("catalog contains %d copies of %s", count, name)
		}
	}
	manager := agentbrowser.New(agentbrowser.Config{DataDir: t.TempDir()})
	t.Cleanup(func() { manager.Close() })
	server := browsertools.Tools{Caller: "trusted-chat", S: &browsertools.Service{Manager: manager, Desktop: func(context.Context, string, string, string, *jsvalue.Object) *jsvalue.Object {
		t.Fatal("server login reached Desktop")
		return nil
	}}}
	if server.Has("chrome_scroll") || !server.Has("chrome_request_login") {
		t.Fatal("server catalog changed")
	}
	for _, raw := range server.Tools() {
		tool := raw.(*jsvalue.Object)
		if tool.String("name") == "chrome_request_login" && !slices.Equal(tool.Object("inputSchema").Object("properties").Keys(), []string{"url", "why"}) {
			t.Fatal(tool)
		}
	}
	out := server.Call(t.Context(), "chrome_request_login", jsvalue.NewObject("url", "https://example.test", "why", "test", "device", browserDevice))
	if v, _ := out.Get("isError"); v != true {
		t.Fatal("server login accepted device")
	}
}

func TestDesktopBrowserExactDeviceOnly(t *testing.T) {
	var direct, mac, inventory int
	tools := Tools{Conversation: "trusted-chat", BrowserDevice: browserDevice,
		Devices: func(context.Context) ([]hubproto.DeviceInfo, string) { inventory++; return nil, "" },
		CallDevice: func(context.Context, string, string, string, *jsvalue.Object) *jsvalue.Object {
			mac++
			return jsvalue.NewObject()
		},
		CallBrowser: func(_ context.Context, device, conv, op string, args *jsvalue.Object) *jsvalue.Object {
			direct++
			if device != browserDevice || conv != "trusted-chat" || args.Has("device") || hubproto.DeviceMCPGrant(op) != hubproto.GrantBrowser {
				t.Fatal(device, conv, op, args)
			}
			return failure(hubproto.DeviceNeedsPermission, "Check permission")
		},
	}
	for _, name := range []string{"open", "tabs", "snapshot", "navigate", "click", "type", "close_tab", "scroll", "request_login"} {
		args := jsvalue.NewObject("device", browserDevice, "tab", browserTab)
		if name == "scroll" {
			args.Set("direction", "down")
		}
		out := tools.Call(t.Context(), "mac_browser_"+name, args)
		if out.Object("structuredContent").String("code") != hubproto.DeviceNeedsPermission || !args.Has("device") {
			t.Fatal(name, out)
		}
	}
	for _, name := range []string{"mac_browser_screenshot", "mac_browser_network", "mac_browser_console", "mac_browser_evaluate", "mac_browser_fill_secret", "mac_browser_request_secret", "computer_act", "mac_browser_files_read"} {
		tools.Call(t.Context(), name, jsvalue.NewObject("device", browserDevice))
	}
	for _, device := range []string{"", "dv_someone1", " " + browserDevice, "dv_linux002"} {
		tools.Call(t.Context(), "mac_browser_snapshot", jsvalue.NewObject("device", device))
	}
	tools.Call(t.Context(), "mac_browser_tabs", jsvalue.NewObject())
	if direct != 9 || inventory != 0 || mac != 0 {
		t.Fatal(direct, inventory, mac)
	}
	// Files retain their Mac-only path, including when a browser mark exists.
	tools.Call(t.Context(), "files_list", jsvalue.NewObject("device", browserDevice, "path", "/"))
	tools.BrowserDevice = ""
	tools.Call(t.Context(), "mac_browser_scroll", jsvalue.NewObject("device", browserDevice, "tab", browserTab, "direction", "up"))
	if direct != 9 || inventory != 2 || mac != 2 {
		t.Fatal(direct, inventory, mac)
	}
}

func TestDesktopBrowserRejectsExtraArguments(t *testing.T) {
	never := func(context.Context, string, string, string, *jsvalue.Object) *jsvalue.Object {
		t.Fatal("dispatched invalid request")
		return nil
	}
	tools := Tools{Conversation: "trusted-chat", BrowserDevice: browserDevice, CallDevice: never, CallBrowser: never, Devices: func(context.Context) ([]hubproto.DeviceInfo, string) {
		t.Fatal("inventory for invalid request")
		return nil, ""
	}}
	for _, name := range []string{"mac_browser_scroll", "mac_browser_request_login"} {
		args := jsvalue.NewObject("device", browserDevice, "tab", browserTab)
		if name == "mac_browser_scroll" {
			args.Set("direction", "up")
		}
		for _, key := range args.Keys() {
			bad := args.Copy()
			bad.Delete(key)
			tools.Call(t.Context(), name, bad)
		}
		for key, v := range map[string]any{"direction": "left", "tab": "https://example.test", "device": 123, "password": "invalid", "url": "https://example.test", "why": "test", "secret": "invalid", "origin": "https://example.test", "conversation": "other", "approval_id": "invalid"} {
			bad := args.Copy()
			bad.Set(key, v)
			out := tools.Call(t.Context(), name, bad)
			if out.Object("structuredContent").String("code") != hubproto.DeviceInvalidRequest {
				t.Fatal(key, out)
			}
		}
	}
}
