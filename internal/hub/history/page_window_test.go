package history

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestLooseEntriesFollowThePageWindow(t *testing.T) {
	ctx, db := context.Background(), openDB(t)
	if _, err := ApplyFrame(ctx, db, mine, live("convs", 1, upsert("tab-a", 1, 1)), now); err != nil {
		t.Fatal(err)
	}
	notice := func(id string, at int) any {
		return map[string]any{"t": "notice", "id": id, "turnId": nil, "at": at, "rev": 1}
	}
	page := map[string]any{
		"type": "feed_reset", "beforeTurnId": nil,
		"turns": []any{turn("a", 10), turn("b", 20), turn("c", 20), turn("d", 30)},
		"entries": []any{
			notice("intro", 1), entry("a", "a", 10), notice("between", 15),
			entry("b", "b", 20), entry("c", "c", 20), notice("boundary", 20),
			notice("legacy", 22), entry("d", "d", 30), notice("tail", 35),
		},
	}
	fill := func() {
		t.Helper()
		if err := ApplyBackfill(ctx, db, mine, hubproto.HistoryBackfill{
			Ch: "conv:tab-a", Events: []json.RawMessage{j(page)},
		}, now); err != nil {
			t.Fatal(err)
		}
	}
	fill()
	var loose int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM history_entries WHERE turn_id IS NULL`).Scan(&loose); err != nil || loose != 5 {
		t.Fatalf("wire null turn IDs stored as SQL NULL: got %d, %v", loose, err)
	}
	// A persisted row from before this fix must work without waiting for a replay.
	if _, err := db.Exec(ctx, `UPDATE history_entries SET turn_id = '' WHERE entry_id = 'legacy'`); err != nil {
		t.Fatal(err)
	}
	read := func(before string, compact bool, want ...string) {
		t.Helper()
		load := Read
		if compact {
			load = ReadCompact
		}
		got, err := load(ctx, db, mine.UserID, "tab-a", []string{mine.MachineID}, before, 1)
		if err != nil {
			t.Fatal(err)
		}
		if have := ids(t, got.Entries); !slices.Equal(have, want) {
			t.Fatalf("before %q, compact %t: got %v, want %v", before, compact, have, want)
		}
	}
	// The unfinished backfill may still have an older turn for the preamble.
	read("b", false, "a", "between")
	page["history"] = map[string]string{"from": ""}
	fill()
	for _, compact := range []bool{false, true} {
		read("", compact, "d", "tail")
		read("d", compact, "c", "boundary", "legacy")
		read("c", compact, "b")
		read("b", compact, "intro", "a", "between")
		read("a", compact)
		read("missing", compact)
	}
}

func TestChatWithOnlyLooseEntries(t *testing.T) {
	ctx, db := context.Background(), openDB(t)
	if _, err := ApplyFrame(ctx, db, mine, live("convs", 1, upsert("tab-a", 1, 1)), now); err != nil {
		t.Fatal(err)
	}
	notice := map[string]any{"t": "notice", "id": "intro", "turnId": nil, "at": 1, "rev": 1}
	if _, err := ApplyFrame(ctx, db, mine, live("conv:tab-a", 1, j(map[string]any{"type": "step", "entry": notice})), now); err != nil {
		t.Fatal(err)
	}
	page, err := Read(ctx, db, mine.UserID, "tab-a", []string{mine.MachineID}, "", 1)
	if err != nil || len(page.Turns) != 0 || page.BeforeTurnID != nil || !slices.Equal(ids(t, page.Entries), []string{"intro"}) {
		t.Fatalf("unexpected page: %+v, %v", page, err)
	}
	empty := j(map[string]any{"type": "feed_reset", "turns": []any{}, "entries": []any{}, "beforeTurnId": nil})
	if _, err := ApplyFrame(ctx, db, mine, live("conv:tab-a", 2, empty), now); err != nil {
		t.Fatal(err)
	}
	page, err = Read(ctx, db, mine.UserID, "tab-a", []string{mine.MachineID}, "", 1)
	if err != nil || len(page.Entries) != 0 {
		t.Fatalf("rewound notice returned: %+v, %v", page, err)
	}
}

func TestLiveResetReplacesOnlyCoveredLooseRows(t *testing.T) {
	ctx, db := t.Context(), openDB(t)
	const ch = "conv:tab-a"
	notice := func(id string, at int) any {
		return map[string]any{"t": "notice", "id": id, "turnId": nil, "at": at, "rev": 1}
	}
	old := map[string]any{
		"type": "feed_reset", "beforeTurnId": nil, "history": map[string]string{"from": ""},
		"turns": []any{turn("a", 10), turn("b", 20), turn("later", 20), turn("old", 30)},
		"entries": []any{notice("intro", 1), entry("a", "a", 10), notice("edge", 20), entry("b", "b", 20),
			entry("folded", "b", 21), notice("keep", 22), notice("stale", 23), notice("legacy", 24), entry("old", "old", 30)},
	}
	for _, owner := range []Owner{mine, second} {
		if _, err := ApplyFrame(ctx, db, owner, live("convs", 1, upsert("tab-a", 1, 1)), now); err != nil {
			t.Fatal(err)
		}
		if err := ApplyBackfill(ctx, db, owner, hubproto.HistoryBackfill{Ch: ch, Events: []json.RawMessage{j(old)}}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE history_entries SET turn_id = '' WHERE entry_id = 'legacy'`); err != nil {
		t.Fatal(err)
	}
	check := func(owner Owner, want ...string) {
		t.Helper()
		page, err := Read(ctx, db, owner.UserID, "tab-a", []string{owner.MachineID}, "", 33)
		if err != nil || !slices.Equal(ids(t, page.Entries), want) {
			t.Fatalf("got %v, want %v, %v", ids(t, page.Entries), want, err)
		}
	}
	reset := map[string]any{"type": "feed_reset", "beforeTurnId": "b", "turns": []any{turn("b", 20)},
		"entries": []any{entry("b", "b", 20), notice("keep", 22)}}
	apply := func(seq int64) {
		t.Helper()
		if _, err := ApplyFrame(ctx, db, mine, live(ch, seq, j(reset)), now); err != nil {
			t.Fatal(err)
		}
	}
	apply(1)
	check(mine, "intro", "a", "edge", "b", "folded", "keep")
	check(second, "intro", "a", "edge", "b", "folded", "keep", "stale", "legacy", "old")
	writes := countWrites(t, db, "history_entries", "history_turns")
	apply(2)
	if n := writes(); n != 0 {
		t.Fatalf("unchanged reset rewrote %d rows", n)
	}
	// Undo can bring loose entries back. The turn's folded steps were
	// retained, not rebuilt from the reduced reset.
	delete(old, "history")
	reset = old
	apply(3)
	check(mine, "intro", "a", "edge", "b", "folded", "keep", "stale", "legacy", "old")
}

