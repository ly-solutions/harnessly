package designview

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/filestore"
)

// revRoom is a room of one revision per change of a file, as the store keeps them.
type revRoom struct{ entries []filestore.Entry }

func (r *revRoom) put(path, body string) int64 {
	e := filestore.Entry{Rev: int64(len(r.entries) + 1), Path: path, Author: "anna@example.com"}
	if body == "" {
		e.Deleted = true
	} else {
		e.Sha = shaOf(body)
	}
	r.entries = append(r.entries, e)
	return e.Rev
}

func (r *revRoom) HistoryUnder(_ context.Context, prefix string, limit int) ([]filestore.Entry, error) {
	var out []filestore.Entry
	for i := len(r.entries) - 1; i >= 0 && len(out) < limit; i-- {
		if strings.HasPrefix(r.entries[i].Path, prefix) {
			out = append(out, r.entries[i])
		}
	}
	return out, nil
}

func (r *revRoom) Snapshot(_ context.Context, prefix string, at int64) (filestore.Snapshot, error) {
	last := map[string]filestore.Entry{}
	for _, e := range r.entries {
		if e.Rev <= at && strings.HasPrefix(e.Path, prefix) {
			last[e.Path] = e
		}
	}
	s := filestore.Snapshot{At: at}
	for _, e := range last {
		if !e.Deleted {
			s.Entries = append(s.Entries, e)
		}
	}
	return s, nil
}

func (r *revRoom) OpenBlob(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (r *revRoom) PutBlob(context.Context, string, io.Reader) error { return nil }
func (r *revRoom) Current(context.Context, string) (*filestore.Entry, error) {
	return nil, nil
}
func (r *revRoom) Commit(_ context.Context, req filestore.CommitRequest, machine string) (*filestore.Entry, bool, error) {
	e := filestore.Entry{Rev: int64(len(r.entries) + 1), Path: req.Path, Sha: req.Sha, Deleted: req.Deleted, Author: req.Author, Machine: machine}
	r.entries = append(r.entries, e)
	return &e, false, nil
}

// The hub's restore of a version gives the design back and leaves what people wrote since, and who owns the project.
func TestRestoreKeepsCommentsAndTheOwner(t *testing.T) {
	ctx := context.Background()
	room := &revRoom{}
	room.put("deck/.owner.json", "first")
	room.put("deck/meta/comments/A.json", "open")
	at := room.put("deck/project/one.dc.html", "v1")
	room.put("deck/project/one.dc.html", "v2")
	room.put("deck/project/two.dc.html", "added")
	room.put("deck/.owner.json", "second")
	room.put("deck/meta/comments/A.json", "resolved")
	room.put("deck/meta/comments/B.json", "new")
	v := New(Options{Rooms: func(context.Context, string) (Room, error) { return room, nil }, Dir: t.TempDir()})

	list, err := v.Versions(ctx, "space", "deck", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, ver := range list {
		for _, f := range ver.Files {
			if !strings.HasPrefix(f.Path, "project/") {
				t.Errorf("%s is listed as a change of the design", f.Path)
			}
		}
	}
	changes, other, err := v.Compare(ctx, "space", "deck", at)
	if err != nil || len(changes) != 2 || other != 0 {
		t.Fatalf("compare: %+v other=%d %v", changes, other, err)
	}
	if _, err := v.Restore(ctx, "space", "deck", at, 0, "anna@example.com"); err != nil {
		t.Fatal(err)
	}
	s, _ := room.Snapshot(ctx, "deck/", int64(len(room.entries)))
	got := map[string]string{}
	for _, e := range s.Entries {
		got[strings.TrimPrefix(e.Path, "deck/")] = e.Sha
	}
	want := map[string]string{".owner.json": shaOf("second"), "meta/comments/A.json": shaOf("resolved"), "meta/comments/B.json": shaOf("new"), "project/one.dc.html": shaOf("v1")}
	if len(got) != len(want) {
		t.Fatalf("after the restore: %v", got)
	}
	for p, sha := range want {
		if got[p] != sha {
			t.Errorf("%s after the restore: %s", p, got[p])
		}
	}
}
