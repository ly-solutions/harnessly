package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestSessionSumsSQLite(t *testing.T)   { exerciseSessionSums(t, openTest(t)) }
func TestSessionSumsPostgres(t *testing.T) { exerciseSessionSums(t, openPostgres(t)) }

// exerciseSessionSums: the sums kept in usage_session_sums are the sums of the calls, after every way they change — a
// call taken, a call priced and summed again, the organization summed anew — subagents and long calls included.
func exerciseSessionSums(t *testing.T, db *DB) {
	ctx := context.Background()
	s := db.S()
	const key = "space:sums"
	for _, x := range []AgentSession{
		{SessionKey: "top"}, {SessionKey: "sub", ParentKey: "top"}, {SessionKey: "other"},
	} {
		x.OrgKey, x.Provider, x.Funding, x.Origin, x.Attribution, x.StartedAt, x.Seq, x.UpdatedAt = key, "claude", FundingOrg, "live", "guessed", 1000, 1, 1000
		if _, err := s.PutSession(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	add := func(session, model string, input int64, list *int64) {
		n++
		c := UsageCall{OrgKey: key, Provider: "claude", MsgKey: fmt.Sprintf("m%d", n), SessionKey: session, Ts: 3600000 + int64(n), Model: model,
			Input: input, Output: 7, CacheRead: 100, CacheWrite5m: 3, CacheWrite1h: 2, ListCostMicros: list, ReceivedAt: 1}
		if ok, err := s.AddCall(ctx, c); err != nil || !ok {
			t.Fatalf("add %v %v", ok, err)
		}
	}
	add("top", "opus", 10, i64(100))
	add("top", "opus", 300000, i64(5000))
	add("sub", "opus", 20, i64(200))
	add("sub", "haiku", 260000, nil)
	add("other", "opus", 1, i64(1))
	refs := []SessionRef{{key, "claude", "top"}, {key, "claude", "other"}}
	// past sessionChunk the sums are picked from the whole organization's rows: the same answer
	many := slices.Clone(refs)
	for i := range sessionChunk {
		many = append(many, SessionRef{key, "claude", fmt.Sprintf("absent%d", i)})
	}
	same := func(when string) {
		t.Helper()
		for _, c := range []struct {
			refs []SessionRef
			over int64
		}{{refs, 0}, {refs, LongContextTokens}, {many, 0}, {many, LongContextTokens}} {
			refs, over := c.refs, c.over
			got, gotSubs, err := s.sessionSums(ctx, refs, over)
			if err != nil {
				t.Fatal(err)
			}
			want, wantSubs, err := s.sessionSumsFromCalls(ctx, refs, over)
			if err != nil {
				t.Fatal(err)
			}
			order := func(a, b SessionCallSum) int {
				return strings.Compare(a.SessionKey+"/"+a.Model, b.SessionKey+"/"+b.Model)
			}
			slices.SortFunc(got, order)
			slices.SortFunc(want, order)
			if fmt.Sprint(got) != fmt.Sprint(want) || fmt.Sprint(gotSubs) != fmt.Sprint(wantSubs) {
				t.Fatalf("%s, over %d:\n kept  %v %v\n calls %v %v", when, over, got, gotSubs, want, wantSubs)
			}
			if over == 0 && len(got) != 3 {
				t.Fatalf("%s: %v", when, got)
			}
		}
	}
	same("taken")
	// A price given later: the hour summed again sums its sessions again.
	if ok, err := s.PriceCall(ctx, key, "claude", "m4", 9999, 1); err != nil || !ok {
		t.Fatalf("price %v %v", ok, err)
	}
	if err := s.Rollup(ctx, key, []int64{3600000}); err != nil {
		t.Fatal(err)
	}
	same("priced")
	if err := db.Tx(ctx, func(s Store) error { return s.ResumSessions(ctx, key) }); err != nil {
		t.Fatal(err)
	}
	same("summed anew")
}

func TestSumsUnchangedAreNotWrittenSQLite(t *testing.T) { exerciseSumsRest(t, openTest(t)) }
func TestSumsUnchangedAreNotWrittenPostgres(t *testing.T) {
	exerciseSumsRest(t, openPostgres(t))
}

// exerciseSumsRest: the sums are worked out again on every start of a leader, every hour and for every
// batch of calls; only the rows that come out different are written.
func exerciseSumsRest(t *testing.T, db *DB) {
	ctx := context.Background()
	s := db.S()
	const key, hour = "space:rest", int64(3600000)
	for i, name := range []string{"a", "b", "c"} {
		x := AgentSession{SessionKey: name, UserID: "", OrgKey: key, Provider: "claude", Funding: FundingOrg, Origin: "live", Attribution: "guessed",
			StartedAt: 1000, Seq: 1, UpdatedAt: 1000}
		if _, err := s.PutSession(ctx, x); err != nil {
			t.Fatal(err)
		}
		for n := range 3 {
			c := UsageCall{OrgKey: key, Provider: "claude", MsgKey: fmt.Sprint(name, n), SessionKey: name, Ts: hour + int64(n), Model: "model-" + name,
				Input: 10, Output: int64(i), CacheRead: 300000 * int64(n%2), ListCostMicros: i64(5), ReceivedAt: 1}
			if ok, err := s.AddCall(ctx, c); err != nil || !ok {
				t.Fatalf("add %v %v", ok, err)
			}
		}
	}
	// A second model in b has no price change. A session-wide rewrite of b would touch it too.
	second := UsageCall{OrgKey: key, Provider: "claude", MsgKey: "extra", SessionKey: "b", Ts: hour, Model: "extra", ListCostMicros: i64(7), ReceivedAt: 1}
	if ok, err := s.AddCall(ctx, second); err != nil || !ok {
		t.Fatalf("add second model %v %v", ok, err)
	}
	again := func() {
		t.Helper()
		if err := db.Tx(ctx, func(s Store) error {
			if err := s.Rollup(ctx, key, []int64{hour}); err != nil {
				return err
			}
			return s.ResumSessions(ctx, key)
		}); err != nil {
			t.Fatal(err)
		}
	}
	// A row's own mark: rowid grows with every insert on SQLite, xmin and ctid name the writing on Postgres.
	mark := map[Driver]string{SQLite: `CAST(rowid AS TEXT)`, Postgres: `xmin::text || ctid::text || xmax::text`}[db.Driver()]
	rowsNow := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for table, name := range map[string]string{"usage_session_sums": "session_key || '/' || model", "usage_rollup_hour": "model"} {
			rows, err := db.Query(ctx, `SELECT `+name+`, `+mark+` FROM `+table+` WHERE org_key = ?`, key)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var k, m string
				if err := rows.Scan(&k, &m); err != nil {
					t.Fatal(err)
				}
				out[table+" "+k] = m
			}
			rows.Close()
		}
		return out
	}
	// On SQLite a table emptied and filled again counts its rowids from 1: a row of another organization keeps them growing.
	other := UsageCall{OrgKey: "space:other", Provider: "claude", MsgKey: "o", SessionKey: "o", Ts: hour, Model: "m", ReceivedAt: 1}
	again()
	if _, err := s.AddCall(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := s.Rollup(ctx, other.OrgKey, []int64{hour}); err != nil {
		t.Fatal(err)
	}
	first := rowsNow()
	if len(first) != 8 {
		t.Fatalf("%v", first)
	}
	again()
	if got := rowsNow(); fmt.Sprint(got) != fmt.Sprint(first) {
		t.Errorf("nothing changed and rows were written:\n%v\n%v", first, got)
	}
	// One session's call costs more behind the sums' back, and one loses its calls with its machine: these two are written.
	if _, err := db.Exec(ctx, `UPDATE usage_calls SET list_cost_micros = 900 WHERE msg_key = 'b0'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM usage_calls WHERE session_key = 'c'`); err != nil {
		t.Fatal(err)
	}
	again()
	got := rowsNow()
	for _, table := range []string{"usage_session_sums a/model-a", "usage_rollup_hour model-a", "usage_session_sums b/extra", "usage_rollup_hour extra"} {
		if got[table] != first[table] {
			t.Errorf("%s was written and did not change", table)
		}
	}
	for _, table := range []string{"usage_session_sums b/model-b", "usage_rollup_hour model-b"} {
		if got[table] == first[table] || got[table] == "" {
			t.Errorf("%s was not summed anew: %q", table, got[table])
		}
	}
	if len(got) != 6 {
		t.Errorf("the sums of removed calls stay: %v", got)
	}
	var list int64
	if err := db.QueryRow(ctx, `SELECT list_cost_micros FROM usage_session_sums WHERE org_key = ? AND session_key = 'b' AND model = 'model-b'`, key).Scan(&list); err != nil || list != 910 {
		t.Errorf("sum %d %v", list, err)
	}
}
