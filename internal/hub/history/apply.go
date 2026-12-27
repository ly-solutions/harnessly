// Package history keeps the person's chats in the hub (docs/hub/history.md): the chat list and every chat's
// feed, written from the frames a machine's agent sends of its runtime's conversation channels (`convs`, `conv:<id>`)
// and read by the chat's owner while the machine is on or off. The model is a closed cluster's copy of the chats: a
// channel's events carry a seq of the runtime's epoch and a cursor says how far each channel is applied; a backfill
// (the chat list, pages of turns) carries no seq and is applied by the stable ids; every chat has a cursor of its own
// that says how far its pages were walked, so a chat ends up whole even when walks are cut short.
package history

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dbblobs"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Owner is the machine a frame came from and the person its chats belong to: the machine's own, never anything a
// frame says.
type Owner struct {
	MachineID string
	UserID    string
}

var convID = regexp.MustCompile(`^tab-[A-Za-z0-9_-]{1,200}$`)

// convOf is the chat of a `conv:<id>` channel; "" for any other.
func convOf(ch string) string {
	id, ok := strings.CutPrefix(ch, "conv:")
	if !ok || !convID.MatchString(id) {
		return ""
	}
	return id
}

// replicated: the channels the history is made of.
func replicated(ch string) bool { return ch == "convs" || convOf(ch) != "" }

// ErrBadFrame is a frame that names no chat channel or carries too many events.
var ErrBadFrame = errors.New("history: bad frame")

// FrameResult is what an applied frame of live events tells the agent (hubproto.HistoryAck).
type FrameResult struct {
	AckSeq  int64
	Epoch   string
	Applied int
	Gap     bool
}

// ord is the order entries first arrived in, to tell apart entries of one turn that share a millisecond.
var ordClock atomic.Int64

func nextOrd() int64 {
	now := time.Now().UnixNano()
	for {
		last := ordClock.Load()
		next := max(now, last+1)
		if ordClock.CompareAndSwap(last, next) {
			return next
		}
	}
}

type obj = map[string]json.RawMessage

func str(raw json.RawMessage) (string, bool) {
	var s string
	if raw == nil || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

func num(raw json.RawMessage) (int64, bool) {
	var f float64
	// Unmarshalling JSON null into a float succeeds with zero. A live turn's
	// endedAt:null must remain SQL NULL so that its step counts can advance.
	if raw == nil || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &f) != nil {
		return 0, false
	}
	return int64(f), true
}

func nullNum(raw json.RawMessage) any {
	if n, ok := num(raw); ok {
		return n
	}
	return nil
}

func object(raw json.RawMessage) (obj, bool) {
	var o obj
	if raw == nil || json.Unmarshal(raw, &o) != nil || o == nil {
		return nil, false
	}
	return o, true
}

// ApplyFrame applies a frame of live events of one channel. The cursor says how far the channel is applied: a frame is
// cut to what comes after it, and a frame that starts later than the cursor is not applied at all (Gap) — the agent
// resends from AckSeq+1. A new epoch (the runtime restarted) starts a new count; Reset is a new baseline.
func ApplyFrame(ctx context.Context, db *store.DB, o Owner, f hubproto.HistoryEvents, now time.Time) (FrameResult, error) {
	return applyFrame(ctx, db, nil, o, f, now)
}

