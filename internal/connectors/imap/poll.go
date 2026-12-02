package imap

import (
	"context"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// Poll is one sign-in, the same catch-up by UID as a session of Watch does before its IDLE, and out (stage
// 3). Since stage 5 the managed path, like the machine's own, takes a Watcher before a Poller: a managed mailbox runs
// IDLE, its batches committed as frames; Poll stays for a server or a test that only polls.

// pollEveryManaged is how often a managed mailbox is read.
const pollEveryManaged = 2 * time.Minute

// Interval is how long the managed path waits between two reads of a mailbox.
func (mailConn) Interval(connectors.Instance) time.Duration { return pollEveryManaged }

// Poll reads what came since the cursor: new letters by UID, replies sent, waits overdue.
func (mailConn) Poll(ctx context.Context, in connectors.Instance, from connectors.Cursor) ([]connectors.Event, connectors.Cursor, error) {
	cfg, err := configOf(ctx, in)
	if err != nil {
		return nil, from, err
	}
	c, err := dialIMAP(ctx, cfg)
	if err != nil {
		return nil, from, err
	}
	defer func() { _ = c.Terminate() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Terminate() })
	defer stop()
	var events []connectors.Event
	next := from
	emit := func(evs []connectors.Event, cur connectors.Cursor) error {
		events = append(events, evs...)
		next = cur
		return nil
	}
	w := &watcher{c: c, cfg: cfg, emit: emit, in: in}
	cur, known := readCursor(from)
	w.cur = cur
	if !known {
		if err := w.learn(); err != nil {
			return nil, from, err
		}
		return nil, w.cur.encode(), nil
	}
	if err := w.check(); err != nil {
		if len(events) == 0 {
			return nil, from, err
		}
		// What was read before the error is kept: the cursor of its last batch.
		return events, next, nil
	}
	return events, w.cur.encode(), nil
}
