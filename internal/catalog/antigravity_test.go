package catalog

import (
	"encoding/json"
	"testing"
)

func TestAntigravityLaunch(t *testing.T) {
	cfg := LaunchConfig{AntigravityOptions: func() LaunchOptions {
		return LaunchOptions{Models: []Model{{ID: "actual-flash-low", Label: "Actual", Efforts: []string{"high"}, DefaultEffort: strPtr("high")}}}
	}}
	r := cfg.Launch("antigravity")
	// The efforts are the bridge's to set apart from the model: what the options say is offered as it is.
	if r.Provider != "antigravity" || len(r.Models) != 1 || r.Models[0].ID != "actual-flash-low" || len(r.Models[0].Efforts) != 1 || r.Models[0].DefaultEffort == nil || r.CliDefault.Model != nil {
		t.Fatalf("launch: %+v", r)
	}
	for _, provider := range []string{"antigravity", "unknown"} {
		r := (LaunchConfig{}).Launch(provider)
		if r.Provider != provider || len(r.Models) != 0 || len(r.Warnings) == 0 {
			t.Fatalf("fallback for %s: %+v", provider, r)
		}
	}
}

func TestAntigravityCommandsCatalog(t *testing.T) {
	if !IsProvider("antigravity") || IsProvider("unknown") {
		t.Fatal("provider recognition")
	}
	c := New(Config{WorkspaceRoot: t.TempDir(), CodexDir: t.TempDir(), GeminiDir: t.TempDir()}, func(v any) []byte { b, _ := json.Marshal(v); return b })
	r := c.Get("antigravity", c.root(), c.root())
	found := map[string]bool{}
	for _, item := range r.Catalog.Items {
		found[item.Name] = true
	}
	for _, want := range []string{"plan", "goal", "grill-me", "boost", "swarm", "teamwork", "run-workflow", "compact"} {
		if !found[want] {
			t.Fatalf("missing antigravity builtin %q in %+v", want, r.Catalog.Items)
		}
		if _, ok := Builtin("antigravity", want); !ok {
			t.Fatalf("Builtin(antigravity, %q) = false", want)
		}
	}
	u := c.Get("unknown", c.root(), c.root())
	if len(u.Catalog.Items) != 0 {
		t.Fatalf("unexpected items for unknown: %+v", u.Catalog.Items)
	}
	if _, ok := Builtin("unknown", "help"); ok {
		t.Fatal("invented builtin for unknown")
	}
}
