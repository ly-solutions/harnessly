package connectors

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// ackTestConn is testConn as a source of the class ack: its poll acknowledges the batch before.
type ackTestConn struct{ testConn }

func (ackTestConn) Spec() Spec {
	sp := testConn{}.Spec()
	sp.ID, sp.Title = "test-ack", T("Test ack", "Тест ack")
	return sp
}

func (ackTestConn) Acks(Instance) bool { return true }

func init() { Register(ackTestConn{}) }

func TestAckSourcePollsOnlyAfterTheBatchWasTaken(t *testing.T) {
	reset()
	dir, safe := t.TempDir(), &memSafe{m: map[string]string{}}
	hub := &fakeHub{down: true}
	s := newSvc(t, dir, safe)
	s.runner.ackEvery = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx, Hub(hub.send))
	c, err := s.Connect(context.Background(), "test-ack", "HSE", map[string]string{"host": "example.com", "password": "right"})
	if err != nil {
		t.Fatal(err)
	}
	queue(Event{Type: "mail.received", ID: "m1", Title: "Оценка"})
	waitFor(t, "the batch kept", func() bool { return len(s.runner.load(c.ID).Outbox) == 1 })
	testMu.Lock()
	polls := testPolls
	testMu.Unlock()
	// A cursor source polls every millisecond here; the ack source waits, since its next poll would acknowledge m1.
	time.Sleep(100 * time.Millisecond)
	testMu.Lock()
	after := testPolls
	testMu.Unlock()
	if after != polls {
		t.Fatalf("polled %d more times while its batch was not taken", after-polls)
	}
	cancel()
	s.WaitStopped()

	// A restart with the hub back: the kept batch goes first, then the poll from the kept cursor; the service gives m1
	// again (it was never acknowledged) and m2, and the hub gets each once.
	queue(Event{Type: "mail.received", ID: "m1", Title: "Оценка"}, Event{Type: "mail.received", ID: "m2", Title: "Дедлайн"})
	hub.mu.Lock()
	hub.down = false
	hub.mu.Unlock()
	s2 := newSvc(t, dir, safe)
	s2.runner.ackEvery = 5 * time.Millisecond
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	s2.Start(ctx2, Hub(hub.send))
	waitFor(t, "both delivered", func() bool { return hub.count() == 2 })
	time.Sleep(50 * time.Millisecond)
	if hub.count() != 2 || hub.fps[0] != "test-ack:"+c.ID+":m1" || hub.fps[1] != "test-ack:"+c.ID+":m2" {
		t.Fatalf("delivered %v", hub.fps)
	}
	testMu.Lock()
	defer testMu.Unlock()
	if last := testFromIn[polls]; last != "+" {
		t.Fatalf("the poll after the restart began from %q, want the kept cursor", last)
	}
}

// managedAckPoller is managedPoller as an ack source.
type managedAckPoller struct{ managedPoller }

func (managedAckPoller) Spec() Spec {
	sp := managedPoller{}.Spec()
	sp.ID = "managed-ack-test"
	return sp
}

func (managedAckPoller) Acks(Instance) bool { return true }

func init() { Register(managedAckPoller{}) }

// On the managed path an ack source polls again only after the hub committed its frame with events.
func TestManagedAckSourceWaitsForTheCommit(t *testing.T) {
	managedMu.Lock()
	managedItems = 0
	managedMu.Unlock()
	hub := &scriptedHub{down: true, answer: func(c hubproto.Commit) hubproto.CommitResult {
		return hubproto.CommitResult{Source: c.Source, CommitID: c.CommitID, Result: hubproto.CommitOK, Seq: c.BaseSeq + 1}
	}}
	svc := New(t.TempDir(), nil, nil)
	m := svc.Managed()
	m.Hub, m.Every, m.SendEvery, m.AckEvery, m.Caps = hub, 10*time.Millisecond, time.Hour, 5*time.Millisecond, []string{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); m.Wait() })
	m.Start(ctx)
	m.Bind(hubproto.Binding{Connection: "c1", Epoch: 1, Kind: "connector", Config: map[string]string{"connector": "managed-ack-test"},
		SourceClass: hubproto.ClassAck, Sources: []hubproto.BoundSource{{ID: "s1", Version: "v1", Spec: json.RawMessage(`{}`)}}})
	managedMu.Lock()
	managedItems = 1
	managedMu.Unlock()
	waitFor(t, "the frame", func() bool { n, _, _ := m.Chain("s1"); return n >= 1 })
	polls := m.Polls("s1")
	time.Sleep(100 * time.Millisecond)
	if got := m.Polls("s1"); got != polls {
		t.Fatalf("polled %d more times before the hub took the frame", got-polls)
	}
	hub.mu.Lock()
	hub.down = false
	hub.mu.Unlock()
	for {
		if n, _, _ := m.Chain("s1"); n == 0 {
			break
		}
		if _, err := m.SendOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "a poll after the commit", func() bool { return m.Polls("s1") > polls })
}
