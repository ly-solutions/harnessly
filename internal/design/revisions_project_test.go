package design

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// syncedFolder is the runtime's sync over fakeRevisions: a push makes every change of the project's folder a revision.
type syncedFolder struct {
	*fakeRevisions
	root string
	now  *time.Time
	off  bool
	// onRead is called before a file of a version is given.
	onRead func()
}

func (s *syncedFolder) Read(ctx context.Context, sha string) ([]byte, error) {
	if s.onRead != nil {
		s.onRead()
	}
	return s.fakeRevisions.Read(ctx, sha)
}

func (s *syncedFolder) PushProject(ctx context.Context, project string) error {
	if s.off {
		return nil
	}
	have, _ := s.Snapshot(ctx, project+"/", 1<<40)
	known := map[string]string{}
	for _, e := range have {
		known[e.Path] = e.Sha
	}
	err := filepath.WalkDir(filepath.Join(s.root, project), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(s.root, p)
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); known[rel] != sha256Hex(body) {
			s.put(rel, string(body), "vm", s.now.UnixMilli())
		}
		delete(known, rel)
		return nil
	})
	// As the sync sends it: a deletion does not say who made it.
	for rel := range known {
		s.revs = append(s.revs, Revision{Rev: int64(len(s.revs) + 1), Path: rel, Machine: "vm", At: s.now.UnixMilli(), Deleted: true})
	}
	return err
}

func syncedLibrary(t *testing.T) (*Library, *syncedFolder, *time.Time) {
	t.Helper()
	root := t.TempDir()
	l := testLibrary(t, root)
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	s := &syncedFolder{fakeRevisions: &fakeRevisions{}, root: root, now: &now}
	l.UseRevisions(s)
	l.UseStorePusher(s)
	return l, s, &now
}

func historyIDs(t *testing.T, l *Library, project string) []string {
	t.Helper()
	h, err := l.ProjectHistory(project, 100)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range h.Points {
		ids = append(ids, p.ID)
	}
	return ids
}

