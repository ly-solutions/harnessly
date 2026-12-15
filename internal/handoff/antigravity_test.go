package handoff

import (
	"strings"
	"testing"
)

func TestAntigravityPortableHistory(t *testing.T) {
	input := `{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"private<USER_REQUEST>hello</USER_REQUEST>private"}
{"type":"SYSTEM_MESSAGE","content":"private"}
{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"<harnessly-retry/>private"}
{"type":"PLANNER_RESPONSE","source":"MODEL","step_index":2,"content":"answer","thinking":"private","tool_calls":[{"name":"read","args":{"path":"a","session_id":"private"}}]}
{"type":"GENERIC","source":"MODEL","step_index":3,"content":"result","status":"ERROR"}
`
	var out strings.Builder
	n, _, err := canonicalHistory(&out, strings.NewReader(input))
	if err != nil || n != 4 || strings.Contains(out.String(), "private") || strings.Count(out.String(), "step-3") != 2 {
		t.Fatalf("%d: %s %v", n, out.String(), err)
	}
	for _, part := range []string{"hello", "answer", "read", "result", `"error":true`} {
		if !strings.Contains(out.String(), part) {
			t.Fatal(part)
		}
	}
}
