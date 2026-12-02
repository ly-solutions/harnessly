package connectors

import (
	"context"
	"errors"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Sources that run until stopped on the managed path (HRN-1822 stage 5, docs/hub/sources.md «Долгоживущие источники»):
// a bot's long poll, IMAP IDLE, a folder. The watcher emits batches as it reads them; each batch becomes frames of the
// chain, as a poll's does, and the cursor on this disk still lives only in frames.
//
//   - cursor (IMAP by UID): emit returns when the frame is on disk; a new holder catches up from the hub's cursor.
//   - ack (a bot's getUpdates, whose next call acknowledges the offset): emit returns only when the hub answered ok or
//     duplicate to the frame, so Telegram is told «taken» only after the hub took it. Without the hub the watcher
//     stands; the binding unconfirmed for SelfStop stops it, and a new holder starts only after StartAfter — one
//     consumer of the token at a time.
//   - exclusive (an MTProto account, a folder): pinned to one machine by the hub; it waits for StartAfter and stops
//     unconfirmed for SelfStop as ack does, so a hand move never runs it twice.
//   - The beat names a watcher's liveness: Alive (the connection answers) is an attempt and a success, Tried (it does
//     not) an attempt only, so a watcher that hangs is told from a quiet mailbox and from a service that is down.

const (
	watchEvery   = 5 * time.Minute
	watchRestart = time.Minute
)

// errChainReset stops a watcher whose chain was reset under it (a conflict, a refused frame): it runs again from the
// state the chain has now.
var errChainReset = errors.New("the chain was reset: the watcher starts again from the hub's state")

// errNotConfirmed stops an ack watcher the hub has not confirmed for SelfStop.
var errNotConfirmed = errors.New("the hub has not confirmed the binding: the watcher waits")

func (src *msrc) alive(now time.Time) {
	src.mu.Lock()
	src.lastAttempt, src.lastOK, src.lastErr = now, now, ""
	src.mu.Unlock()
}

func (src *msrc) tried(now time.Time, err error) {
	src.mu.Lock()
	src.lastAttempt = now
	if err != nil {
		src.lastErr = sayOf(err)
	}
	src.mu.Unlock()
}

// confirmedFor says the hub confirmed the binding of c within SelfStop, and when the watcher may start (StartAfter).
func (m *Managed) confirmedFor(c *mconn) (fresh bool, startAt time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.b.StartAfter > 0 {
		startAt = time.UnixMilli(c.b.StartAfter)
	}
	return m.now().Sub(c.confirmed) < dur(m.SelfStop, hubproto.AckSelfStop), startAt
}

// waitAckTurn waits until an ack watcher may run: after StartAfter and with the binding confirmed. false when ctx ended.
func (m *Managed) waitAckTurn(ctx context.Context, c *mconn, src *msrc) bool {
	for {
		fresh, startAt := m.confirmedFor(c)
		now := m.now()
		if fresh && !now.Before(startAt) {
			return true
		}
		src.mu.Lock()
		src.lastAttempt = now // waiting for the hub is not a hang
		src.mu.Unlock()
		t := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
	}
}

// watchLoop runs a watcher until ctx ends, again after it stops: from the chain's tip, never from a cursor of its own.
func (m *Managed) watchLoop(ctx context.Context, c *mconn, src *msrc) {
	Trace.Add(src.conn, "source", TraceInfo, "managed watcher started", map[string]any{"source": src.id, "epoch": src.epoch, "class": src.class})
	for ctx.Err() == nil {
		if !m.waitSynced(ctx) {
			return
		}
		if src.class != hubproto.ClassCursor && !m.waitAckTurn(ctx, c, src) {
			return
		}
		select {
		case <-src.restart: // the chain's state is the start already
		default:
		}
		wctx, cancel := context.WithCancel(ctx)
		guard := make(chan struct{})
		go func() {
			// A reset of the chain, or an ack binding the hub stopped confirming, stops this run.
			t := time.NewTicker(250 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-guard:
					return
				case st := <-src.restart:
					src.restart <- st
					cancel()
					return
				case <-t.C:
					if src.class != hubproto.ClassCursor {
						if fresh, _ := m.confirmedFor(c); !fresh {
							Trace.Add(src.conn, "source", TraceWarn, errNotConfirmed.Error(), map[string]any{"source": src.id})
							cancel()
							return
						}
					}
				}
			}
		}()
		src.mu.Lock()
		cur, _ := src.ch.tip()
		gen := src.gen
		src.lastAttempt = m.now()
		src.polls++
		src.mu.Unlock()
		err := watchSafe(wctx, src.watcher, src.in, Cursor(cur), func(events []Event, next Cursor) error {
			return m.watchEmit(wctx, src, gen, events, next)
		})
		close(guard)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil && !errors.Is(err, errChainReset) && !errors.Is(err, context.Canceled) {
			src.tried(m.now(), err)
			Trace.Add(src.conn, "source", TraceError, "managed watcher stopped: "+sayOf(err), map[string]any{"source": src.id})
		}
		if errors.Is(err, errChainReset) || wctx.Err() != nil {
			continue // at once: a reset or a pause of the hub, not the service
		}
		t := time.NewTimer(dur(m.Restart, watchRestart))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// watchEmit keeps a watcher's batch as frames. A cursor watcher goes on when they are on disk; an ack watcher only when
// the hub took the last of them, so the acknowledgement its next read makes never runs ahead of the hub.
func (m *Managed) watchEmit(ctx context.Context, src *msrc, gen int, events []Event, next Cursor) error {
	src.mu.Lock()
	memo := src.memo
	src.mu.Unlock()
	if !m.appendFrames(ctx, src, gen, events, string(next), memo) {
		return ctx.Err()
	}
	src.mu.Lock()
	if src.gen != gen {
		src.mu.Unlock()
		return errChainReset
	}
	target := src.ch.Seq
	if n := len(src.ch.Frames); n > 0 {
		target = src.ch.Frames[n-1].BaseSeq + 1
	}
	src.mu.Unlock()
	src.alive(m.now())
	if src.class != hubproto.ClassAck {
		return nil
	}
	for {
		src.mu.Lock()
		switch {
		case src.gen != gen:
			src.mu.Unlock()
			return errChainReset
		case src.ch.Seq >= target:
			src.mu.Unlock()
			return nil
		}
		wait := src.space
		src.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait:
		}
	}
}

// memoOf gives the record of a connection the hub runs here (its first source's memo): a connection that came over from
// this machine keeps acting here (a bot's notices and the buttons of its offers), and its actions must read and write
// the record its source commits, not a stale copy of the machine's own path. A write goes into the chain at once (a
// frame without events folds into the last one not sent), so a restart does not lose it.
func (m *Managed) memoOf(connection string) (load, store func(v any) error, ok bool) {
	m.mu.Lock()
	c := m.conns[connection]
	var src *msrc
	if c != nil {
		for _, bs := range c.b.Sources {
			if s := c.srcs[bs.ID]; s != nil {
				src = s
				break
			}
		}
	}
	ctx := m.ctx
	m.mu.Unlock()
	if src == nil || ctx == nil {
		return nil, nil, false
	}
	store = func(v any) error {
		if err := src.in.Store(v); err != nil {
			return err
		}
		src.mu.Lock()
		gen, memo := src.gen, src.memo
		cur, _ := src.ch.tip()
		src.mu.Unlock()
		m.appendFrames(ctx, src, gen, nil, cur, memo)
		return nil
	}
	return src.in.Load, store, true
}
