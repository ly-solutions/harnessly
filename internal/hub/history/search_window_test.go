package history

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestHistoryWindowBeforeTextAndAuthorization(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, "sqlite:"+t.TempDir()+"/search.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Cross the page boundary, leave a hidden turn and a matching tool blob on
	// an authorized machine, and put the only valid user text in the last chat.
	for i := range searchPageChats + 2 {
		conv := fmt.Sprintf("chat-%02d", i)
		if _, err = db.Exec(ctx, `INSERT INTO history_conversations(machine_id,conv_id,owner_id,record,rev,seq,last_prompt_ms,last_activity_ms,updated_at)
 VALUES('m1',?,'u1','{}',1,1,1,1,1)`, conv); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(c, id, kind, turn, body string, at int) {
		t.Helper()
		if _, err := db.Exec(ctx, `INSERT INTO history_entries(machine_id,conv_id,entry_id,turn_id,kind,at_ms,ord,body)
 VALUES('m1',?,?,?,?,?,?,?)`, c, id, turn, kind, at, at, body); err != nil {
			t.Fatal(err)
		}
	}
	insert("chat-00", "old", "user", "old", `{"text":"непроверенная запись"}`, 0)
	for n := 1; n <= searchRowsPerChat; n++ {
		insert("chat-00", fmt.Sprint(n), "tool", "", `{"text":"УСЛОВИЕ","credentials":"example"}`, n)
	}
	if _, err := db.Exec(ctx, `INSERT INTO history_turns(machine_id,conv_id,turn_id,started_ms,status,body,left_after)
 VALUES('m1','chat-01','retired',10,'done','{}',11)`); err != nil {
		t.Fatal(err)
	}
	insert("chat-01", "retired", "user", "retired", `{"text":"УСЛОВИЕ"}`, 10)
	insert("chat-02", "meta", "say", "", `{"unrelated":"УСЛОВИЕ"}`, 11)
	insert(fmt.Sprintf("chat-%02d", searchPageChats+1), "visible", "say", "", `{"md":"Согласовано новое УСЛОВИЕ в чате"}`, 7)
	for _, tc := range []struct {
		q    string
		want int
	}{{"условие", 1}, {"непроверенная", 0}} {
		r, err := SearchScoped(ctx, db, "u1", []string{"m1"}, nil, tc.q, "mine", 5)
		if err != nil || len(r.Hits) != tc.want || !r.Partial || r.Coverage == "" || r.Conversations != searchPageChats+2 {
			t.Fatalf("%s: %+v %v", tc.q, r, err)
		}
		if tc.want > 0 && r.Hits[0].EntryID != "visible" {
			t.Fatalf("hidden or metadata hit: %+v", r.Hits)
		}
	}
	// No current chat must silently become a broad all-machines query.
	empty, err := SearchScoped(ctx, db, "u1", nil, nil, "условие", "all", 1)
	if err != nil || len(empty.Hits) > 0 {
		t.Fatal(empty, err)
	}
	if _, err := json.Marshal(empty); err != nil {
		t.Fatal(err)
	}
}
