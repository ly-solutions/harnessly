package main

import (
	"testing"

	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A chat on a model of the person's provider that declares no effort levels has the effort its transcript reported
// (Claude Code's «high») on its record; a fork or a relaunch of it must start without one, not fail as «Invalid launch
// effort». A level the model lists goes through, and a model the profile does not know keeps its effort.
func TestLaunchEffortDropsALevelTheProfileModelLacks(t *testing.T) {
	providers.SetCustom([]providers.Preset{{ID: "x-test", Label: "Test", Via: wire.ProviderClaude, BaseURL: "https://example.com",
		Models: []providers.Model{
			{ID: "test--plain", Label: "plain", EffortUnknown: true},
			{ID: "test--levels", Label: "levels", Efforts: []wire.Effort{wire.EffortLow, wire.EffortHigh}},
		}}})
	t.Cleanup(func() { providers.SetCustom(nil) })
	profiles := providers.Launcher{Store: &providers.Store{Dir: t.TempDir()}}
	high := wire.EffortHigh
	for _, tc := range []struct {
		model string
		want  string
	}{{"test--plain", ""}, {"test--levels", "high"}, {"test--gone", "high"}} {
		got := launchEffort(profiles, &wire.Model{ID: tc.model, Profile: "x-test", Effort: &high})
		if (got == nil) != (tc.want == "") || got != nil && *got != tc.want {
			t.Errorf("%s: effort %v, want %q", tc.model, got, tc.want)
		}
	}
	if got := launchEffort(profiles, &wire.Model{ID: "test--levels", Profile: "x-test"}); got != nil {
		t.Errorf("no effort asked, got %q", *got)
	}
}
