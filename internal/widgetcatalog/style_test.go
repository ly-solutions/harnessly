package widgetcatalog

import (
	"strings"
	"testing"
)

func codes(errs []Error) string {
	var out []string
	for _, e := range errs {
		out = append(out, e.Code+"@"+e.Path)
	}
	return strings.Join(out, " ")
}

func TestCheckStyle(t *testing.T) {
	clean := CheckStyle(`<main class="w"><b class="n">42</b></main>`,
		`:root { --mine: #fff; } .w { color: var(--t-text); background: var(--t-surface, #fff); border: 1px solid var(--mine); max-width: 100%; }`)
	if len(clean) != 0 {
		t.Fatalf("a widget on tokens is clean: %s", codes(clean))
	}
	got := codes(CheckStyle("<div style=\"color:red\" onclick=\"x()\">\n<style>\n.a { color: #333 }\n</style></div>",
		".b {\n  background: rgb(1,2,3);\n  color: var(--brand);\n  font-family: Comic Sans;\n  width: 600px;\n  border-color: white;\n}"))
	for _, want := range []string{"W201@css:2", "W201@css:6", "W201@html:3", "W202@html:1", "W203@css:3", "W204@css:4", "W205@css:5", "W206@html:1"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if !KnownToken("--t-text") && !KnownToken("--t-fg") {
		t.Errorf("the host's tokens are known")
	}
}
