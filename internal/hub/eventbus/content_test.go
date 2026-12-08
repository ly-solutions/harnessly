package eventbus

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func chatEvent(ext, content string) Event {
	return Event{Owner: "u1", Type: "chat.message", Source: "telegram-account", Connection: "c1", Ext: ext, Mine: true,
		Via: []string{ViaConnector}, Content: content}
}

// The text of a chat message is kept sealed for its owner: the journal's column holds no plain text, the
// owner reads it by seq or id, another owner's key does not open it, and no list or JSON carries it.
func TestContentIsSealedForItsOwner(t *testing.T) {
	db, _ := openDB(t)
	b := New(db, nil, nil)
	b.SetContentKey([]byte("master-key-of-the-hub-for-tests-0123456789"))
	ctx := context.Background()
	e, _, err := b.Append(ctx, chatEvent("7:1", "план поездки: Бали с 27.12"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.Content(ctx, "u1", e.Seq)
	if err != nil || got != "план поездки: Бали с 27.12" {
		t.Fatalf("content %q %v", got, err)
	}
	if byID, err := b.ContentByID(ctx, "u1", e.ID); err != nil || byID != got {
		t.Fatalf("by id %q %v", byID, err)
	}
	var sealed string
	if err := db.QueryRow(ctx, `SELECT enc FROM bus_event_content WHERE seq = ?`, e.Seq).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, "v1.") || strings.Contains(sealed, "Бали") {
		t.Fatalf("sealed column: %q", sealed)
	}
	if other, _ := b.Content(ctx, "u2", e.Seq); other != "" {
		t.Fatalf("another owner reads: %q", other)
	}
	// Copied to another event, it does not open: the key is bound to the event's id.
	if _, err := db.Exec(ctx, `UPDATE bus_event_content SET event_id = 'moved' WHERE seq = ?`, e.Seq); err != nil {
		t.Fatal(err)
	}
	if moved, _ := b.Content(ctx, "u1", e.Seq); moved != "" {
		t.Fatalf("a moved row opens: %q", moved)
	}
	evs, err := b.List(ctx, Query{Owner: "u1"})
	if err != nil || len(evs) != 1 || evs[0].Content != "" {
		t.Fatalf("a list carries no content: %+v %v", evs, err)
	}
	raw, _ := json.Marshal(e)
	if strings.Contains(string(raw), "Бали") || strings.Contains(string(raw), "content") {
		t.Fatalf("json: %s", raw)
	}
}

func TestContentNeedsAKeyAndTheOwnersRows(t *testing.T) {
	db, _ := openDB(t)
	b := New(db, nil, nil)
	ctx := context.Background()
	e, _, err := b.Append(ctx, chatEvent("7:2", "без ключа"))
	if err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM bus_event_content WHERE seq = ?`, e.Seq).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("nothing is kept without a key: %d %v", rows, err)
	}
	if got, err := b.Content(ctx, "u1", e.Seq); got != "" || err != nil {
		t.Fatalf("%q %v", got, err)
	}
	if got, err := b.Content(ctx, "u1", 99999); got != "" || err != nil {
		t.Fatalf("a missing event: %q %v", got, err)
	}
	// An event without content stays without it, with a key too.
	b.SetContentKey([]byte("master-key-of-the-hub-for-tests-0123456789"))
	e2, _, _ := b.Append(ctx, chatEvent("7:3", ""))
	if got, _ := b.Content(ctx, "u1", e2.Seq); got != "" {
		t.Fatalf("empty: %q", got)
	}
}

func TestContentsByBatchAndTheLimit(t *testing.T) {
	db, _ := openDB(t)
	b := New(db, nil, nil)
	b.SetContentKey([]byte("master-key-of-the-hub-for-tests-0123456789"))
	ctx := context.Background()
	long := strings.Repeat("ж", ContentMax)
	outs, err := b.AppendBatch(ctx, []Event{chatEvent("1", "первое"), chatEvent("2", long), chatEvent("3", ""), chatEvent("4", "четвёртое")})
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int64
	for _, o := range outs {
		seqs = append(seqs, o.Event.Seq)
	}
	got, err := b.Contents(ctx, "u1", seqs)
	if err != nil || len(got) != 3 || got[seqs[0]] != "первое" || got[seqs[3]] != "четвёртое" {
		t.Fatalf("contents %v %v", got, err)
	}
	if n := len(got[seqs[1]]); n > ContentMax || n < ContentMax-4 {
		t.Fatalf("a long content is cut at the limit, at a rune: %d", n)
	}
	if other, _ := b.Contents(ctx, "u2", seqs); len(other) != 0 {
		t.Fatalf("another owner: %v", other)
	}
}

// A content lives 14 days by default, goes with the sweep, at the person's request and with its connection.
func TestContentTermErasureAndConnection(t *testing.T) {
	db, _ := openDB(t)
	clock := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	b := New(db, nil, func() time.Time { return clock })
	b.SetContentKey([]byte("master-key-of-the-hub-for-tests-0123456789"))
	ctx := context.Background()
	a, _, err := b.Append(ctx, chatEvent("1", "срок"))
	if err != nil {
		t.Fatal(err)
	}
	other := chatEvent("2", "другое подключение")
	other.Connection = "c2"
	o, _, _ := b.Append(ctx, other)
	var until int64
	if err := db.QueryRow(ctx, `SELECT expires_at FROM bus_event_content WHERE seq = ?`, a.Seq).Scan(&until); err != nil {
		t.Fatal(err)
	}
	if want := store.Ms(clock.Add(14 * 24 * time.Hour)); until != want {
		t.Fatalf("a content lives 14 days: %d, want %d", until, want)
	}
	// With its connection.
	if n, err := b.DeleteConnectionContent(ctx, "u1", "c2"); err != nil || n != 1 {
		t.Fatalf("connection: %d %v", n, err)
	}
	if got, _ := b.Content(ctx, "u1", o.Seq); got != "" {
		t.Fatalf("the connection's content stays: %q", got)
	}
	if got, _ := b.Content(ctx, "u1", a.Seq); got != "срок" {
		t.Fatalf("another connection's content went: %q", got)
	}
	// Past its term it is not read, and the sweep drops the row, the event stays.
	clock = clock.Add(15 * 24 * time.Hour)
	if got, _ := b.Content(ctx, "u1", a.Seq); got != "" {
		t.Fatalf("an expired content opens: %q", got)
	}
	if _, err := b.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	var rows int
	_ = db.QueryRow(ctx, `SELECT COUNT(*) FROM bus_event_content`).Scan(&rows)
	if rows != 0 {
		t.Fatalf("the sweep leaves %d contents", rows)
	}
	// At the person's request: all of theirs, no one else's.
	b2, _, _ := b.Append(ctx, chatEvent("3", "по запросу"))
	foreign := chatEvent("4", "чужой")
	foreign.Owner = "u2"
	f, _, _ := b.Append(ctx, foreign)
	if n, err := b.DeleteContent(ctx, "u1", time.Time{}); err != nil || n != 1 {
		t.Fatalf("erase: %d %v", n, err)
	}
	if got, _ := b.Content(ctx, "u1", b2.Seq); got != "" {
		t.Fatalf("erased: %q", got)
	}
	if got, _ := b.Content(ctx, "u2", f.Seq); got != "чужой" {
		t.Fatalf("another owner's content went: %q", got)
	}
}