func TestPartialOrTransportFramesCannotEraseLooseHistory(t *testing.T) {
	ctx, db := t.Context(), openDB(t)
	const ch = "conv:tab-a"
	if _, err := ApplyFrame(ctx, db, mine, live("convs", 1, upsert("tab-a", 1, 10)), now); err != nil {
		t.Fatal(err)
	}
	notice := map[string]any{"t": "notice", "id": "keep", "turnId": nil, "at": 15, "rev": 1}
	if _, err := ApplyFrame(ctx, db, mine, live(ch, 1, j(map[string]any{"type": "step", "entry": notice})), now); err != nil {
		t.Fatal(err)
	}
	empty := j(map[string]any{"type": "feed_reset", "turns": []any{}, "entries": []any{}, "beforeTurnId": nil})
	if err := ApplyBackfill(ctx, db, mine, hubproto.HistoryBackfill{Ch: ch, Events: []json.RawMessage{empty}}, now); err != nil {
		t.Fatal(err)
	}
	frame := live(ch, 2, empty)
	frame.Reset = true
	if _, err := ApplyFrame(ctx, db, mine, frame, now); err != nil {
		t.Fatal(err)
	}
	for i, raw := range []string{
		`{"type":"feed_reset","turns":[],"beforeTurnId":null}`,
		`{"type":"feed_reset","turns":[],"entries":null,"beforeTurnId":null}`,
		`{"type":"feed_reset","turns":[],"entries":[]}`,
		`{"type":"feed_reset","turns":[],"entries":[],"beforeTurnId":"older"}`,
		`{"type":"feed_reset","turns":[{}],"entries":[],"beforeTurnId":null}`,
		`{"type":"feed_reset","turns":[],"entries":[{}],"beforeTurnId":null}`,
		`{"type":"feed_reset","turns":[],"entries":[],"beforeTurnId":null,"history":{"from":"older"}}`,
		`{"type":"feed_reset","turns":[],"entries":[{"id":"s","t":"say","turnId":"x","at":1,"rev":1}],"beforeTurnId":null}`,
	} {
		if _, err := ApplyFrame(ctx, db, mine, live(ch, int64(i+3), json.RawMessage(raw)), now); err != nil {
			t.Fatal(err)
		}
	}
	page, err := Read(ctx, db, mine.UserID, "tab-a", []string{mine.MachineID}, "", 1)
	if err != nil || !slices.Equal(ids(t, page.Entries), []string{"keep"}) {
		t.Fatalf("lost loose row: %+v, %v", page, err)
	}
}
