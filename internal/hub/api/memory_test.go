package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func memoryPost(t *testing.T, s *hubtest.Stack, m *hubtest.Agent, path string, body any) hubtest.Resp {
	t.Helper()
	host, _ := hubproto.DialHost(s.Cfg.PublicURL)
	auth, _ := hubproto.SignMemory(m.Priv, m.MachineID, s.Clock.Now(), host)
	return s.Browser().Do("POST", path, body, "Authorization", auth)
}

func memoryPull(t *testing.T, s *hubtest.Stack, m *hubtest.Agent, projects ...string) []hubproto.MemoryNote {
	t.Helper()
	r := memoryPost(t, s, m, hubproto.MemoryPullPath, hubproto.MemoryPull{Projects: projects})
	if r.Code != http.StatusOK {
		t.Fatalf("pull: %s", r)
	}
	var out hubproto.MemoryNotes
	r.JSON(&out)
	return out.Notes
}

func memoryPut(t *testing.T, s *hubtest.Stack, m *hubtest.Agent, put hubproto.MemoryPut) hubproto.MemoryPutResult {
	t.Helper()
	r := memoryPost(t, s, m, hubproto.MemoryPutPath, put)
	if r.Code != http.StatusOK {
		t.Fatalf("put: %s", r)
	}
	var out hubproto.MemoryPutResult
	r.JSON(&out)
	return out
}

