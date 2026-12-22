package dbblobs

import (
	"context"
	"encoding/base64"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const (
	firstPass  = 5 * time.Minute
	sweepEvery = time.Hour
	moveEvery  = 24 * time.Hour
	sweepShare = 1000
	pageRows   = 1000
)

// used says that the chat or the take a row belongs to is still there.
const used = `((kind = 'history' AND EXISTS (SELECT 1 FROM history_conversations c WHERE c.machine_id = db_blobs.scope AND c.conv_id = db_blobs.item))
	OR (kind = 'voice' AND EXISTS (SELECT 1 FROM voice_takes v WHERE v.user_id = db_blobs.scope AND v.id = db_blobs.item AND v.audio_blob = db_blobs.id)))`

// Mover moves one kind of values that are still in their rows: a whole pass, a little at a time (Step). It says how
// many it moved.
type Mover func(ctx context.Context) (int, error)

// Run removes the objects whose chat or take is gone, and, when moving is on, moves the values the rows still hold.
// One replica runs it (the leader).
func (b *Blobs) Run(ctx context.Context, movers ...Mover) {
	if b == nil {
		return
	}
	var moved time.Time
	for wait := firstPass; ; wait = sweepEvery {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		n, err := b.Sweep(ctx)
		if err != nil && ctx.Err() == nil {
			b.log.Warn("db blobs: objects of removed chats and recordings not removed", "removed", n, "error", err)
		} else if n > 0 {
			b.log.Info("db blobs: objects of removed chats and recordings removed", "objects", n)
		}
		if !b.move || (!moved.IsZero() && b.now().Sub(moved) < moveEvery) {
			continue
		}
		moved = b.now()
		for _, m := range append(movers, b.MoveVoice) {
			n, err := m(ctx)
			if err != nil && ctx.Err() == nil {
				moved = time.Time{} // the rest at the next pass
				b.log.Warn("db blobs: values not moved out of the database", "moved", n, "error", err)
			} else if n > 0 {
				b.log.Info("db blobs: values moved out of the database", "values", n)
			}
		}
	}
}

// Step is the pause between two steps of a background pass.
func (b *Blobs) Step(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(b.pause):
		return nil
	}
}

// Sweep marks the objects whose place is gone, takes the mark off those whose place is back, and removes the ones
// marked for orphanKept.
func (b *Blobs) Sweep(ctx context.Context) (int, error) {
	now := b.now()
	if _, err := b.db.Exec(ctx, `UPDATE db_blobs SET orphan_since = NULL WHERE orphan_since IS NOT NULL AND `+used); err != nil {
		return 0, err
	}
	if _, err := b.db.Exec(ctx, `UPDATE db_blobs SET orphan_since = ? WHERE orphan_since IS NULL AND NOT `+used, store.Ms(now)); err != nil {
		return 0, err
	}
	before := store.Ms(now.Add(-orphanKept))
	ids, err := b.list(ctx, `SELECT id FROM db_blobs WHERE orphan_since <= ? LIMIT ?`, before, sweepShare)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		gone := false
		err := b.db.Tx(ctx, func(s store.Store) error {
			res, err := s.Q().Exec(ctx, `DELETE FROM db_blobs WHERE id = ? AND orphan_since <= ? AND NOT `+used, id, before)
			if err != nil {
				return err
			}
			if c, _ := res.RowsAffected(); c == 0 {
				return nil
			}
			gone = true
			// Inside the transaction, so that an object the bucket did not remove keeps its row and is tried again.
			dctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			return b.bucket.Delete(dctx, id)
		})
		if err != nil {
			return n, err
		}
		if gone {
			n++
		}
		if err := b.Step(ctx); err != nil {
			return n, err
		}
	}
	return n, nil
}

func (b *Blobs) list(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := b.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// MoveVoice moves the audio the takes hold in their rows.
func (b *Blobs) MoveVoice(ctx context.Context) (int, error) {
	n := 0
	var user, id string
	for {
		type key struct{ user, id string }
		var page []key
		rows, err := b.db.Query(ctx, `SELECT user_id, id FROM voice_takes WHERE audio IS NOT NULL AND (user_id, id) > (?, ?) ORDER BY user_id, id LIMIT ?`, user, id, pageRows)
		if err != nil {
			return n, err
		}
		for rows.Next() {
			var k key
			if err := rows.Scan(&k.user, &k.id); err != nil {
				rows.Close()
				return n, err
			}
			page = append(page, k)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return n, err
		}
		if len(page) == 0 {
			return n, nil
		}
		for _, k := range page {
			user, id = k.user, k.id
			ok, err := b.moveTake(ctx, user, id)
			if err != nil {
				return n, err
			}
			if ok {
				n++
			}
			if err := b.Step(ctx); err != nil {
				return n, err
			}
		}
	}
}

func (b *Blobs) moveTake(ctx context.Context, user, id string) (bool, error) {
	list, err := b.list(ctx, `SELECT audio FROM voice_takes WHERE user_id = ? AND id = ? AND audio IS NOT NULL`, user, id)
	if err != nil || len(list) == 0 {
		return false, err
	}
	raw, err := base64.StdEncoding.DecodeString(list[0])
	if err != nil || len(raw) == 0 || len(raw) > MaxSize {
		return false, nil // not what the hub writes: it stays as it is
	}
	blob, err := b.Put(ctx, Voice, user, id, raw)
	if err != nil {
		return false, err
	}
	// Only the audio that was read: the person may have recorded over the take meanwhile.
	res, err := b.db.Exec(ctx, `UPDATE voice_takes SET audio = NULL, audio_blob = ? WHERE user_id = ? AND id = ? AND audio = ?`, blob, user, id, list[0])
	if err != nil {
		return false, err
	}
	c, err := res.RowsAffected()
	return c > 0, err
}