// Under a hub a project steps back and forth, is compared and gets named versions by the store's revisions.
func TestProjectVersionsOnTheStoresRevisions(t *testing.T) {
	l, _, now := syncedLibrary(t)
	dir := filepath.Join(l.Root(), "proj", "project")
	main, extra := filepath.Join(dir, "Main.dc.html"), filepath.Join(dir, "Extra.dc.html")
	writeFile(t, main, "v1")
	writeFile(t, filepath.Join(dir, "a.css"), "one")
	first := historyIDs(t, l, "proj")
	if len(first) != 1 {
		t.Fatalf("the files of one save are %d versions", len(first))
	}
	*now = now.Add(time.Hour)
	writeFile(t, main, "v2")
	writeFile(t, extra, "new")
	named, err := l.SaveProjectVersion("proj", "shown", "Anna")
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Second)
	writeFile(t, main, "v3")
	l.listing.invalidateAll()

	h, err := l.ProjectHistory("proj", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Points) != 3 || h.Points[1].ID != named.ID || h.Points[1].Name != "shown" || h.Points[2].ID != first[0] {
		t.Fatalf("points: %+v, named %s", h.Points, named.ID)
	}
	diff, err := l.DiffProject("proj", first[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(diff.Boards) != 2 || diff.Boards[0].Kind != "added" || diff.Boards[0].Board != "Extra" || diff.Boards[1].Kind != "changed" || diff.Other != 0 {
		t.Fatalf("diff: %+v", diff)
	}

	// Back, twice, then forward by the revision the first step saved.
	*now = now.Add(time.Hour)
	back, err := l.RestoreProjectVersion("proj", named.ID, "Anna")
	if err != nil {
		t.Fatal(err)
	}
	if back.Before != h.Points[0].ID || back.Revision != historyIDs(t, l, "proj")[0] || readFile(t, main) != "v2" {
		t.Fatalf("back: %+v, the board is %q", back, readFile(t, main))
	}
	*now = now.Add(time.Hour)
	again, err := l.RestoreProjectVersion("proj", first[0], "Anna")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(extra); !errors.Is(err, fs.ErrNotExist) || readFile(t, main) != "v1" {
		t.Fatalf("a board the version did not have is there (%v), the other is %q", err, readFile(t, main))
	}
	if got := historyIDs(t, l, "proj")[0]; got != again.Revision {
		t.Fatalf("a step made %s, the history's newest is %s", again.Revision, got)
	}
	if _, err := l.RestoreProjectVersion("proj", back.Before, "Anna"); err != nil {
		t.Fatal(err)
	}
	if readFile(t, main) != "v3" || readFile(t, extra) != "new" {
		t.Fatalf("forward: %q %q", readFile(t, main), readFile(t, extra))
	}
	if _, err := l.RestoreProjectVersion("proj", StoreRevID(9999), "Anna"); err == nil {
		t.Fatal("a revision that is not there was restored")
	}
	if err := l.RenameProjectVersion("proj", named.ID, ""); err != nil {
		t.Fatal(err)
	}
	if h, _ := l.ProjectHistory("proj", 100); len(h.Named) != 0 {
		t.Fatalf("the name is still there: %+v", h.Named)
	}
}

// A restore goes over nothing the store does not have, and leaves what is no part of a version.
func TestStoreRestoreLosesNothing(t *testing.T) {
	l, s, now := syncedLibrary(t)
	main := filepath.Join(l.Root(), "proj", "project", "Main.dc.html")
	comment := filepath.Join(l.Root(), "proj", "meta", "comments", "A.json")
	writeFile(t, main, "v1")
	at := historyIDs(t, l, "proj")[0]
	*now = now.Add(time.Hour)
	writeFile(t, main, "v2")
	if len(historyIDs(t, l, "proj")) != 2 {
		t.Fatal("the change is not in the history")
	}
	*now = now.Add(time.Hour)
	writeFile(t, comment, "{}")
	if n := len(historyIDs(t, l, "proj")); n != 2 {
		t.Fatalf("a comment is a version of the design: %d", n)
	}
	s.off = true
	writeFile(t, main, "typed just now")
	if _, err := l.RestoreProjectVersion("proj", at, "Anna"); !IsHistoryRefusal(err) || readFile(t, main) != "typed just now" {
		t.Fatalf("an edit the store does not have: %v, the board is %q", err, readFile(t, main))
	}
	s.off = false
	if _, err := l.RestoreProjectVersion("proj", at, "Anna"); err != nil {
		t.Fatal(err)
	}
	if readFile(t, main) != "v1" || readFile(t, comment) != "{}" {
		t.Fatalf("after the restore: %q, comment %q", readFile(t, main), readFile(t, comment))
	}
}

// Steps made in a row within seconds are points of their own: the editor finds where it stands in the list.
func TestStoreStepsInARowStayApart(t *testing.T) {
	l, _, now := syncedLibrary(t)
	dir := filepath.Join(l.Root(), "proj", "project")
	main, extra := filepath.Join(dir, "Main.dc.html"), filepath.Join(dir, "Extra.dc.html")
	writeFile(t, main, "v1")
	first := historyIDs(t, l, "proj")[0]
	*now = now.Add(time.Hour)
	writeFile(t, main, "v2")
	writeFile(t, extra, "new")
	edited := historyIDs(t, l, "proj")[0]
	*now = now.Add(2 * time.Second)
	back, err := l.RestoreProjectVersion("proj", first, "Anna")
	if err != nil {
		t.Fatal(err)
	}
	h, err := l.ProjectHistory("proj", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Points) != 3 || h.Points[0].ID != back.Revision || h.Points[1].ID != edited || h.Points[2].ID != first {
		t.Fatalf("after a step back: %+v", h.Points)
	}
	if h.Points[0].Auto || h.Points[0].Who != "Mate · vm" {
		t.Fatalf("a step that took a board away is nobody's: %+v", h.Points[0])
	}
	*now = now.Add(2 * time.Second)
	forward, err := l.RestoreProjectVersion("proj", back.Before, "Anna")
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Second)
	writeFile(t, main, "v3")
	if ids := historyIDs(t, l, "proj"); len(ids) != 5 || ids[1] != forward.Revision || ids[2] != back.Revision || ids[3] != edited {
		t.Fatalf("after a step forward and an edit: %v", ids)
	}
}

// What an agent writes while the version's files are on their way is not written over.
func TestStoreRestoreStopsAtAnEditMadeMeanwhile(t *testing.T) {
	l, s, now := syncedLibrary(t)
	main := filepath.Join(l.Root(), "proj", "project", "Main.dc.html")
	writeFile(t, main, "v1")
	at := historyIDs(t, l, "proj")[0]
	*now = now.Add(time.Hour)
	writeFile(t, main, "v2")
	s.onRead = func() { writeFile(t, main, "written meanwhile") }
	if _, err := l.RestoreProjectVersion("proj", at, "Anna"); !IsHistoryRefusal(err) || readFile(t, main) != "written meanwhile" {
		t.Fatalf("%v, the board is %q", err, readFile(t, main))
	}
}
