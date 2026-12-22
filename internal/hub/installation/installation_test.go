package installation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func parse(t *testing.T, text string) *Document {
	t.Helper()
	d, ps := Parse([]byte(text), "installation.yaml")
	if len(Errors(ps)) > 0 {
		t.Fatalf("refused: %+v", ps)
	}
	return d
}

func texts(ps []Problem) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.Code + "  " + p.Text() + " | " + p.Hint + "\n")
	}
	return b.String()
}

func TestShortAndLongFormsAreEqual(t *testing.T) {
	short := parse(t, "schemaVersion: 1\nmachines:\n  safe: auto\n  memory: on\nfeatures:\n  secrets.vault: on\nswitches:\n  connections-shared: true\n")
	long := parse(t, `{"schemaVersion":1,"switches":{"connections-shared":{"value":"on"}},"features":{"secrets.vault":{"mode":"default","value":true}},
		"machines":{"memory":{"applyTo":"new","value":"ON","mode":"default"},"safe":{"value":"auto"}}}`)
	if short.Hash() != long.Hash() || short.Hash() == "" {
		t.Errorf("%s and %s", short.Hash(), long.Hash())
	}
	if other := parse(t, "schemaVersion: 1\nmachines:\n  memory: off\n"); other.Hash() == short.Hash() {
		t.Error("another document has the same hash")
	}
	if (*Document)(nil).Hash() != "" {
		t.Error("no document has a hash")
	}
}

func TestOnAndOff(t *testing.T) {
	for word, want := range map[string]bool{"on": true, "off": false, "true": true, "false": false, `"on"`: true, "Off": false} {
		d := parse(t, "schemaVersion: 1\nfeatures: {org.events: "+word+"}\nmachines: {memory: "+word+"}\n")
		if d.Features["org.events"].On != want || (d.Machines.Memory.Value == "on") != want {
			t.Errorf("%s: %+v, %+v", word, d.Features, d.Machines.Memory)
		}
	}
	if _, ps := Parse([]byte("schemaVersion: 1\nfeatures: {org.events: yes}\n"), "f"); len(ps) != 1 || !strings.Contains(ps[0].Hint, "on or off") {
		t.Errorf("yes: %+v", ps)
	}
}

