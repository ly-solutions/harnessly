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
		Devices: func(context.Context) []hubproto.DeviceInfo {
			return []hubproto.DeviceInfo{
				{ID: "wrong-device", Online: true, Tools: []string{"files_read"}},
				{ID: "offline-device", Tools: []string{"computer_snapshot"}},
				{ID: "right-device", Online: true, Tools: []string{"computer_snapshot"}},
			}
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
	if len(tools.Tools()) != 2 {
		t.Fatalf("available tools: %v", tools.Tools())
	}
	args := jsvalue.NewObject("app", "com.apple.finder")
	tools.Call(t.Context(), "computer_snapshot", args)
	if calls != 1 {
		t.Fatalf("calls: %d", calls)
	}
}
