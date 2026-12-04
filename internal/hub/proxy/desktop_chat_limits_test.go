package proxy

import (
	"slices"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestDesktopLimitsKeepModelWindowsDistinct(t *testing.T) {
	got := desktopLimitWindows("machine", []byte(`{
		"claude":{"fiveHour":{"usedPct":14,"resetsAt":81},"extra":[
			{"id":"seven_day_opus","title":"Opus","usedPct":92,"resetsAt":160},
			{"id":"seven_day_sonnet","title":"Sonnet","usedPct":31,"resetsAt":90}
		]},
		"codex":{"fiveHour":{"usedPct":63,"resetsAt":300}},
		"unrelated":true
	}`), time.Unix(100, 0))
	want := []hubproto.DesktopLimit{
		{MachineID: "machine", Provider: "claude", Model: "Opus", Window: "seven_day_opus", UsedPct: 92, ResetsAt: 160000},
		{MachineID: "machine", Provider: "codex", Window: "five_hour", UsedPct: 63, ResetsAt: 300000},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
