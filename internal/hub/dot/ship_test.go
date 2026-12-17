package dot

import (
	"context"
	"strings"
	"testing"
)

func TestTaskChatShipsOnlyForThePersonWhoAllowedIt(t *testing.T) {
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	var email string
	if err := s.d.DB.QueryRow(ctx, `SELECT email FROM users WHERE id = 'u1'`).Scan(&email); err != nil {
		t.Fatal(err)
	}
	email = strings.ToLower(email)
	start := func(on ...string) string {
		t.Helper()
		gate := mapGate{Switch + "|" + email: true}
		for _, f := range on {
			gate[f+"|"+email] = true
		}
		s.d.Gate = gate
		if _, _, err := s.startTaskRunner(ctx, "u1", Message{Body: "Фикс"}, `{"key":"APP-1"}`); err != nil {
			t.Fatal(err)
		}
		p, _ := links.calls[len(links.calls)-1]["prompt"].(string)
		return p
	}
	const ships, asks = "сам мержи свою работу", "Не выкатывай в прод"
	if p := start(SwitchCodeWork, SwitchShip); !strings.Contains(p, ships) || strings.Contains(p, asks) {
		t.Fatalf("the person allowed to ship: %s", p)
	}
	if p := start(SwitchCodeWork); strings.Contains(p, ships) || !strings.Contains(p, asks) {
		t.Fatalf("code work alone must not ship: %s", p)
	}
	if p := start(SwitchShip); strings.Contains(p, ships) {
		t.Fatalf("a read-only chat must not ship: %s", p)
	}
}
