package hlcli

import (
	"strings"
	"testing"
)

// A setting that says how what it switches is doing is printed with those lines, and --json keeps them.
func TestSettingsPrintTheirState(t *testing.T) {
	var last seen
	env := previewServer(t, `{"settings":[{"key":"sync.providers","section":"Machines","title":"API accounts","description":"d","kind":"enum",
		"options":[{"value":"on","label":"On"}],"value":"on","valueLabel":"On","state":["On: the same everywhere.","Stays here: Lan. No https."]}]}`, &last)
	for _, args := range [][]string{{"settings", "list"}, {"settings", "get", "sync.providers"}} {
		r := runWith(t, t.TempDir(), env, "hs-me", args...)
		if r.code != 0 || !strings.Contains(r.out, "sync.providers = on") || !strings.Contains(r.out, "\n  On: the same everywhere.\n  Stays here: Lan. No https.\n") {
			t.Errorf("%v: %+v", args, r)
		}
	}
	r := runWith(t, t.TempDir(), env, "hs-me", "settings", "get", "sync.providers", "--json")
	if r.code != 0 || !strings.Contains(r.out, `"state": [`) {
		t.Errorf("json: %+v", r)
	}
}

// Where a value comes from is a line of its own; a runtime of before says nothing of it.
func TestSettingsPrintWhereAValueHolds(t *testing.T) {
	var last seen
	env := previewServer(t, `{"settings":[{"key":"runtime.idleStop","title":"Stop","kind":"enum","options":[],"value":"2h",
		"where":{"from":"all","text":"All your machines, set on laptop.","machine":"laptop"}},
		{"key":"runtime.old","title":"Old","kind":"bool","value":"on"}]}`, &last)
	r := runWith(t, t.TempDir(), env, "hs-me", "settings", "list")
	if r.code != 0 || strings.Count(r.out, "holds for:") != 1 || !strings.Contains(r.out, "\n  holds for: All your machines, set on laptop.\n") {
		t.Errorf("%+v", r)
	}
	r = runWith(t, t.TempDir(), env, "hs-me", "settings", "get", "runtime.idleStop", "--json")
	if r.code != 0 || !strings.Contains(r.out, `"from": "all"`) {
		t.Errorf("json: %+v", r)
	}
}
