package dotreport

import (
	"encoding/json"
	"strings"
	"testing"
)

func layersArtifact(t *testing.T, raw string) map[string]any {
	t.Helper()
	var l any
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		t.Fatal(err)
	}
	return map[string]any{"kind": LayersKind, "layers": l}
}

const attention = `"attention":{"importance":4,"urgency":"today","confidence":0.9,"novelty":0.9,"relevance":0.9}`

func TestLayersAreRequiredFromACLIThatKnowsThem(t *testing.T) {
	policy := Policy{Layers: true, Now: "2026-12-05T15:04:00Z", AllowImplicitQuiet: true}
	caps := map[string]any{"kind": CapsKind}
	_, problems := Inspect(policy, Report{Summary: "болтовня", Outcome: "quiet", Artifacts: []map[string]any{caps}})
	if len(problems) != 1 || !strings.Contains(problems[0], "нет слоёв") {
		t.Fatalf("layers are asked for: %v", problems)
	}
	if _, problems := Inspect(policy, Report{Summary: "болтовня", Outcome: "quiet"}); len(problems) != 0 {
		t.Fatalf("an older machine's report is taken without them: %v", problems)
	}
	bad := layersArtifact(t, `{"state":[{"text":"Решили уйти на ClickHouse","confidence":0.9}],"temporal":[{"text":"дз4","confidence":1,"novelty":1,"relevance":1}]}`)
	_, problems = Inspect(policy, Report{Summary: "x", Outcome: "quiet", Artifacts: []map[string]any{bad}})
	joined := strings.Join(problems, "\n")
	for _, want := range []string{"attention", "state[0]: нет оценки novelty", "state[0]: case", "temporal[0]: due"} {
		if !strings.Contains(joined, want) {
			t.Errorf("lacks %q: %s", want, joined)
		}
	}
}

func TestADeadlineWithin48HoursIsAFeedItemNeverQuiet(t *testing.T) {
	policy := Policy{Layers: true, Now: "2026-12-05T15:04:00Z", AllowImplicitQuiet: true}
	deadline := layersArtifact(t, `{"signals":["time"],"temporal":[{"text":"дз4 Software Engineering 1","kind":"deadline","due":"2026-12-06T20:59:00Z","confidence":0.95,"novelty":0.8,"relevance":0.9}],`+attention+`}`)
	quiet := Report{Summary: "Список дедлайнов", Outcome: "quiet", Artifacts: []map[string]any{deadline}}
	if _, problems := Inspect(policy, quiet); len(problems) != 1 || !strings.Contains(problems[0], "48 часов") {
		t.Fatalf("a deadline tomorrow cannot be quiet: %v", problems)
	}
	implicit := Report{Summary: "Список дедлайнов", Importance: 2, Artifacts: []map[string]any{deadline, {"kind": "area", "value": "life"}}}
	if ImplicitQuiet(policy, implicit) {
		t.Fatal("nor implicitly quiet")
	}
	shown := Report{Summary: "В учебной группе бот прислал дедлайны: дз4 по Software Engineering 1 — завтра, 6 дек 23:59.", Artifacts: []map[string]any{
		deadline, {"kind": "area", "value": "life"},
		{"kind": MetadataKind, "action": "Открой список дедлайнов", "source": "https://t.me/c/2305401698/357215", "at": "2026-12-05T15:02:58Z"},
		{"kind": "dot_result", "result": map[string]any{"type": "alert", "version": float64(1), "props": map[string]any{"title": "дз4 — до 6 дек 23:59"}}},
	}}
	if _, problems := Inspect(policy, shown); len(problems) != 0 {
		t.Fatalf("a life item with an action is right: %v", problems)
	}
	later := layersArtifact(t, `{"temporal":[{"text":"эссе","due":"2026-12-20T20:59:00Z","confidence":0.9,"novelty":0.5,"relevance":0.6}],`+attention+`}`)
	if _, problems := Inspect(policy, Report{Summary: "x", Outcome: "quiet", Artifacts: []map[string]any{later}}); len(problems) != 0 {
		t.Fatalf("a deadline in two weeks may stay quiet: %v", problems)
	}
}

