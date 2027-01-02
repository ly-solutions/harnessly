package sockets

import (
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestDrainedFramesReleasePayloads(t *testing.T) {
	c := newClient(nil, false)
	for range 64 {
		if !c.Send(make([]byte, 8192)) {
			t.Fatal("unexpected drop")
		}
	}
	backing := c.queue
	for range 63 {
		if _, ok := c.take(); !ok {
			t.Fatal("missing frame")
		}
	}
	retained := 0
	for _, f := range backing {
		retained += len(f.raw)
	}
	if retained != 8192 {
		t.Fatalf("retained %d bytes for one pending 8192-byte frame", retained)
	}
	if _, ok := c.take(); !ok || c.queue != nil {
		t.Fatal("empty queue held its backing array")
	}
	c.Send([]byte("unsent"))
	c.Close(websocket.StatusGoingAway, "")
	if c.queue != nil || c.queued != 0 || c.Send([]byte("late")) {
		t.Fatal("closed client retained work")
	}
}

type countedStatus struct {
	fakeSource
	reads int
}

func (s *countedStatus) Tabs() any {
	s.reads++
	return strings.Repeat("x", backpressure+1)
}

func TestLargeStatusSnapshotDoesNotResyncItself(t *testing.T) {
	src := &countedStatus{}
	src.limits = 1
	s := StatusServer{Source: src}
	c := newClient(nil, false)
	defer c.Close(websocket.StatusNormalClosure, "")
	c.resync = func(*Client) { t.Fatal("snapshot dropped its own tail") }
	for range 100 {
		s.sync(c, true)
	}
	if len(c.queue) != 1 || src.reads != 0 {
		t.Fatalf("queued %d jobs, %d premature reads", len(c.queue), src.reads)
	}
	f, ok := c.take()
	if !ok || f.snapshot == nil {
		t.Fatal("missing snapshot")
	}
	var got []string
	f.snapshot(func(v any) bool {
		got = append(got, v.(map[string]any)["type"].(string))
		if len(got) == 1 {
			c.Send([]byte("subsequent change"))
		}
		return true
	})
	if src.reads != 1 || strings.Join(got, ",") != "status:sync,background:sync,rate-limits:update,prompt-queue:sync,pane-intents:sync" {
		t.Fatalf("read %d times, frames %v", src.reads, got)
	}
	if next, ok := c.take(); !ok || string(next.raw) != "subsequent change" {
		t.Fatal("update lost during snapshot")
	}
	if _, ok := c.take(); ok || c.dropped {
		t.Fatal("unnecessary resync")
	}
}

func TestCloseCancelsPendingSnapshots(t *testing.T) {
	src := &countedStatus{}
	s := StatusServer{Source: src}
	c := newClient(nil, false)
	s.open(c)
	c.Close(websocket.StatusGoingAway, "")
	s.sync(c, true)
	if _, ok := c.take(); ok || src.reads != 0 {
		t.Fatal("closed client still requested snapshots")
	}
}

func TestHubShutdownRejectsInFlightUpgradeOnly(t *testing.T) {
	h := NewHub()
	epoch := h.epoch()
	a, b := newClient(nil, false), newClient(nil, false)
	if !h.add(a, epoch) {
		t.Fatal("attach failed")
	}
	h.Shutdown()
	if !a.closed() || h.Count() != 0 || h.add(b, epoch) {
		t.Fatal("an old socket survived shutdown")
	}
	if !h.add(b, h.epoch()) || h.Count() != 1 {
		t.Fatal("new generation could not start")
	}
	h.Shutdown()
}
