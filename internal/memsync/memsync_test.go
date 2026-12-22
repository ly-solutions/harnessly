package memsync

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// fakeHub keeps notes the way the hub does (internal/hub/store PutMemoryNote): a write from a stale base is a conflict.
type fakeHub struct {
	notes map[string]hubproto.MemoryNote
	down  bool
}

func newHub() *fakeHub { return &fakeHub{notes: map[string]hubproto.MemoryNote{}} }

type machine struct {
	hub  *fakeHub
	name string
}

func (m machine) Pull(_ context.Context, _ string, projects []string) ([]hubproto.MemoryNote, error) {
	if m.hub.down {
		return nil, errors.New("offline")
	}
	want := map[string]bool{}
	for _, p := range projects {
		want[p] = true
	}
	out := []hubproto.MemoryNote{}
	for _, n := range m.hub.notes {
		if want[n.Project] {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m machine) Put(_ context.Context, p hubproto.MemoryPut) (hubproto.MemoryPutResult, error) {
	if m.hub.down {
		return hubproto.MemoryPutResult{}, errors.New("offline")
	}
	n := hubproto.MemoryNote{Project: p.Project, Name: p.Name, Body: p.Body, Version: hubproto.MemoryVersion(p.Body), Machine: m.name}
	if p.Delete {
		n.Body, n.Version, n.Deleted = "", hubproto.MemoryTombstone, true
	}
	key := p.Project + "/" + p.Name
	cur, ok := m.hub.notes[key]
	if ok && !(cur.Version == n.Version && cur.Deleted == n.Deleted) && cur.Version != p.Base {
		c := cur
		return hubproto.MemoryPutResult{Conflict: &c}, nil
	}
	m.hub.notes[key] = n
	return hubproto.MemoryPutResult{Note: &n}, nil
}

const project = "git:example.com/acme/app"

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "<missing>"
	}
	return string(raw)
}

func TestNoteReachesAnotherMachineAndConflictsKeepBoth(t *testing.T) {
	hub := newHub()
	a := &Syncer{Client: machine{hub, "a"}}
	b := &Syncer{Client: machine{hub, "b"}}
	da, db := filepath.Join(t.TempDir(), "memory"), filepath.Join(t.TempDir(), "memory")
	ctx := context.Background()

	write(t, da, "deploy.md", "synthetic note\n")
	write(t, da, "MEMORY.md", "- [Deploy](deploy.md)\n")
	if rep := a.Sync(ctx, []Project{{project, da}}); len(rep.Pushed) != 2 || len(rep.Errors) != 0 {
		t.Fatalf("a: %+v", rep)
	}
	// A fresh machine of the same person, a folder that does not exist yet.
	if rep := b.Sync(ctx, []Project{{project, db}}); len(rep.Pulled) != 2 {
		t.Fatalf("b: %+v", rep)
	}
	if got := read(t, db, "deploy.md"); got != "synthetic note\n" {
		t.Fatalf("b reads %q", got)
	}

	// B edits, A syncs: A gets it. A second sync changes nothing.
	write(t, db, "deploy.md", "edited on b\n")
	b.Sync(ctx, []Project{{project, db}})
	a.Sync(ctx, []Project{{project, da}})
	if got := read(t, da, "deploy.md"); got != "edited on b\n" {
		t.Fatalf("a reads %q", got)
	}
	if rep := a.Sync(ctx, []Project{{project, da}}); len(rep.Pulled)+len(rep.Pushed)+len(rep.Conflicts) != 0 {
		t.Fatalf("an idle sync did something: %+v", rep)
	}

	// Both edit the same note: both versions survive.
	write(t, da, "deploy.md", "from a\n")
	write(t, db, "deploy.md", "from b\n")
	a.Sync(ctx, []Project{{project, da}})
	rep := b.Sync(ctx, []Project{{project, db}})
	if len(rep.Conflicts) != 1 || rep.Conflicts[0].Machine != "a" {
		t.Fatalf("conflict: %+v", rep)
	}
	if got := read(t, db, "deploy.md"); got != "from b\n" {
		t.Fatalf("the local note was overwritten: %q", got)
	}
	if got := read(t, db, rep.Conflicts[0].Copy); got != "from a\n" {
		t.Fatalf("the other version: %q", got)
	}
	// Nobody merged them yet: three syncs in a row send nothing, take nothing and say it again.
	cp := rep.Conflicts[0].Copy
	write(t, da, "deploy.md", "from a again\n")
	for i := range 3 {
		if i == 1 {
			a.Sync(ctx, []Project{{project, da}})
		}
		rep := b.Sync(ctx, []Project{{project, db}})
		if len(rep.Pushed)+len(rep.Pulled) != 0 || len(rep.Conflicts) != 1 || rep.Conflicts[0].Copy != cp || read(t, db, "deploy.md") != "from b\n" {
			t.Fatalf("sync %d with the copy there: %+v", i, rep)
		}
	}
	if got := Unmerged(Project{project, db}); len(got) != 1 || got[0].Name != "deploy.md" || got[0].Copy != cp {
		t.Fatalf("Unmerged: %+v", got)
	}
	if got := hub.notes[project+"/deploy.md"]; got.Body != "from a again\n" {
		t.Fatalf("the hub has %+v", got)
	}
	// Merged, but the note went on elsewhere: a new conflict with the newer version, never a lost one.
	os.Remove(filepath.Join(db, cp))
	write(t, db, "deploy.md", "from a and b\n")
	rep = b.Sync(ctx, []Project{{project, db}})
	if len(rep.Conflicts) != 1 || rep.Conflicts[0].Copy == cp || read(t, db, rep.Conflicts[0].Copy) != "from a again\n" {
		t.Fatalf("a further change: %+v", rep)
	}
	// Merged for good: it goes up over the version the copy came from, and a gets it.
	os.Remove(filepath.Join(db, rep.Conflicts[0].Copy))
	if rep := b.Sync(ctx, []Project{{project, db}}); len(rep.Pushed) != 1 || len(rep.Conflicts) != 0 || len(hub.notes) != 2 {
		t.Fatalf("after the merge: %+v %v", rep, hub.notes)
	}
	a.Sync(ctx, []Project{{project, da}})
	if got := read(t, da, "deploy.md"); got != "from a and b\n" {
		t.Fatalf("after the merge a reads %q", got)
	}
}

