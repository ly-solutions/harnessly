package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// Machines that changed hands before the hub kept who had them: a transfer has its moment from the journal, and one
// registered anew is known by its name, account and platform, when the other person's was not seen since.
func TestMachinesThatChangedHandsBeforeTheUpgrade(t *testing.T) {
	ctx := context.Background()
	url := "sqlite://" + filepath.Join(t.TempDir(), "hub.db")
	old, err := OpenWith(ctx, url, Options{Last: 154})
	if err != nil {
		t.Fatal(err)
	}
	s := old.S()
	for _, id := range []string{"alice", "bob"} {
		if err := s.CreateUser(ctx, &User{ID: id, Email: id + "@example.com"}); err != nil {
			t.Fatal(err)
		}
	}
	space, apart := &Space{Slug: "acme", Name: "Acme", CreatedBy: "alice"}, &Space{Slug: "apart", Name: "Apart", CreatedBy: "alice"}
	for _, sp := range []*Space{space, apart} {
		if err := s.CreateSpace(ctx, sp); err != nil {
			t.Fatal(err)
		}
	}
	at := func(day int) time.Time { return time.Date(2026, 11, day, 10, 0, 0, 0, time.UTC) }
	add := func(id, host, by, connected string, sp *Space, made, seen int) {
		t.Helper()
		last := at(seen)
		if err := s.CreateMachine(ctx, &Machine{ID: id, SpaceID: sp.ID, Name: host, Hostname: host, OS: "linux", Arch: "amd64", UnixUser: "root",
			KeyPub: id, CreatedBy: by, ConnectedBy: connected, CreatedAt: at(made), LastSeenAt: &last}); err != nil {
			t.Fatal(err)
		}
	}
	add("a-gone", "one", "alice", "", space, 1, 4)
	add("b-anew", "one", "bob", "", space, 5, 20)
	add("a-lives", "two", "alice", "", space, 1, 20)
	add("b-namesake", "two", "bob", "", space, 5, 20)
	add("a-apart", "three", "alice", "", apart, 1, 4)
	add("b-stranger", "three", "bob", "", space, 5, 20)
	add("given", "four", "bob", "alice", space, 1, 20)
	if err := s.AddAuthEvent(ctx, AuthEvent{UserID: "alice", Kind: "machine_owner_changed", Detail: "given", CreatedAt: at(9)}); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := OpenWith(ctx, url, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for id, want := range map[string]*time.Time{"b-anew": new(at(5)), "given": new(at(9)), "a-gone": nil, "a-lives": nil, "b-namesake": nil, "b-stranger": nil} {
		m, err := db.S().MachineByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		who, since := m.Before()
		if want == nil && who != "" || want != nil && (who != "alice" || since == nil || !since.Equal(*want)) {
			t.Errorf("%s: before it was %q's, since %v", id, who, since)
		}
	}
}
