package connectors

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// the runner never loses what a source read in silence.

func connected(t *testing.T, s *Service) Conn {
	t.Helper()
	c, err := s.Connect(context.Background(), "test", "Work", map[string]string{"host": "example.com", "password": "right"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func conn(t *testing.T, s *Service, id string) Conn {
	t.Helper()
	c, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDamagedStateIsSetAsideAndSaidNotReadAsEmpty(t *testing.T) {
	reset()
	dir, safe := t.TempDir(), &memSafe{m: map[string]string{}}
	hub := &fakeHub{down: true}
	s := newSvc(t, dir, safe)
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx, Hub(hub.send))
	c := connected(t, s)
	queue(Event{Type: "mail.received", ID: "m1", Title: "Hello"})
	waitFor(t, "the batch kept", func() bool { return len(s.runner.load(c.ID).Outbox) == 1 })
	cancel()
	s.WaitStopped()

	file := filepath.Join(dir, "state", c.ID+".json")
	if err := os.WriteFile(file, []byte(`{"cursor":"+","outbox":[{`), 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := newSvc(t, dir, safe)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	s2.Start(ctx2, Hub(hub.send))
	waitFor(t, "a warning on the connection", func() bool { return conn(t, s2, c.ID).Warning != "" })
	if w := conn(t, s2, c.ID).Warning; !strings.Contains(w, "damaged") {
		t.Fatalf("warning %q", w)
	}
	aside, _ := filepath.Glob(file + ".corrupt-*")
	if len(aside) != 1 {
		t.Fatalf("the damaged file was not set aside: %v", aside)
	}
	if raw, _ := os.ReadFile(aside[0]); string(raw) != `{"cursor":"+","outbox":[{` {
		t.Fatalf("set aside changed: %s", raw)
	}
	// A check the person asks for takes the warning back.
	if _, err := s2.Check(context.Background(), c.ID); err != nil {
		t.Fatal(err)
	}
	if w := conn(t, s2, c.ID).Warning; w != "" {
		t.Fatalf("the check kept the warning %q", w)
	}
}

func TestErrorClearsWhenTheSourceWorksAgainWithoutNewEvents(t *testing.T) {
	reset()
	dir, safe := t.TempDir(), &memSafe{m: map[string]string{}}
	s := newSvc(t, dir, safe)
	s.runner.healthyAfter = time.Hour // only the source's own word may clear it here
	testMu.Lock()
	testFail = 1
	testMu.Unlock()
	hub := &fakeHub{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx, Hub(hub.send))
	c := connected(t, s)
	waitFor(t, "the error kept", func() bool { return conn(t, s, c.ID).State == StateError || testPollsNow() > 1 })
	waitFor(t, "back to ok with no event", func() bool { return conn(t, s, c.ID).State == StateOK && testPollsNow() > 1 })
	if hub.count() != 0 {
		t.Fatal("an event came")
	}
}

func testPollsNow() int { testMu.Lock(); defer testMu.Unlock(); return testPolls }

// refusingHub refuses for good the events whose id is in bad, takes the rest.
type refusingHub struct {
	fakeHub
	bad string
}

func (h *refusingHub) send(ctx context.Context, source, fp string, ev json.RawMessage) error {
	if strings.HasSuffix(fp, ":"+h.bad) {
		return fmt.Errorf("%w: the agent refused the event (400): too big", ErrRefused)
	}
	return h.fakeHub.send(ctx, source, fp, ev)
}

func TestOneRefusedEventDoesNotHoldTheOutboxAndIsSaid(t *testing.T) {
	reset()
	dir, safe := t.TempDir(), &memSafe{m: map[string]string{}}
	hub := &refusingHub{bad: "m1"}
	s := newSvc(t, dir, safe)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx, Hub(hub.send))
	c := connected(t, s)
	queue(Event{Type: "mail.received", ID: "m1", Title: "Huge"}, Event{Type: "mail.received", ID: "m2", Title: "Next"})
	waitFor(t, "the next one delivered", func() bool { return hub.count() == 1 })
	waitFor(t, "the outbox empty", func() bool { return len(s.runner.load(c.ID).Outbox) == 0 })
	if w := conn(t, s, c.ID).Warning; !strings.Contains(w, "refused 1 events") {
		t.Fatalf("warning %q", w)
	}
}

func TestEventsDroppedAfterGiveUpAreSaid(t *testing.T) {
	reset()
	dir, safe := t.TempDir(), &memSafe{m: map[string]string{}}
	hub := &fakeHub{down: true}
	s := newSvc(t, dir, safe)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx, Hub(hub.send))
	c := connected(t, s)
	queue(Event{Type: "mail.received", ID: "m1", Title: "Hello"})
	waitFor(t, "the batch kept", func() bool { return len(s.runner.load(c.ID).Outbox) == 1 })
	s.runner.stateMu.Lock()
	st := s.runner.load(c.ID)
	st.Outbox[0].Since = time.Now().Add(-giveUp - time.Hour)
	_ = s.runner.save(c.ID, st)
	s.runner.stateMu.Unlock()
	waitFor(t, "the outbox empty", func() bool { return len(s.runner.load(c.ID).Outbox) == 0 })
	waitFor(t, "a warning", func() bool { return strings.Contains(conn(t, s, c.ID).Warning, "did not take 1 events") })
}