func TestEveryProblemAtOnceWithItsPlace(t *testing.T) {
	_, ps := Parse([]byte(`schemaVersion: 1
machine: {}
machines:
  safe: hubb
  memory: {value: on, aplyTo: all}
  memory: off
  messages: {mode: locked}
  profile: {value: on, mode: locked}
features:
  secret.vault: on
  org.events: [on]
switches:
  connections-shared: {value: on, mode: locked}
checks: {}
`), "installation.yaml")
	got := texts(ps)
	for _, want := range []string{
		`installation.yaml:2: machine: unknown field | did you mean "machines"?`,
		`installation.yaml:4: machines.safe: "hubb" is not a value of this field | did you mean "hub"?`,
		`installation.yaml:5: machines.memory.aplyTo: unknown field | did you mean "applyTo"?`,
		`installation.yaml:6: machines.memory: written twice, the first time on line 5`,
		`installation.yaml:7: machines.messages.value: is required`,
		`installation.yaml:10: features.secret.vault: the hub has no such flag | did you mean "secrets.vault"?`,
		`installation.yaml:11: features.org.events: expected a value or a mapping, got a list`,
		`installation.yaml:13: switches.connections-shared.mode: a switch cannot be locked`,
		`installation.yaml:14: checks: expected a list`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
	if !slices.IsSortedFunc(ps, func(a, b Problem) int { return a.Line - b.Line }) {
		t.Error("the problems are not in the order of the lines")
	}
	if _, ps := Parse([]byte("schemaVersion: 1\nmachines:\n  profile: {value: on, mode: locked}\n"), "f"); !strings.Contains(texts(ps), "on cannot be locked") {
		t.Errorf("a locked profile: %s", texts(ps))
	}
}

func TestDocumentsThatAreNone(t *testing.T) {
	for text, want := range map[string]string{
		"":                                "empty",
		"# nothing\n":                     "empty",
		"machines: {}\n":                  "schemaVersion: is required",
		"schemaVersion: 2\n":              "version 1 only",
		"- 1\n":                           "not a mapping",
		"schemaVersion: 1\n---\na: 1\n":   "a second document",
		"schemaVersion: 1\nmachines: {\n": "not YAML",
		"schemaVersion: 1\n# " + strings.Repeat("x", MaxBytes): "larger than 256 KiB",
	} {
		d, ps := Parse([]byte(text), "f")
		if d != nil || !strings.Contains(texts(ps), want) {
			t.Errorf("%.40q: %v, %s", text, d, texts(ps))
		}
	}
}

func TestAnchorsAndTheirBounds(t *testing.T) {
	d := parse(t, "schemaVersion: 1\nmachines:\n  memory: &all {value: on, applyTo: all}\n  messages:\n    <<: *all\n    value: off\n  safe: auto\n")
	if m := d.Machines.Messages; m.Value != "off" || m.ApplyTo != "all" || m.Approve != "others" {
		t.Errorf("a merge: %+v", m)
	}
	bomb := "schemaVersion: 1\nmachines:\n  memory: &a\n    <<: [*a, *a]\n    value: on\n"
	if d, _ := Parse([]byte(bomb), "f"); d != nil {
		t.Error("an anchor that holds itself was taken")
	}
}

func TestAKeyIsRefusedAndNeverShown(t *testing.T) {
	key := "sk-" + "ant-REDACTED-0123456789"
	provider := "schemaVersion: 1\nproviders: [{id: gw, title: Gateway, api: openai, baseUrl: "
	for _, text := range []string{
		"schemaVersion: 1\nmachines: {safe: " + key + "}\n",
		"schemaVersion: 1\nfeatures: {" + key + ": on}\n",
		"schemaVersion: 1\n" + key + ": {a: b}\n",
		"schemaVersion: 1\nproviders: [{key: " + key + "}]\n",
		"schemaVersion: 1\nmachines: {safe: {value: auto, note: 'token " + key + "'}}\n",
		// Inside a longer word.
		provider + "'http://127.0.0.1:18952/" + key + "/v1'}]\n",
		provider + "'https://llm.example.com', description: 'docs: https://wiki.example.com/?t=" + key + "'}]\n",
		provider + "'https://llm.example.com', env: {CUSTOM_HEADERS: 'x-api-key:" + key + "'}}]\n",
		provider + "'https://llm.example.com', env: {MY_URL: 'https://user:REDACTED@proxy'}}]\n",
		"schemaVersion: 1\n'https://user:REDACTED.b@proxy.example.com': {a: b}\n",
		"schemaVersion: 1\nfeatures: {'https://user:REDACTED.b@proxy.example.com': on}\n",
	} {
		_, ps := Parse([]byte(text), "installation.yaml")
		raw, _ := json.Marshal(ps)
		if !strings.Contains(string(raw), CodeSecret) {
			t.Errorf("not refused as a key: %s", texts(ps))
		}
		if strings.Contains(string(raw), "REDACTED") || strings.Contains(texts(ps), "REDACTED") {
			t.Error("the key is in the output")
		}
	}
}

func TestExampleDocument(t *testing.T) {
	raw, err := os.ReadFile("../../../deploy/installation.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	d, ps := Parse(raw, "installation.example.yaml")
	if len(ps) > 0 {
		t.Fatalf("the example has problems:\n%s", texts(ps))
	}
	if d.Machines.Safe == nil || d.Machines.Memory == nil || d.Machines.Messages == nil || d.Machines.Profile == nil {
		t.Error("the example shows every machine default")
	}
	if len(d.Providers) == 0 || len(d.ProviderPresets) == 0 {
		t.Error("the example shows a provider and a template")
	}
	if ps := d.Check(Hub{SafeServer: true, Peers: true, Memory: true}); len(ps) > 0 {
		t.Errorf("the example does not work with a hub that has everything:\n%s", texts(ps))
	}
}

// Every field the parser takes is in the schema, with the values it takes.
func TestSchemaHasEveryField(t *testing.T) {
	raw, err := json.Marshal(Schema())
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	_ = json.Unmarshal(raw, &root)
	var walk func(path string, f *field, s map[string]any)
	walk = func(path string, f *field, s map[string]any) {
		if both, ok := s["oneOf"].([]any); ok && f.short != "" {
			s = both[1].(map[string]any)
		}
		props, _ := s["properties"].(map[string]any)
		for name, p := range f.props {
			sub, ok := props[name].(map[string]any)
			if !ok {
				t.Errorf("the schema lacks %s.%s", path, name)
				continue
			}
			walk(path+"."+name, p, sub)
		}
		if f.kind == kindList {
			walk(path+"[]", f.item, s["items"].(map[string]any))
		}
		if f.kind == kindString && s["type"] != "string" || f.kind == kindText && s["oneOf"] == nil || f.kind == kindNumber && s["type"] != "number" {
			t.Errorf("the schema of %s does not say what it takes: %v", path, s)
		}
		if f.kind == kindMap {
			walk(path+".*", f.item, s["additionalProperties"].(map[string]any))
		}
		if f.kind == kindEnum {
			for _, v := range f.values {
				if !slices.Contains(s["enum"].([]any), any(v)) {
					t.Errorf("the schema of %s lacks %s", path, v)
				}
			}
		}
	}
	props := root["properties"].(map[string]any)
	for _, s := range sections {
		sub, ok := props[s.name].(map[string]any)
		if !ok {
			t.Errorf("section %s is not in the schema", s.name)
			continue
		}
		walk(s.name, s.field, sub)
	}
}

func TestBlock(t *testing.T) {
	all := Served{Safe: true, Memory: true, Messages: true}
	var none *Document
	b := none.Block(all)
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	want := map[string]hubproto.MachineDefault{
		"safe":     {Value: "hub", From: "builtin", ApplyTo: "new"},
		"memory":   {Value: "on", From: "builtin", ApplyTo: "new"},
		"messages": {Value: "on", From: "builtin", ApplyTo: "new", Approve: "others"},
		"profile":  {Value: "off", From: "builtin", ApplyTo: "new"},
	}
	for key, w := range want {
		if b.Defaults[key] != w {
			t.Errorf("no document, %s: %+v", key, b.Defaults[key])
		}
	}
	b = none.Block(Served{})
	for key, value := range map[string]string{"safe": "local", "memory": "off", "messages": "off"} {
		if d := b.Defaults[key]; d.Value != value || d.Reason != hubproto.ReasonNotServed {
			t.Errorf("a hub that serves nothing, %s: %+v", key, d)
		}
	}
	d := parse(t, "schemaVersion: 1\nmachines:\n  safe: {value: hub, mode: locked, applyTo: all}\n  messages: {value: off, approve: none}\n")
	b = d.Block(Served{})
	if s := b.Defaults["safe"]; s != (hubproto.MachineDefault{Value: "hub", From: "installation", Locked: true, ApplyTo: "all", Reason: "not_served"}) {
		t.Errorf("the operator's word stays: %+v", s)
	}
	if m := b.Defaults["messages"]; m.Value != "off" || m.Reason != "" || m.Approve != "none" {
		t.Errorf("messages: %+v", m)
	}
	if b.Source != "installation.yaml" || b.DocumentHash != d.Hash()[:8] || b.Validate() != nil {
		t.Errorf("the block: %+v, %v", b, b.Validate())
	}
}

func TestCheckNamesWhatIsMissing(t *testing.T) {
	d := parse(t, "schemaVersion: 1\nmachines:\n  safe: hub\n  memory: on\n  messages: on\n  profile: on\nfeatures:\n  org.events: off\n  env: on\nswitches:\n  hub-search: on\n  hub-serch: on\n")
	got := texts(d.Check(Hub{FeaturesForce: map[string]bool{"org.events": true}, FeaturesFixed: map[string]string{"env": "HUB_ENV_FEATURES"}, SwitchSeeds: map[string]bool{"hub-search": false}}))
	for _, want := range []string{"HUB-C012", "set HUB_PEERS=on", "set HUB_MEMORY_SYNC=on", "set HUB_SECRETS_VAULT_ADDR", "HUB_FEATURES_FORCE says on", "HUB_ENV_FEATURES puts it on", "HUB_SWITCHES has a row"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if got := texts(d.Check(Hub{SafeServer: true, Peers: true, Memory: true})); !strings.Contains(got, "add secrets.vault: on under features") || strings.Contains(got, "HUB_PEERS") {
		t.Errorf("a safe without the flag:\n%s", got)
	}
	_, ps := Parse([]byte("schemaVersion: 1\nswitches: {hub-serch: on}\n"), "f")
	if len(Errors(ps)) != 0 || !strings.Contains(texts(ps), `did you mean "hub-search"?`) {
		t.Errorf("an unknown switch: %s", texts(ps))
	}
	_, ps = Parse([]byte("schemaVersion: 1\nfeatures: {env.app.board: off}\n"), "f")
	if len(Errors(ps)) != 1 || !strings.Contains(texts(ps), `did you mean "env.app.boards"?`) {
		t.Errorf("an unknown app: %s", texts(ps))
	}
	if ps := (*Document)(nil).Check(Hub{}); ps != nil {
		t.Errorf("no document: %v", ps)
	}
}

func TestExplainPrecedence(t *testing.T) {
	d := parse(t, "schemaVersion: 1\nfeatures:\n  org.events: {value: off, mode: locked}\n  catalog: on\n  env.app.boards: {value: off, mode: locked}\nmachines:\n  memory: {value: on, applyTo: all}\nswitches:\n  hub-search: on\n")
	for _, c := range []struct {
		name, key, value, from string
		h                      Hub
	}{
		{"force beats locked", "features.org.events", "on", "HUB_FEATURES_FORCE", Hub{FeaturesForce: map[string]bool{"org.events": true}}},
		{"locked beats the organization", "features.org.events", "off", "installation.yaml:3", Hub{Org: "acme", OrgFeatures: map[string]bool{"org.events": true}, FeaturesDefault: map[string]bool{"org.events": true}}},
		{"the organization beats the defaults", "features.catalog", "off", "organization acme", Hub{Org: "acme", OrgFeatures: map[string]bool{"catalog": false}}},
		{"HUB_FEATURES_DEFAULT beats the document", "features.catalog", "off", "HUB_FEATURES_DEFAULT", Hub{FeaturesDefault: map[string]bool{"catalog": false}}},
		{"the document beats the built-in", "features.catalog", "on", "installation.yaml:4", Hub{}},
		{"the built-in", "features.machine.seats", "on", "built-in", Hub{FeaturesBuiltin: map[string]bool{"machine.seats": true}}},
		{"an app of the platform is on by itself", "features.env.app.docs", "on", "built-in", Hub{}},
		{"an app the document locks", "features.env.app.boards", "off", "installation.yaml:5", Hub{Org: "acme", OrgFeatures: map[string]bool{"env.app.boards": true}}},
		{"a machine default", "machines.memory", "on", "installation.yaml:7", Hub{Memory: true}},
		{"auto unserved", "machines.messages", "off", "built-in", Hub{}},
		{"a row beats a switch", "switches.hub-search", "off", "a row of the hub", Hub{SwitchRows: map[string]bool{"hub-search": false}}},
		{"a switch", "switches.hub-search", "on", "installation.yaml:9", Hub{SwitchRows: map[string]bool{}}},
	} {
		es, err := d.Explain(c.h, c.key)
		if err != nil || len(es) != 1 {
			t.Errorf("%s: %v %v", c.name, es, err)
			continue
		}
		if es[0].Value != c.value || !strings.Contains(es[0].Layers[0].From, c.from) || !strings.Contains(es[0].Text(), c.key+" = "+c.value) {
			t.Errorf("%s: %+v", c.name, es[0])
		}
	}
	if es, err := d.Explain(Hub{}, "machines"); err != nil || len(es) != 4 {
		t.Errorf("a whole section: %v %v", es, err)
	}
	if es, err := (*Document)(nil).Explain(Hub{}, ""); err != nil || len(es) < 20 {
		t.Errorf("no document: %d %v", len(es), err)
	}
	if es, _ := d.Explain(Hub{}, "features.env"); len(es) != 1 {
		t.Errorf("features.env is one flag: %v", es)
	}
	if _, err := d.Explain(Hub{}, "machines.memroy"); err == nil || !strings.Contains(err.Error(), "machines.memory") {
		t.Errorf("a misspelt key: %v", err)
	}
}

func TestText(t *testing.T) {
	if (Text{En: "a"}).In("ru") != "a" || (Text{Ru: "б"}).In("en") != "б" || (Text{En: "a", Ru: "б"}).In("ru") != "б" {
		t.Error("a missing language falls back to the other")
	}
}

// The document the guide shows is one the hub takes, the same in both languages.
func TestTheDocumentOfTheGuide(t *testing.T) {
	hashes := map[string]bool{}
	for _, file := range []string{"../../../docs/hub/installation.md", "../../../docs/ru/hub/installation.md"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		_, text, _ := strings.Cut(string(raw), "```yaml\n")
		text, _, ok := strings.Cut(text, "```")
		doc, problems := Parse([]byte(text), filepath.Base(file))
		if !ok || doc == nil || len(problems) > 0 {
			t.Fatalf("%s: %v", file, problems)
		}
		hashes[doc.Hash()] = true
	}
	if len(hashes) != 1 {
		t.Error("the guides show different documents")
	}
}
