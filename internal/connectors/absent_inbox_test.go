package connectors

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// With no inbox app nothing waits for one: the outbox empties once the hub took the events, an ack source polls on and
// the connection warns of no loss.
func TestNothingWaitsForAnInboxThatIsNotInstalled(t *testing.T) {
	reset()
	var installed atomic.Bool
	var got atomic.Int32
	inbox := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		got.Add(1)
	}))
	defer inbox.Close()
	hub := &fakeHub{}
	s := newSvc(t, t.TempDir(), &memSafe{m: map[string]string{}})
	s.runner.ackEvery = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); s.WaitStopped() }()
	installed.Store(true)
	var token atomic.Value
	token.Store("")
	s.Start(ctx, Hub(hub.send), Inbox(func() (string, string, bool) {
		return inbox.URL, token.Load().(string), installed.Load()
	}, inbox.Client()))
	c, err := s.Connect(context.Background(), "test-ack", "", map[string]string{"host": "example.com", "password": "right"})
	if err != nil {
		t.Fatal(err)
	}
	box := func() int {
		s.runner.stateMu.Lock()
		defer s.runner.stateMu.Unlock()
		return len(s.runner.load(c.ID).Outbox)
	}
	// An installed inbox that is not ready yet: the event waits for it.
	queue(Event{Type: "mail.received", ID: "m1", Title: "One"})
	waitFor(t, "the hub to take m1", func() bool { return hub.count() == 1 })
	time.Sleep(50 * time.Millisecond)
	if box() != 1 {
		t.Fatalf("%d events wait for an inbox that is not ready", box())
	}
	// Removed: what waited for it is let go, and what comes later goes to the hub alone.
	installed.Store(false)
	waitFor(t, "the outbox to empty", func() bool { return box() == 0 })
	queue(Event{Type: "mail.received", ID: "m2", Title: "Two"})
	waitFor(t, "the next poll", func() bool { return hub.count() == 2 })
	waitFor(t, "the outbox to empty again", func() bool { return box() == 0 })
	if now, err := s.Get(c.ID); err != nil || now.Warning != "" {
		t.Fatalf("the connection warns %q (%v)", now.Warning, err)
	}
	if got.Load() != 0 {
		t.Fatal("an event went to an inbox that is not there")
	}
	installed.Store(true)
	token.Store("tok")
	queue(Event{Type: "mail.received", ID: "m3", Title: "Three"})
	waitFor(t, "the inbox to take m3", func() bool { return got.Load() == 1 })
}
