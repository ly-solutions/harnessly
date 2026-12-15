package hlcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const eventWorkflow = `{"version":1,"description":"Read","steps":[{"title":"Check","detail":"Only the selected thread"}],"listen":{"types":["chat.message"],"connection":"chat","threads":["42"]}}`

func TestRoutineWorkflowCreate(t *testing.T) {
	f := newFake(t)
	result := f.run(t, "hs-me", "routine", "create", "--name", "x", "--prompt", "read", "--workflow", eventWorkflow, "--model-chain", `[{"provider":"claude","model":"example"}]`)
	if result.code != 0 {
		t.Fatal(result.errs)
	}
	body := f.last().Body
	rt := body["routine"].(map[string]any)
	if body["trigger"].(map[string]any)["source"] != "signal" || rt["chatId"] != "t-1" || rt["workflow"] == nil || rt["modelChain"] == nil || rt["context"] != nil {
		t.Fatalf("%+v", body)
	}
}

func TestRoutineJSONBodyEdit(t *testing.T) {
	previous := func() (map[string]any, error) {
		return map[string]any{"chatId": "tab", "future": true, "delivery": map[string]any{"channels": []string{"notice"}}, "modelChain": []any{"original"}}, nil
	}
	body, err := routineBody([]string{"--json-body", "-"}, strings.NewReader(`{"routine":{"delivery":{"when":"failure"}},"workflow":`+eventWorkflow+`}`), false, previous)
	if err != nil {
		t.Fatal(err)
	}
	rt := body["routine"].(map[string]any)
	if rt["future"] != true || rt["modelChain"] == nil || rt["workflow"] == nil || rt["delivery"].(map[string]any)["channels"] == nil {
		t.Fatalf("%+v", rt)
	}
	body, err = routineBody([]string{"--model-chain", "[]", "--expected-updated-at", "stamp"}, nil, false, previous)
	if err != nil || body["routine"] != nil || body["modelChain"] == nil || body["expectedUpdatedAt"] != "stamp" {
		t.Fatalf("%+v %v", body, err)
	}
}

func TestRoutineWorkflowErrors(t *testing.T) {
	for _, flags := range [][]string{
		{"--workflow", eventWorkflow, "--cron", "0 9 * * *"},
		{"--workflow", strings.Replace(eventWorkflow, "detail", "unknown", 1)},
		{"--model-chain", "null"},
		{"--model-chain", `[{"provider":"unknown","model":"x"}]`},
		{"--json-body", `{"routine":{"delivery":{"send":true}}}`},
		{"--json-body", `{"modelchain":[]}`},
		{"--json-body", `{"workflow":null}`},
	} {
		if _, err := routineBody(flags, nil, false, nil); err == nil {
			t.Errorf("accepted %v", flags)
		}
	}
}

func TestRoutineModelRevisionAndRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_, _ = w.Write([]byte(`{"routine":{"id":"r","updatedAt":"2026-01-02T03:04:05.001Z","routine":{"chatId":"tab"}}}`))
			return
		}
		var patch map[string]any
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			t.Error(err)
		}
		if r.Method != "PATCH" || patch["modelChain"] == nil || patch["expectedUpdatedAt"] != "2026-01-02T03:04:05.001Z" || patch["routine"] != nil {
			t.Errorf("wrong patch %s %+v", r.Method, patch)
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"plan_restricted","message":"Модель недоступна"}`))
	}))
	defer srv.Close()
	res := runWith(t, t.TempDir(), map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "test"}, "", "routine", "set", "r", "--model-chain", `[{"provider":"claude","model":"example"}]`)
	if res.code == 0 || !strings.Contains(res.errs, "plan_restricted") || !strings.Contains(res.errs, "Модель недоступна") {
		t.Fatalf("%+v", res)
	}
}

func TestRoutineSchemaOffline(t *testing.T) {
	res := runWith(t, t.TempDir(), nil, "", "routine", "schema")
	if res.code != 0 || !json.Valid([]byte(res.out)) || !strings.Contains(res.out, `"modelChain"`) || !strings.Contains(res.out, `"workflow"`) {
		t.Fatalf("%+v", res)
	}
}