// Both sides became the same note: the copy holds nothing. Nor does one that was left after its note went on.
func TestACopyOfNoConflictHoldsNothing(t *testing.T) {
	hub := newHub()
	a, b := &Syncer{Client: machine{hub, "a"}}, &Syncer{Client: machine{hub, "b"}}
	da, db := t.TempDir(), t.TempDir()
	ctx := context.Background()
	write(t, da, "n.md", "from a")
	a.Sync(ctx, []Project{{project, da}})
	write(t, db, "n.md", "from b")
	if rep := b.Sync(ctx, []Project{{project, db}}); len(rep.Conflicts) != 1 {
		t.Fatalf("%+v", rep)
	}
	write(t, db, "n.md", "from a")
	if rep := b.Sync(ctx, []Project{{project, db}}); len(rep.Conflicts) != 0 || len(Unmerged(Project{project, db})) != 0 {
		t.Fatalf("equal on both sides: %+v", rep)
	}
	write(t, da, "n.md", "from a, more")
	a.Sync(ctx, []Project{{project, da}})
	write(t, da, "n.conflict-00000000.md", "somebody's old copy")
	write(t, da, "n.md", "from a, and more")
	if rep := a.Sync(ctx, []Project{{project, da}}); len(rep.Pushed) != 1 || len(rep.Conflicts) != 0 {
		t.Fatalf("an old copy: %+v", rep)
	}
}

