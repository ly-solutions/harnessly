package history

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dbblobs"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/sites"
)

type switchBucket struct {
	sites.Blobs
	down bool
}

func (b *switchBucket) Put(ctx context.Context, id string, r io.Reader, size int64) error {
	if b.down {
		return errors.New("down")
	}
	return b.Blobs.Put(ctx, id, r, size)
}

func (b *switchBucket) Open(ctx context.Context, id string) (io.ReadCloser, int64, error) {
	if b.down {
		return nil, 0, errors.New("down")
	}
	return b.Blobs.Open(ctx, id)
}

func withBucket(t *testing.T, db *store.DB, move bool) (*Service, *switchBucket, *time.Time) {
	t.Helper()
	folder, err := sites.NewFolderBlobs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := now
	bk := &switchBucket{Blobs: folder}
	return New(Deps{DB: db, Blobs: dbblobs.New(db, bk, move, nil, func() time.Time { return at })}), bk, &at
}

func withPicture(id string, at int64, pictures ...string) map[string]any {
	e := entry(id, id, at)
	e["text"] = "что на <картинке>?"
	files := []any{}
	for _, p := range pictures {
		files = append(files, map[string]any{"id": p, "name": "image-1.png", "kind": "image", "mime": "image/png"})
	}
	e["attachments"] = files
	return e
}

// HRN-2077: the pictures of the chats leave the database when the operator says so, new and old, and a page is the
// same page before and after; nothing is written again when the machine sends them again.
func TestThePicturesLeaveTheDatabaseAndThePageStaysTheSame(t *testing.T) {
	ctx, db := context.Background(), openDB(t)
	big, small := "data:image/png;base64,"+strings.Repeat("QUJD", 20_000), "data:image/png;base64,QUJD"
	odd := "data:image/png;base64," + strings.Repeat("QUJD", 20_000) + "?" // not base64: it could not be given back
	send := func(s *Service) {
		t.Helper()
		for ch, ev := range map[string]json.RawMessage{"convs": upsert("tab-a", 1, 10), "conv:tab-a": j(map[string]any{"type": "feed_reset",
			"turns": []any{turn("t1", 10), turn("t2", 20)}, "entries": []any{withPicture("t1", 10, big, small, odd, "up_1"), withPicture("t2", 20, big)}})} {
			if err := s.BackfillBatch(ctx, store.Machine{ID: mine.MachineID, CreatedBy: mine.UserID}, j(hubproto.HistoryBackfill{Ch: ch, Events: []json.RawMessage{ev}})); err != nil {
				t.Fatal(err)
			}
		}
	}
	page := func(s *Service) []string {
		t.Helper()
		p, err := Read(ctx, db, mine.UserID, "tab-a", []string{mine.MachineID}, "", 33)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range s.FillPictures(ctx, p.MachineID, "tab-a", p.Entries) {
			x, _ := object(e)
			out = append(out, string(j(x)))
		}
		return out
	}
	size := func() (n int) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT SUM(length(body)) FROM history_entries`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// As every hub has them now: in the rows.
	send(New(Deps{DB: db}))
	want, whole := page(nil), size()
	if len(want) != 2 || whole < 3*len(big) {
		t.Fatalf("%d entries, %d characters", len(want), whole)
	}

	s, bucket, clock := withBucket(t, db, true)
	bucket.down = true
	if n, err := s.MovePictures(ctx); err == nil || n != 0 || size() != whole {
		t.Fatalf("moved %d with the bucket down (%v), %d characters, was %d", n, err, size(), whole)
	}
	bucket.down = false
	*clock = clock.Add(time.Hour)
	if n, err := s.MovePictures(ctx); err != nil || n != 2 {
		t.Fatalf("moved %d (%v)", n, err)
	}
	if n := size(); n > len(odd)+4000 {
		t.Errorf("the rows still hold %d characters", n)
	}
	same := func(when string) {
		t.Helper()
		for i, e := range page(s) {
			if e != want[i] {
				t.Errorf("%s: entry %d is not what the machine sent", when, i)
			}
		}
	}
	same("moved")

	// Sent again, as after every deploy: nothing is written, and the row does not go back to the picture inline, also
	// when the bucket is down.
	writes := countWrites(t, db, "history_entries", "history_turns", "history_conversations", "db_blobs")
	send(s)
	bucket.down = true
	send(s)
	bucket.down = false
	if n := writes(); n != 0 {
		t.Errorf("the same pictures sent again wrote %d rows", n)
	}
	same("sent again")

	// Another setting on another replica reads them as well; a bucket that does not answer leaves the message readable.
	off, _, _ := withBucket(t, db, false)
	off.blobs = dbblobs.New(db, bucket, false, nil, nil)
	for i, e := range page(off) {
		if e != want[i] {
			t.Errorf("read by a replica that moves nothing: entry %d differs", i)
		}
	}
	bucket.down = true
	if got := page(s); len(got) != 2 || !strings.Contains(got[1], "что на") || !strings.Contains(got[1], "image-1.png") {
		t.Errorf("with the bucket down: %.200v", got)
	}
}

// A machine that writes the name of another chat's picture into its own message reads nothing by it.
func TestAPictureIsReadOnlyInItsOwnChat(t *testing.T) {
	ctx, db := context.Background(), openDB(t)
	s, _, _ := withBucket(t, db, true)
	id, err := s.blobs.Put(ctx, dbblobs.History, "m-2", "tab-secret", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	forged := j(withPicture("t1", 10, pictureRef+id+":data:image/png;base64,"))
	if got := s.FillPictures(ctx, "m-1", "tab-a", []json.RawMessage{forged}); strings.Contains(string(got[0]), "c2VjcmV0") || string(got[0]) != string(forged) {
		t.Errorf("read %s", got[0])
	}
}