func applyFrame(ctx context.Context, db *store.DB, blobs *dbblobs.Blobs, o Owner, f hubproto.HistoryEvents, now time.Time) (FrameResult, error) {
	if !replicated(f.Ch) || f.Epoch == "" || f.FromSeq < 1 || len(f.Events) > hubproto.HistoryFrameMax {
		return FrameResult{}, ErrBadFrame
	}
	// Nothing is stored with a secret in it: the gateway's rules, before the transaction (redact.go).
	f.Events = moveEventPictures(ctx, blobs, o, f.Ch, redactEvents(f.Events))
	var res FrameResult
	// Two links of one machine (the old one ending, the new one started) may bring frames of one channel at once: the
	// cursor moves only from what this transaction read, and the one that lost runs again from its read.
	err := db.TxRetry(ctx, func(s store.Store) error {
		res = FrameResult{}
		q := s.Q()
		cur, stored, err := s.HistoryCursorOf(ctx, o.MachineID, f.Ch)
		if err != nil {
			return err
		}
		epoch, seq := cur.Epoch, cur.Seq
		last := f.FromSeq + int64(len(f.Events)) - 1
		continues := stored && epoch == f.Epoch
		from := f.FromSeq
		if continues && !f.Reset {
			if f.FromSeq > seq+1 {
				res = FrameResult{AckSeq: seq, Epoch: epoch, Gap: true}
				return nil
			}
			if last <= seq {
				res = FrameResult{AckSeq: seq, Epoch: epoch}
				return nil
			}
			from = seq + 1
		}
		for n := from; n <= last; n++ {
			// A transport baseline may replay an older window over a newer
			// feed. It can supply records, but absence there proves no rewind.
			if err := applyEvent(ctx, q, o, f.Ch, f.Events[n-f.FromSeq], n, now, !f.Reset); err != nil {
				return err
			}
			res.Applied++
		}
		if last >= f.FromSeq {
			var read *store.HistoryCursor
			if stored {
				read = &cur
			}
			if to := (store.HistoryCursor{Epoch: f.Epoch, Seq: last}); !stored || to != cur {
				if err := s.MoveHistoryCursor(ctx, o.MachineID, f.Ch, read, to, now); err != nil {
					return err
				}
			}
		}
		res.AckSeq, res.Epoch = last, f.Epoch
		if continues && !f.Reset {
			res.AckSeq = max(last, seq)
		}
		return nil
	})
	return res, err
}

// ApplyBackfill applies events made from what the machine holds now; they carry no seq and change no channel cursor.
func ApplyBackfill(ctx context.Context, db *store.DB, o Owner, f hubproto.HistoryBackfill, now time.Time) error {
	return applyBackfill(ctx, db, nil, o, f, now)
}

func applyBackfill(ctx context.Context, db *store.DB, blobs *dbblobs.Blobs, o Owner, f hubproto.HistoryBackfill, now time.Time) error {
	if !replicated(f.Ch) || len(f.Events) > hubproto.HistoryFrameMax {
		return ErrBadFrame
	}
	f.Events = moveEventPictures(ctx, blobs, o, f.Ch, redactEvents(f.Events))
	return db.TxRetry(ctx, func(s store.Store) error {
		for _, ev := range f.Events {
			if err := applyEvent(ctx, s.Q(), o, f.Ch, ev, 0, now, false); err != nil {
				return err
			}
		}
		return nil
	})
}

func applyEvent(ctx context.Context, q store.Q, o Owner, ch string, raw json.RawMessage, seq int64, now time.Time, live bool) error {
	e, ok := object(raw)
	if !ok {
		return nil
	}
	kind, _ := str(e["type"])
	if ch == "convs" {
		switch kind {
		case "conversation_upsert":
			return upsertConversation(ctx, q, o, e["conv"], seq, now)
		case "conversation_state", "conversation_seen":
			return changeConversation(ctx, q, o, kind, e, seq, now)
		case "conversation_removed":
			id, _ := str(e["id"])
			_, err := q.Exec(ctx, `UPDATE history_conversations SET deleted_at = ?, seq = ?, updated_at = ?
				WHERE machine_id = ? AND conv_id = ? AND owner_id = ? AND deleted_at IS NULL`,
				store.Ms(now), seq, store.Ms(now), o.MachineID, id, o.UserID)
			return err
		}
		return nil // projects, favorites and drafts are not part of the history
	}
	if conv := convOf(ch); conv != "" {
		return applyConvEvent(ctx, q, o, conv, kind, e, now, live && seq > 0)
	}
	return nil
}