// A new machine never takes a note away: an empty folder without a state is no list of deletions, and a note that
// cannot be read is not a deleted one.
func TestAbsenceDeletesNothing(t *testing.T) {
	hub := newHub()
	a, b := &Syncer{Client: machine{hub, "a"}}, &Syncer{Client: machine{hub, "b"}}
	da, db := t.TempDir(), t.TempDir()
	ctx := context.Background()
	for _, n := range []string{"one.md", "two.md", "three.md"} {
		write(t, da, n, n)
	}
	a.Sync(ctx, []Project{{project, da}})
	if rep := b.Sync(ctx, []Project{{project, db}}); len(rep.Pulled) != 3 || len(rep.Deleted) != 0 {
		t.Fatalf("a new machine: %+v", rep)
	}
	// The whole folder is gone, its state too: as a new machine.
	os.RemoveAll(da)
	if rep := a.Sync(ctx, []Project{{project, da}}); len(rep.Pulled) != 3 || len(rep.Deleted) != 0 {
		t.Fatalf("a lost folder: %+v", rep)
	}
	// Too long to sync, and not a file any more: there, but not a note to send. The hub keeps what it has.
	write(t, db, "one.md", string(make([]byte, hubproto.MemoryMaxNote+1)))
	os.Remove(filepath.Join(db, "two.md"))
	if err := os.Symlink(filepath.Join(db, "nowhere"), filepath.Join(db, "two.md")); err != nil {
		t.Fatal(err)
	}
	rep := b.Sync(ctx, []Project{{project, db}})
	if len(rep.Errors) != 2 || len(rep.Deleted) != 0 || rep.Err() != nil {
		t.Fatalf("notes that cannot be read: %+v", rep)
	}
	for k, n := range hub.notes {
		if n.Deleted {
			t.Fatalf("%s was deleted", k)
		}
	}
	// No notes on either side: no folder is made.
	none := filepath.Join(t.TempDir(), "p", "memory")
	if rep := b.Sync(ctx, []Project{{"git:example.com/acme/none", none}}); len(rep.Errors) != 0 {
		t.Fatalf("%+v", rep)
	}
	if _, err := os.Stat(none); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an empty memory folder was made: %v", err)
	}
}

// The notes a machine's previous owner left do not go into the new one's memory until they ask for that folder.
func TestAnotherPersonsNotesWait(t *testing.T) {
	ann, bob := newHub(), newHub()
	ctx := context.Background()
	projects := t.TempDir()
	synced, never := MemoryDir(projects, "/src/app"), MemoryDir(projects, "/src/lib")
	write(t, synced, "n.md", "ann's")
	write(t, never, "m.md", "ann's too")
	p := []Project{{project, synced}}
	s := &Syncer{Client: machine{ann, "a"}}
	if rep := s.SyncFor(ctx, p, For{Person: "ann"}); len(rep.Pushed) != 1 {
		t.Fatalf("%+v", rep)
	}
	s = &Syncer{Client: machine{bob, "a"}}
	if err := s.Disown(ctx, projects, "bob"); err != nil {
		t.Fatal(err)
	}
	both := append(p, Project{"git:example.com/acme/lib", never})
	for _, who := range []For{{Person: "bob"}, {}} {
		if rep := s.SyncFor(ctx, both, who); len(rep.Held) != 2 || len(rep.Pushed) != 0 || len(bob.notes) != 0 {
			t.Fatalf("%+v: %+v", who, rep)
		}
	}
	if !Held(never, "bob") {
		t.Fatal("not marked")
	}
	bob.notes[project+"/n.md"] = hubproto.MemoryNote{Project: project, Name: "n.md", Deleted: true, Version: hubproto.MemoryTombstone}
	if rep := s.SyncFor(ctx, p, For{Person: "bob", Claim: true}); len(rep.Pushed) != 1 || len(rep.Deleted) != 0 || Held(synced, "bob") {
		t.Fatalf("claimed: %+v", rep)
	}
	if rep := s.SyncFor(ctx, both, For{Person: "bob"}); len(rep.Held) != 1 {
		t.Fatalf("the other folder: %+v", rep)
	}
}

// A folder synced before folders kept whose it is: when the hub has the notes in the person's memory it is theirs and goes
// on syncing. One whose notes the person's memory does not have, or has only by name, waits as the previous owner's.
func TestDisownKnowsWhatThePersonSyncedBefore(t *testing.T) {
	bob, ctx, projects := newHub(), context.Background(), t.TempDir()
	mine, anns, namesake := MemoryDir(projects, "/src/app"), MemoryDir(projects, "/src/lib"), MemoryDir(projects, "/src/web")
	const libID, webID = "git:example.com/acme/lib", "git:example.com/acme/web"
	write(t, mine, "n.md", "bob's")
	write(t, mine, "m.md", "bob's too")
	write(t, anns, "n.md", "ann's")
	write(t, namesake, "MEMORY.md", "ann's list")
	s := &Syncer{Client: machine{bob, "a"}}
	s.Sync(ctx, []Project{{project, mine}})
	before := &Syncer{Client: machine{newHub(), "a"}}
	before.Sync(ctx, []Project{{libID, anns}, {webID, namesake}})
	bob.notes[webID+"/MEMORY.md"] = hubproto.MemoryNote{Project: webID, Name: "MEMORY.md", Body: "bob's list", Version: hubproto.MemoryVersion("bob's list")}
	// Changed on another machine since the last sync here.
	bob.notes[project+"/m.md"] = hubproto.MemoryNote{Project: project, Name: "m.md", Body: "later", Version: hubproto.MemoryVersion("later")}

	bob.down = true
	if err := s.Disown(ctx, projects, "bob"); err == nil || Held(mine, "bob") || Held(anns, "bob") {
		t.Fatalf("the hub is away: %v", err)
	}
	bob.down = false
	if err := s.Disown(ctx, projects, "bob"); err != nil {
		t.Fatal(err)
	}
	if Held(mine, "bob") || !Held(anns, "bob") || !Held(namesake, "bob") {
		t.Fatalf("held: %v %v %v", Held(mine, "bob"), Held(anns, "bob"), Held(namesake, "bob"))
	}
	if rep := s.SyncFor(ctx, []Project{{project, mine}}, For{Person: "bob"}); len(rep.Held) != 0 || read(t, mine, "m.md") != "later" {
		t.Fatalf("%+v", rep)
	}
}

