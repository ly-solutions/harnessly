package dotreport

import (
	"strings"
	"testing"
)

// An own message is told to the person in the second person: «ты обещал», never «Виктор написал».
func TestOwnMessageReportIsNotInTheThirdPerson(t *testing.T) {
	policy := Policy{Own: true, Person: "Виктор"}
	bad := []string{
		"Виктор написал в Acme C-Level план поездки на Бали",
		"Виктор пообещал Роме прислать отчёт до пятницы",
		"Владелец спросил, когда будет ответ",
		"Пользователь договорился о встрече в четверг",
		"Человек планирует вылет в Сингапур 9 января",
		"виктору: виктор спросил Рому про сроки",
	}
	for _, s := range bad {
		if got := inspectOwn(policy, Report{Summary: s}); len(got) != 1 || !strings.Contains(got[0], "на «ты»") {
			t.Fatalf("%q: %v", s, got)
		}
	}
	good := []string{
		"Ты обещал Роме отчёт до пятницы — срок 12.12",
		"Ты спросил Рому про сроки и ждёшь ответа",
		"У тебя в планах: Бали с 27.12, Сингапур 9–10.01 на 4–5 дней, потом Москва",
		"Рома ответил Виктору про отчёт", // another's message to the person: not own
		"",
	}
	for _, s := range good {
		if got := inspectOwn(policy, Report{Summary: s}); len(got) != 0 {
			t.Fatalf("%q: %v", s, got)
		}
	}
	// Not an own message: nothing to check; a quiet close: nothing to say.
	if got := inspectOwn(Policy{}, Report{Summary: "Виктор написал Роме"}); len(got) != 0 {
		t.Fatalf("not own: %v", got)
	}
	// A quiet close is read too, in the digest of the person's day; so is «вы».
	if got := inspectOwn(policy, Report{Summary: "Виктор написал Роме", Outcome: "quiet"}); len(got) != 1 {
		t.Fatalf("quiet: %v", got)
	}
	if got := inspectOwn(policy, Report{Summary: "Вы спросили Аню, успеет ли она", Outcome: "quiet"}); len(got) != 1 || !strings.Contains(got[0], "«вы»") {
		t.Fatalf("you: %v", got)
	}
	if got := inspectOwn(policy, Report{Summary: "Ты спросил Аню про макет, ответа нет", Outcome: "quiet"}); len(got) != 0 {
		t.Fatalf("second person: %v", got)
	}
	if got := inspectOwn(policy, Report{Summary: "Виктор в чате C-Level: с 27.12 на Бали, потом Сингапур", Outcome: "quiet"}); len(got) != 1 {
		t.Fatalf("the name opens the line: %v", got)
	}
	if got := inspectOwn(policy, Report{Summary: "У тебя в планах Бали с 27.12; встреча с Виктором из бухгалтерии в среду", Outcome: "quiet"}); len(got) != 0 {
		t.Fatalf("another Виктор inside a line is fine: %v", got)
	}
	// The check runs with the others.
	_, problems := Inspect(policy, Report{Summary: "Виктор пообещал прислать отчёт", Outcome: "quiet"})
	found := false
	for _, p := range problems {
		found = found || strings.Contains(p, "третьем лице")
	}
	if !found {
		t.Fatalf("quiet: %v", problems)
	}
	_, problems = Inspect(policy, Report{Summary: "Виктор пообещал прислать отчёт"})
	found = false
	for _, p := range problems {
		found = found || strings.Contains(p, "третьем лице")
	}
	if !found {
		t.Fatalf("Inspect misses it: %v", problems)
	}
}

func TestOwnWithoutAName(t *testing.T) {
	policy := Policy{Own: true}
	if got := inspectOwn(policy, Report{Summary: "Владелец пообещал прислать отчёт"}); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if got := inspectOwn(policy, Report{Summary: "Ты пообещал прислать отчёт"}); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

// A promise under 48 hours told back to the person is a feed line with its action; it needs no card.
func TestOwnFeedLineNeedsNoCard(t *testing.T) {
	report := Report{Summary: "Ты пообещал Ане макет к завтра", Importance: 3, Artifacts: []map[string]any{
		{"kind": MetadataKind, "action": "Отправь Ане макет"}, {"kind": "area", "value": "work"}}}
	own := Policy{Own: true, Person: "Виктор", NoLink: true, At: "2026-12-05T16:21:00Z"}
	if _, problems := Inspect(own, report); len(problems) != 0 {
		t.Fatalf("own: %v", problems)
	}
	other := own
	other.Own = false
	if _, problems := Inspect(other, report); len(problems) == 0 {
		t.Fatal("somebody else's message still needs its card")
	}
	two := report
	two.Artifacts = append(append([]map[string]any{}, report.Artifacts...), map[string]any{"kind": "dot_result", "result": map[string]any{}}, map[string]any{"kind": "dot_result", "result": map[string]any{}})
	if _, problems := Inspect(own, two); len(problems) == 0 {
		t.Fatal("two cards are not one")
	}
}

// An own answer that calls a case done must close it, or not call it done.
func TestOwnAnswerThatCallsACaseDoneClosesIt(t *testing.T) {
	policy := Policy{Own: true, Person: "Виктор", Layers: true, Now: "2026-12-05T17:12:00Z"}
	layers := map[string]any{"kind": "layers", "layers": map[string]any{
		"context":   "чат",
		"attention": map[string]any{"importance": 2, "confidence": 0.8, "novelty": 0.5, "relevance": 0.8, "urgency": "none", "reply": false},
		"state":     []any{map[string]any{"text": "Итоги отправлены Роме", "kind": "change", "case": "dw_report01", "confidence": 0.9, "novelty": 0.8, "relevance": 0.9}}}}
	open := Report{Summary: "Ты отправил Роме итоги", Outcome: "quiet", Artifacts: []map[string]any{layers}}
	if got := inspectOwnClose(open); got == "" || !strings.Contains(got, "--watch-done dw_report01") {
		t.Fatalf("open: %q", got)
	}
	closed := open
	closed.Artifacts = []map[string]any{layers, {"kind": "watch_done", "id": "dw_report01"}}
	if got := inspectOwnClose(closed); got != "" {
		t.Fatalf("closed: %q", got)
	}
	if got := inspectOwn(policy, Report{Summary: "Итоги отправлены Роме (со слов Виктора)", Outcome: "quiet"}); len(got) != 1 {
		t.Fatalf("со слов: %v", got)
	}
}
