package dotreport

import (
	"strings"
	"testing"
)

func TestV14RepairKeepsUnchangedLayersAndChecksContent(t *testing.T) {
	p := Policy{Layers: true, NoLink: true, At: "2026-03-19T13:00:00Z", Now: "2026-03-19T13:00:00Z"}
	r := Report{Summary: "Поменялось хранилище событий", Artifacts: []map[string]any{
		{"kind": "dot_invalid_result"}, {"kind": "area", "value": "work"},
		layersArtifact(t, `{"attention":{"importance":3,"confidence":0.8,"novelty":0.8,"relevance":0.9},"state":[{"case":"dw_example","kind":"decision","text":"private detail","quote":"private detail","confidence":0.8,"novelty":0.8,"relevance":0.9}]}`)}}
	first := CheckAttempt(p, r, 0)
	feedback := strings.Join(first.Problems, " ")
	if first.Salvaged || first.Remaining != MaxAttempts-1 || !strings.Contains(feedback, "state (1)") || strings.Contains(feedback, "private detail") {
		t.Fatalf("feedback %q", feedback)
	}
	last := CheckAttempt(p, r, MaxAttempts-1)
	if !last.Salvaged || last.Remaining != 0 || len(last.Report.Artifacts) != 2 {
		t.Fatalf("last %+v", last)
	}
	l, ok := ParseLayers(last.Report.Artifacts)
	if !ok || len(l.State) != 1 || l.State[0].Text != "private detail" {
		t.Fatal("state was lost")
	}
	if len(r.Artifacts) != 3 {
		t.Fatal("input overwritten")
	}
	r.Summary = ""
	bad := CheckAttempt(p, r, MaxAttempts-1)
	if bad.Salvaged || bad.Remaining != 0 || len(bad.Problems) == 0 {
		t.Fatal("accepted content failure")
	}
}

func TestV14ImplicitQuietStillValidatesLayers(t *testing.T) {
	p := Policy{AllowImplicitQuiet: true, Layers: true}
	r := Report{Summary: "Ситуация прежняя", Importance: 1, Artifacts: []map[string]any{layersArtifact(t, `{"attention":{"importance":6}}`)}}
	if !ImplicitQuiet(p, r) {
		t.Fatal("fixture is not implicit quiet")
	}
	result := CheckAttempt(p, r, 0)
	if result.Remaining == 0 || len(result.Problems) == 0 {
		t.Fatal("implicit quiet bypassed the check")
	}
	result = CheckAttempt(p, r, MaxAttempts-1)
	if result.Salvaged {
		t.Fatal("invalid layers salvaged")
	}
}

func TestV14ConditionDoesNotSilentlySalvageAnUnconfirmedAction(t *testing.T) {
	p := Policy{ConditionRef: "DEP-19", At: "2026-03-19T13:00:00Z", NoLink: true}
	r := Report{Summary: "Условие пока не проверено", Artifacts: []map[string]any{layersArtifact(t, `{"review":{"v":14,"subjectRef":"DEP-19","status":"unknown","card":"upsert","notify":"normal"}}`)}}
	if len(inspectDecision(p, r)) == 0 {
		t.Fatal("unconfirmed action")
	}
	if _, ok := Salvage(p, r); ok {
		t.Fatal("lost proof check on final attempt")
	}
	r.Outcome = "quiet"
	if len(inspectDecision(p, r)) != 0 {
		t.Fatal("silence is a valid outcome")
	}
	r.Outcome = ""
	r.Artifacts = []map[string]any{layersArtifact(t, `{"review":{"v":14,"subjectRef":"DEP-19","status":"verified","quote":"still red","card":"upsert","notify":"normal","stopReason":"answered"}}`)}
	if len(inspectDecision(p, r)) != 0 {
		t.Fatal("a checked condition goes to hub verification")
	}
	p.ConditionRef = "DEP-1"
	if len(inspectDecision(p, r)) == 0 {
		t.Fatal("accepted a different issue")
	}
}

