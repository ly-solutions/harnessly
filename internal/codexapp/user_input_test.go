package codexapp

import (
	"context"
	"testing"
	"time"
)

type userInputEvents struct {
	events
	gotReq  chan UserInputRequest
	answers map[string][]string
}

func (e *userInputEvents) UserInput(_ context.Context, req UserInputRequest) (map[string][]string, bool) {
	e.gotReq <- req
	return e.answers, true
}

func TestUserInputIsAnsweredOverTheChannel(t *testing.T) {
	f := newFake()
	ev := &userInputEvents{
		gotReq:  make(chan UserInputRequest, 1),
		answers: map[string][]string{"db": {"Postgres"}},
	}
	s := NewSession(f.dial, ev)
	defer s.Close()
	if err := s.Send(context.Background(), Message{ID: "m1", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	f.send(map[string]any{
		"id":     11,
		"method": "item/tool/requestUserInput",
		"params": map[string]any{
			"threadId": "thread-1",
			"callId":   "call_ui_1",
			"questions": []map[string]any{
				{
					"id":       "db",
					"header":   "Database",
					"question": "Which DB?",
					"options":  []map[string]any{{"label": "Postgres", "description": "primary"}},
				},
			},
		},
	})
	select {
	case req := <-ev.gotReq:
		if req.CallID != "call_ui_1" || len(req.Questions) != 1 || req.Questions[0].ID != "db" {
			t.Fatalf("unexpected request: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UserInput callback")
	}
	select {
	case r := <-f.replies:
		if string(r.ID) != "11" || string(r.Result) != `{"answers":{"db":{"answers":["Postgres"]}}}` {
			t.Fatalf("unexpected reply: id=%s result=%s", r.ID, r.Result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no reply")
	}
}
