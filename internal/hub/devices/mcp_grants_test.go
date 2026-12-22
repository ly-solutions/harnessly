package devices

import (
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Harnessly Desktop's computer_* tools: the screen right lists the tools that observe, input beside it the ones that
// act. Freefall's and the Mac agent's old tools stay out even with every right.
func TestComputerToolsFollowScreenAndInput(t *testing.T) {
	dev := store.Device{MCPTools: `["chrome_open","computer_act","computer_list_apps","computer_snapshot","computer_task"]`}

	screen := hubproto.DeviceGrants{Screen: true, Browser: true}
	if got, want := effectiveTools(dev, screen), []string{"chrome_open", "computer_list_apps", "computer_snapshot"}; !slices.Equal(got, want) {
		t.Fatalf("screen only: %v, want %v", got, want)
	}
	both := hubproto.DeviceGrants{Screen: true, Input: true, Browser: true}
	if got, want := effectiveTools(dev, both), []string{"chrome_open", "computer_act", "computer_list_apps", "computer_snapshot"}; !slices.Equal(got, want) {
		t.Fatalf("screen and input: %v, want %v", got, want)
	}
	if allowedMCPTool(hubproto.DeviceGrants{Input: true}, "computer_act") {
		t.Fatal("input without the screen must not act")
	}
	every := hubproto.DeviceGrants{Screen: true, Input: true, Apps: true, Clipboard: true, Browser: true}
	if allowedMCPTool(every, "computer_task") || allowedMCPTool(every, "computer_batch") {
		t.Fatal("the removed tools must not be allowed")
	}
}

// The executor's refusals keep their codes and get the status the runtime expects; an unknown one is outcome_unknown.
func TestComputerRefusalCodes(t *testing.T) {
	cases := map[string]int{
		hubproto.DeviceIdempotencyConflict:   409,
		hubproto.DeviceLeaseHeld:             409,
		hubproto.DeviceHumanActive:           409,
		hubproto.DeviceStaleTarget:           409,
		hubproto.DeviceStaleDocument:         409,
		hubproto.DeviceBackgroundUnavailable: 503,
		hubproto.DeviceProtected:             403,
		hubproto.DeviceNeedsPermission:       403,
		"made_up":                            502,
	}
	for code, status := range cases {
		e := deviceMCPError(&hubproto.DeviceMCPError{Code: -32000, Message: "x", Data: &hubproto.DeviceMCPErrorData{Code: code}})
		want := code
		if code == "made_up" {
			want = hubproto.DeviceOutcomeUnknown
		}
		if e.Status != status || e.Code != want {
			t.Fatalf("%s: %d %s", code, e.Status, e.Code)
		}
	}
}