// The machine comes back to the person: a folder nobody touched meanwhile syncs again, a changed one waits.
func TestNotesOfAMachineGivenBack(t *testing.T) {
	ann, ctx, projects := newHub(), context.Background(), t.TempDir()
	same, changed := MemoryDir(projects, "/src/app"), MemoryDir(projects, "/src/lib")
	both := []Project{{project, same}, {"git:example.com/acme/lib", changed}}
	write(t, same, "n.md", "ann's")
	write(t, changed, "n.md", "ann's")
	s := &Syncer{Client: machine{ann, "a"}}
	s.SyncFor(ctx, both, For{Person: "ann"})
	if err := (&Syncer{Client: machine{newHub(), "a"}}).Disown(ctx, projects, "bob"); err != nil {
		t.Fatal(err)
	}
	if !Held(same, "bob") || !Held(changed, "bob") {
		t.Fatal("not held from bob")
	}
	write(t, changed, "n.md", "bob wrote this")
	if err := s.Disown(ctx, projects, "ann"); err != nil {
		t.Fatal(err)
	}
	if rep := s.SyncFor(ctx, both, For{Person: "ann"}); len(rep.Held) != 1 || Held(same, "ann") || len(rep.Pushed) != 0 {
		t.Fatalf("%+v", rep)
	}
}

// handedClient is a hub where the machine becomes another person's between the pull and the first put.
type handedClient struct{ machine }

func (c handedClient) Put(ctx context.Context, p hubproto.MemoryPut) (hubproto.MemoryPutResult, error) {
	if p.Person != "bob" && p.Person != "" {
		return hubproto.MemoryPutResult{}, errors.New(hubproto.CodePersonChanged)
	}
	return c.machine.Put(ctx, p)
}

// A note says whose memory it is for, so the hub can refuse it when the machine changed hands in the middle of a sync.
func TestAHandoverInTheMiddleOfASync(t *testing.T) {
	bob, dir := newHub(), t.TempDir()
	write(t, dir, "n.md", "ann's")
	s := &Syncer{Client: handedClient{machine{bob, "a"}}}
	if rep := s.SyncFor(context.Background(), []Project{{project, dir}}, For{Person: "ann"}); rep.Err() == nil || len(bob.notes) != 0 {
		t.Fatalf("ann's note went to bob: %+v", rep)
	}
}

type slowClient struct {
	machine
	in, out chan struct{}
}

func (c slowClient) Pull(ctx context.Context, person string, projects []string) ([]hubproto.MemoryNote, error) {
	if projects[0] == project {
		c.in <- struct{}{}
		<-c.out
	}
	return c.machine.Pull(ctx, person, projects)
}

// A sync that hangs holds its own folder only, and nobody waits for that one longer than they said.
func TestASlowSyncHoldsItsFolderOnly(t *testing.T) {
	c := slowClient{machine{newHub(), "a"}, make(chan struct{}), make(chan struct{})}
	s := &Syncer{Client: c}
	d1, d2 := t.TempDir(), t.TempDir()
	write(t, d2, "n.md", "x")
	done := make(chan Report)
	go func() { done <- s.Sync(context.Background(), []Project{{project, d1}}) }()
	<-c.in
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if rep := s.Sync(ctx, []Project{{project, d1}}); !errors.Is(rep.Err(), context.DeadlineExceeded) {
		t.Fatalf("the same folder: %+v", rep)
	}
	if rep := s.Sync(context.Background(), []Project{{"git:example.com/acme/lib", d2}}); len(rep.Pushed) != 1 {
		t.Fatalf("another folder: %+v", rep)
	}
	close(c.out)
	<-done
}

