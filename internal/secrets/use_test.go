package secrets_test

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// The place of the safe changes under readers; whoever holds it sees the new one, and nothing moves by itself.
func TestTheSafeChangesPlaceWhileItIsRead(t *testing.T) {
	dir := t.TempDir()
	safe := &secrets.Safe{Local: secrets.Open(dir, filepath.Join(t.TempDir(), "k"))}
	if _, _, err := safe.Put("old", "from-file"); err != nil {
		t.Fatal(err)
	}
	kv := secretstest.New()
	remote := secrets.NewRemote(kv, "me", dir)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if v, err := safe.Reveal([]string{"old"}, secrets.Use{}); err != nil || v["old"] != "from-file" {
					t.Errorf("old: %v %v", v, err)
					return
				}
				if views, err := safe.List(); err != nil || len(views) == 0 {
					t.Errorf("list: %v %v", views, err)
					return
				}
				_, _ = safe.Lookup("old", "")
			}
		}()
	}
	for range 20 {
		safe.Use(remote, remote, secrets.WhereVault, true)
		safe.Use(nil, nil, "", false)
	}
	safe.Use(remote, remote, secrets.WhereVault, true)
	close(stop)
	wg.Wait()

	if len(kv.Data) != 0 {
		t.Errorf("secrets went to the server by themselves: %v", len(kv.Data))
	}
	if v, _, err := safe.Put("new", "to-server"); err != nil || v.Where != secrets.WhereVault || safe.Local.Has("new") {
		t.Errorf("a new secret goes to the server alone: %+v %v", v, err)
	}
	views, err := safe.List()
	if err != nil || len(views) != 2 || views[0].Where != secrets.WhereVault || views[1].Where != secrets.WhereLocal {
		t.Errorf("each says where it is: %+v %v", views, err)
	}
}

// An outage does not send the safe back to the file: what only the file has stays in use, what the server keeps is
// unavailable, and a new secret is refused rather than kept here.
func TestAnOutageKeepsTheFilesOwnSecrets(t *testing.T) {
	dir := t.TempDir()
	local := secrets.Open(dir, filepath.Join(t.TempDir(), "k"))
	put := func(name, value string) {
		t.Helper()
		if _, _, err := local.Put(name, value); err != nil {
			t.Fatal(err)
		}
	}
	put("mine", "m")
	kv := secretstest.New()
	remote := secrets.NewRemote(kv, "me", dir)
	safe := &secrets.Safe{Local: local}
	safe.Use(remote, remote, secrets.WhereVault, true)
	if _, _, err := safe.Put("shared", "s"); err != nil {
		t.Fatal(err)
	}
	put("shared", "stale") // a copy of the file the server's value is over
	kv.Down = true
	if v, err := safe.Reveal([]string{"mine"}, secrets.Use{}); err != nil || v["mine"] != "m" {
		t.Errorf("the file's own secret: %v %v", v, err)
	}
	if v, err := safe.Reveal([]string{"shared"}, secrets.Use{}); secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Errorf("a secret of the server was answered from the file: %v %v", v, err)
	}
	if _, _, err := safe.Put("another", "x"); secrets.ReasonOf(err) != secrets.ReasonUnavailable || local.Has("another") {
		t.Errorf("a new secret landed in the file: %v", err)
	}
	views, away, err := safe.ListAway()
	if err != nil || secrets.ReasonOf(away) != secrets.ReasonUnavailable || len(views) != 2 || views[0].Where != secrets.WhereLocal {
		t.Errorf("list: %+v %v %v", views, away, err)
	}
	// A machine whose operator chose the server keeps today's answer.
	safe.Use(remote, remote, secrets.WhereVault, false)
	if _, err := safe.Reveal([]string{"mine"}, secrets.Use{}); secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Errorf("the chosen server: %v", err)
	}
	if _, err := safe.List(); err == nil {
		t.Error("the chosen server: a list without the server")
	}
}

// A machine given a shared safe by default does not send its apps' old secrets there; a new value goes.
func TestAppSecretsOfBeforeStayApart(t *testing.T) {
	kv, dir, key := secretstest.New(), t.TempDir(), filepath.Join(t.TempDir(), "k")
	open := func(now bool) *secrets.Store {
		t.Helper()
		s := secrets.Open(dir, key)
		if err := s.KeepApart(now); err != nil {
			t.Fatal(err)
		}
		s.SetShared(secrets.NewRemote(kv, "me", dir))
		return s
	}
	if err := secrets.Open(dir, key).PutApp("acme.inbox", "token", "t0"); err != nil {
		t.Fatal(err)
	}
	s := open(false)
	if n := s.ShareApps(); n != 0 {
		t.Errorf("%d went up at start", n)
	}
	if got, err := s.RevealApp("acme.inbox", []string{"token"}); err != nil || got["token"] != "t0" || len(kv.Data) != 0 {
		t.Errorf("a use: %v %v, on the server %d", got, err, len(kv.Data))
	}
	// A value put while the server is away goes up after a restart: the names of before are not taken again.
	kv.Down = true
	if err := s.PutApp("acme.inbox", "second", "t1"); err != nil {
		t.Fatal(err)
	}
	kv.Down = false
	s = open(false)
	if n := s.ShareApps(); n != 1 || len(kv.Data) != 1 {
		t.Errorf("after a restart %d went up", n)
	}
	if err := s.PutApp("acme.inbox", "token", "t2"); err != nil || len(kv.Data) != 2 {
		t.Errorf("a new value of an old secret goes up: %v, on the server %d", err, len(kv.Data))
	}
	// The operator who turns the hub's safe on shares everything, as before.
	other := secrets.Open(t.TempDir(), key)
	if err := other.PutApp("acme.inbox", "third", "t3"); err != nil {
		t.Fatal(err)
	}
	if err := other.KeepApart(false); err != nil {
		t.Fatal(err)
	}
	other.SetShared(secrets.NewRemote(kv, "me", t.TempDir()))
	other.ShareAll()
	if n := other.ShareApps(); n != 1 {
		t.Errorf("by the operator's word %d went up", n)
	}
}
