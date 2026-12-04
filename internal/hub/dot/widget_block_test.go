package dot

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

// Every fixture of the catalog becomes a stored result the feed renders, and the old flat form still decodes.
func TestCatalogFixturesBecomeFeedResults(t *testing.T) {
	for _, b := range widgetcatalog.Blocks() {
		for _, f := range b.Fixtures {
			obj := map[string]any{"type": b.Type, "version": float64(b.Version), "props": f.Props}
			raw, _ := json.Marshal(obj)
			_ = json.Unmarshal(raw, &obj)
			res, err := resultFromBlock(obj)
			if err != nil {
				t.Fatalf("%s/%s: %v", b.Type, f.Name, err)
			}
			if res.Kind != b.LegacyKind {
				t.Errorf("%s/%s: kind %q, want %q", b.Type, f.Name, res.Kind, b.LegacyKind)
			}
			if again := decodeResult(mustJSON(t, res)); again == nil || again.Kind != res.Kind {
				t.Errorf("%s/%s: stored result does not decode back", b.Type, f.Name)
			}
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestBlockFieldsReachTheFeedResult(t *testing.T) {
	var obj map[string]any
	_ = json.Unmarshal([]byte(`{"type":"doc-digest","version":1,"props":{"title":"Неделя","url":"https://docs.example.com/a","points":[{"title":"A","meaning":"B"}],"readingMinutes":4,"tone":"ok"}}`), &obj)
	_ = obj
	delete(obj["props"].(map[string]any), "tone")
	res, err := resultFromBlock(obj)
	if err != nil || res.Kind != "doc" || len(res.DocPoints) != 1 || res.ReadingMinutes != 4 {
		t.Fatalf("%+v %v", res, err)
	}
	_ = json.Unmarshal([]byte(`{"type":"file","version":1,"props":{"title":"r.pdf","url":"https://f.example.com/r.pdf","tone":"warn"}}`), &obj)
	if res, err = resultFromBlock(obj); err != nil || res.Kind != "file" || res.Tone != "warn" || res.URL == "" {
		t.Fatalf("%+v %v", res, err)
	}
}

// A block outside the schema is refused with the code and the path, not trimmed in silence.
func TestReportWithBadBlockIsRefused(t *testing.T) {
	long := strings.Repeat("x", 300)
	artifacts := []map[string]any{{"kind": "dot_result", "result": map[string]any{
		"type": "issue", "version": float64(1), "props": map[string]any{"title": long, "colour": "red"},
	}}}
	err := checkReportArtifacts(artifacts)
	var blockErr *ErrWidgetBlock
	if !errors.As(err, &blockErr) {
		t.Fatalf("err %v", err)
	}
	msg := err.Error()
	for _, want := range []string{"W106 props.title", "W103 props.colour"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q misses %q", msg, want)
		}
	}
	// The old flat form passes as before.
	flat := []map[string]any{{"kind": "dot_result", "result": map[string]any{"kind": "issue", "title": "x"}}}
	if err := checkReportArtifacts(flat); err != nil {
		t.Fatal(err)
	}
	// A valid block lands as the report's result.
	var rep WorkerReport
	applyReportArtifacts(&rep, []map[string]any{{"kind": "dot_result", "result": map[string]any{
		"type": "mr", "version": float64(1), "props": map[string]any{"title": "feat", "url": "https://gitlab.example.com/x"},
	}}}, time.Time{})
	if rep.Result == nil || rep.Result.Kind != "mr" {
		t.Fatalf("result %+v", rep.Result)
	}
}

func TestTreeResult(t *testing.T) {
	var ok map[string]any
	_ = json.Unmarshal([]byte(`{"type":"card","props":{"title":"Выкат"},"children":[
		{"type":"stages","props":{"items":[{"label":"Сборка","progress":100},{"label":"Тесты","progress":40}]}},
		{"type":"deal","version":1,"props":{"title":"RU.GRAPE","value":"2,4 млн ₽"}}]}`), &ok)
	r, err := resultFromWidget(ok)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != "tree" || r.Title != "Выкат" || strings.Contains(string(r.Tree), `"deal"`) {
		t.Fatalf("tree result: %+v %s", r, r.Tree)
	}
	stored, _ := json.Marshal(r)
	if back := decodeResult(string(stored)); back == nil || len(back.Tree) == 0 {
		t.Fatalf("the stored tree does not come back: %s", stored)
	}

	var bad map[string]any
	_ = json.Unmarshal([]byte(`{"type":"card","children":[{"type":"text","props":{"text":"x","color":"#f00"}}]}`), &bad)
	if _, err := resultFromWidget(bad); err == nil || !strings.Contains(err.Error(), "W103 children[0].props.color") {
		t.Fatalf("a colour must be refused with W103, got %v", err)
	}
	if decodeResult(`{"kind":"tree","tree":{"type":"marquee"}}`) != nil {
		t.Fatal("a stored tree that does not pass must not render")
	}
}

func TestBlockCarriesItsPreset(t *testing.T) {
	var obj map[string]any
	_ = json.Unmarshal([]byte(`{"type":"issue","version":1,"props":{"title":"HRN-1952","status":"In Progress"}}`), &obj)
	r, err := resultFromWidget(obj)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != "issue" || !strings.Contains(string(r.Tree), `"type":"card"`) {
		t.Fatalf("block: %+v %s", r, r.Tree)
	}
}
