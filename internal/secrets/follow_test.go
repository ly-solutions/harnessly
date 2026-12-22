package secrets_test

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// followSafe is a machine's safe over the person's folder in kv.
func followSafe(t *testing.T, kv secrets.KV) (*secrets.Safe, *secrets.Remote) {
	t.Helper()
	dir := t.TempDir()
	r := secrets.NewRemote(kv, "me", dir)
	return &secrets.Safe{Local: secrets.Open(dir, filepath.Join(dir, "key")), Primary: r, Where: secrets.WhereVault}, r
}

func TestRaiseMovesASecretWithItsLimitsAndOverwritesNothing(t *testing.T) {
	kv := secretstest.New()
	s, r := followSafe(t, kv)
	if _, _, err := s.Local.PutAsked(secrets.Ask{Name: "limited", Project: "p", Origin: "https://a.example"}, "value-a"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plain", "taken"} {
		if _, _, err := s.Local.Put(name, "value-of-"+name); err != nil {
			t.Fatal(err)
		}
	}
	kv.Data["me/taken"] = map[string]string{"value": "the hub's"}

	if err := s.Raise("", "limited", "limited", "https://b.example", nil); err != nil {
		t.Fatal(err)
	}
	value, v, err := r.Peek("limited")
	if err != nil || value != "value-a" || !slices.Equal(v.Origins, []string{"https://a.example"}) || !slices.Equal(v.Projects, []string{"p"}) {
		t.Fatalf("the limits did not go with the value: %+v %v", v, err)
	}
	if err := s.Raise("", "plain", "plain-2", "https://b.example/v1", nil); err != nil {
		t.Fatal(err)
	}
	if _, v, err := r.Peek("plain-2"); err != nil || len(v.Origins) != 0 {
		t.Fatalf("an address with a path is no site: %+v %v", v, err)
	}
	if err := s.Raise("", "plain", "plain", "https://b.example", nil); err != nil {
		t.Fatal(err)
	}
	if _, v, _ := r.Peek("plain"); !slices.Equal(v.Origins, []string{"https://b.example"}) {
		t.Fatalf("not limited to its server: %+v", v)
	}
	if err := s.Raise("", "taken", "taken", "", nil); secrets.ReasonOf(err) != secrets.ReasonExists || kv.Data["me/taken"]["value"] != "the hub's" {
		t.Fatalf("overwritten: %v %v", err, kv.Data["me/taken"])
	}
	no := errors.New("not this one")
	if err := s.Raise("", "plain", "other", "", func(string) error { return no }); !errors.Is(err, no) || kv.Data["me/other"] != nil {
		t.Fatalf("a refused value went up: %v", err)
	}
	// A server that cannot list its names moves nothing, and does not read as one without the secret.
	kv.Down = true
	if err := s.Raise("", "plain", "late", "", nil); secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Fatalf("the server is away: %v", err)
	}
	if _, err := r.Names(); secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Fatalf("names: %v", err)
	}
	if _, err := r.Who(); !errors.Is(err, secrets.ErrWhoUnknown) {
		t.Fatalf("who: %v", err)
	}
}

func TestASecretIsNotGivenForAnotherServer(t *testing.T) {
	kv := secretstest.New()
	s, _ := followSafe(t, kv)
	for name, store := range map[string]secrets.Provider{"file": s.Local, "server": s.Primary} {
		if _, _, err := store.PutAsked(secrets.Ask{Name: "bound", Origin: "https://a.example"}, "v"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.Put("free", "v"); err != nil {
			t.Fatal(err)
		}
		for _, server := range []string{"https://b.example", "http://10.0.0.7:8000", "http://a.example"} {
			if _, err := store.Reveal([]string{"bound"}, secrets.Use{Server: server}); secrets.ReasonOf(err) != secrets.ReasonOriginDenied {
				t.Errorf("%s: given for %s: %v", name, server, err)
			}
			if _, err := store.Reveal([]string{"free"}, secrets.Use{Server: server}); err != nil {
				t.Errorf("%s: a secret with no site recorded is given as before: %v", name, err)
			}
		}
		if got, err := store.Reveal([]string{"bound"}, secrets.Use{Server: "https://a.example"}); err != nil || got["bound"] != "v" {
			t.Errorf("%s: its own server: %v", name, err)
		}
	}
}

func TestRenameKeepsTheValueAndRefusesATakenName(t *testing.T) {
	s, _ := followSafe(t, secretstest.New())
	if _, _, err := s.Local.PutAsked(secrets.Ask{Name: "old", Origin: "https://a.example"}, "v"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Local.Put("other", "w"); err != nil {
		t.Fatal(err)
	}
	if err := s.Local.Rename("old", "other"); secrets.ReasonOf(err) != secrets.ReasonExists {
		t.Fatalf("a taken name: %v", err)
	}
	if err := s.Local.Rename("old", "new"); err != nil {
		t.Fatal(err)
	}
	value, v, err := s.Local.Peek("new")
	if err != nil || value != "v" || v.Name != "new" || len(v.Origins) != 1 || s.Local.Has("old") {
		t.Fatalf("renamed: %+v %v", v, err)
	}
}
