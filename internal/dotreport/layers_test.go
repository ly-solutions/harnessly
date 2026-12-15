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

func TestLayersLeaveReadReferenceToTheIndividualItemCheck(t *testing.T) {
	for _, ref := range []string{"-10001:42", "[333:4]", "ev_0123456789abcdef01234567", ""} {
		source := `{"knowledge":[{"case":"project","kind":"fact","text":"confirmed date","quote":"confirmed date","source":"chat","evidenceRef":"` + ref + `","confidence":0.9,"novelty":0.9,"relevance":0.9}],` + attention + `}`
		r := Report{Summary: "Schedule", Artifacts: []map[string]any{layersArtifact(t, source)}}
		p := inspectLayers(Policy{Layers: true}, r)
		parsed, ok := ParseLayers(r.Artifacts)
		if len(p) > 0 || !ok || len(parsed.Knowledge) != 1 || parsed.Knowledge[0].EvidenceRef != ref {
			t.Errorf("reference %q must reach the hub unchanged without dropping the whole report: %v", ref, p)
		}
	}
}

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

func TestClosedTemporalEntriesNeverForceCards(t *testing.T) {
	policy := Policy{Layers: true, Now: "2026-12-05T15:04:00Z", AllowImplicitQuiet: true}
	late := `{"text":"Бронь на завтра","due":"2026-12-06T15:04:00Z","confidence":1,"novelty":1,"relevance":1}`
	for _, status := range []string{"done", " CANCELLED "} {
		past := `{"case":"dw_prior","key":"reply","kind":"deadline","quote":"Уже ответил","due":"2026-12-06T15:04:00Z","confidence":1,"novelty":1,"relevance":1,"status":"` + status + `"}`
		art := layersArtifact(t, `{"temporal":[`+past+`],`+attention+`}`)
		if _, p := Inspect(policy, Report{Summary: "Уже ответил", Outcome: "quiet", Artifacts: []map[string]any{art}}); len(p) != 0 {
			t.Fatal("closed time forced a card", p)
		}
		mix := layersArtifact(t, `{"temporal":[`+past+` , `+late+`],`+attention+`}`)
		r := Report{Summary: "Проверка", Outcome: "quiet", Artifacts: []map[string]any{mix}}
		if item := soonDeadline(policy, r); item == nil || item.Text != "Бронь на завтра" {
			t.Fatal("active deadline was hidden", item)
		}
		if _, p := Inspect(policy, r); !strings.Contains(strings.Join(p, " "), "Бронь на завтра") {
			t.Fatal("actual deadline went quiet", p)
		}
	}
	incomplete := layersArtifact(t, `{"temporal":[{"status":"done","key":"abc","quote":"yes"}],`+attention+`}`)
	if _, p := Inspect(policy, Report{Summary: "Проверка", Outcome: "quiet", Artifacts: []map[string]any{incomplete}}); !strings.Contains(strings.Join(p, " "), "confidence") {
		t.Fatal("bypassed scoring", p)
	}
}

func TestOneCaseAsAnArrayStillNeedsAValidOutcome(t *testing.T) {
	policy := Policy{Layers: true, Now: "2026-12-05T15:04:00Z"}
	for _, tc := range []struct {
		outcome string
		ok      bool
	}{
		{`"case":[{"id":"dw_1","outcome":"unchanged"}]`, true},
		{`"case":[{"id":"dw_1","outcome":"resolved"}]`, false},
		{`"case":[{"id":"dw_1","outcome":"bad"}]`, false},
		{`"case":[{"id":"dw_1","outcome":"unchanged"},{"id":"dw_2","outcome":"unchanged"}]`, false},
		{`"case":[{"id":"dw_1","outcome":"unchanged"}],"cases":[]`, false},
	} {
		r := Report{Summary: "Проверка", Outcome: "quiet", Artifacts: []map[string]any{layersArtifact(t, `{`+tc.outcome+`,`+attention+`}`)}}
		if p := inspectLayers(policy, r); (len(p) == 0) != tc.ok {
			t.Fatal(tc, p)
		}
		if tc.ok {
			l, ok := ParseLayers(r.Artifacts)
			if !ok || len(l.CaseOutcomes()) != 1 || l.Case.ID != "dw_1" {
				t.Fatal("lost the single case")
			}
		}
	}
}
