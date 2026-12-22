package dot

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// An outage of a watcher: the machine that holds its connection (or asks its model) does not answer. A restart, an update
// or a closed laptop is not a broken script, so no agent is asked to repair it. The event or the poll waits and is tried
// again with growing pauses. A failure that lasts shows as broken, and is still tried: the first answer mends it.

// watcherOutagePauses are the pauses between the tries; the last one repeats.
var watcherOutagePauses = []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

// watcherOutageLasts is how long an outage goes on before the watcher shows as broken.
const watcherOutageLasts = time.Hour

func watcherOutagePause(tries int) time.Duration {
	return watcherOutagePauses[min(max(tries, 1), len(watcherOutagePauses))-1]
}

// pollSlot is the slot of a failed poll and the one it moved on to; empty for an event.
type pollSlot struct{ at, next int64 }

// linkOutage marks an error of the link to a machine that is worth a second try.
func linkOutage(err error) error {
	var he *httpx.Error
	if errors.As(err, &he) {
		switch he.Code {
		case httpx.ErrMachineOffline.Code:
			return errors.Join(watchspec.ErrOffline, err)
		case httpx.ErrMachineTimeout.Code, "busy":
			return errors.Join(watchspec.ErrNoAnswer, err)
		}
	}
	return err
}

// waitOutage puts a watcher off when what failed is the machine and not the script. false: the script is broken, or a
// machine that is online has given no answer for too long, which the script's own call may cause.
func (s *Service) waitOutage(ctx context.Context, r watcherRow, scriptErr *watchspec.ScriptError, poll pollSlot) (bool, error) {
	offline := errors.Is(scriptErr, watchspec.ErrOffline)
	if !offline && !errors.Is(scriptErr, watchspec.ErrNoAnswer) && !errors.Is(scriptErr, context.DeadlineExceeded) {
		return false, nil
	}
	now := store.Ms(s.d.Now())
	since, tries := r.outageAt, r.outageTries+1
	if since == 0 {
		since = now
	}
	lasts := now-since >= watcherOutageLasts.Milliseconds()
	if lasts && !offline {
		return false, nil
	}
	brokenAt, brokenError := r.brokenAt, ""
	if lasts {
		brokenError = clip(scriptErr.Error(), 1000)
		if brokenAt == 0 {
			brokenAt = now
		}
	}
	return true, s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		if _, err := q.Exec(ctx, `UPDATE dot_watchers SET outage_at = ?, outage_tries = ?, throttled_until = ?, broken_at = ?,
			broken_error = ?, updated_at = ? WHERE item_id = ?`, since, tries, now+watcherOutagePause(tries).Milliseconds(),
			brokenAt, brokenError, now, r.id); err != nil {
			return err
		}
		if poll.next > 0 {
			// The slot is given back, so a daily poll is not lost and the ones after it keep their time.
			if _, err := q.Exec(ctx, `UPDATE dot_watchers SET next_poll_at = ? WHERE item_id = ? AND next_poll_at = ?`,
				poll.at, r.id, poll.next); err != nil {
				return err
			}
		}
		if !lasts || r.brokenAt > 0 {
			return nil
		}
		detail, _ := json.Marshal(map[string]any{"error": scriptErr, "since": since, "tries": tries})
		_, err := q.Exec(ctx, `INSERT INTO dot_watcher_firings (id, item_id, key, seq, kind, outcome, reason, detail, created_at)
			VALUES (?, ?, ?, 0, 'outage', ?, ?, ?, ?) ON CONFLICT DO NOTHING`, newID("wf"), r.id,
			"outage:"+strconv.FormatInt(since, 10), watchspec.OutcomeOutage, clip(brokenError, 500), string(detail), now)
		return err
	})
}

// endOutage forgets an outage at the first answer: a watcher that showed as broken for it works again.
func (s *Service) endOutage(ctx context.Context, r watcherRow) error {
	if r.outageAt == 0 {
		return nil
	}
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_watchers SET outage_at = 0, outage_tries = 0, broken_at = 0, broken_error = '', updated_at = ?
		WHERE item_id = ? AND outage_at > 0`, store.Ms(s.d.Now()), r.id)
	return err
}
