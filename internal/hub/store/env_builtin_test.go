package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A database of the version before the table is upgraded with its people in it; the switches go with their person.
func TestEnvBuiltinOffs(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		exerciseEnvBuiltinOffs(t, "sqlite://"+filepath.Join(t.TempDir(), "upgrade.db"), "")
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := envURL(t, "HUB_TEST_POSTGRES_URL")
		_, schema := freshSchema(t, dsn)
		exerciseEnvBuiltinOffs(t, dsn, schema)
	})
}

func exerciseEnvBuiltinOffs(t *testing.T, dsn, schema string) {
	ctx := context.Background()
	old, err := OpenWith(ctx, dsn, Options{Schema: schema, Last: 154})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(ctx, `INSERT INTO users (id,email,name,created_at) VALUES ('alice','alice@example.com','Alice',1),('bob','bob@example.com','Bob',2)`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := OpenWith(ctx, dsn, Options{Schema: schema, Check: CheckStrict})
	if err != nil {
		t.Fatalf("the upgrade: %v", err)
	}
	defer db.Close()
	s, now := db.S(), time.UnixMilli(1_700_000_000_000)
	const gateway, other = "builtin-installation-company-gateway", "builtin-installation-other"
	if off, err := s.EnvBuiltinOffs(ctx, "alice"); err != nil || len(off) != 0 {
		t.Fatalf("after the upgrade: %v %v", off, err)
	}
	for _, sw := range []struct {
		user, item string
		off        bool
	}{{"alice", gateway, true}, {"alice", gateway, true}, {"alice", other, true}, {"alice", other, false}, {"bob", other, true}} {
		if err := s.SetEnvBuiltinOff(ctx, sw.user, sw.item, sw.off, now); err != nil {
			t.Fatal(sw, err)
		}
	}
	if off, err := s.EnvBuiltinOffs(ctx, "alice"); err != nil || len(off) != 1 || !off[gateway] {
		t.Fatalf("alice: %v %v", off, err)
	}
	if all, err := s.AllEnvBuiltinOffs(ctx); err != nil || len(all) != 2 || !all["bob"][other] || all["bob"][gateway] {
		t.Fatalf("everybody: %v %v", all, err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM users WHERE id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	if all, err := s.AllEnvBuiltinOffs(ctx); err != nil || len(all) != 1 || all["alice"] != nil {
		t.Fatalf("a removed person's switches stayed: %v %v", all, err)
	}
}
