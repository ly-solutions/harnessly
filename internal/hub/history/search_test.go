package history

import (
	"context"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestSearchRespectsScopeAndTeamIsolation(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, "sqlite:"+t.TempDir()+"/hub.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	insertChat := func(machine, conv, owner, title, body string, atMs int64, deleted bool) {
		t.Helper()
		var del any
		if deleted {
			del = atMs
		}
		if _, err := db.Exec(ctx, `INSERT INTO history_conversations
			(machine_id, conv_id, owner_id, record, rev, seq, last_prompt_ms, last_activity_ms, deleted_at, updated_at)
			VALUES (?, ?, ?, ?, 1, 1, ?, ?, ?, ?)`,
			machine, conv, owner, `{"title":"`+title+`"}`, atMs, atMs, del, atMs); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO history_entries
			(machine_id, conv_id, entry_id, turn_id, at_ms, rev, kind, ord, body)
			VALUES (?, ?, 'e1', 't1', ?, 1, 'assistant', 1, ?)`,
			machine, conv, atMs, `{"text":"`+body+`"}`); err != nil {
			t.Fatal(err)
		}
	}

	// Own chat on m1
	insertChat("m1", "tab-own", "u1", "Курсач архитектура", "Решили использовать федеративный поиск и граф контекста", 1000, false)
	// Team chat on m2 (accessible team space)
	insertChat("m2", "tab-team", "u2", "Ревью биллинга", "Решили использовать федеративный поиск для логов оплат", 2000, false)
	// Private chat on unauthorized machine m3 (must NEVER leak)
	insertChat("m3", "tab-secret", "u3", "Секретный чат", "Решили использовать федеративный поиск в приватном проекте", 3000, false)
	// Deleted own chat (must NEVER appear)
	insertChat("m1", "tab-del", "u1", "Удалённый", "Решили использовать федеративный поиск", 4000, true)

	// 1. scope=all returns own + team, never m3 or deleted
	allRes, err := SearchScoped(ctx, db, "u1", []string{"m1"}, []string{"m1", "m2"}, "федеративный поиск", "all", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(allRes.Hits) != 2 {
		t.Fatalf("scope=all expected 2 hits (own+team), got %d: %+v", len(allRes.Hits), allRes.Hits)
	}
	if allRes.Hits[0].ConvID != "tab-team" || !allRes.Hits[0].Shared {
		t.Fatalf("expected newest hit tab-team (shared=true), got %+v", allRes.Hits[0])
	}
	if allRes.Hits[1].ConvID != "tab-own" || allRes.Hits[1].Shared {
		t.Fatalf("expected second hit tab-own (shared=false), got %+v", allRes.Hits[1])
	}

	// 2. scope=mine returns only own chat
	mineRes, err := SearchScoped(ctx, db, "u1", []string{"m1"}, []string{"m1", "m2"}, "федеративный поиск", "mine", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(mineRes.Hits) != 1 || mineRes.Hits[0].ConvID != "tab-own" {
		t.Fatalf("scope=mine expected only tab-own, got %+v", mineRes.Hits)
	}

	// 3. scope=team returns only team chat
	teamRes, err := SearchScoped(ctx, db, "u1", []string{"m1"}, []string{"m1", "m2"}, "федеративный поиск", "team", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(teamRes.Hits) != 1 || teamRes.Hits[0].ConvID != "tab-team" {
		t.Fatalf("scope=team expected only tab-team, got %+v", teamRes.Hits)
	}
}
