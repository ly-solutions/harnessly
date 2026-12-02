package eventbus

import (
	"context"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// AppendTx journals a batch inside the caller's transaction (a commit of a managed source): q is the
// transaction, run by the caller with store.TxRetry. It is AppendBatch without a transaction of its own — the same
// path (appendIn): bus_seq first, for the whole batch, then the dedup under its lock, so it locks in the same order as
// Append and two writers of one fingerprint see each other. Each event has its own outcome; a duplicate's Event is the
// one given (its Seq the journal's), not read back. The caller tells the bus when its transaction committed
// (Committed).
func (b *Bus) AppendTx(ctx context.Context, q store.Q, events []Event) ([]Outcome, error) {
	now := b.now()
	out := make([]Outcome, len(events))
	valid := 0
	for i, e := range events {
		n, err := e.normalize(now)
		if err != nil {
			out[i] = Outcome{Event: e, State: StateInvalid, Err: err}
			continue
		}
		out[i] = Outcome{Event: n}
		valid++
	}
	if valid == 0 {
		return out, nil
	}
	if err := b.appendIn(ctx, q, out, valid, now); err != nil {
		return nil, err
	}
	return out, nil
}

// Committed is told after a transaction that ran AppendTx committed with at least one event journaled: the
// dispatcher and the followers wake, as after AppendBatch.
func (b *Bus) Committed() {
	b.Wake()
	b.grown()
}
