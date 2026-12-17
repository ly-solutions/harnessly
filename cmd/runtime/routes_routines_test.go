package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The routine of a chat is a list with ?chat=; without it the list stays the list.
func TestRoutinesCallOfChat(t *testing.T) {
	c, ok := routinesCall(httptest.NewRequest("GET", platformAPI+"/routines?chat=conv-1&limit=5", nil))
	if !ok || c.Op != "chat" || c.ID != "conv-1" || c.Limit != 5 {
		t.Fatalf("chat: %+v %v", c, ok)
	}
	c, ok = routinesCall(httptest.NewRequest("GET", platformAPI+"/routines", nil))
	if !ok || c.Op != "list" || c.ID != "" {
		t.Fatalf("list: %+v %v", c, ok)
	}
}

type routineSignalProbe struct {
	chatWork
	chats []string
}

func (p *routineSignalProbe) routineChanged(chat string) { p.chats = append(p.chats, chat) }

func TestRoutineCreatedSignalsOnlyConfirmedChat(t *testing.T) {
	const saved = `{"routine":{"id":"r","routine":{"chatId":"tab-current"}}}`
	for _, tc := range []struct {
		name, op, caller, raw string
		status                int
		want                  bool
	}{
		{"tool", "create", "tab-current", saved, 200, true},
		{"cli", "create", "", saved, 200, true},
		{"another tool chat", "create", "tab-other", saved, 200, false},
		{"another CLI chat", "create", "", `{"routine":{"id":"r","routine":{"chatId":"tab-other"}}}`, 200, false},
		{"failed", "create", "tab-current", saved, 409, false},
		{"read", "get", "tab-current", saved, 200, false},
		{"no id", "create", "tab-current", `{"routine":{"routine":{"chatId":"tab-current"}}}`, 200, false},
		{"broken", "create", "", "{", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &routineSignalProbe{}
			d := deps{ChatWork: func() chatWork { return probe }}
			call := hubproto.RoutinesCall{Op: tc.op, Body: []byte(`{"routine":{"chatId":"tab-current"}}`)}
			routineCreated(d, call, tc.caller, tc.status, []byte(tc.raw))
			if tc.want {
				if len(probe.chats) != 1 || probe.chats[0] != "tab-current" {
					t.Fatalf("wrong destination %v", probe.chats)
				}
			} else if len(probe.chats) != 0 {
				t.Fatalf("unexpected signal %v", probe.chats)
			}
		})
	}
}

func TestRoutineChatBodyResolvesOnlyTheLayoutTab(t *testing.T) {
	raw := json.RawMessage(`{"name":"test","routine":{"chatId":"tab-temporary","workflow":{"version":1}},"extra":1234567890123456789}`)
	got := routineChatBody(raw, func(tab string) string {
		if tab != "tab-temporary" {
			t.Fatal(tab)
		}
		return "tab-durable"
	})
	var body struct {
		Routine struct {
			ChatID   string
			Workflow json.RawMessage
		}
		Name  string
		Extra int64
	}
	if json.Unmarshal(got, &body) != nil || body.Routine.ChatID != "tab-durable" || string(body.Routine.Workflow) != `{"version":1}` || body.Name != "test" || body.Extra != 1234567890123456789 {
		t.Fatalf("unexpected rewritten payload: %s", got)
	}
	if got := routineChatBody(raw, func(string) string { return "" }); string(got) != string(raw) {
		t.Fatalf("unresolved tab changed: %s", got)
	}
}
