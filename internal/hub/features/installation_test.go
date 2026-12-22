package features

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
)

// The order of the instance's word, the document's and the organization's, and that the explanation says the same as
// the gate.
func TestPrecedenceWithTheInstallationDocument(t *testing.T) {
	ctx := context.Background()
	db := storetest.Open(t)
	const flag = OrgEvents // on by itself, so each step below turns the answer over
	now := time.Unix(1000, 0)
	if err := db.S().SetOrgFeature(ctx, "chose-on", flag, true, "", now); err != nil {
		t.Fatal(err)
	}
	if err := db.S().SetOrgFeature(ctx, "chose-off", flag, false, "", now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, force, def, doc, org string
		want                       bool
		from, forcedBy             string
	}{
		{"force over locked", "org.events", "", "{value: off, mode: locked}", "chose-off", true, "HUB_FEATURES_FORCE", "HUB_FEATURES_FORCE"},
		{"locked over the organization", "", "org.events", "{value: off, mode: locked}", "chose-on", false, "installation document", "installation document"},
		{"the organization over the defaults", "", "org.events", "on", "chose-off", false, "organization", ""},
		{"HUB_FEATURES_DEFAULT over the document", "", "org.events", "off", "", true, "HUB_FEATURES_DEFAULT", ""},
		{"the document over the built-in", "", "", "off", "", false, "installation document", ""},
		{"the built-in", "", "", "", "", true, "built-in", ""},
	} {
		vars := map[string]string{"HUB_PUBLIC_URL": "http://127.0.0.1:1", "HUB_FEATURES_FORCE": c.force, "HUB_FEATURES_DEFAULT": c.def}
		if c.doc != "" {
			vars["HUB_INSTALLATION"] = "schemaVersion: 1\nfeatures:\n  org.events: " + c.doc + "\n"
		}
		cfg, err := config.Load(func(k string) (string, bool) { v, ok := vars[k]; return v, ok })
		if err != nil {
			t.Fatal(err)
		}
		g := New(db, cfg.Features, func() time.Time { return now })
		if on := g.On(ctx, c.org, flag); on != c.want {
			t.Errorf("%s: on %v", c.name, on)
		}
		if on, sure := g.Answer(ctx, c.org, flag); on != c.want || !sure {
			t.Errorf("%s: answer %v, sure %v", c.name, on, sure)
		}
		if by := cfg.Features.ForcedBy[flag]; by != c.forcedBy || g.Forced(flag) != (c.forcedBy != "") {
			t.Errorf("%s: forced by %q", c.name, by)
		}
		h := cfg.InstallationHub()
		if c.org != "" {
			h.Org, h.OrgFeatures = c.org, map[string]bool{flag: c.org == "chose-on"}
		}
		es, err := cfg.Installation.Explain(h, "features."+flag)
		if err != nil || (es[0].Value == "on") != c.want || !strings.HasPrefix(es[0].Layers[0].From, c.from) {
			t.Errorf("%s: the explanation is %+v, %v", c.name, es, err)
		}
	}
}

func TestAnswerIsNotSureWithoutTheTable(t *testing.T) {
	db := storetest.Open(t)
	g := New(db, config.Features{Force: map[string]bool{Env: true}, Default: map[string]bool{SecretsVault: true}}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // a table that cannot be read
	if _, sure := g.Answer(ctx, "o", SecretsVault); sure {
		t.Error("an answer that hangs on an unread choice is called sure")
	}
	if on, sure := g.Answer(ctx, "o", Env); !on || !sure {
		t.Error("a forced flag needs no table")
	}
}
