package config

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/installation"
)

func hubVars(kv ...string) map[string]string {
	m := map[string]string{"HUB_PUBLIC_URL": "https://h.example.com", "HUB_SMTP_URL": "smtp://mail.example.com"}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func TestInstallationIsReadFromTheTextAndTheFile(t *testing.T) {
	text := "\n\nschemaVersion: 1\nmachines: {memory: on}\nswitches: {hub-search: on}\n"
	file := filepath.Join(t.TempDir(), "installation.yaml")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	inline, err := Load(env(hubVars("HUB_INSTALLATION", text)))
	if err != nil {
		t.Fatal(err)
	}
	fromFile, err := Load(env(hubVars("HUB_INSTALLATION_FILE", file)))
	if err != nil {
		t.Fatal(err)
	}
	if fromFile.Installation.Hash() != inline.Installation.Hash() || fromFile.Installation.Source != "installation.yaml" || inline.Installation.Source != "HUB_INSTALLATION" {
		t.Errorf("%s and %s", fromFile.InstallationLine(), inline.InstallationLine())
	}
	// The lines are those of the file, blank ones at its start included.
	if l := fromFile.Installation.Line("machines.memory"); l != 4 {
		t.Errorf("machines.memory is on line %d", l)
	}
	if !fromFile.SwitchDefaults()["hub-search"] {
		t.Errorf("switches: %v", fromFile.SwitchDefaults())
	}
}

// No document, and a variable compose passes on empty, leave the hub as it was.
func TestNoInstallationChangesNothing(t *testing.T) {
	for _, vars := range []map[string]string{hubVars(), hubVars("HUB_INSTALLATION", "", "HUB_INSTALLATION_FILE", " ")} {
		c, err := Load(env(vars))
		if err != nil {
			t.Fatal(err)
		}
		if c.Installation != nil || c.SwitchDefaults() != nil || len(c.InstallationWarnings) != 0 {
			t.Errorf("a document out of nothing: %+v", c.Installation)
		}
		if !maps.Equal(c.Features.Default, map[string]bool{"org.events": true, "machine.seats": true}) || len(c.Features.Force) != 0 {
			t.Errorf("flags: %+v", c.Features)
		}
	}
}

func TestABadInstallationStopsTheHubWithEverythingElse(t *testing.T) {
	_, err := Load(env(map[string]string{"HUB_INSTALLATION": "schemaVersion: 1\nmachines: {safe: x, memroy: on}\n"}))
	var le *LoadError
	if !errors.As(err, &le) || len(le.Problems) == 0 || len(le.Installation) != 2 {
		t.Fatalf("%v", err)
	}
	for _, want := range []string{"HUB_PUBLIC_URL is required", "HUB_INSTALLATION:2: machines.safe", "machines.memroy"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %v", want, err)
		}
	}
	if _, err := Load(env(hubVars("HUB_INSTALLATION_FILE", "/nonexistent/installation.yaml"))); err == nil || !strings.Contains(err.Error(), "installation.yaml: not readable") {
		t.Errorf("a file that is not there: %v", err)
	}
}

func TestInstallationHubFacts(t *testing.T) {
	c, err := Load(env(hubVars("HUB_PEERS", "on", "HUB_ENV_FEATURES", "env", "HUB_FEATURES_DEFAULT", "-org.events",
		"HUB_SWITCHES", `[{"feature":"hub-search","enabled":true},{"feature":"hub-stats","person":"a@example.org","enabled":true}]`)))
	if err != nil {
		t.Fatal(err)
	}
	h := c.InstallationHub()
	if !h.Peers || h.Memory || h.SafeServer || h.FeaturesFixed["env"] != "HUB_ENV_FEATURES" {
		t.Errorf("%+v", h)
	}
	if on, said := h.FeaturesDefault["org.events"]; on || !said || !h.FeaturesBuiltin["org.events"] {
		t.Errorf("flags: %+v", h)
	}
	if len(h.SwitchSeeds) != 1 || !h.SwitchSeeds["hub-search"] {
		t.Errorf("a row of one person is not for everyone: %v", h.SwitchSeeds)
	}
}

func TestCodesAreTheDocumented(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/hub/doctor.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{installation.CodeField, installation.CodeSecret, installation.CodeWarning} {
		if !strings.Contains(string(raw), "\n## "+code+"\n") {
			t.Errorf("docs/hub/doctor.md has no section %s", code)
		}
	}
}
