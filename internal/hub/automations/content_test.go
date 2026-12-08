package automations

import (
	"context"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The text of a chat message goes from the machine to the sealed content of the journal and nowhere else:
// the rules never see it, the title stays on the machine.
func TestChatTextIsSealedInTheJournalAndOutOfTheRules(t *testing.T) {
	s := newSvc(t, noon())
	s.bus = eventbus.New(s.db, nil, s.now)
	s.bus.SetContentKey([]byte("master-key-of-the-hub-for-tests-0123456789"))
	ctx := context.Background()
	m := store.Machine{ID: "m1", CreatedBy: "u1"}
	raw := []byte(`{"source":"telegram-account","fingerprint":"telegram-account:c1:-5080026710:1171094","data":{"type":"chat.message",
		"connector":"telegram-account","connection":"c1","id":"-5080026710:1171094","at":"2026-12-05T10:00:00Z","mine":true,
		"actor":"me","thread":"tg:-5080026710","content":"План: Бали с 27.12, потом Сингапур","title":"Acme C-Level",
		"facts":{"chat":"group","sent_by":"metis"}}}`)
	if _, err := s.machineEvent(ctx, m, raw); err != nil {
		t.Fatal(err)
	}
	events, err := s.bus.List(ctx, eventbus.Query{Owner: "u1"})
	if err != nil || len(events) != 1 {
		t.Fatalf("journal: %+v %v", events, err)
	}
	e := events[0]
	if !e.Mine || e.Facts["sent_by"] != "metis" || e.Facts["chat"] != "group" || e.Thread != "tg:-5080026710" {
		t.Fatalf("event: %+v", e)
	}
	got, err := s.bus.Content(ctx, "u1", e.Seq)
	if err != nil || got != "План: Бали с 27.12, потом Сингапур" {
		t.Fatalf("content %q %v", got, err)
	}
	if strings.Contains(e.Actor+e.URL+e.Ref+e.Thread+e.Ext, "Бали") || strings.Contains(strings.Join(mapValues(e.Facts), " "), "Бали") {
		t.Fatalf("the text is in the open envelope: %+v", e)
	}
	// What the rules take: the event without any text key.
	var b struct{ Event map[string]any }
	b.Event = map[string]any{"type": "chat.message", "content": "x", "title": "y", "text": "z"}
	for _, k := range textKeys {
		delete(b.Event, k)
	}
	if len(b.Event) != 1 {
		t.Fatalf("rules keep only the type: %v", b.Event)
	}
	// Text from outside (the shared /hook) is never sealed.
	hooked := hookBusEvent("u1", "hook", "f1", map[string]any{"type": "chat.message", "id": "x", "content": "outside text"})
	if hooked.Content != "" {
		t.Fatalf("an outside event brings no content: %+v", hooked)
	}
}

func mapValues(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
