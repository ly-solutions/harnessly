package widgetcatalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPrimitiveExamplesPass(t *testing.T) {
	for _, p := range Primitives() {
		for _, ex := range p.Examples {
			root := ex.Node
			if p.Type != "card" {
				root = map[string]any{"type": "card", "children": []any{ex.Node}}
			}
			if errs := CheckTree(root); len(errs) > 0 {
				t.Errorf("%s/%s: %s", p.Type, ex.Name, Format(errs))
			}
		}
	}
}

// Every block of the catalog has a preset, and every fixture of it expands into a tree of primitives that passes.
func TestPresetsExpandToValidTrees(t *testing.T) {
	for _, b := range Blocks() {
		if _, ok := presets[b.Type]; !ok {
			t.Errorf("%s has no preset", b.Type)
		}
		for _, f := range b.Fixtures {
			tree := Expand(map[string]any{"type": b.Type, "version": float64(b.Version), "props": roundTrip(t, f.Props)})
			if errs := CheckTree(roundTrip(t, tree)); len(errs) > 0 {
				t.Errorf("%s/%s expands into a wrong tree: %s", b.Type, f.Name, Format(errs))
			}
			if strings.Contains(mustJSON(t, tree), `"type":"`+b.Type+`"`) {
				t.Errorf("%s/%s: the block stays in the expanded tree", b.Type, f.Name)
			}
		}
	}
}

func roundTrip(t *testing.T, v any) map[string]any {
	var m map[string]any
	if err := json.Unmarshal([]byte(mustJSON(t, v)), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func mustJSON(t *testing.T, v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestTreeFindings(t *testing.T) {
	cases := []struct {
		name, tree, code, path string
	}{
		{"root not card", `{"type":"text","props":{"text":"x"}}`, CodeTree, "type"},
		{"unknown primitive", `{"type":"card","children":[{"type":"marquee"}]}`, CodeUnknownType, "children[0].type"},
		{"children on a leaf", `{"type":"card","children":[{"type":"text","props":{"text":"x"},"children":[]}]}`, CodeChildren, "children[0].children"},
		{"colour prop", `{"type":"card","children":[{"type":"text","props":{"text":"x","color":"#f00"}}]}`, CodeUnknownProp, "children[0].props.color"},
		{"tone outside the list", `{"type":"card","props":{"tone":"red"}}`, CodeEnum, "props.tone"},
		{"open without url", `{"type":"card","children":[{"type":"keys","props":{"items":[{"label":"Go","action":"open"}]}}]}`, CodeAction, "children[0].props.items[0].url"},
		{"two primaries", `{"type":"card","children":[{"type":"keys","props":{"items":[{"label":"A","action":"reply","text":"a","primary":true},{"label":"B","action":"reply","text":"b","primary":true}]}}]}`, CodeAction, "children[0].props.items"},
		{"choose without choice", `{"type":"card","children":[{"type":"keys","props":{"items":[{"label":"A","action":"choose","choice":"plan"}]}}]}`, CodeAction, "children[0].props.items[0].choice"},
		{"time not ISO", `{"type":"card","children":[{"type":"meeting","props":{"title":"x","start":"в 10","end":"2026-12-04T10:00:00Z"}}]}`, CodeType, "children[0].props.start"},
		{"labels mismatch", `{"type":"card","children":[{"type":"chart","props":{"points":[1,2,3],"labels":["a"]}}]}`, CodeLimit, "children[0].props.labels"},
		{"block inside", `{"type":"card","children":[{"type":"deal","version":1,"props":{}}]}`, CodeRequired, "children[0].props.title"},
	}
	for _, c := range cases {
		_, errs := CheckTreeRaw([]byte(c.tree))
		found := false
		for _, e := range errs {
			if e.Code == c.code && e.Path == c.path {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: want %s at %s, got %s", c.name, c.code, c.path, Format(errs))
		}
	}
}

func TestTreeLimits(t *testing.T) {
	deep := `{"type":"text","props":{"text":"x"}}`
	for i := 0; i < MaxDepth; i++ {
		deep = `{"type":"stack","children":[` + deep + `]}`
	}
	_, errs := CheckTreeRaw([]byte(`{"type":"card","children":[` + deep + `]}`))
	if len(errs) == 0 || errs[0].Code != CodeTree {
		t.Errorf("too deep: %s", Format(errs))
	}
}

func TestPrimitivesAndBlocksDoNotShareNames(t *testing.T) {
	for _, p := range Primitives() {
		if _, ok := Lookup(p.Type); ok {
			t.Errorf("%s is both a primitive and a block", p.Type)
		}
	}
}

func TestSecondWaveRules(t *testing.T) {
	codes := func(raw string) string {
		_, errs := CheckTreeRaw([]byte(raw))
		var out []string
		for _, e := range errs {
			out = append(out, e.Code+" "+e.Path)
		}
		return strings.Join(out, "; ")
	}
	form := `{"type":"card","children":[{"type":"form","props":{"id":"f","fields":[{"id":"a","label":"А","kind":"select","options":["x"]},{"id":"a","label":"Б","kind":"text"}]}},{"type":"keys","props":{"items":[{"label":"Ок","action":"choose","choice":"f"}]}}]}`
	if got := codes(form); !strings.Contains(got, "W104 children[0].props.fields[0].options") || !strings.Contains(got, "W106 children[0].props.fields[1].id") || strings.Contains(got, "W111") {
		t.Errorf("form: %s", got)
	}
	table := `{"type":"card","children":[{"type":"table","props":{"columns":[{"label":"a"},{"label":"b"}],"rows":[["1"]],"highlight":3}}]}`
	if got := codes(table); !strings.Contains(got, "children[0].props.rows[0]") || !strings.Contains(got, "children[0].props.highlight") {
		t.Errorf("table: %s", got)
	}
	cal := `{"type":"card","children":[{"type":"calendar","props":{"month":"2026-12","days":[{"date":"2026-11-30"}]}}]}`
	if got := codes(cal); !strings.Contains(got, "children[0].props.days[0].date") {
		t.Errorf("calendar: %s", got)
	}
	sweep := `{"type":"card","children":[{"type":"archive","props":{"at":"2027-01-02T09:30:00Z","items":[{"chat":"tab-a1"},{"chat":"tab-a1"},{"chat":"../x"}]}}]}`
	if got := codes(sweep); !strings.Contains(got, "W106 children[0].props.items[1].chat") || !strings.Contains(got, "children[0].props.items[2].chat") {
		t.Errorf("archive: %s", got)
	}
}
