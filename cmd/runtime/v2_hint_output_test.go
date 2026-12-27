package main

import (
	"strings"
	"testing"
)

func TestHintProviderFormats(t *testing.T) {
	const snake = `{"prompt":"Check tests","confidence":0.72,"reason":"check","safety_class":"read_only"}`
	const camel = `{"prompt":"Check tests","confidence":"0.72","reason":"nextStep","safetyClass":"readOnly"}`
	for _, raw := range []string{snake, camel, "\ufeff" + snake, "\x60\x60\x60JSON\r\n" + camel + "\r\n\x60\x60\x60", "Check tests"} {
		if got := parseHintOutput(raw); got != "Check tests" {
			t.Fatalf("valid envelope returned %q", got)
		}
	}
	for _, bad := range []string{
		"Check tests…", "Check tests...", "Check tests\xff", "Check tests\nadditional text",
		snake[:len(snake)-1], snake + camel,
		strings.Replace(camel, "0.72", "0.23", 1),
		strings.Replace(camel, "0.72", "NaN", 1),
		strings.Replace(camel, "readOnly", "externalAction", 1),
		strings.Replace(camel, "nextStep", "done", 1),
		strings.Replace(snake, "{", `{"safetyClass":"irreversible",`, 1),
		strings.Replace(snake, "{", `{"partial":true,`, 1),
		strings.Replace(snake, "{", `{"status":"incomplete",`, 1),
		strings.Replace(snake, "{", `{"truncated":true,`, 1),
	} {
		if got := parseHintOutput(bad); got != "" {
			t.Errorf("unexpected suggestion %q", got)
		}
	}
}

func TestHintClaudeFinalOnly(t *testing.T) {
	st := claudePlanStream{finalOnly: true}
	fail := func(string) { t.Fatal("emitted a partial line") }
	st.line([]byte(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Run unverified"}}}`), fail)
	st.line([]byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"Not final"}]}}`), fail)
	if st.result != nil {
		t.Fatal("intermediate answer")
	}
	st.line([]byte(`{"type":"result","subtype":"success","result":"Review tests","stop_reason":"end_turn"}`), fail)
	if st.result == nil || st.result.isError || st.result.text != "Review tests" {
		t.Fatal("lost final answer")
	}
	for _, bad := range []string{`{"type":"result","stop_reason":"max_tokens","result":"Partial"}`, `{"type":"result","subtype":"error_max_turns","result":"Partial"}`} {
		st.line([]byte(bad), fail)
		if st.result == nil || !st.result.isError {
			t.Fatal("truncated answer treated as success")
		}
	}
}

func TestHintCodexReplacementAndInterruption(t *testing.T) {
	st := codexPlanStream{finalOnly: true}
	fail := func(string) { t.Fatal("emitted a partial item") }
	st.line([]byte(`{"type":"item.completed","item":{"id":"0","type":"agent_message","phase":"commentary","text":"Progress"}}`), fail)
	st.line([]byte(`{"type":"item.updated","item":{"id":"1","type":"agent_message","text":"Old draft"}}`), fail)
	if st.final != "" {
		t.Fatal("intermediate text")
	}
	st.line([]byte(`{"type":"item.completed","item":{"id":"1","type":"agent_message","text":"Проверь итог"}}`), fail)
	if st.final != "Проверь итог" {
		t.Fatal("a rewritten prefix was spliced into the answer")
	}
	st.line([]byte(`{"type":"turn.failed","error":{}}`), fail)
	if st.final != "" {
		t.Fatal("lost error detail is not successful completion")
	}
}

func TestPlanAppendOnlyDeltas(t *testing.T) {
	st := codexPlanStream{}
	var text strings.Builder
	for _, raw := range []string{
		`{"type":"item.updated","item":{"id":"m","type":"agent_message","text":"X"}}`,
		`{"type":"item.updated","item":{"id":"m","type":"agent_message","text":"Я"}}`,
		`{"type":"item.completed","item":{"id":"m","type":"agent_message","text":"XYZ"}}`,
	} {
		st.line([]byte(raw), func(s string) { text.WriteString(s) })
	}
	if text.String() != "XYZ" {
		t.Fatalf("invalid appended delta: %q", text.String())
	}
}
