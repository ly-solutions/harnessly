package store

import "testing"

// TestSchemaSnapshotsAgree needs no Postgres: a migration regenerated on SQLite only leaves the other snapshot behind,
// and a hub on Postgres then warns of a table it does not expect.
func TestSchemaSnapshotsAgree(t *testing.T) {
	lite, err := ExpectedSchema(SQLite)
	if err != nil {
		t.Fatal(err)
	}
	pg, err := ExpectedSchema(Postgres)
	if err != nil {
		t.Fatal(err)
	}
	columns := func(tb Table) map[string]bool {
		m := map[string]bool{}
		for _, c := range tb.Columns {
			m[c.Name] = true
		}
		return m
	}
	for name, a := range lite.Tables {
		b, ok := pg.Tables[name]
		if !ok {
			t.Errorf("postgres.json has no table %s", name)
			continue
		}
		x, y := columns(a), columns(b)
		for c := range x {
			if !y[c] {
				t.Errorf("postgres.json has no column %s.%s", name, c)
			}
		}
		for c := range y {
			if !x[c] {
				t.Errorf("sqlite.json has no column %s.%s", name, c)
			}
		}
	}
	for name := range pg.Tables {
		if _, ok := lite.Tables[name]; !ok {
			t.Errorf("sqlite.json has no table %s", name)
		}
	}
}
