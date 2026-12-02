package eventbus

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The rate of POST /events: a token bucket per token in the database, so every replica counts against the
// same bucket. A request takes as many events as it carries; the bucket fills at the token's rate up to its burst.
// The installation sets the default and the ceiling (HUB_EVENTS_EMIT_RATE, HUB_EVENTS_EMIT_MAX); a token may have its
// own limit within the ceiling, given when it is issued.

// EmitLimit is a rate of events: Rate a second, Burst at once.
type EmitLimit struct {
	Rate  int `json:"rate"`
	Burst int `json:"burst"`
}

// The installation's defaults when the configuration names none.
var (
	DefaultEmitLimit = EmitLimit{Rate: 100, Burst: 1000}
	DefaultEmitMax   = EmitLimit{Rate: 1000, Burst: 10000}
)

// SetEmitLimits sets the installation's default rate of a token and the ceiling a token's own rate may not pass.
// A zero field keeps the built-in value; a default above the ceiling is cut to it.
func (b *Bus) SetEmitLimits(def, max EmitLimit) {
	if max.Rate <= 0 {
		max.Rate = DefaultEmitMax.Rate
	}
	if max.Burst <= 0 {
		max.Burst = DefaultEmitMax.Burst
	}
	if def.Rate <= 0 {
		def.Rate = DefaultEmitLimit.Rate
	}
	if def.Burst <= 0 {
		def.Burst = DefaultEmitLimit.Burst
	}
	b.mu.Lock()
	b.emitDef, b.emitMax = clampLimit(def, max), max
	b.mu.Unlock()
}

func (b *Bus) emitLimits() (def, max EmitLimit) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	def, max = b.emitDef, b.emitMax
	if max.Rate == 0 {
		max = DefaultEmitMax
	}
	if def.Rate == 0 {
		def = DefaultEmitLimit
	}
	return def, max
}

func clampLimit(l, max EmitLimit) EmitLimit {
	l.Rate, l.Burst = min(l.Rate, max.Rate), min(l.Burst, max.Burst)
	if l.Burst < 1 {
		l.Burst = 1
	}
	return l
}

// effective is a token's limit: its own (rate, burst; 0 is the default), within the ceiling as it is now.
func (b *Bus) effective(rate, burst int64) EmitLimit {
	def, max := b.emitLimits()
	l := def
	if rate > 0 {
		l.Rate = int(rate)
	}
	if burst > 0 {
		l.Burst = int(burst)
	}
	return clampLimit(l, max)
}

// SetTokenLimit gives a token its own rate (zero fields: the default), cut to the ceiling, and fills its bucket.
// It gives the limit the token got.
func (b *Bus) SetTokenLimit(ctx context.Context, tokenID, owner string, l EmitLimit) (EmitLimit, error) {
	def, ceil := b.emitLimits()
	if l.Rate > 0 || l.Burst > 0 {
		if l.Rate <= 0 {
			l.Rate = def.Rate
		}
		if l.Burst <= 0 {
			l.Burst = max(l.Rate*10, def.Burst)
		}
		l = clampLimit(l, ceil)
	}
	eff := b.effective(int64(l.Rate), int64(l.Burst))
	_, err := b.db.Exec(ctx, `INSERT INTO bus_emit_limits (token_id, owner_id, rate, burst, level, at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (token_id) DO UPDATE SET rate = excluded.rate, burst = excluded.burst, level = excluded.level, at = excluded.at`,
		tokenID, owner, l.Rate, l.Burst, int64(eff.Burst)*1000, store.Ms(b.now()))
	return eff, err
}

// TokenLimit is a token's limit as it works now.
func (b *Bus) TokenLimit(ctx context.Context, tokenID string) (EmitLimit, error) {
	var rate, burst int64
	err := b.db.QueryRow(ctx, `SELECT rate, burst FROM bus_emit_limits WHERE token_id = ?`, tokenID).Scan(&rate, &burst)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return EmitLimit{}, err
	}
	return b.effective(rate, burst), nil
}

// take takes n events from a token's bucket. Not enough: ok false, and how long until there will be. n above the
// token's burst never fits: wait is 0 then.
func (b *Bus) takeEmit(ctx context.Context, tokenID, owner string, n int) (ok bool, wait time.Duration, lim EmitLimit, err error) {
	now := store.Ms(b.now())
	for range 3 {
		var rate, burst, level, at int64
		err = b.db.QueryRow(ctx, `SELECT rate, burst, level, at FROM bus_emit_limits WHERE token_id = ?`, tokenID).Scan(&rate, &burst, &level, &at)
		if errors.Is(err, sql.ErrNoRows) {
			// The first request of a token issued before its row was made: a full bucket of the default.
			lim = b.effective(0, 0)
			if n > lim.Burst {
				return false, 0, lim, nil
			}
			res, err := b.db.Exec(ctx, `INSERT INTO bus_emit_limits (token_id, owner_id, rate, burst, level, at) VALUES (?, ?, 0, 0, ?, ?)
				ON CONFLICT (token_id) DO NOTHING`, tokenID, owner, int64(lim.Burst-n)*1000, now)
			if err != nil {
				return false, 0, lim, err
			}
			if k, _ := res.RowsAffected(); k == 1 {
				return true, 0, lim, nil
			}
			continue // another replica made it: take from it
		}
		if err != nil {
			return false, 0, lim, err
		}
		lim = b.effective(rate, burst)
		if n > lim.Burst {
			return false, 0, lim, nil
		}
		r, c, cost := int64(lim.Rate), int64(lim.Burst)*1000, int64(n)*1000
		// One statement fills and takes, so two replicas never take the same events. The clocks of replicas may
		// differ a little: a bucket is never filled backwards.
		const fill = `(CASE WHEN level + (CASE WHEN ? > at THEN ? - at ELSE 0 END) * ? > ? THEN ? ELSE level + (CASE WHEN ? > at THEN ? - at ELSE 0 END) * ? END)`
		res, err := b.db.Exec(ctx, `UPDATE bus_emit_limits SET level = `+fill+` - ?, at = CASE WHEN ? > at THEN ? ELSE at END
			WHERE token_id = ? AND `+fill+` >= ?`,
			now, now, r, c, c, now, now, r, cost, now, now, tokenID,
			now, now, r, c, c, now, now, r, cost)
		if err != nil {
			return false, 0, lim, err
		}
		if k, _ := res.RowsAffected(); k == 1 {
			return true, 0, lim, nil
		}
		avail := min(c, level+max(0, now-at)*r)
		need := cost - avail
		if need <= 0 {
			continue // filled between the read and the take: try again
		}
		return false, time.Duration((need+r-1)/r) * time.Millisecond, lim, nil
	}
	return false, time.Second, lim, err
}
