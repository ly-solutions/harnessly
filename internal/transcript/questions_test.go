package transcript

import (
	"testing"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

func TestCodexRequestUserInputStructuredQuestions(t *testing.T) {
	raw := `{"timestamp":"2026-12-08T16:00:00.000Z","type":"response_item","payload":{"type":"function_call","call_id":"call_q1","name":"request_user_input","arguments":"{\"questions\":[{\"id\":\"db\",\"header\":\"Database\",\"question\":\"Which DB?\",\"options\":[{\"label\":\"Postgres\",\"description\":\"primary\"},{\"label\":\"SQLite\",\"description\":\"embedded\"}]}]}"}}` + "\n"
	entries := ParseCodexContentAt(raw, 0, CodexOptions{})
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}
	e := entries[0]
	if e.String("type") != "ask-user-question" || e.String("toolUseId") != "call_q1" {
		t.Fatalf("unexpected entry: %v", e)
	}
	qsRaw, _ := e.Get("questions")
	qs, _ := qsRaw.([]any)
	if len(qs) != 1 {
		t.Fatalf("got %d questions, want 1", len(qs))
	}
	q, _ := qs[0].(*jsvalue.Object)
	if q.String("header") != "Database" || q.String("question") != "Which DB?" {
		t.Fatalf("unexpected question: %v", q)
	}
	optsRaw, _ := q.Get("options")
	opts, _ := optsRaw.([]any)
	if len(opts) != 2 {
		t.Fatalf("got %d options, want 2", len(opts))
	}
}

func TestAntigravityAskQuestionParsed(t *testing.T) {
	raw := `{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon","tool_calls":[{"name":"ask_question","args":{"questions":[{"question":"Deploy now?","is_multi_select":false,"options":["Yes","No"]}]}}]}` + "\n"
	entries := ParseAntigravityContentAt(raw, 0)
	var found *jsvalue.Object
	for _, e := range entries {
		if e.String("type") == "ask-user-question" {
			found = e
		}
	}
	if found == nil {
		t.Fatalf("no ask-user-question entry in %v", entries)
	}
	qsRaw, _ := found.Get("questions")
	qs, _ := qsRaw.([]any)
	if len(qs) != 1 {
		t.Fatalf("got %d questions, want 1", len(qs))
	}
	q, _ := qs[0].(*jsvalue.Object)
	if q.String("question") != "Deploy now?" {
		t.Fatalf("unexpected question text: %q", q.String("question"))
	}
	optsRaw, _ := q.Get("options")
	opts, _ := optsRaw.([]any)
	if len(opts) != 2 {
		t.Fatalf("got %d options, want 2", len(opts))
	}
}
