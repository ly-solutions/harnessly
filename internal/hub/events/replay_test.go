package events

import (
	"fmt"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReplayWrapsInOrderWithTheSameAudience(t *testing.T) {
	b := NewMemoryBus(nil)
	for i := range 3*OrgRing - 2 {
		b.Publish("o", "earlier", i)
	}
	last := b.next
	b.Publish("o", "before", 1)
	b.Publish("o", "other", For(Audience{User: "other"}, 2))
	b.Publish("o", "after", 3)
	b.Publish("o", "latest", 4)
	s := b.Subscribe("o", Filter{UserID: "u", Role: RoleAdmin}, &last)
	got := drain(s)
	if s.lost.Load() || len(got) != 3 || got[0].ID != last+1 || got[1].ID != last+3 || got[2].ID != last+4 {
		t.Fatalf("replayed %+v, lost=%v", got, s.lost.Load())
	}
	var size int
	for _, e := range b.rings["o"].events {
		size += len(e.Data)
	}
	if b.bytes != size {
		t.Fatalf("retained %d bytes, accounted %d", size, b.bytes)
	}
}

func TestReplayEvictionResyncsWithoutInterruptingLiveStreams(t *testing.T) {
	b := NewMemoryBus(nil)
	f := Filter{Role: RoleAdmin}
	live := b.Subscribe("old", f, nil)
	b.Publish("old", "first", 1)
	last := b.next
	b.Publish("old", "missed", 2)
	b.Publish("hot", "a", 1)
	for i := range maxReplayOrgs - 1 {
		b.Publish(fmt.Sprint(i), "e", i)
	}
	if len(b.rings) != maxReplayOrgs || b.rings["old"] != nil || b.Count("old") != 1 {
		t.Fatal("expected a bounded replay cache and an intact subscription")
	}
	if !b.Subscribe("old", f, &last).lost.Load() {
		t.Fatal("no resync after eviction")
	}
	b.Publish("hot", "b", 2)
	b.Publish("old", "back", 3)
	if b.rings["hot"] == nil || len(drain(live)) != 3 || !b.Subscribe("old", f, &last).lost.Load() {
		t.Fatal("an evicted ring lost live data or replayed an incomplete history")
	}
	// Reuse a single payload so this test exercises the byte budget without
	// allocating a budget's worth of data.
	data := make([]byte, maxReplayJSON/OrgRing+1)
	for i := range OrgRing {
		b.publish(fmt.Sprint(i%2), "large", data, Audience{})
	}
	if b.bytes > maxReplayJSON || b.bytes == 0 || len(b.rings) != b.recent.Len() {
		t.Fatalf("unexpected accounting: %d bytes, %d rings", b.bytes, len(b.rings))
	}
	b.Close()
	if b.bytes != 0 || b.recent.Len() != 0 || len(b.rings) != 0 {
		t.Fatal("a closed bus retained replay data")
	}
}

type streamRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
	bounded  int
}

func (w *streamRecorder) SetWriteDeadline(d time.Time) error {
	w.deadline = d
	return nil
}

func (w *streamRecorder) FlushError() error {
	if !w.deadline.IsZero() && time.Until(w.deadline) <= frameWriteTimeout {
		w.bounded++
	}
	w.Flush()
	return nil
}

func TestStreamBoundsEveryFlushAndStopsAtKick(t *testing.T) {
	w := &streamRecorder{ResponseRecorder: httptest.NewRecorder()}
	kick := make(chan struct{})
	s := newStream(w, t.Context(), kick)
	for i := range 3 {
		if !s.send("data: %d\n\n", i) || !w.deadline.IsZero() || w.bounded != i+1 {
			t.Fatalf("frame %d: %d bounded flushes, idle deadline %v", i, w.bounded, w.deadline)
		}
	}
	close(kick)
	if s.send("data: queued\n\n") || w.bounded != 3 {
		t.Fatal("a queued event was written after the subscription closed")
	}
}