func TestV14FinalCorrectionKeepsDecisionAndNeverGuessesACase(t *testing.T) {
	p := Policy{Layers: true, ConditionRef: "QA-81", NoLink: true, At: "2026-03-19T13:00:00Z"}
	base := `{"attention":{"importance":4,"confidence":0.8,"novelty":0.8,"relevance":0.9},"review":{"v":14,"subjectRef":"QA-81","status":"verified","quote":"issue persists","card":"upsert","notify":"normal","stopReason":"answered"},"case":{"text":"cannot sign in","kind":"fact","case":"QA-81","quote":"issue persists"}}`
	r := Report{Summary: "Пользователь всё ещё не может войти", Artifacts: []map[string]any{
		layersArtifact(t, base), {"kind": "area", "value": "work"},
		{"kind": "dot_result", "result": map[string]any{"type": "alert", "version": float64(1), "props": map[string]any{"title": "Вход недоступен"}}}}}
	first := CheckAttempt(p, r, 0)
	if first.Salvaged || first.Remaining != MaxAttempts-1 || len(first.Problems) == 0 {
		t.Fatal("skipped ordinary correction")
	}
	last := CheckAttempt(p, r, MaxAttempts-1)
	l, ok := ParseLayers(last.Report.Artifacts)
	if !last.Salvaged || !ok || l.Review == nil || l.Review.Quote != "issue persists" || l.Case != nil || len(l.Knowledge) != 0 || len(last.Report.Artifacts) != 3 {
		t.Fatal(last.Problems)
	}
	if _, issues := Inspect(p, last.Report); len(issues) > 0 {
		t.Fatal(issues)
	}
	if raw, _ := ParseLayers(r.Artifacts); raw == nil || raw.Case == nil {
		t.Fatal("changed original")
	}
	for _, bad := range []string{
		strings.Replace(base, "verified", "unknown", 1),
		strings.Replace(base, "QA-81", "QA-82", 1),
		strings.Replace(base, "issue persists", "issue resolved", 1),
		strings.Replace(base, `"kind":"fact"`, `"kind":"fact","preparedAction":{"kind":"message"}`, 1),
		strings.Replace(base, `"kind":"fact"`, `"kind":"fact","outcome":"resolved"`, 1),
		strings.Replace(base, `"kind":"fact"`, `"kind":"fact","status":"removed"`, 1),
		strings.Replace(base, `"v":14`, `"v":12`, 1),
	} {
		r.Artifacts[0] = layersArtifact(t, bad)
		if _, ok := Salvage(p, r); ok {
			t.Errorf("accepted ambiguous output %q", bad)
		}
	}
}

func TestOwnReportsAskForVerbatimSupportDuringCorrection(t *testing.T) {
	for _, key := range []string{"knowledge", "state", "temporal"} {
		p := Policy{Own: true, Layers: true, AllowImplicitQuiet: true, Now: "2026-12-05T16:21:30Z"}
		item := map[string]any{"text": "Поездка", "case": "Декабрь", "confidence": .95, "novelty": .71, "relevance": .83, "kind": "window", "due": "2026-12-09", "end": "2026-12-13"}
		att := map[string]any{"importance": 2, "confidence": .95, "novelty": .71, "relevance": .83}
		r := Report{Outcome: "quiet", Summary: "План поездки", Artifacts: []map[string]any{{"kind": "layers", "layers": map[string]any{"attention": att, key: []any{item}}}}}
		first := CheckAttempt(p, r, 0)
		if first.Remaining == 0 || !strings.Contains(strings.Join(first.Problems, " "), "quote") {
			t.Fatal(key, first)
		}
		last := CheckAttempt(p, r, MaxAttempts-1)
		if len(last.Problems) > 0 {
			t.Fatal("missing quote should not discard unrelated valid items at the hub", last)
		}
		item["quote"] = "с 9 по 13 декабря"
		if good := CheckAttempt(p, r, 1); len(good.Problems) > 0 {
			t.Fatal(key, good)
		}
	}
}

// The flags the CLI could not read are told in the same answer as the rest, and cost the finding nothing on the last try.
func TestFormProblemsAreToldTogetherAndForgivenLast(t *testing.T) {
	p := Policy{Source: "https://t.me/c/1/2", At: "2026-12-04T21:07:00Z"}
	r := Report{Summary: "Возможно, Олег ждёт итог", Form: []string{Problem("--importance", "целое число от 1 до 5", "--importance 3")}}
	first := CheckAttempt(p, r, 0)
	got := strings.Join(first.Problems, "\n")
	for _, want := range []string{"--importance: ", "догадка", "--area: ", "--result: "} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if last := CheckAttempt(p, r, MaxAttempts-1); !last.Salvaged {
		t.Fatalf("the finding was lost for its form: %v", last.Problems)
	}
}

func TestSummaryIsOneCheckedPoint(t *testing.T) {
	p := Policy{Own: true, Source: "https://t.me/c/1/2", At: "2026-12-04T21:07:00Z"}
	area := map[string]any{"kind": "area", "value": "work"}
	for text, want := range map[string]string{
		"Фото не читается, вероятно, это чек":         "догадка",
		"Олег пишет: «возможно, приеду в среду»":      "",
		"Олег ждёт итог по рассылке, срок до вечера.": "",
		strings.Repeat("Олег ждёт итог. ", 30):        "знаков",
	} {
		_, problems := Inspect(p, Report{Summary: text, Artifacts: []map[string]any{area}})
		if got := strings.Join(problems, "\n"); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%.40s: %q", text, got)
		}
	}
	if _, problems := Inspect(p, Report{Summary: "вероятно, шум", Outcome: "quiet"}); len(problems) != 0 {
		t.Errorf("a quiet line is not read in the feed: %v", problems)
	}
}
