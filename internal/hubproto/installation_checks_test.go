package hubproto

import (
	"slices"
	"strings"
	"testing"
)

func TestABlockWithChecks(t *testing.T) {
	good := func() InstallationCheck {
		return InstallationCheck{ID: "vpn", Title: Text{En: "VPN"}, Button: Text{En: "Connect"}, Check: "true", TimeoutSeconds: 10, Secrets: []string{"vpn-token", "vault:a#b"},
			Fix: &InstallationFix{Script: "true", TimeoutSeconds: 120}}
	}
	taken := func(cs ...InstallationCheck) bool { return (&InstallationBlock{Checks: cs}).Validate() == nil }
	// The words of a check a later version has are no reason to refuse the list.
	if !taken(good(), InstallationCheck{ID: "of_a_later_version", Hidden: true}) {
		t.Error("a good block is refused")
	}
	for name, change := range map[string]func(*InstallationCheck){
		"an id with a colon": func(c *InstallationCheck) { c.ID = "custom:vpn" },
		"no title":           func(c *InstallationCheck) { c.Title = Text{} },
		"two lines":          func(c *InstallationCheck) { c.Title.En = "a\nb" },
		"no button":          func(c *InstallationCheck) { c.Button = Text{} },
		"a long script":      func(c *InstallationCheck) { c.Check = strings.Repeat("a", MaxCheckScript+1) },
		"a NUL":              func(c *InstallationCheck) { c.Fix.Script = "a\x00" },
		"an empty fix":       func(c *InstallationCheck) { c.Fix.Script = " " },
		"no timeout":         func(c *InstallationCheck) { c.TimeoutSeconds = 0 },
		"a long timeout":     func(c *InstallationCheck) { c.Fix.TimeoutSeconds = 601 },
		"a bad secret":       func(c *InstallationCheck) { c.Secrets = []string{"two words"} },
		"a fix alone":        func(c *InstallationCheck) { c.Check = "" },
	} {
		c := good()
		change(&c)
		if taken(c) {
			t.Errorf("%s was taken", name)
		}
	}
	if taken(good(), good()) || (&InstallationBlock{NeedsSetup: []string{"a b"}}).Validate() == nil {
		t.Error("the same id twice, or a bad needsSetup, was taken")
	}
	b := &InstallationBlock{Checks: []InstallationCheck{good()}}
	if b.Empty() || (&InstallationBlock{NeedsSetup: []string{NeedsChecks}}).Empty() {
		t.Error("a block with checks is called empty")
	}
	if EnvSetHashWith("", "", nil, b) == EnvSetHashWith("", "", nil, &InstallationBlock{NeedsSetup: []string{NeedsChecks}}) {
		t.Error("the checks take no part in the hash")
	}
}

func TestLastingChecksAreBuiltIn(t *testing.T) {
	for _, id := range []string{"apps_boundary", "apps_boundary_kernel", "launch_env_reserved", "installation_setup_off"} {
		if !LastingCheck(id) || !slices.Contains(BuiltinChecks, id) {
			t.Error(id)
		}
	}
	if LastingCheck("ffmpeg") {
		t.Error("ffmpeg can be hidden")
	}
}
