package imap

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// nothing of the mailbox is lost silently.

// warnings collects what a source said to the person.
type warnings struct {
	mu   sync.Mutex
	said []string
}

func (w *warnings) warn(msg string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.said = append(w.said, msg)
}

func (w *warnings) list() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.said...)
}

func TestWatchAfterAPauseReadsEveryLetterNotOnlyTheLast300(t *testing.T) {
	fastWatch(t)
	f := newFake(t)
	in := f.instance("cx-gap")
	r := newRecorder()
	stop := run(t, in, "", r)
	r.waitFor(t, func([]connectors.Event) bool { return r.cursor() != "" })
	stop()
	learned := r.cursor()

	// While the connection is away 350 letters come.
	const n = 350
	for i := range n {
		f.deliver("INBOX", letterRaw(fmt.Sprintf("m%d@example.org", i), "Ann <ann@example.org>", fmt.Sprintf("Letter %d", i), "", "x"))
	}
	r2 := newRecorder()
	stop = run(t, in, learned, r2)
	ev := r2.waitFor(t, func(e []connectors.Event) bool { return len(e) >= n })
	stop()
	if len(ev) != n || ev[0].ID != "m0@example.org" || ev[n-1].ID != fmt.Sprintf("m%d@example.org", n-1) {
		t.Fatalf("after a pause got %d letters (first %q), want all %d oldest first", len(ev), ev[0].ID, n)
	}
}

func TestWatchRenumberedInboxWarnsInsteadOfJumpingSilently(t *testing.T) {
	fastWatch(t)
	f := newFake(t)
	in := f.instance("cx-uv")
	var w warnings
	in.Warn = w.warn
	r := newRecorder()
	stop := run(t, in, "", r)
	r.waitFor(t, func([]connectors.Event) bool { return r.cursor() != "" })
	stop()
	cur, _ := readCursor(r.cursor())
	cur.V++ // the server renumbered INBOX while the connection was away
	r2 := newRecorder()
	stop = run(t, in, cur.encode(), r2)
	deadline := time.Now().Add(3 * time.Second)
	for len(w.list()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	if len(w.list()) == 0 {
		t.Fatal("a renumbered INBOX said nothing to the person")
	}
}