// ensure makes the row of a chat a frame names, a stub when only its turns have arrived; false: the chat is somebody
// else's (never written to).
func ensure(ctx context.Context, q store.Q, o Owner, conv string, now time.Time) (bool, error) {
	if _, err := q.Exec(ctx, `INSERT INTO history_conversations (machine_id, conv_id, owner_id, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (machine_id, conv_id) DO NOTHING`, o.MachineID, conv, o.UserID, store.Ms(now)); err != nil {
		return false, err
	}
	var owner string
	if err := q.QueryRow(ctx, `SELECT owner_id FROM history_conversations WHERE machine_id = ? AND conv_id = ?`, o.MachineID, conv).Scan(&owner); err != nil {
		return false, err
	}
	return owner == o.UserID, nil
}

func upsertConversation(ctx context.Context, q store.Q, o Owner, raw json.RawMessage, seq int64, now time.Time) error {
	c, ok := object(raw)
	if !ok {
		return nil
	}
	id, _ := str(c["id"])
	rev, hasRev := num(c["rev"])
	if !convID.MatchString(id) || !hasRev {
		return nil
	}
	if mine, err := ensure(ctx, q, o, id, now); err != nil || !mine {
		return err
	}
	parent := parentOf(raw)
	var record, hadParent *string
	var have int64
	var deleted *int64
	if err := q.QueryRow(ctx, `SELECT record, rev, parent_id, deleted_at FROM history_conversations WHERE machine_id = ? AND conv_id = ?`,
		o.MachineID, id).Scan(&record, &have, &hadParent, &deleted); err != nil {
		return err
	}
	if record != nil && have > rev {
		return nil
	}
	if record != nil && have == rev {
		previous := json.RawMessage(*record)
		// Keep the fast path for identical copies. A live read mark can beat
		// a full record at this same revision. SeenCmd only advances it within
		// a revision. A newer revision remains authoritative, even if lower.
		unchanged := deleted == nil && hadParent != nil && *hadParent == parent
		if unchanged && sameJSON(previous, raw) {
			return nil
		}
		if stored, ok := object(previous); ok && newerMark(stored, c) {
			c["seenAt"] = stored["seenAt"]
			merged, err := json.Marshal(c)
			if err != nil {
				return err
			}
			raw = merged
			if unchanged && sameJSON(previous, raw) {
				return nil
			}
		}
	}
	// Match the exact version we merged with, including an empty placeholder
	// from a feed arriving before the list. TxRetry re-reads on a lost race.
	match := "record IS NULL"
	args := []any{string(raw), rev, seq, nullNum(c["lastPromptAt"]), nullNum(c["lastActivityAt"]), parent, store.Ms(now),
		o.MachineID, id, o.UserID, have}
	if record != nil {
		match = "record = ?"
		args = append(args, *record)
	}
	res, err := q.Exec(ctx, `UPDATE history_conversations SET record = ?, rev = ?, seq = ?, last_prompt_ms = ?, last_activity_ms = ?,
		parent_id = ?, deleted_at = NULL, updated_at = ?
		WHERE machine_id = ? AND conv_id = ? AND owner_id = ? AND rev = ? AND `+match, args...)
	return checkConversationWrite(res, err)
}

// Only compare marks from the same revision. Missing and null are common
// in records from older machines.
func newerMark(stored, incoming obj) bool {
	have, ok := num(stored["seenAt"])
	if !ok {
		return false
	}
	next, present := num(incoming["seenAt"])
	return !present || next < have
}

// changeConversation follows a chat's state and seen mark into its stored record.
func changeConversation(ctx context.Context, q store.Q, o Owner, kind string, e obj, seq int64, now time.Time) error {
	id, _ := str(e["id"])
	rev, ok := num(e["rev"])
	if !ok || !convID.MatchString(id) {
		return nil
	}
	field, value := "state", e["state"]
	if kind == "conversation_seen" {
		field, value = "seenAt", e["seenAt"]
		if _, ok := num(value); !ok {
			return nil
		}
	} else if _, ok := object(value); !ok {
		return nil
	}
	var record *string
	var have int64
	err := q.QueryRow(ctx, `SELECT record, rev FROM history_conversations WHERE machine_id = ? AND conv_id = ? AND owner_id = ?`,
		o.MachineID, id, o.UserID).Scan(&record, &have)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if record == nil || have > rev {
		return nil
	}
	c, ok := object(json.RawMessage(*record))
	if !ok {
		return nil
	}
	if have == rev && sameJSON(c[field], value) {
		return nil
	}
	if have == rev && kind == "conversation_seen" && newerMark(c, e) {
		return nil
	}
	c[field] = value
	c["rev"], _ = json.Marshal(rev)
	out, err := json.Marshal(c)
	if err != nil {
		return err
	}
	// A backfill or a second link can update the other field even at the
	// same revision. Merge again on the current document before acking.
	res, err := q.Exec(ctx, `UPDATE history_conversations SET record = ?, rev = ?, seq = ?, updated_at = ?
		WHERE machine_id = ? AND conv_id = ? AND owner_id = ? AND rev = ? AND record = ?`,
		string(out), rev, seq, store.Ms(now), o.MachineID, id, o.UserID, have, *record)
	return checkConversationWrite(res, err)
}

