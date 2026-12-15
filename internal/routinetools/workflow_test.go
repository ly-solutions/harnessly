package routinetools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

func TestEventWorkflowAndModelPatch(t *testing.T) {
	var calls []hubproto.RoutinesCall
	tools := Tools{Chat: "tab-test", Hub: func(_ context.Context, c hubproto.RoutinesCall) (int, []byte, error) {
		calls = append(calls, c)
		return 200, []byte(`{"routine":{"id":"r","enabled":true,"name":"x","updatedAt":"2026-01-02T03:04:05Z","routine":{"workflow":{"version":1,"description":"x","steps":[{"title":"t","detail":"d"}]},"modelChain":[{"provider":"qwen","model":"example"}],"chatId":"tab-test"}}}`), nil
	}}
	call := func(name, input string) map[string]any {
		t.Helper()
		res := tools.Call(context.Background(), name, mustObject(t, input))
		if res.Has("isError") || len(calls) == 0 {
			t.Fatalf("%s", jsvalue.Stringify(res, ""))
		}
		var body map[string]any
		if err := json.Unmarshal(calls[len(calls)-1].Body, &body); err != nil {
			t.Fatalf("%v %s", err, jsvalue.Stringify(res, ""))
		}
		return body
	}
	body := call(ToolCreate, `{"name":"x","prompt":"read","workflow":{"version":1,"description":"Read","steps":[{"title":"Read","detail":"Only here"}],"listen":{"types":["chat.message"],"connection":"chat","threads":["42"]}},"modelChain":[{"provider":"codex","model":"example"}]}`)
	rt := body["routine"].(map[string]any)
	if len(calls) != 1 || body["trigger"].(map[string]any)["source"] != "signal" || rt["chatId"] != "tab-test" || rt["workflow"] == nil || rt["modelChain"] == nil {
		t.Fatalf("create: %+v", body)
	}
	body = call(ToolUpdate, `{"id":"r","modelChain":[]}`)
	if len(calls) != 3 || body["routine"] != nil || body["expectedUpdatedAt"] != "2026-01-02T03:04:05Z" || len(body["modelChain"].([]any)) != 0 {
		t.Fatalf("patch: %+v", body)
	}
	body = call(ToolUpdate, `{"id":"r","when":"failure","expectedUpdatedAt":"earlier"}`)
	rt = body["routine"].(map[string]any)
	if rt["workflow"] == nil || rt["modelChain"] == nil || body["expectedUpdatedAt"] != "earlier" {
		t.Fatalf("lost settings: %+v", body)
	}
}

func TestRoutineInvalidInputNeverWrites(t *testing.T) {
	tools := Tools{Hub: func(context.Context, hubproto.RoutinesCall) (int, []byte, error) {
		t.Fatal("unexpected hub call")
		return 0, nil, nil
	}}
	for _, input := range []string{
		`"typo":1`, `"modelChain":null`, `"modelChain":[{"provider":"codex","model":"example","unlimited":true}]`,
		`"checks":[{"kind":"fresh","unknown":true}]`,
		`"workflow":{"version":1,"description":"x","steps":[{"title":"t","detail":"d","run":true}]}`,
		`"workflow":{"version":1,"description":"x","steps":[{"title":"t","detail":"d"}],"execution":"script"}`,
	} {
		tools.Call(context.Background(), ToolCreate, mustObject(t, `{"name":"x","prompt":"x","cron":"0 9 * * *",`+input+"}"))
	}
}

func TestRoutineListDiscoveryAndRefusal(t *testing.T) {
	status := 200
	tools := Tools{Hub: func(context.Context, hubproto.RoutinesCall) (int, []byte, error) {
		if status == 200 {
			return status, []byte(`{"routines":[],"capabilities":{"workflowVersion":1,"features":[],"restrictions":["worker_unavailable"],"models":[]}}`), nil
		}
		return status, []byte(`{"error":"plan_restricted","message":"Недоступно на тарифе"}`), nil
	}}
	for _, code := range []int{200, 403} {
		status = code
		data := string(jsvalue.Stringify(tools.Call(context.Background(), ToolList, jsvalue.NewObject("schema", true)), ""))
		want := []string{"worker_unavailable", "workflowVersion", "modelChain", "additionalProperties"}
		if code == 403 {
			want = []string{"plan_restricted", "Недоступно на тарифе"}
		}
		for _, part := range want {
			if !strings.Contains(data, part) {
				t.Fatalf("missing %s: %s", part, data)
			}
		}
	}
}
