package routinetools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

func TestCreateSendsTheRoutine(t *testing.T) {
	var got hubproto.RoutinesCall
	tools := Tools{Chat: "tab-1", Hub: func(_ context.Context, c hubproto.RoutinesCall) (int, []byte, error) {
		got = c
		return 200, []byte(`{"routine":{"id":"r1","name":"Дайджест","enabled":true},"next":["2026-11-19T06:00:00Z"]}`), nil
	}}
	res := tools.Call(context.Background(), ToolCreate, jsvalue.NewObject("name", "Дайджест", "prompt", "собери", "cron", "0 9 * * 1-5",
		"channels", []any{"telegram", "file"}, "file", "digest/{date}.md", "checks", []any{jsvalue.NewObject("kind", "file")}))
	out := jsvalue.Stringify(res, "")
	if !strings.Contains(string(out), "made: Дайджест") || !strings.Contains(string(out), "next start") {
		t.Fatalf("answer: %s", out)
	}
	var body map[string]any
	_ = json.Unmarshal(got.Body, &body)
	rt := body["routine"].(map[string]any)
	d := rt["delivery"].(map[string]any)
	if got.Op != "create" || rt["chatId"] != "tab-1" || d["file"] != "digest/{date}.md" || len(d["channels"].([]any)) != 2 {
		t.Fatalf("body: %s", got.Body)
	}
	if body["trigger"].(map[string]any)["schedule"].(map[string]any)["cron"] != "0 9 * * 1-5" {
		t.Fatalf("trigger: %s", got.Body)
	}
}

func TestUpdateKeepsWhatIsNotNamed(t *testing.T) {
	var calls []hubproto.RoutinesCall
	tools := Tools{Hub: func(_ context.Context, c hubproto.RoutinesCall) (int, []byte, error) {
		calls = append(calls, c)
		if c.Op == "get" {
			return 200, []byte(`{"routine":{"id":"r1","routine":{"words":"по будням","delivery":{"when":"changed","channels":["telegram"]}}}}`), nil
		}
		return 200, []byte(`{"routine":{"id":"r1","name":"x","enabled":false}}`), nil
	}}
	tools.Call(context.Background(), ToolUpdate, jsvalue.NewObject("id", "r1", "when", "failure"))
	var body map[string]any
	_ = json.Unmarshal(calls[1].Body, &body)
	rt := body["routine"].(map[string]any)
	d := rt["delivery"].(map[string]any)
	if rt["words"] != "по будням" || d["when"] != "failure" || d["channels"].([]any)[0] != "telegram" {
		t.Fatalf("update lost fields: %s", calls[1].Body)
	}
	calls = nil
	tools.Call(context.Background(), ToolUpdate, jsvalue.NewObject("id", "r1", "enabled", false))
	body = map[string]any{}
	_ = json.Unmarshal(calls[1].Body, &body)
	if _, has := body["routine"]; has || body["enabled"] != false {
		t.Fatalf("pause body: %s", calls[1].Body)
	}
}

func TestRefusalIsSaidInWords(t *testing.T) {
	tools := Tools{Hub: func(context.Context, hubproto.RoutinesCall) (int, []byte, error) {
		return 400, []byte(`{"error":"invalid_request","message":"Имя правила: от 1 до 120 символов"}`), nil
	}}
	out := jsvalue.Stringify(tools.Call(context.Background(), ToolList, jsvalue.NewObject()), "")
	if !strings.Contains(string(out), "Имя правила") {
		t.Fatalf("refusal: %s", out)
	}
}

func mustObject(t *testing.T, raw string) *jsvalue.Object {
	t.Helper()
	v, err := jsvalue.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v.(*jsvalue.Object)
}

func TestWatcherToolsWorkOfflineForCheckAndTest(t *testing.T) {
	tools := Tools{} // no hub
	spec := mustObject(t, `{"spec": {"title": "Да", "listen": {"types": ["chat.message"]}, "when": "facts.text contains \"да\"",
		"actions": [{"kind": "notify", "text": "ok"}], "until": {"fires": 1, "at": "2099-01-01"}},
		"event": {"type": "chat.message", "facts": {"text": "да"}}}`)
	out := jsvalue.Stringify(tools.Call(context.Background(), "watcher_test", spec), "")
	if !strings.Contains(string(out), `\"outcome\": \"fire\"`) {
		t.Fatalf("offline test: %s", out)
	}
	bad := mustObject(t, `{"spec": {"title": "x", "whne": "true"}}`)
	if out := jsvalue.Stringify(tools.Call(context.Background(), "watcher_check", bad), ""); !strings.Contains(string(out), "refused") {
		t.Fatalf("offline check: %s", out)
	}
	if out := jsvalue.Stringify(tools.Call(context.Background(), "watcher_create", spec), ""); !strings.Contains(string(out), "refused") {
		t.Fatalf("create without a hub: %s", out)
	}
}

func TestChatSearchDispatch(t *testing.T) {
	var got hubproto.RoutinesCall
	tools := Tools{Hub: func(_ context.Context, c hubproto.RoutinesCall) (int, []byte, error) {
		got = c
		return 200, []byte(`{"hits":[]}`), nil
	}}
	if !tools.Has(ToolChatSearch) {
		t.Fatal("missing chat_search")
	}
	result := tools.Call(context.Background(), ToolChatSearch, jsvalue.NewObject("query", "deploy", "scope", "mine"))
	if got.Op != "chat_search" || !strings.Contains(string(got.Body), `"query":"deploy"`) || !strings.Contains(string(jsvalue.Stringify(result, "")), "hits") {
		t.Fatalf("request %v result %v", got, result)
	}
}

func TestWatcherRefusalIsNotAnOfflineSuccess(t *testing.T) {
	spec := mustObject(t, `{"spec":{"title":"Test","listen":{"types":["chat.poll"]},"when":"true","actions":[{"kind":"notify","text":"ok"}],"until":{"fires":1,"at":"2099-12-31"}},"event":{"type":"chat.poll"}}`)
	for _, status := range []int{400, 403, 502, 503} {
		tools := Tools{Hub: func(context.Context, hubproto.RoutinesCall) (int, []byte, error) {
			return status, []byte(`{"error":"missing connection (HTTP 400)"}`), nil
		}}
		for _, op := range []string{"watcher_check", "watcher_test"} {
			s := string(jsvalue.Stringify(tools.Call(context.Background(), op, spec), ""))
			if !strings.Contains(s, "refused: missing connection") || strings.Contains(s, "checked here") {
				t.Fatalf("%s HTTP %d %s", op, status, s)
			}
		}
	}
	tools := Tools{}
	out := string(jsvalue.Stringify(tools.Call(context.Background(), "watcher_check", spec), ""))
	if !strings.Contains(out, `\"hubChecked\": false`) || strings.Contains(out, `\"ok\": true`) {
		t.Fatal(out)
	}
}
