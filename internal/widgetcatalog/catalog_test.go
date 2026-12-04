package widgetcatalog

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFixturesPassTheirOwnSchema(t *testing.T) {
	if got := len(Blocks()); got != 12 {
		t.Fatalf("first wave is 12 types, got %d", got)
	}
	for _, b := range Blocks() {
		if len(b.Fixtures) == 0 {
			t.Errorf("%s: no fixtures", b.Type)
		}
		for _, f := range b.Fixtures {
			raw, _ := json.Marshal(map[string]any{"type": b.Type, "version": b.Version, "props": f.Props})
			if _, errs := CheckRaw(raw); len(errs) > 0 {
				t.Errorf("%s/%s: %s", b.Type, f.Name, Format(errs))
			}
		}
	}
}

func check(t *testing.T, block string) []Error {
	t.Helper()
	_, errs := CheckRaw([]byte(block))
	return errs
}

func wantCode(t *testing.T, errs []Error, code, path string) {
	t.Helper()
	for _, e := range errs {
		if e.Code == code && e.Path == path {
			return
		}
	}
	t.Errorf("want %s at %s, got %q", code, path, Format(errs))
}

func TestRefusesWithCodeAndPath(t *testing.T) {
	long := strings.Repeat("я", 300)
	cases := []struct{ name, block, code, path string }{
		{"not an object", `[1]`, CodeEnvelope, ""},
		{"no type", `{"version":1,"props":{}}`, CodeEnvelope, "type"},
		{"unknown type", `{"type":"nope","version":1,"props":{}}`, CodeUnknownType, "type"},
		{"version", `{"type":"issue","version":2,"props":{"title":"x"}}`, CodeVersion, "version"},
		{"unknown prop", `{"type":"issue","version":1,"props":{"title":"x","colour":"red"}}`, CodeUnknownProp, "props.colour"},
		{"required", `{"type":"issue","version":1,"props":{}}`, CodeRequired, "props.title"},
		{"wrong type", `{"type":"issue","version":1,"props":{"title":5}}`, CodeType, "props.title"},
		{"too long", `{"type":"issue","version":1,"props":{"title":"` + long + `"}}`, CodeLimit, "props.title"},
		{"too many", `{"type":"choice","version":1,"props":{"choices":["a","b","c","d","e"]}}`, CodeLimit, "props.choices"},
		{"tone", `{"type":"issue","version":1,"props":{"title":"x","tone":"purple"}}`, CodeEnum, "props.tone"},
		{"http", `{"type":"mr","version":1,"props":{"title":"x","url":"http://a.example.com"}}`, CodeURL, "props.url"},
		{"nested", `{"type":"doc-digest","version":1,"props":{"title":"x","url":"https://a.example.com","points":[{"title":"a"}]}}`, CodeRequired, "props.points[0].meaning"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantCode(t, check(t, c.block), c.code, c.path) })
	}
}

func TestGeneratedFilesAreCurrent(t *testing.T) {
	root := filepath.Join("..", "..")
	files, err := Generated(root)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range files {
		got, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is stale: run go run ./tools/widgetgen", path)
		}
	}
}

func TestPromptNamesEveryType(t *testing.T) {
	p := Prompt()
	for _, name := range Types() {
		if !strings.Contains(p, "- "+name+":") {
			t.Errorf("prompt misses %s", name)
		}
	}
}
