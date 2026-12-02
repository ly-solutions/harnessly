package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The hub puts a routine's run into an existing chat: the runtime gets the chat, the run and the report's
// port in the run's environment (never the token in the body), and the run's report reaches the hub as a started run's
// does. A chat that is gone is told to the hub as not_found chat-gone.
func TestHubSendsARoutineRunIntoAChat(t *testing.T) {
	var got map[string]json.RawMessage
	gone := false
	r := startHubAgent(t, rigOptions{runtimeRoute: func(w http.ResponseWriter, req *http.Request) bool {
		if !strings.HasSuffix(req.URL.Path, "/api/agent/automations/send") {
			return false
		}
		raw, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(raw, &got)
		w.Header().Set("content-type", "application/json")
		if gone {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":"chat-gone"}`))
			return true
		}
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"conversationId":"conv-7","mode":"queued"}`))
		return true
	}})
	c := r.connect()
	c.mustCall("link.subscribe", map[string]any{"events": []string{"automations.result"}})
	c.mustCall(hubproto.OpConversationsSend, map[string]any{"conversationId": "conv-7", "prompt": "p", "runId": "run-1",
		"resultToken": "tok-1", "env": map[string]string{"AUTOMATION_TOKEN": "tok-1"}})
	if _, has := got["resultToken"]; has {
		t.Fatal("the token went to the runtime in the body")
	}
	var env map[string]string
	_ = json.Unmarshal(got["env"], &env)
	if string(got["conversationId"]) != `"conv-7"` || string(got["runId"]) != `"run-1"` || env["AUTOMATION_TOKEN"] != "tok-1" || len(env) != 2 {
		t.Fatalf("runtime got %s", got)
	}
	if rec := post(r.agent, "/automations/report", "", `{"runId":"run-1","resultToken":"tok-1","summary":"done"}`); rec.Code != 200 {
		t.Fatalf("report answered %d", rec.Code)
	}
	if ev, _ := c.waitEvent("automations.result", 0, 5*time.Second); ev == nil {
		t.Fatal("the report did not reach the hub")
	}
	gone = true
	if _, e := c.call(hubproto.OpConversationsSend, map[string]any{"conversationId": "conv-8", "prompt": "p", "runId": "run-2",
		"resultToken": "tok-2"}); e != "not_found: chat-gone" {
		t.Fatalf("gone chat: %q", e)
	}
}

func TestHubRoutineSendIsRefusedOutsideItsCase(t *testing.T) {
	r := startHubAgent(t, rigOptions{policy: "runtime_session = false\n"})
	c := r.connect()
	for _, params := range []map[string]any{
		{"conversationId": "c", "prompt": "p"},
		{"conversationId": "c", "prompt": "p", "runId": "run-1", "resultToken": "tok-1"},
	} {
		if _, e := c.call(hubproto.OpConversationsSend, params); !strings.HasPrefix(e, "policy_denied: ") {
			t.Errorf("%v: %q", params, e)
		}
	}
}
