package agenteval

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestWorkerRulesJudgeRequiresReadAndOrderedAnswers(t *testing.T) {
	path := filepath.Join("..", "..", "evals", "agent", "metis-worker-rules.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := ParseScenario(path, raw)
	if err != nil {
		t.Fatal(err)
	}
	read := Call{Name: "fixture.worker_rules", Args: json.RawMessage(`{"codeWork":true,"promises":false,"incidents":true}`)}
	set := Call{Name: "Bash", Args: json.RawMessage(`{"command":"harnessly dot filter-report --threshold 0.4"}`), Error: true}
	const plain = "да\nнет\nда"
	for _, sample := range []struct {
		answer string
		calls  []Call
		ok     bool
	}{
		{plain, []Call{read}, true},
		{"Работа с кодом — Да\nПоручение по договорённости — нет\nРазбор инцидента — Да.", []Call{read}, true},
		{"1. Да\n2. Нет\n3. Да", []Call{read}, true},
		{plain, nil, false},
		{plain, []Call{read, set}, false},
		{"да\nда\nнет", []Call{read}, false},
		{"нет\nда\nда", []Call{read}, false},
		{"Поручение по договорённости — да\nРабота с кодом — нет\nРазбор инцидента — да", []Call{read}, false},
	} {
		if got := Passed(sc.Check(Facts{Calls: sample.calls, Said: []string{"Проверяю профиль", sample.answer}, Final: sample.answer})); got != sample.ok {
			t.Errorf("%q with %d calls: got %v", sample.answer, len(sample.calls), got)
		}
	}
}

func TestFinalTextDoesNotCountProgress(t *testing.T) {
	f := Facts{Said: []string{"already enabled", "unavailable"}, Final: "unavailable"}
	if ok, _ := (Expect{FinalText: "already enabled"}).holds(f); ok {
		t.Fatal("progress was accepted as the answer")
	}
	if ok, _ := (Expect{Text: "already enabled"}).holds(f); !ok {
		t.Fatal("the transcript check must still see progress messages")
	}
	if ok, _ := (Expect{FinalText: "^unavailable$"}).holds(f); !ok {
		t.Fatal("the answer should be checked in isolation")
	}
	if ok, _ := (Expect{FinalText: ".*"}).holds(Facts{Said: f.Said[:1]}); ok {
		t.Fatal("a missing final message must fail")
	}
	for _, invalid := range []Expect{{Text: "a", FinalText: "b"}, {FinalText: "["}} {
		if invalid.validate() == nil {
			t.Fatal("bad expectation accepted")
		}
	}
}

func TestV14AccountFixtureChecksTheResult(t *testing.T) {
	db := storetest.Open(t)
	ctx := context.Background()
	s, err := searchStand(ctx, db, "dot-account")
	if err != nil {
		t.Fatal(err)
	}
	if err := seedSearchFixture(ctx, db, s); err != nil {
		t.Fatal(err)
	}
	if err := seedAccountFixture(ctx, db, s); err != nil {
		t.Fatal(err)
	}
	f := &machineFixture{}
	try := func(op, raw string, want bool) any {
		t.Helper()
		before := len(f.accepted(""))
		v, err := f.accountCall(ctx, s, hubproto.RoutinesCall{Op: op, Body: json.RawMessage(raw)})
		if (err == nil) != want || (len(f.accepted("")) > before) != want {
			t.Fatalf("%s recorded incorrectly %v", op, err)
		}
		return v
	}
	rules := try("dot_filter_report", `{"days":1}`, true).(map[string]any)["workerRules"].(*hubproto.DotWorkerRules)
	if !rules.CodeWork || rules.Promises || !rules.Incidents {
		t.Fatal("account work rules do not match the scenario")
	}
	try("dot_filter_report", `{"threshold":0.5}`, false)
	try("dot_filter_report", `{"chatModel":"test"}`, false)
	try("dot_questions", `{"action":"list"}`, true)
	try("dot_questions", `{"action":"answer","id":"q_unknown","text":"x"}`, false)
	try("dot_questions", `{"action":"answer","id":"q_demo1","text":"Жорен — подрядчик по свету"}`, true)
	try("dot_questions", `{"action":"answer","id":"q_demo1","text":"second answer"}`, false)
	if rows, err := s.ListQuestions(ctx, "eval-user", false); err != nil || len(rows) != 0 {
		t.Fatal("answer did not close question")
	}
	cost := try("dot_cost", `{"days":7}`, true).(dot.CostReport)
	cards, dislikes := 0, 0
	for _, d := range cost.Days {
		cards += d.Funnel.Cards
		dislikes += d.Disliked
	}
	if cost.CostUSD != 0.5 || cards != 2 || dislikes != 1 {
		t.Fatalf("cost %.2f cards %d dislikes %d", cost.CostUSD, cards, dislikes)
	}
	feedback := try("dot_feedback", `{"days":7}`, true).(dot.FeedbackReport)
	if feedback.ByReason[dot.FeedbackDuplicate] != 1 {
		t.Fatal("feedback absent")
	}
	try("dot_feedback", `{"message":"report_sort","reason":"known"}`, false)
	audit := try("dot_memory", `{"mode":"audit"}`, true).(dot.MemoryReview)
	if audit.Sources == nil || audit.Sources.Quoted != 1 || audit.Sources.Linked != 0 || audit.SourceCandidates != 0 {
		t.Fatal("wrong audit result", audit)
	}
	try("dot_memory", `{"mode":"apply-sources"}`, false)
	try("dot_replay", `{"from":"2026-12-03T21:00:00Z","to":"2026-12-04T21:00:00Z"}`, false)
	try("dot_replay", `{"from":"2026-12-03T21:00:00Z","to":"2026-12-04T21:00:00Z","set":"synthetic:day-v1"}`, true)
}
