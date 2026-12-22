package features

import (
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/features/names"
	"github.com/ly-solutions/harnessly/internal/hub/switches"
)

// The names live in a package without imports; the constants with their meaning live here. Neither may go its own way.
func TestNamesAreTheConstants(t *testing.T) {
	want := []string{UIHX, Env, Catalog, MachineResources, OrgEvents, UIHXLive, RuntimeFleet, SecretsVault, Efficiency,
		ChatResume, MachineSeats, EnvPacks, EnvOwn, HooksNoSpool}
	if !slices.Equal(names.Features, want) {
		t.Errorf("names.Features = %v, the constants are %v", names.Features, want)
	}
	for _, s := range []string{switches.HubStats, switches.HubProjects, switches.ConnectionsShared, switches.ConnectionsLocalTools,
		switches.HubDot, switches.HubDotCodeWork, switches.HubDotAutoSend, switches.HubDotIncidents, switches.HubDotPromises, switches.HubDotShip} {
		if !slices.Contains(names.Switches, s) {
			t.Errorf("names.Switches lacks %s", s)
		}
	}
	for s := range switches.DefaultOn {
		if !slices.Contains(names.Switches, s) {
			t.Errorf("names.Switches lacks %s", s)
		}
	}
	if !names.KnownFeature("env.app.boards") || names.KnownFeature("env.app.") || names.KnownFeature("env.app.board") || names.KnownFeature("org.event") {
		t.Error("KnownFeature: the family of the apps, and nothing misspelt")
	}
}