// The answers of the relay: a hub or an agent without the list of projects, a hub without memory, and a refusal.
func TestRelayAnswers(t *testing.T) {
	code, body := 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := &HTTPClient{URL: srv.URL, Secret: []byte("fixture")}
	ctx := context.Background()
	for _, x := range []struct {
		code         int
		body         string
		noList, none bool
	}{
		{http.StatusNotFound, `{"error":"not found"}`, true, true},
		{http.StatusNotImplemented, `{"error":"no"}`, true, true},
		{http.StatusBadGateway, `{"error":"Not found (HTTP 404)"}`, true, true},
		{http.StatusBadGateway, `{"error":"the hub does not answer"}`, false, false},
		{http.StatusServiceUnavailable, `{"error":"off"}`, false, false},
	} {
		code, body = x.code, x.body
		if _, err := c.Projects(ctx, ""); err == nil || errors.Is(err, ErrNoList) != x.noList {
			t.Errorf("%d %s: projects: %v", x.code, x.body, err)
		}
		if _, err := c.Pull(ctx, "", []string{project}); err == nil || errors.Is(err, ErrNotKept) != x.none {
			t.Errorf("%d %s: pull: %v", x.code, x.body, err)
		}
	}
	code, body = http.StatusOK, `{"projects":[{"id":"git:example.com/acme/app","notes":2,"updatedAt":5}]}`
	if got, err := c.Projects(ctx, ""); err != nil || len(got) != 1 || got[0].Notes != 2 {
		t.Errorf("%+v %v", got, err)
	}
}

func TestDeleteTravelsAndOfflineKeepsNotes(t *testing.T) {
	hub := newHub()
	a := &Syncer{Client: machine{hub, "a"}}
	b := &Syncer{Client: machine{hub, "b"}}
	da, db := t.TempDir(), t.TempDir()
	ctx := context.Background()
	write(t, da, "old.md", "stale\n")
	a.Sync(ctx, []Project{{project, da}})
	b.Sync(ctx, []Project{{project, db}})

	os.Remove(filepath.Join(da, "old.md"))
	if rep := a.Sync(ctx, []Project{{project, da}}); len(rep.Deleted) != 1 {
		t.Fatalf("delete: %+v", rep)
	}
	if rep := b.Sync(ctx, []Project{{project, db}}); len(rep.Deleted) != 1 || read(t, db, "old.md") != "<missing>" {
		t.Fatalf("b kept a deleted note: %+v", rep)
	}
	if trash, _ := filepath.Glob(filepath.Join(db, TrashDir, "*-old.md")); len(trash) != 1 {
		t.Fatalf("no copy in the trash: %v", trash)
	}
	// The deleted note does not come back from a machine that never changed it.
	a.Sync(ctx, []Project{{project, da}})
	if read(t, da, "old.md") != "<missing>" {
		t.Fatal("the note came back")
	}

	hub.down = true
	write(t, db, "new.md", "written offline\n")
	rep := b.Sync(ctx, []Project{{project, db}})
	if len(rep.Errors) == 0 || read(t, db, "new.md") != "written offline\n" {
		t.Fatalf("offline: %+v", rep)
	}
	hub.down = false
	if rep := b.Sync(ctx, []Project{{project, db}}); len(rep.Pushed) != 1 {
		t.Fatalf("retry: %+v", rep)
	}
	projects := t.TempDir()
	dir := MemoryDir(projects, "/src/app")
	write(t, dir, "n.md", "x")
	b.Sync(ctx, []Project{{project, dir}})
	if got := Known(projects); len(got) != 1 || got[0].ID != project || got[0].Dir != dir {
		t.Fatalf("Known: %+v", got)
	}
}

func TestOnlyNotesSync(t *testing.T) {
	hub := newHub()
	a := &Syncer{Client: machine{hub, "a"}}
	da := t.TempDir()
	write(t, da, "note.md", "x")
	write(t, da, "secret.env", "x")
	write(t, da, ".hidden.md", "x")
	write(t, da, ".credentials.json", "x")
	write(t, da, ".claude.json", "x")
	write(t, da, "token.md", "a sign-in")
	a.Refuse = func(body string) error {
		if body == "a sign-in" {
			return errors.New("it has a sign-in")
		}
		return nil
	}
	if rep := a.Sync(context.Background(), []Project{{project, da}, {"", t.TempDir()}}); len(rep.Errors) != 1 {
		t.Fatalf("%+v", rep)
	}
	if len(hub.notes) != 1 {
		t.Fatalf("synced more than notes: %v", hub.notes)
	}
}