func checkConversationWrite(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return store.ErrConflict
	}
	return err
}

var convKinds = map[string]bool{
	"turn_started": true, "turn_finished": true, "turn_failed": true, "step": true, "entry_update": true,
	"entry_replace": true, "compaction": true, "feed_reset": true,
}

// applyConvEvent is one event of a `conv:<id>` channel. Only what the history is made of is stored; the live parts
// (queue, gates, the agent's `now`) stay on the machine.
func applyConvEvent(ctx context.Context, q store.Q, o Owner, conv, kind string, e obj, now time.Time, live bool) error {
	if !convKinds[kind] {
		return nil
	}
	if mine, err := ensure(ctx, q, o, conv, now); err != nil || !mine {
		return err
	}
	switch kind {
	case "turn_started", "turn_finished", "turn_failed":
		return storeTurn(ctx, q, o, conv, e["turn"])
	case "step", "entry_update", "compaction":
		if err := storeEntries(ctx, q, o, conv, e["entry"]); err != nil {
			return err
		}
		counts, _ := object(e["counts"])
		entry, _ := object(e["entry"])
		turn, _ := str(entry["turnId"])
		tools, okT := num(counts["toolCount"])
		steps, okS := num(counts["stepCount"])
		if turn == "" || !okT || !okS {
			return nil
		}
		return bumpCounts(ctx, q, o, conv, turn, tools, steps)
	case "entry_replace":
		entry, _ := object(e["entry"])
		newID, _ := str(entry["id"])
		if oldID, ok := str(e["oldId"]); ok && oldID != "" && oldID != newID {
			if _, err := q.Exec(ctx, `DELETE FROM history_entries WHERE machine_id = ? AND conv_id = ? AND entry_id = ?`, o.MachineID, conv, oldID); err != nil {
				return err
			}
		}
		return storeEntries(ctx, q, o, conv, e["entry"])
	case "feed_reset":
		var turns, entries []json.RawMessage
		_ = json.Unmarshal(e["turns"], &turns)
		_ = json.Unmarshal(e["entries"], &entries)
		for _, t := range turns {
			err := storePageTurn(ctx, q, o, conv, t, live)
			if errors.Is(err, errRewoundPage) {
				// The walk read the former branch. Do not mix its loose
				// entries into the replacement or move that branch's cursor.
				return nil
			}
			if err != nil {
				return err
			}
		}
		if err := storeEntries(ctx, q, o, conv, entries...); err != nil {
			return err
		}
		if live && e["history"] == nil && turns != nil && entries != nil {
			if err := replaceWindow(ctx, q, o, conv, turns, entries, e["beforeTurnId"]); err != nil {
				return err
			}
		}
		return moveCursor(ctx, q, o, conv, e)
	}
	return nil
}

