package dot

import (
	"context"
	"testing"
	"time"
)

// A reminder rings the phone, not only the bell inside an open page: the hub asks the person's connected
// machine to push it.
func TestReminderRingsThePhone(t *testing.T) {
	s, links, _, rings := setupDot(t)
	links.online["m1"] = true
	links.notified = make(chan map[string]any, 2)
	s.remindPlainly(context.Background(), WatchItem{ID: "dw_1", UserID: "u1", Title: "Теннис в 20:00", SourceKind: SourceOwn})
	select {
	case p := <-links.notified:
		if p["title"] != "Теннис в 20:00" || p["body"] != "Теннис в 20:00" || p["tag"] != "dot-wake:dw_1" {
			t.Fatalf("pushed %v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the reminder did not reach the phone")
	}
	if *rings != 1 {
		t.Fatalf("bell rang %d times", *rings)
	}
}

// With no machine connected the bell still rings and nothing waits.
func TestPhoneWithoutAMachine(t *testing.T) {
	s, links, _, rings := setupDot(t)
	links.notified = make(chan map[string]any, 1)
	s.ringPhone(context.Background(), "u1", "k", "Метис", "Важное")
	if *rings != 1 || len(links.notified) != 0 {
		t.Fatalf("rings %d, pushes %d", *rings, len(links.notified))
	}
}
