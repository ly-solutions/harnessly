package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/hub/automations"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Only the machine and model are simulated. Exercise signed HTTP creation,
// the event consumer, worker protocol, socket reports and account boundaries.
// Identical display names are deliberate. Session isolation uses sender IDs.
func TestWorkflowSessionAcrossMachineReports(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	s := hubtest.New(t, hubtest.Env("HUB_AUTOMATIONS", "on"), hubtest.Env("HUB_EVENT_BUS", "on"))
	owner := s.SignIn("one@example.com")
	other := s.SignIn("other@example.com")
	space, _ := owner.NewSpace("Demo")
	machine := owner.Machine(space, nil)
	base := strings.TrimRight(s.Cfg.DesignPlatformAPI, "/") + "/automations"
	host, _ := hubproto.DialHost(s.Cfg.PublicURL)
	if err := s.Hub.Dot.SetPaused(ctx, owner.ID, true); err != nil {
		t.Fatal(err)
	}
	s.Hub.Bus.SetContentKey([]byte("test-run-in-memory-demo-encrypted-input"))
	agent := func(op, id string, body any) hubtest.Resp {
		t.Helper()
		signature, err := hubproto.SignRoutines(machine.Priv, machine.MachineID, s.Clock.Now(), host)
		if err != nil {
			t.Fatal(err)
		}
		req := map[string]any{"op": op, "id": id}
		if body != nil {
			req["body"] = body
		}
		return s.Browser().Do("POST", hubproto.RoutinesPath, req, "Authorization", signature)
	}
	model := automationdef.ModelChoice{Provider: "antigravity", Model: "neon", Effort: "high"}
	var signedIn atomic.Bool
	machine.Handle(hubproto.OpAgentsStatus, func(hubtest.Call) (any, error) {
		if !signedIn.Load() {
			// An older sample from a different replica lists only Codex.
			return map[string]any{"agents": []hubproto.AgentStatus{{Provider: "codex", Installed: true, Login: hubproto.LoggedIn}},
				"codexExec": true, "automationModels": []automationdef.ModelChoice{{Provider: "codex", Model: "demo"}}}, nil
		}
		return map[string]any{
			"agents":   []hubproto.AgentStatus{{Provider: model.Provider, Installed: true, Login: hubproto.LoggedIn}},
			"agyTools": true, "promptOnlyV1": true, "automationModels": []automationdef.ModelChoice{model},
		}, nil
	})
	machine.Handle(hubproto.OpConversationsStartReadOnly, func(c hubtest.Call) (any, error) { return map[string]any{"conversationId": ""}, nil })
	if err := s.Hub.Automations.SubscribeWorkflows(ctx); err != nil {
		t.Fatal(err)
	}
	post := func(sender string, num int) {
		t.Helper()
		s.Clock.Advance(3 * time.Second)
		_, _, err := s.Hub.Bus.Append(ctx, eventbus.Event{Owner: owner.ID, Source: "telegram-bot", Connection: "demo", Thread: "tg:-7", Actor: "Same Name",
			Facts: map[string]string{"sender_id": sender}, Ext: fmt.Sprint("-7:", num), Type: "chat.message",
			At: s.Clock.Now(), Content: fmt.Sprint("Question number ", num), Via: []string{eventbus.ViaConnector}})
		if err != nil {
			t.Fatal(err)
		}
		s.Hub.Bus.Pass(ctx)
	}
	post("123", 1)
	s.Clock.Advance(time.Second)
	input := map[string]any{
		"name": "Test assistant", "trigger": map[string]string{"source": "signal"},
		"promptTemplate": "Draft a short answer",
		"routine": automations.Routine{
			Autonomy: "draft", ChatID: "tab-domain", ModelChain: []automationdef.ModelChoice{model},
			Workflow: &automationdef.Workflow{
				Version: 1, Description: "Support", Session: "partitioned",
				Steps:  []automationdef.Step{{Title: "Read", Detail: "Review material"}},
				Listen: &automationdef.Listen{Connection: "demo", Threads: []string{"tg:-7"}, Types: []string{"chat.message"}},
			},
		},
	}
	if prior := agent("list", "", nil); prior.Code != 200 || !strings.Contains(string(prior.Body), "codex") || strings.Contains(string(prior.Body), "neon") {
		t.Fatal("missing initial catalog")
	}
	signedIn.Store(true)
	made := agent("create", "", input)
	if made.Code != 200 {
		t.Fatalf("create %d %s", made.Code, made.Err())
	}
	var target struct{ Routine automations.Rule }
	made.JSON(&target)
	id := target.Routine.ID
	if id == "" {
		t.Fatal("no rule id")
	}
	if res := owner.Do("GET", base+"/routines", nil); res.Code != 200 || !strings.Contains(string(res.Body), id) {
		t.Fatalf("missing in owner list: %d", res.Code)
	}
	if res := other.Do("GET", base+"/rules/"+id+"/access", nil); res.Code != 404 {
		t.Fatalf("cross-owner: %d", res.Code)
	}
	if res := owner.Do("GET", base+"/rules/"+id+"/access", nil); res.Code != 200 || !strings.Contains(string(res.Body), `"matched":true`) {
		t.Fatalf("access: %d", res.Code)
	}
	// Do not accept a stale positive result either.
	signedIn.Store(false)
	if failed := agent("update", id, map[string]any{"expectedUpdatedAt": target.Routine.UpdatedAt, "modelChain": []automationdef.ModelChoice{model}}); failed.Code != 400 {
		t.Fatalf("accepted revoked route or misclassified it: %d", failed.Code)
	}
	signedIn.Store(true)
	t.Log("verified signed machine creation, visible to owner only, active evidence")
	var initialSession string
	for i, sender := range []string{"123", "123", "456"} {
		post(sender, i+2)
		if !s.Hub.Automations.Dispatch(ctx) {
			t.Fatal("no dispatch")
		}
		// QueueRoutine dispatches asynchronously. A second dispatch call may
		// immediately return while that first dispatcher still owns the queue.
		s.Eventually("exactly one worker start", func() bool {
			return len(machine.Calls(hubproto.OpConversationsStartReadOnly)) >= i+1
		})
		calls := machine.Calls(hubproto.OpConversationsStartReadOnly)
		if len(calls) != i+1 {
			t.Fatalf("starts=%d want=%d", len(calls), i+1)
		}
		c := calls[i]
		prompt := c.Str("prompt")
		if string(c.Params["promptOnly"]) != "true" || c.Str("model") != "neon-high" || !strings.Contains(prompt, fmt.Sprint("Question number ", i+2)) {
			t.Fatalf("invalid input/isolation model=%s", c.Str("model"))
		}
		if strings.Contains(prompt, "demo-context-turn-0") != (i == 1) || strings.Contains(prompt, "Question number 2") != (i < 2) {
			t.Fatalf("incorrect carry-over at turn %d", i)
		}
		payload := map[string]any{"event": hubproto.EventAutomationResult, "runId": c.Str("runId"), "resultToken": c.Str("resultToken"),
			"summary": "Ответ подготовлен", "outcome": "ok", "body": fmt.Sprint("demo-context-turn-", i),
			"artifacts": []map[string]string{{"kind": "area", "value": "work"}}}
		machine.Emit(payload)
		var runs []automations.Run
		s.Eventually("worker report", func() bool {
			res := agent("runs", id, nil)
			if res.Code != 200 {
				t.Fatalf("runs: %d", res.Code)
			}
			var history struct{ Runs []automations.Run }
			if json.Unmarshal(res.Body, &history) != nil {
				t.Fatal("history is invalid")
			}
			runs = history.Runs
			return len(runs) == i+1 && runs[0].Outcome != ""
		})
		if len(runs) != i+1 || runs[0].Outcome != "ok" || runs[0].SessionID == "" {
			if len(runs) > 0 {
				t.Logf("last status=%s worker=%s err=%s", runs[0].Status, runs[0].WorkerStatus, runs[0].ErrorCode)
			}
			t.Fatal("missing outcome or session")
		}
		if i == 0 {
			initialSession = runs[0].SessionID
		}
		if (runs[0].SessionID == initialSession) != (i != 2) {
			t.Fatal("partition mismatch")
		}
	}
	t.Log("three socket reports and linked session transitions verified with proactive work paused")
}