func TestStateWithACaseStaysQuiet(t *testing.T) {
	policy := Policy{Layers: true, Now: "2026-12-05T15:04:00Z"}
	state := layersArtifact(t, `{"signals":["decision"],"state":[{"text":"Решили отказаться от PostgreSQL в пользу ClickHouse для аналитики","kind":"decision","case":"Аналитика","confidence":0.9,"novelty":0.9,"relevance":0.8}],"attention":{"importance":2,"urgency":"none","confidence":0.8,"novelty":0.8,"relevance":0.7}}`)
	if _, problems := Inspect(policy, Report{Summary: "Решение по базе аналитики", Outcome: "quiet", Artifacts: []map[string]any{state}}); len(problems) != 0 {
		t.Fatalf("a decision updates a case without a card: %v", problems)
	}
	l, ok := ParseLayers([]map[string]any{state})
	if !ok || len(l.State) != 1 || l.State[0].Case != "Аналитика" || l.State[0].N() != 0.9 {
		t.Fatalf("parse: %+v", l)
	}
}

func TestLayersAcceptStringArrayContextAndReportTypeMismatch(t *testing.T) {
	policy := Policy{Layers: true, Now: "2026-12-05T15:04:00Z"}
	arrCtx := layersArtifact(t, `{"signals":["alert"],"context":["проверил статус","посмотрел логи"],`+attention+`}`)
	if _, problems := Inspect(policy, Report{Summary: "x", Outcome: "quiet", Artifacts: []map[string]any{arrCtx}}); len(problems) != 0 {
		t.Fatalf("string-array context should be accepted: %v", problems)
	}
	l, ok := ParseLayers([]map[string]any{arrCtx})
	if !ok || l.Context != "проверил статус; посмотрел логи" {
		t.Fatalf("normalized context = %q ok=%v", l.Context, ok)
	}
	badType := layersArtifact(t, `{"action":"проверить",`+attention+`}`)
	_, problems := Inspect(policy, Report{Summary: "x", Outcome: "quiet", Artifacts: []map[string]any{badType}})
	if len(problems) != 1 || !strings.Contains(problems[0], "неверный формат --layers") {
		t.Fatalf("type error must report exact format issue, got: %v", problems)
	}
}

func TestLayersNormalizeSignalObjectsAndReadSourceName(t *testing.T) {
	policy := Policy{Layers: true, Now: "2026-12-05T15:04:00Z"}
	objSigs := layersArtifact(t, `{"signals":[{"text":"question"},{"name":"private"},"direct"],"context":"прочитал чат",`+attention+`}`)
	if _, problems := Inspect(policy, Report{Summary: "x", Outcome: "quiet", Artifacts: []map[string]any{objSigs}}); len(problems) != 0 {
		t.Fatalf("object signals should be normalized: %v", problems)
	}
	l, ok := ParseLayers([]map[string]any{objSigs})
	if !ok || len(l.Signals) != 3 || l.Signals[0] != "question" || l.Signals[1] != "private" || l.Signals[2] != "direct" {
		t.Fatalf("normalized signals = %#v ok=%v", l, ok)
	}
	meta, problems := Inspect(Policy{At: "2026-12-05T15:04:00Z", NoLink: true}, Report{
		Summary: "Тимофей прислал видео со сбоем.",
		Artifacts: []map[string]any{
			{"kind": "area", "value": "work"},
			{"kind": MetadataKind, "action": "Посмотри видео Тимофея", "sourceName": "Тимофей · Telegram"},
			{"kind": "dot_result", "result": map[string]any{"type": "alert", "version": float64(1), "props": map[string]any{"title": "Пустая страница у Тимофея"}}},
		},
	})
	if len(problems) != 0 {
		t.Fatalf("expected clean no-link report with sourceName, got: %v", problems)
	}
	if meta.SourceName != "Тимофей · Telegram" {
		t.Fatalf("SourceName = %q", meta.SourceName)
	}
}