// A live feed_reset from switchTranscript replaces the window returned by
// Feed.page and FitConv. Folded steps can be absent, but loose entries in
// that window are always included. Incomplete payloads are additive only.
func replaceWindow(ctx context.Context, q store.Q, o Owner, conv string, turns, entries []json.RawMessage, cursor json.RawMessage) error {
	var before *string
	if json.Unmarshal(cursor, &before) != nil || before != nil && (*before == "" || len(turns) == 0) {
		return nil
	}
	var first, last int64
	newest := ""
	in := make(map[string]bool, len(turns))
	args := []any{"", o.MachineID, conv}
	for i, raw := range turns {
		var t struct {
			ID      string `json:"id"`
			Started *int64 `json:"startedAt"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(raw, &t) != nil || t.ID == "" || in[t.ID] || t.Started == nil || t.Status == "" {
			return nil
		}
		if i == 0 {
			if before != nil && *before != t.ID {
				return nil
			}
			first = *t.Started
		} else if *t.Started < last {
			return nil
		}
		newest, last = t.ID, *t.Started
		in[t.ID] = true
		args = append(args, t.ID)
	}
	keep := make(map[string]bool)
	for _, raw := range entries {
		var e struct {
			ID   string  `json:"id"`
			Turn *string `json:"turnId"`
			At   *int64  `json:"at"`
			Kind string  `json:"t"`
		}
		if json.Unmarshal(raw, &e) != nil || e.ID == "" || e.At == nil || e.Kind == "" {
			return nil
		}
		if e.Turn == nil || *e.Turn == "" {
			keep[e.ID] = true
		} else if !in[*e.Turn] {
			return nil // a page of one turn's steps or a transported output
		}
	}
	args[0] = newest
	// Retain the old turns for undo. At a partial boundary
	// timestamps alone cannot place a missing row on either side of it.
	bounds := ""
	if len(in) > 0 {
		bounds = ` AND turn_id NOT IN (` + placeholders(len(in)) + `)`
		if before != nil {
			bounds += ` AND started_ms > ?`
		} else {
			bounds += ` AND started_ms >= ?`
		}
		args = append(args, first)
	}
	if _, err := q.Exec(ctx, `UPDATE history_turns SET left_after = ? WHERE machine_id = ? AND conv_id = ? AND left_after IS NULL`+bounds, args...); err != nil {
		return err
	}
	if before == nil {
		first = math.MinInt64
	}
	return removeReplacedLoose(ctx, q, o, conv, first, keep)
}

// Select only loose rows of the replaced window. Delete specific versions
// in bounded groups, never the chat's entries or a turn's folded steps.
func removeReplacedLoose(ctx context.Context, q store.Q, o Owner, conv string, after int64, keep map[string]bool) error {
	const scope = `machine_id = ? AND conv_id = ? AND (turn_id IS NULL OR turn_id = '') AND at_ms > ?`
	rows, err := q.Query(ctx, `SELECT entry_id, ord, rev FROM history_entries WHERE `+scope, o.MachineID, conv, after)
	if err != nil {
		return err
	}
	type version struct {
		id       string
		ord, rev int64
	}
	var gone []version
	for rows.Next() {
		var v version
		if err := rows.Scan(&v.id, &v.ord, &v.rev); err != nil {
			rows.Close()
			return err
		}
		if !keep[v.id] {
			gone = append(gone, v)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for batch := range slices.Chunk(gone, 100) {
		args := []any{o.MachineID, conv, after}
		for _, v := range batch {
			args = append(args, v.id, v.ord, v.rev)
		}
		const row = `(?, CAST(? AS BIGINT), CAST(? AS BIGINT)),`
		if _, err := q.Exec(ctx, `DELETE FROM history_entries WHERE `+scope+
			` AND (entry_id, ord, rev) IN (VALUES `+strings.TrimSuffix(strings.Repeat(row, len(batch)), ",")+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}

// storeTurn upserts a turn; a turn that has ended is not made running again by a late copy of an earlier state of it.
func storeTurn(ctx context.Context, q store.Q, o Owner, conv string, raw json.RawMessage) error {
	return storePageTurn(ctx, q, o, conv, raw, true)
}

func storePageTurn(ctx context.Context, q store.Q, o Owner, conv string, raw json.RawMessage, live bool) error {
	t, ok := object(raw)
	if !ok {
		return nil
	}
	id, _ := str(t["id"])
	started, okS := num(t["startedAt"])
	status, _ := str(t["status"])
	if id == "" || !okS || status == "" {
		return nil
	}
	ended := nullNum(t["endedAt"])
	same, err := sameTurn(ctx, q, o, conv, id, started, ended, status, raw, live)
	if err != nil || same {
		return err
	}
	_, err = q.Exec(ctx, `INSERT INTO history_turns (machine_id, conv_id, turn_id, started_ms, ended_ms, status, body) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (machine_id, conv_id, turn_id) DO UPDATE SET started_ms = excluded.started_ms, ended_ms = excluded.ended_ms,
			status = excluded.status, body = excluded.body, left_after = NULL
		WHERE history_turns.ended_ms IS NULL OR excluded.ended_ms IS NOT NULL
			OR (history_turns.ended_ms = 0 AND history_turns.status = 'live')`,
		o.MachineID, conv, id, started, ended, status, string(raw))
	return err
}

// sameJSON says whether two objects say the same: a body the hub wrote again itself (a count followed, an output
// kept) has its keys in another order than the machine sends them in.
//
// Every write of the history asks first whether the row already says it. A machine that connects again (each deploy of
// the hub makes all of them do it) sends what it sent before, and Postgres writes a whole new row, body included, for
// an update that changes nothing. The question is a read of its own and not a condition of the upsert, because ON
// CONFLICT DO UPDATE locks the row, which is a write too, before it looks at its WHERE.
func sameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	x, okX := object(a)
	y, okY := object(b)
	if !okX || !okY || len(x) != len(y) {
		return false
	}
	p, errP := json.Marshal(x)
	q, errQ := json.Marshal(y)
	return errP == nil && errQ == nil && bytes.Equal(p, q)
}

// sameTurn: the stored turn says this already, or it has ended and this is an earlier state of it.
func sameTurn(ctx context.Context, q store.Q, o Owner, conv, id string, started int64, ended any, status string, raw json.RawMessage, live bool) (bool, error) {
	var haveStarted int64
	var haveEnded sql.NullInt64
	var haveStatus, body string
	var left *string
	err := q.QueryRow(ctx, `SELECT started_ms, ended_ms, status, body, left_after FROM history_turns WHERE machine_id = ? AND conv_id = ? AND turn_id = ?`,
		o.MachineID, conv, id).Scan(&haveStarted, &haveEnded, &haveStatus, &body, &left)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if left != nil && !live {
		if err := checkRewind(ctx, q, o, conv, *left); err != nil {
			return false, err
		}
	}
	at, isEnded := ended.(int64)
	// Older hubs stored zero for endedAt:null. Only live rows can be repaired by a live replay.
	if haveEnded.Valid && !isEnded && !(haveEnded.Int64 == 0 && haveStatus == "live") {
		return true, nil
	}
	return left == nil && haveStarted == started && haveEnded == sql.NullInt64{Int64: at, Valid: isEnded} && haveStatus == status &&
		sameJSON(json.RawMessage(body), raw), nil
}

var errRewoundPage = errors.New("history: backfill predates the current rewind")

// Only a backfill that would revive a hidden turn needs this extra read.
// Undo may have reached the list before the feed (or during a disconnect).
// Once the mark is gone the walk must be allowed to restore older pages too.
func checkRewind(ctx context.Context, q store.Q, o Owner, conv, after string) error {
	var raw []byte
	if err := q.QueryRow(ctx, `SELECT record FROM history_conversations WHERE machine_id = ? AND conv_id = ? AND owner_id = ?`,
		o.MachineID, conv, o.UserID).Scan(&raw); err != nil {
		return err
	}
	var rec struct {
		Rewinds []struct {
			After string `json:"afterTurnId"`
		} `json:"rewinds"`
	}
	if json.Unmarshal(raw, &rec) == nil {
		for _, mark := range rec.Rewinds {
			if mark.After == after {
				return errRewoundPage
			}
		}
	}
	return nil
}

type entryWrite struct {
	id, kind, body string
	turn           *string
	at, rev        int64
}

// storeEntries applies a page in wire order. Each batch has distinct ids: a second copy
// must see the first one's revision and any longer tool output. Bound both the argument
// count (9 per insert) and the body bytes, letting a single large attachment stand alone.
func storeEntries(ctx context.Context, q store.Q, o Owner, conv string, entries ...json.RawMessage) error {
	const maxRows, maxBytes = 100, 256 << 10
	batch := make([]entryWrite, 0, min(len(entries), maxRows))
	seen := make(map[string]bool, cap(batch))
	size := 0
	flush := func() error {
		err := writeEntries(ctx, q, o, conv, batch)
		clear(seen)
		clear(batch)
		batch, size = batch[:0], 0
		return err
	}
	for _, raw := range entries {
		x, ok := object(raw)
		if !ok {
			continue
		}
		id, _ := str(x["id"])
		at, okA := num(x["at"])
		kind, _ := str(x["t"])
		if id == "" || !okA || kind == "" {
			continue
		}
		if seen[id] || len(batch) == maxRows {
			if err := flush(); err != nil {
				return err
			}
		}
		rev, _ := num(x["rev"])
		raw, err := keepLonger(ctx, q, o, conv, id, rev, x, raw)
		if err != nil {
			return err
		}
		// keepLonger may have restored a much larger body than the one on the wire.
		if len(batch) != 0 && size+len(raw) > maxBytes {
			if err := flush(); err != nil {
				return err
			}
		}
		e := entryWrite{id: id, kind: kind, at: at, rev: rev, body: string(raw)}
		// A loose entry is sent with turnId:null. JSON null unmarshals into
		// a string without an error, but an empty string is not a turn ID.
		if turn, ok := str(x["turnId"]); ok && turn != "" {
			e.turn = &turn
		}
		batch = append(batch, e)
		seen[id] = true
		size += len(raw)
	}
	return flush()
}

// writeEntries compares bodies in the database, so even a replay of a page with
// pictures sends only ids back. Keep the read separate from the upsert (see sameJSON).
func writeEntries(ctx context.Context, q store.Q, o Owner, conv string, batch []entryWrite) error {
	if len(batch) == 0 {
		return nil
	}
	if len(batch) == 1 {
		// The common live step needs only a point lookup.
		e := batch[0]
		var one int
		err := q.QueryRow(ctx, `SELECT 1 FROM history_entries WHERE machine_id = ? AND conv_id = ? AND entry_id = ?
			AND (rev > ? OR (rev = ? AND at_ms = ? AND kind = ? AND COALESCE(turn_id, '') = COALESCE(?, '') AND body = ?))`,
			o.MachineID, conv, e.id, e.rev, e.rev, e.at, e.kind, e.turn, e.body).Scan(&one)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	} else {
		// Cast numbers explicitly: a VALUES column of untyped parameters is text on Postgres.
		const row = `(?, CAST(? AS BIGINT), CAST(? AS BIGINT), ?, ?, ?),`
		args := make([]any, 0, len(batch)*6+2)
		for _, e := range batch {
			args = append(args, e.id, e.rev, e.at, e.kind, e.turn, e.body)
		}
		rows, err := q.Query(ctx, `WITH incoming (id, rev, at_ms, kind, turn_id, body) AS (VALUES `+
			strings.TrimSuffix(strings.Repeat(row, len(batch)), ",")+`)
			SELECT i.id FROM incoming i WHERE EXISTS (
				SELECT 1 FROM history_entries h WHERE h.machine_id = ? AND h.conv_id = ? AND h.entry_id = i.id
				AND (h.rev > i.rev OR (h.rev = i.rev AND h.at_ms = i.at_ms AND h.kind = i.kind
					AND COALESCE(h.turn_id, '') = COALESCE(i.turn_id, '') AND h.body = i.body)))`,
			append(args, o.MachineID, conv)...)
		if err != nil {
			return err
		}
		skip := make(map[string]bool, len(batch))
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			skip[id] = true
		}
		if err := rows.Err(); err != nil {
			return err
		}
		batch = slices.DeleteFunc(batch, func(e entryWrite) bool { return skip[e.id] })
		if len(batch) == 0 {
			return nil
		}
	}
	args := make([]any, 0, len(batch)*9)
	for _, e := range batch {
		args = append(args, o.MachineID, conv, e.id, e.turn, e.at, e.rev, e.kind, nextOrd(), e.body)
	}
	const row = `(?, ?, ?, ?, ?, ?, ?, ?, ?),`
	_, err := q.Exec(ctx, `INSERT INTO history_entries (machine_id, conv_id, entry_id, turn_id, at_ms, rev, kind, ord, body) VALUES `+
		strings.TrimSuffix(strings.Repeat(row, len(batch)), ",")+`
		ON CONFLICT (machine_id, conv_id, entry_id) DO UPDATE SET turn_id = excluded.turn_id, at_ms = excluded.at_ms, rev = excluded.rev,
			kind = excluded.kind, body = excluded.body
		WHERE history_entries.rev <= excluded.rev`, args...)
	return err
}

// bumpCounts follows the tool and step counts of a running turn into its stored body.
func bumpCounts(ctx context.Context, q store.Q, o Owner, conv, turn string, tools, steps int64) error {
	var body string
	err := q.QueryRow(ctx, `SELECT body FROM history_turns WHERE machine_id = ? AND conv_id = ? AND turn_id = ? AND ended_ms IS NULL`,
		o.MachineID, conv, turn).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // no running turn of that id: nothing to follow
	}
	if err != nil {
		return err
	}
	t, ok := object(json.RawMessage(body))
	if !ok {
		return nil
	}
	haveTools, okT := num(t["toolCount"])
	haveSteps, okS := num(t["stepCount"])
	if okT && okS && haveTools == tools && haveSteps == steps {
		return nil
	}
	t["toolCount"], _ = json.Marshal(tools)
	t["stepCount"], _ = json.Marshal(steps)
	out, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE history_turns SET body = ? WHERE machine_id = ? AND conv_id = ? AND turn_id = ? AND ended_ms IS NULL`,
		string(out), o.MachineID, conv, turn)
	return err
}

// moveCursor: a page of an agent's walk through a chat says where it was read from (`history.from`, "" for the newest
// page). When that is where the chat's walk stands, the walk moves to the page's `beforeTurnId`, and a page with none is
// the chat's first, so the chat is held whole. A page read from anywhere else moves nothing.
func moveCursor(ctx context.Context, q store.Q, o Owner, conv string, e obj) error {
	mark, ok := object(e["history"])
	if !ok {
		return nil
	}
	from, ok := str(mark["from"])
	if !ok {
		return nil
	}
	next, _ := str(e["beforeTurnId"])
	var before any
	done := 1
	if next != "" {
		before, done = next, 0
	}
	_, err := q.Exec(ctx, `UPDATE history_conversations SET history_before = ?, history_done = ?
		WHERE machine_id = ? AND conv_id = ? AND owner_id = ? AND history_done = 0 AND COALESCE(history_before, '') = ?`,
		before, done, o.MachineID, conv, o.UserID, from)
	return err
}

// Start is what the agent is told when its link comes up: where every channel stands, the revision of every chat with
// a record, and the chats not held whole with the turn their walk goes on before.
func Start(ctx context.Context, db *store.DB, machineID string) (hubproto.HistoryStart, error) {
	st := hubproto.HistoryStart{Enabled: true, Cursors: map[string]hubproto.HistoryCursor{}, Known: map[string]int64{}, Pending: map[string]string{}}
	rows, err := db.Query(ctx, `SELECT ch, epoch, seq FROM history_cursors WHERE machine_id = ?`, machineID)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var ch string
		var c hubproto.HistoryCursor
		if err := rows.Scan(&ch, &c.Epoch, &c.Seq); err != nil {
			rows.Close()
			return st, err
		}
		st.Cursors[ch] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	rows, err = db.Query(ctx, `SELECT conv_id, rev, history_before, history_done FROM history_conversations WHERE machine_id = ? AND record IS NOT NULL`, machineID)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var rev int64
		var before *string
		var done int
		if err := rows.Scan(&id, &rev, &before, &done); err != nil {
			return st, err
		}
		st.Known[id] = rev
		if done == 0 {
			st.Pending[id] = ""
			if before != nil {
				st.Pending[id] = *before
			}
		}
	}
	return st, rows.Err()
}