// A note one machine of a person writes, another machine of the same person reads; a machine of another person, in
// the same space, sees none of it and cannot write over it.
func TestMemorySharedByThePersonOnly(t *testing.T) {
	s := hubtest.New(t, hubtest.Env("HUB_MEMORY_SYNC", "on"))
	owner := s.SignIn("owner@example.com")
	other := s.SignIn("other@example.com")
	space, _ := owner.NewSpace("Acme")
	owner.Join(space, other)
	// Only an owner of the space adds machines: the other person is one too, and still reads none of the owner's notes.
	if err := s.DB.S().SetRole(context.Background(), space, other.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	a := owner.Machine(space, nil)
	b := owner.Machine(space, nil)
	c := other.Machine(space, nil)
	const project = "git:example.com/acme/app"

	host, _ := hubproto.DialHost(s.Cfg.PublicURL)
	peers, _ := hubproto.SignPeers(a.Priv, a.MachineID, s.Clock.Now(), host)
	if r := s.Browser().Do("POST", hubproto.MemoryPullPath, hubproto.MemoryPull{Projects: []string{project}}, "Authorization", peers); r.Code != http.StatusUnauthorized {
		t.Fatalf("a signature for messages read the memory: %s", r)
	}

	res := memoryPut(t, s, a, hubproto.MemoryPut{Project: project, Name: "deploy.md", Body: "---\nname: deploy\n---\nsynthetic note\n"})
	if res.Note == nil || res.Note.Version != hubproto.MemoryVersion("---\nname: deploy\n---\nsynthetic note\n") {
		t.Fatalf("put: %+v", res)
	}
	got := memoryPull(t, s, b, project)
	if len(got) != 1 || got[0].Name != "deploy.md" || got[0].Body != "---\nname: deploy\n---\nsynthetic note\n" || got[0].Machine == "" {
		t.Fatalf("the other machine of the person: %+v", got)
	}
	if got := memoryPull(t, s, c, project); len(got) != 0 {
		t.Fatalf("another person read the note: %+v", got)
	}
	// The other person writes the same name: it lands in their own memory, the owner's note is untouched.
	if res := memoryPut(t, s, c, hubproto.MemoryPut{Project: project, Name: "deploy.md", Body: "theirs"}); res.Note == nil {
		t.Fatalf("other's put: %+v", res)
	}
	if got := memoryPull(t, s, a, project); len(got) != 1 || got[0].Body != "---\nname: deploy\n---\nsynthetic note\n" {
		t.Fatalf("another person wrote over the owner's note: %+v", got)
	}
	// Nothing in the body can name a person: an unknown field is ignored.
	if r := memoryPost(t, s, c, hubproto.MemoryPullPath, map[string]any{"projects": []string{project}, "person": "owner@example.com"}); r.Code != http.StatusOK {
		t.Fatalf("pull: %s", r)
	} else {
		var out hubproto.MemoryNotes
		r.JSON(&out)
		if len(out.Notes) != 1 || out.Notes[0].Body != "theirs" {
			t.Fatalf("a claimed person was believed: %+v", out.Notes)
		}
	}
	// Another project of the same person is apart.
	if got := memoryPull(t, s, b, "git:example.com/acme/other"); len(got) != 0 {
		t.Fatalf("another project: %+v", got)
	}
}

// Two machines write the same note from the same version: the second does not overwrite the first, it gets the
// newer note back; a delete leaves a tombstone the others see.
func TestMemoryConflictAndDelete(t *testing.T) {
	s := hubtest.New(t, hubtest.Env("HUB_MEMORY_SYNC", "on"))
	owner := s.SignIn("owner@example.com")
	space, _ := owner.NewSpace("Acme")
	a := owner.Machine(space, nil)
	b := owner.Machine(space, nil)
	const p = "git:example.com/acme/app"
	v1 := memoryPut(t, s, a, hubproto.MemoryPut{Project: p, Name: "n.md", Body: "one"}).Note.Version
	if res := memoryPut(t, s, a, hubproto.MemoryPut{Project: p, Name: "n.md", Body: "from a", Base: v1}); res.Note == nil {
		t.Fatalf("a: %+v", res)
	}
	res := memoryPut(t, s, b, hubproto.MemoryPut{Project: p, Name: "n.md", Body: "from b", Base: v1})
	if res.Note != nil || res.Conflict == nil || res.Conflict.Body != "from a" {
		t.Fatalf("b overwrote a newer note: %+v", res)
	}
	// Writing what is already kept is no conflict.
	if res := memoryPut(t, s, b, hubproto.MemoryPut{Project: p, Name: "n.md", Body: "from a", Base: v1}); res.Note == nil {
		t.Fatalf("same text: %+v", res)
	}
	// A brand-new note over an existing one is a conflict too.
	if res := memoryPut(t, s, b, hubproto.MemoryPut{Project: p, Name: "n.md", Body: "fresh"}); res.Conflict == nil {
		t.Fatalf("a new note overwrote: %+v", res)
	}
	cur := hubproto.MemoryVersion("from a")
	if res := memoryPut(t, s, b, hubproto.MemoryPut{Project: p, Name: "n.md", Delete: true, Base: cur}); res.Note == nil || !res.Note.Deleted {
		t.Fatalf("delete: %+v", res)
	}
	got := memoryPull(t, s, a, p)
	if len(got) != 1 || !got[0].Deleted || got[0].Body != "" || got[0].Version != hubproto.MemoryTombstone {
		t.Fatalf("tombstone: %+v", got)
	}
	if r := memoryPost(t, s, a, hubproto.MemoryPutPath, hubproto.MemoryPut{Project: p, Name: "../x.md", Body: "x"}); r.Code != http.StatusBadRequest {
		t.Fatalf("a path as a name: %s", r)
	}
}

// A revoked machine, and a machine whose person left its space, reach no memory.
func TestMemoryRevokedAndReassigned(t *testing.T) {
	s := hubtest.New(t, hubtest.Env("HUB_MEMORY_SYNC", "on"))
	owner := s.SignIn("owner@example.com")
	guest := s.SignIn("guest@example.com")
	space, _ := owner.NewSpace("Acme")
	owner.Join(space, guest)
	if err := s.DB.S().SetRole(context.Background(), space, guest.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	a := owner.Machine(space, nil)
	g := guest.Machine(space, nil)
	const p = "git:example.com/acme/app"
	memoryPut(t, s, g, hubproto.MemoryPut{Project: p, Name: "n.md", Body: "guest's"})

	ctx := context.Background()
	if _, err := s.DB.S().RevokeMachine(ctx, a.MachineID, s.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	if r := memoryPost(t, s, a, hubproto.MemoryPullPath, hubproto.MemoryPull{Projects: []string{p}}); r.Code == http.StatusOK {
		t.Fatalf("a revoked machine pulled: %s", r)
	}
	if err := s.DB.S().RemoveMember(ctx, space, guest.ID); err != nil {
		t.Fatal(err)
	}
	if r := memoryPost(t, s, g, hubproto.MemoryPullPath, hubproto.MemoryPull{Projects: []string{p}}); r.Code != http.StatusForbidden {
		t.Fatalf("a machine whose person left the space pulled: %s", r)
	}
}

// The list of projects names the machine owner's own, with what is there now and the last change, a removal included.
// A machine that means the memory of its owner before (it asked whose it is a moment before the transfer) is refused.
func TestMemoryMeantForThePersonBefore(t *testing.T) {
	s := hubtest.New(t, hubtest.Env("HUB_MEMORY_SYNC", "on"))
	ann, bob := s.SignIn("ann@example.com"), s.SignIn("bob@example.com")
	space, _ := ann.NewSpace("Acme")
	ann.Join(space, bob)
	m := ann.Machine(space, nil)
	calls := func(person string) map[string]any {
		f := hubproto.MemoryFor{Person: hubproto.PersonTag(person)}
		return map[string]any{
			hubproto.MemoryPutPath:      hubproto.MemoryPut{Project: "git:example.com/a/b", Name: "n.md", Body: "x", MemoryFor: f},
			hubproto.MemoryPullPath:     hubproto.MemoryPull{Projects: []string{}, MemoryFor: f},
			hubproto.MemoryProjectsPath: f,
		}
	}
	for path, body := range calls(ann.ID) {
		if r := memoryPost(t, s, m, path, body); r.Code != http.StatusOK {
			t.Errorf("%s for its owner: %s", path, r)
		}
	}
	for path, body := range calls(bob.ID) {
		if r := memoryPost(t, s, m, path, body); r.Code != http.StatusConflict || r.Err() != hubproto.CodePersonChanged {
			t.Errorf("%s for somebody else: %s", path, r)
		}
	}
	if list, err := s.DB.S().MemoryProjects(context.Background(), bob.ID, 10); err != nil || len(list) != 0 {
		t.Errorf("written: %v %v", list, err)
	}
}

func TestMemoryProjects(t *testing.T) {
	s := hubtest.New(t, hubtest.Env("HUB_MEMORY_SYNC", "on"))
	owner, other := s.SignIn("owner@example.com"), s.SignIn("other@example.com")
	space, _ := owner.NewSpace("Acme")
	owner.Join(space, other)
	ctx := context.Background()
	if err := s.DB.S().SetRole(ctx, space, other.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	a, b, c := owner.Machine(space, nil), owner.Machine(space, nil), other.Machine(space, nil)
	list := func(m *hubtest.Agent) []hubproto.MemoryProject {
		t.Helper()
		r := memoryPost(t, s, m, hubproto.MemoryProjectsPath, map[string]any{"person": "owner@example.com"})
		if r.Code != http.StatusOK {
			t.Fatalf("projects: %s", r)
		}
		var out hubproto.MemoryProjects
		r.JSON(&out)
		if out.Projects == nil {
			t.Fatalf("no list at all: %s", r)
		}
		return out.Projects
	}
	if got := list(a); len(got) != 0 {
		t.Fatalf("before the first note: %+v", got)
	}
	const app, lib = "git:example.com/acme/app", "git:example.com/acme/lib"
	memoryPut(t, s, a, hubproto.MemoryPut{Project: lib, Name: "one.md", Body: "one"})
	time.Sleep(3 * time.Millisecond)
	memoryPut(t, s, a, hubproto.MemoryPut{Project: app, Name: "one.md", Body: "one"})
	memoryPut(t, s, a, hubproto.MemoryPut{Project: app, Name: "two.md", Body: "two"})
	got := list(b)
	if len(got) != 2 || got[0].ID != app || got[0].Notes != 2 || got[1].ID != lib || got[1].Notes != 1 || got[1].UpdatedAt == 0 {
		t.Fatalf("the other machine of the person: %+v", got)
	}
	if theirs := list(c); len(theirs) != 0 {
		t.Fatalf("another person's machine sees %+v", theirs)
	}
	time.Sleep(3 * time.Millisecond)
	memoryPut(t, s, a, hubproto.MemoryPut{Project: lib, Name: "one.md", Delete: true, Base: hubproto.MemoryVersion("one")})
	if after := list(b); len(after) != 2 || after[0].ID != lib || after[0].Notes != 0 || after[0].UpdatedAt <= got[0].UpdatedAt {
		t.Fatalf("after a removal: %+v", after)
	}

	refused := func(what string, m *hubtest.Agent) {
		t.Helper()
		if r := memoryPost(t, s, m, hubproto.MemoryProjectsPath, map[string]any{}); r.Code == http.StatusOK || strings.Contains(r.String(), "example.com") {
			t.Errorf("%s: %s", what, r)
		}
	}
	host, _ := hubproto.DialHost(s.Cfg.PublicURL)
	peers, _ := hubproto.SignPeers(a.Priv, a.MachineID, s.Clock.Now(), host)
	if r := s.Browser().Do("POST", hubproto.MemoryProjectsPath, map[string]any{}, "Authorization", peers); r.Code != http.StatusUnauthorized {
		t.Errorf("a signature for messages: %s", r)
	}
	handed := owner.Machine(space, nil)
	if err := s.DB.S().SetMachineOwner(ctx, handed.MachineID, other.ID); err != nil {
		t.Fatal(err)
	}
	refused("handed over and not accepted", handed)
	if _, err := s.DB.S().RevokeMachine(ctx, b.MachineID, s.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	refused("revoked", b)
	off := owner.Machine(space, nil)
	now := s.Clock.Now()
	if err := s.DB.S().SetMachineDisabled(ctx, off.MachineID, &now); err != nil {
		t.Fatal(err)
	}
	refused("disabled", off)
	if err := s.DB.S().RemoveMember(ctx, space, other.ID); err != nil {
		t.Fatal(err)
	}
	refused("its person left the space", c)

	without := hubtest.New(t)
	o := without.SignIn("owner@example.com")
	sp, _ := o.NewSpace("Acme")
	if r := memoryPost(t, without, o.Machine(sp, nil), hubproto.MemoryProjectsPath, map[string]any{}); r.Code != http.StatusNotFound {
		t.Errorf("without HUB_MEMORY_SYNC: %s", r)
	}
}

func TestMemoryOffByDefault(t *testing.T) {
	s := hubtest.New(t)
	owner := s.SignIn("owner@example.com")
	space, _ := owner.NewSpace("Acme")
	a := owner.Machine(space, nil)
	if r := memoryPost(t, s, a, hubproto.MemoryPullPath, hubproto.MemoryPull{}); r.Code != http.StatusNotFound {
		t.Fatalf("memory without HUB_MEMORY_SYNC: %s", r)
	}
}
