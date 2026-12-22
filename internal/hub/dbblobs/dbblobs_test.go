package dbblobs

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
	"github.com/ly-solutions/harnessly/internal/sites"
)

// bucket is a folder in the place of S3 that can stop answering, or give back other bytes than it took.
type bucket struct {
	sites.Blobs
	down, lies bool
	puts       int
}

var errDown = errors.New("bucket down")

func (b *bucket) Put(ctx context.Context, id string, r io.Reader, size int64) error {
	if b.down {
		return errDown
	}
	b.puts++
	if b.lies {
		data, _ := io.ReadAll(r)
		data[0] ^= 1
		r = bytes.NewReader(data)
	}
	return b.Blobs.Put(ctx, id, r, size)
}

func (b *bucket) Delete(ctx context.Context, id string) error {
	if b.down {
		return errDown
	}
	return b.Blobs.Delete(ctx, id)
}

func open(t *testing.T, move bool) (*Blobs, *bucket, *time.Time) {
	t.Helper()
	folder, err := sites.NewFolderBlobs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.UnixMilli(1_800_000_000_000)
	bk := &bucket{Blobs: folder}
	b := New(storetest.Open(t), bk, move, nil, func() time.Time { return at })
	b.pause = 0
	return b, bk, &at
}

func exec(t *testing.T, db *store.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(context.Background(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func TestAValueHasOneObjectInItsOwnPlace(t *testing.T) {
	ctx := context.Background()
	b, bk, _ := open(t, true)
	id, err := b.Put(ctx, History, "m1", "tab-a", []byte("picture"))
	if err != nil {
		t.Fatal(err)
	}
	if again, err := b.Put(ctx, History, "m1", "tab-a", []byte("picture")); err != nil || again != id || bk.puts != 1 {
		t.Errorf("sent again: %s (was %s) %v, %d objects", again, id, err, bk.puts)
	}
	if other, err := b.Put(ctx, History, "m1", "tab-b", []byte("picture")); err != nil || other == id {
		t.Errorf("another chat shares the object: %v", err)
	}
	if got, err := b.Get(ctx, History, "m1", "tab-a", id); err != nil || string(got) != "picture" {
		t.Errorf("read %q %v", got, err)
	}
	// An id is a word of a body, and a machine writes bodies: it opens nothing of another chat, person or kind.
	for _, at := range [][3]string{{History, "m1", "tab-b"}, {History, "m2", "tab-a"}, {Voice, "m1", "tab-a"}} {
		if _, err := b.Get(ctx, at[0], at[1], at[2], id); !errors.Is(err, ErrGone) {
			t.Errorf("%v reads it: %v", at, err)
		}
	}
}

func TestAValueStaysWhenItCannotBeMoved(t *testing.T) {
	ctx := context.Background()
	for name, breakIt := range map[string]func(*bucket){"down": func(b *bucket) { b.down = true }, "other bytes": func(b *bucket) { b.lies = true }} {
		b, bk, at := open(t, true)
		breakIt(bk)
		if _, err := b.Put(ctx, Voice, "u", "t", []byte("audio")); !errors.Is(err, ErrNotMoved) {
			t.Errorf("%s: %v", name, err)
		}
		bk.down, bk.lies = false, false
		puts := bk.puts
		if _, err := b.Put(ctx, Voice, "u", "t", []byte("audio")); !errors.Is(err, ErrNotMoved) || bk.puts != puts {
			t.Errorf("%s: a bucket that failed is asked again at once: %v", name, err)
		}
		*at = at.Add(2 * breather)
		if _, err := b.Put(ctx, Voice, "u", "t", []byte("audio")); err != nil {
			t.Errorf("%s: not asked again after a while: %v", name, err)
		}
	}
	off, bk, _ := open(t, false)
	if _, err := off.Put(ctx, Voice, "u", "t", []byte("audio")); !errors.Is(err, ErrNotMoved) || bk.puts != 0 {
		t.Errorf("moving is off: %v", err)
	}
	var none *Blobs
	if _, err := none.Put(ctx, Voice, "u", "t", []byte("audio")); !errors.Is(err, ErrNotMoved) {
		t.Errorf("no bucket: %v", err)
	}
	if _, err := none.Get(ctx, Voice, "u", "t", "x"); err == nil || errors.Is(err, ErrGone) {
		t.Errorf("a value this hub cannot reach is not a value that is gone: %v", err)
	}
}

func TestTheObjectOfARemovedChatGoesAfterADay(t *testing.T) {
	ctx := context.Background()
	b, bk, at := open(t, true)
	chat := func(id string) {
		exec(t, b.db, `INSERT INTO history_conversations (machine_id, conv_id, owner_id, updated_at) VALUES ('m1', ?, 'u', 1)`, id)
	}
	sweep := func() int {
		t.Helper()
		n, err := b.Sweep(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	chat("kept")
	chat("gone")
	kept, _ := b.Put(ctx, History, "m1", "kept", []byte("a"))
	gone, _ := b.Put(ctx, History, "m1", "gone", []byte("b"))
	exec(t, b.db, `DELETE FROM history_conversations WHERE conv_id = 'gone'`)
	if n := sweep(); n != 0 {
		t.Fatalf("removed %d at once", n)
	}
	// The chat comes back with the same picture within the day: the object is taken again and its mark goes.
	chat("gone")
	*at = at.Add(23 * time.Hour)
	if id, err := b.Put(ctx, History, "m1", "gone", []byte("b")); err != nil || id != gone {
		t.Fatalf("%s %v", id, err)
	}
	*at = at.Add(2 * time.Hour)
	if n := sweep(); n != 0 {
		t.Fatalf("removed %d of a chat that is back", n)
	}
	exec(t, b.db, `DELETE FROM history_conversations WHERE conv_id = 'gone'`)
	sweep()
	*at = at.Add(25 * time.Hour)
	bk.down = true
	if _, err := b.Sweep(ctx); err == nil {
		t.Fatal("no word of a bucket that removed nothing")
	}
	bk.down = false
	if n := sweep(); n != 1 {
		t.Fatalf("removed %d, want the one that failed before", n)
	}
	if ok, _ := bk.Has(ctx, gone); ok {
		t.Error("the object is still there")
	}
	if got, err := b.Get(ctx, History, "m1", "kept", kept); err != nil || string(got) != "a" {
		t.Errorf("the other chat's picture: %q %v", got, err)
	}
}

func TestOldRecordingsAreMovedAndNoneIsLost(t *testing.T) {
	ctx := context.Background()
	b, bk, at := open(t, true)
	take := func(id string, audio any) {
		exec(t, b.db, `INSERT INTO voice_takes (user_id, id, machine_id, at, ms, mime, state, audio, created_at, changed_at) VALUES ('u', ?, 'm', 1, 1, 'audio/webm', 'done', ?, 1, 1)`, id, audio)
	}
	take("a", base64.StdEncoding.EncodeToString([]byte("first")))
	take("b", nil)
	take("c", "not base64!")
	take("d", base64.StdEncoding.EncodeToString([]byte("second")))
	bk.down = true
	if n, err := b.MoveVoice(ctx); err == nil || n != 0 {
		t.Fatalf("moved %d with the bucket down (%v)", n, err)
	}
	var left int
	_ = b.db.QueryRow(ctx, `SELECT COUNT(*) FROM voice_takes WHERE audio IS NOT NULL`).Scan(&left)
	if left != 3 {
		t.Fatalf("%d takes hold their audio, want 3", left)
	}
	bk.down = false
	*at = at.Add(2 * breather)
	if n, err := b.MoveVoice(ctx); err != nil || n != 2 {
		t.Fatalf("moved %d (%v)", n, err)
	}
	for id, want := range map[string]string{"a": "first", "d": "second"} {
		var audio, blob *string
		if err := b.db.QueryRow(ctx, `SELECT audio, audio_blob FROM voice_takes WHERE id = ?`, id).Scan(&audio, &blob); err != nil || audio != nil || blob == nil {
			t.Fatalf("%s: %v %v %v", id, audio, blob, err)
		}
		if got, err := b.Get(ctx, Voice, "u", id, *blob); err != nil || string(got) != want {
			t.Errorf("%s: %q %v", id, got, err)
		}
	}
	var odd string
	if err := b.db.QueryRow(ctx, `SELECT audio FROM voice_takes WHERE id = 'c'`).Scan(&odd); err != nil || odd != "not base64!" {
		t.Errorf("what is not audio was touched: %q %v", odd, err)
	}
	if n, err := b.MoveVoice(ctx); err != nil || n != 0 {
		t.Errorf("a second pass moved %d (%v)", n, err)
	}
	// Recorded over, and the first object goes after a day; the take itself keeps the new one.
	exec(t, b.db, `UPDATE voice_takes SET audio = ?, audio_blob = NULL WHERE id = 'a'`, base64.StdEncoding.EncodeToString([]byte("third")))
	if n, err := b.MoveVoice(ctx); err != nil || n != 1 {
		t.Fatalf("moved %d (%v)", n, err)
	}
	_, _ = b.Sweep(ctx)
	*at = at.Add(25 * time.Hour)
	if n, err := b.Sweep(ctx); err != nil || n != 1 {
		t.Errorf("removed %d (%v), want the audio recorded over", n, err)
	}
}