func TestProjectNames(t *testing.T) {
	for in, want := range map[string]string{
		"git@example.com:acme/app.git":              "git:example.com/acme/app",
		"https://user:pw@Example.com:443/acme/app/": "git:example.com/acme/app",
		"ssh://git@example.com:22/acme/app.git":     "git:example.com/acme/app",
		"":                                          "",
		"/local/path":                               "",
	} {
		if got := NormalizeRemote(in); got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", in, got, want)
		}
	}
	if got := EntryName("/home/me/src/my_app"); got != "-home-me-src-my-app" {
		t.Errorf("EntryName = %q", got)
	}
}

func TestFolderWithoutRemote(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if got := FolderID(ctx, dir, false); got != "" {
		t.Errorf("a folder without a remote synced: %q", got)
	}
	if got := FolderID(ctx, dir, true); got != "dir:"+filepath.ToSlash(dir) {
		t.Errorf("by path = %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, KeyFile), []byte("team-notes\nignored\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, local := range []bool{false, true} {
		if got := FolderID(ctx, dir, local); got != "dir:team-notes" {
			t.Errorf("by key (local=%v) = %q", local, got)
		}
	}
	// A key that is no key is no key: the folder falls back to what it had.
	if err := os.WriteFile(filepath.Join(dir, KeyFile), []byte("has space\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := FolderKey(dir); got != "" {
		t.Errorf("bad key accepted: %q", got)
	}
	if got := PathID("relative/dir"); got != "" {
		t.Errorf("relative path = %q", got)
	}
	if got := PathID("/with space/dir"); got != "" {
		t.Errorf("path with a space = %q", got)
	}
}

// countingClient refuses every put after the first few and counts the puts it was sent.
type countingClient struct {
	machine
	allow, puts int
}

func (c *countingClient) Put(ctx context.Context, p hubproto.MemoryPut) (hubproto.MemoryPutResult, error) {
	c.puts++
	if c.puts > c.allow {
		return hubproto.MemoryPutResult{}, errors.New("429 rate_limited")
	}
	return c.machine.Put(ctx, p)
}

// A refused put stops the others of the sync: one request per note would only hammer a hub that asked for a pause.
func TestRefusedPutHoldsTheRest(t *testing.T) {
	hub := newHub()
	dir := t.TempDir()
	for i := 0; i < 20; i++ {
		write(t, dir, string(rune('a'+i))+".md", "note")
	}
	c := &countingClient{machine: machine{hub, "a"}, allow: 3}
	rep := (&Syncer{Client: c}).Sync(context.Background(), []Project{{ID: project, Dir: dir}})
	if c.puts != 4 || len(rep.Pushed) != 3 || len(rep.Errors) != 1 {
		t.Fatalf("puts %d, pushed %d, errors %v", c.puts, len(rep.Pushed), rep.Errors)
	}
	c.allow = 100
	rep = (&Syncer{Client: c}).Sync(context.Background(), []Project{{ID: project, Dir: dir}})
	if len(rep.Pushed) != 17 || len(rep.Errors) != 0 {
		t.Fatalf("next sync pushed %d, errors %v", len(rep.Pushed), rep.Errors)
	}
}

func TestAutoMemoryDirAndResolve(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	cwd := "/home/u/workspace/app"

	// Without settings.json, ResolveMemoryDir falls back to the per-cwd folder.
	wantFallback := MemoryDir(filepath.Join(claudeDir, "projects"), cwd)
	if got := ResolveMemoryDir(claudeDir, home, cwd); got != wantFallback {
		t.Fatalf("fallback = %q, want %q", got, wantFallback)
	}

	// With ~/ autoMemoryDirectory, it expands under home.
	write(t, claudeDir, "settings.json", `{"autoMemoryDirectory":"~/.claude/projects/shared/memory"}`)
	wantTilde := filepath.Join(home, ".claude", "projects", "shared", "memory")
	if got := AutoMemoryDir(claudeDir, home); got != wantTilde {
		t.Fatalf("tilde = %q, want %q", got, wantTilde)
	}
	if got := ResolveMemoryDir(claudeDir, home, cwd); got != wantTilde {
		t.Fatalf("resolve tilde = %q, want %q", got, wantTilde)
	}

	// Relative paths are ignored and fall back to per-cwd.
	write(t, claudeDir, "settings.json", `{"autoMemoryDirectory":"relative/memory"}`)
	if got := AutoMemoryDir(claudeDir, home); got != "" {
		t.Fatalf("relative = %q, want empty", got)
	}
	if got := ResolveMemoryDir(claudeDir, home, cwd); got != wantFallback {
		t.Fatalf("resolve relative = %q, want %q", got, wantFallback)
	}
}

// A note that grew over the limit, or cannot be read, is there: it is neither deleted in the hub nor replaced.
func TestNoteThatCannotSyncIsNotADeletedOne(t *testing.T) {
	ctx := context.Background()
	hub := newHub()
	a, b := &Syncer{Client: machine{hub, "a"}}, &Syncer{Client: machine{hub, "b"}}
	da, db := t.TempDir(), t.TempDir()
	write(t, da, "log.md", "start\n")
	a.Sync(ctx, []Project{{project, da}})
	b.Sync(ctx, []Project{{project, db}})

	big := strings.Repeat("x", hubproto.MemoryMaxNote+1)
	write(t, da, "log.md", big)
	rep := a.Sync(ctx, []Project{{project, da}})
	if len(rep.Deleted) != 0 || len(rep.Errors) != 1 {
		t.Fatalf("a note over the limit: %+v", rep)
	}
	b.Sync(ctx, []Project{{project, db}})
	if got := read(t, db, "log.md"); got != "start\n" {
		t.Fatalf("the other machine has %q", got)
	}

	write(t, db, "log.md", "edit b\n")
	b.Sync(ctx, []Project{{project, db}})
	a.Sync(ctx, []Project{{project, da}})
	if read(t, da, "log.md") != big {
		t.Fatal("the big note was replaced by the other version")
	}

	// Under the limit again, it is an edit of a stale version: a conflict that keeps both.
	write(t, da, "log.md", "short a\n")
	rep = a.Sync(ctx, []Project{{project, da}})
	if len(rep.Conflicts) != 1 || len(rep.Errors) != 0 || read(t, da, "log.md") != "short a\n" || read(t, da, rep.Conflicts[0].Copy) != "edit b\n" {
		t.Fatalf("after it shrank: %+v", rep)
	}
}

// The same for a note that cannot be read, and for one that became a link: the hub's text is not written over either.
func TestUnreadableOrLinkedNoteStays(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	ctx := context.Background()
	hub := newHub()
	a, b := &Syncer{Client: machine{hub, "a"}}, &Syncer{Client: machine{hub, "b"}}
	da, db := t.TempDir(), t.TempDir()
	write(t, da, "closed.md", "v1\n")
	write(t, da, "link.md", "v1\n")
	a.Sync(ctx, []Project{{project, da}})
	b.Sync(ctx, []Project{{project, db}})

	closed, link, own := filepath.Join(da, "closed.md"), filepath.Join(da, "link.md"), filepath.Join(t.TempDir(), "own.md")
	for _, err := range []error{os.Chmod(closed, 0), os.Remove(link), os.WriteFile(own, []byte("own\n"), 0o600), os.Symlink(own, link)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if rep := a.Sync(ctx, []Project{{project, da}}); len(rep.Deleted) != 0 || len(rep.Errors) != 2 {
		t.Fatalf("notes that cannot sync: %+v", rep)
	}
	write(t, db, "closed.md", "v2\n")
	write(t, db, "link.md", "v2\n")
	b.Sync(ctx, []Project{{project, db}})
	if rep := a.Sync(ctx, []Project{{project, da}}); len(rep.Pulled) != 0 || len(rep.Errors) != 2 {
		t.Fatalf("after the other machine's edit: %+v", rep)
	}
	if to, err := os.Readlink(link); err != nil || to != own {
		t.Errorf("the link was replaced: %q %v", to, err)
	}

	// Readable again: the other version arrives as usual.
	if err := os.Chmod(closed, 0o600); err != nil {
		t.Fatal(err)
	}
	a.Sync(ctx, []Project{{project, da}})
	if got := read(t, da, "closed.md"); got != "v2\n" {
		t.Errorf("after it could be read again: %q", got)
	}
}
