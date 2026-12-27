package terminal

import (
	"bytes"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// No tmux or PTY. Explicitly interleave start, publication and teardown.
func terminalAttempt(s *Server, id string) *conn {
	return &conn{s: s, clientID: id, session: id, done: make(chan struct{})}
}

func TestAttachReplacementAndShutdown(t *testing.T) {
	s := New(Config{MaxConnections: 2})
	a, b := terminalAttempt(s, "page"), terminalAttempt(s, "neighbor")
	for _, c := range []*conn{a, b} {
		if !s.begin(c) || !s.activate(c, nil, nil) {
			t.Fatal("initial attach refused")
		}
	}
	failed := terminalAttempt(s, "page")
	if !s.begin(failed) {
		t.Fatal("replacement refused")
	}
	failed.close(websocket.StatusInternalError, "failed")
	if s.find("page") != a {
		t.Fatal("failed attach took down the working terminal")
	}
	slow, newest := terminalAttempt(s, "page"), terminalAttempt(s, "page")
	if !s.begin(slow) || !s.begin(newest) || !s.activate(newest, nil, nil) {
		t.Fatal("replacement not installed")
	}
	if s.activate(slow, nil, nil) {
		t.Fatal("late attach won")
	}
	for _, old := range []*conn{a, slow} {
		select {
		case <-old.done:
		default:
			t.Fatal("old connection not closed")
		}
		old.close(websocket.StatusNormalClosure, "")
	}
	if len(s.conns) != 2 || s.find("page") != newest || s.find("neighbor") != b {
		t.Fatal("stale close removed another connection")
	}
	pending := terminalAttempt(s, "pending")
	if !s.begin(pending) {
		t.Fatal("pending start refused")
	}
	s.Shutdown()
	if s.activate(pending, nil, nil) || s.begin(terminalAttempt(s, "late")) || len(s.conns)+len(s.pending) != 0 {
		t.Fatal("attach survived shutdown")
	}
}

func TestAttachConcurrentPublicationBounded(t *testing.T) {
	const limit = 4
	s := New(Config{MaxConnections: limit})
	defer s.Shutdown()
	var wg sync.WaitGroup
	// Every pending start used to see a free slot, then publish after
	// another client had filled it, exceeding the limit at every wave.
	for wave := 0; wave < 32; wave++ {
		start := make(chan struct{})
		for i := range limit {
			c := terminalAttempt(s, strconv.Itoa(wave*limit+i))
			if !s.begin(c) {
				t.Fatal("free pending slot refused")
			}
			wg.Add(1)
			go func() { defer wg.Done(); <-start; s.activate(c, nil, nil) }()
		}
		close(start)
		wg.Wait()
		if len(s.conns) != limit || len(s.pending) != 0 {
			t.Fatalf("wave %d: active %d pending %d", wave, len(s.conns), len(s.pending))
		}
	}
}

func TestResizeBackpressurePreservesOrder(t *testing.T) {
	c := terminalAttempt(New(Config{}), "x")
	c.out = make(chan []byte, 2)
	c.throttleUntil = time.Now().Add(time.Hour)
	chunk := bytes.Repeat([]byte{'a'}, ptyChunk)
	c.deliver(chunk)
	c.deliver([]byte("next"))
	if len(c.buffered) > ptyChunk || len(c.out) != 1 {
		t.Fatalf("held %d bytes, emitted %d", len(c.buffered), len(c.out))
	}
	c.deliver([]byte("last"))
	c.flushThrottle(c.throttleUntil)
	if len(c.out) != 2 || !bytes.Equal(<-c.out, stdout(append(chunk, []byte("next")...))) || !bytes.Equal(<-c.out, stdout([]byte("last"))) {
		t.Fatal("output lost or reordered")
	}
	// The timer is blocked draining a full queue. Disconnect must release it.
	c.buffered = []byte("held")
	c.out = make(chan []byte)
	stopped := make(chan struct{})
	go func() { defer close(stopped); c.flushThrottle(time.Now()) }()
	c.close(websocket.StatusGoingAway, "")
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("blocked timer survived close")
	}
}

func TestComposerByteBudgetAndCancellation(t *testing.T) {
	c := terminalAttempt(New(Config{}), "x")
	c.web, c.webSpace = make(chan []byte, 64), make(chan struct{}, 1)
	c.webBytes = readLimit - 1
	if !c.queueWeb([]byte{'a'}) || c.webBytes != readLimit {
		t.Fatal("last byte did not fit")
	}
	c.typed(1)
	if !c.queueWeb([]byte{'b'}) || c.webBytes != readLimit {
		t.Fatal("released bytes not usable")
	}
	c.close(websocket.StatusGoingAway, "")
	if c.queueWeb([]byte{'c'}) || len(c.web) != 2 {
		t.Fatal("queue accepted input beyond the limit after close")
	}
}
