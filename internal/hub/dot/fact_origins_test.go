package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

func TestV14FactOriginProjectionAndUndo(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	s.d.Bus = eventbus.New(s.d.DB, nil, s.d.Now)
	s.d.Bus.SetContentKey([]byte("disposable-fact-sources-v14-test-only"))
	const quote = "К пятнице проверю экспорт отчёта"
	add := func(id int, words string) eventbus.Event {
		e, _, err := s.d.Bus.Append(ctx, eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "local", Machine: "m1", Thread: "tg:8", Actor: "Contact",
			Type: "chat.message", Ext: fmt.Sprintf("8:%d", id), Via: []string{eventbus.ViaConnector}, At: now.Add(time.Duration(id-30) * time.Second),
			Content: words, Facts: map[string]string{"msg": fmt.Sprint(id)}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	old, lead := add(20, quote), add(21, "Подтверждение получено")
	c := newCase(t, s, "Экспорт")
	payload, _ := json.Marshal(BusDeltaContext{Type: "chat.message", EventID: lead.ID, Thread: "tg:8", Source: "telegram-account", MachineID: "m1", Connection: "local", Batch: []BusDeltaContext{{EventID: old.ID}}})
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "burst-projection", c.ID, string(payload))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='done' WHERE id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	fact := CaseFact{SourceKind: "event", SourceRef: lead.ID, Text: "Обещана проверка экспорта", Quote: quote, Confidence: .9}
	id, err := s.AddCaseFact(ctx, "u1", c.ID, fact, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A person's writing and a fact with no receipt must never be patched.
	for _, name := range []string{"person", "unlinked"} {
		copy := fact
		copy.Text = name
		token := run.ID
		if name == "person" {
			copy.CreatedBy = "person"
		} else {
			token = ""
		}
		if _, err = s.AddCaseFact(ctx, "u1", c.ID, copy, token); err != nil {
			t.Fatal(err)
		}
	}
	inspect := func(want string) {
		t.Helper()
		got := caseOf(t, s, c.ID)
		if len(got.Facts) != 3 {
			t.Fatal("lost fact")
		}
		for _, f := range got.Facts {
			if f.ID == id {
				if f.SourceRef != want || f.Text != fact.Text || f.Quote != quote {
					t.Fatal("wrong projection", f)
				}
			} else if f.SourceRef != lead.ID {
				t.Fatal("changed another fact")
			}
		}
		var direct string
		if err := s.d.DB.QueryRow(ctx, `SELECT source_ref FROM dot_case_facts WHERE id=?`, id).Scan(&direct); err != nil || direct != lead.ID {
			t.Fatal("original reference changed", err)
		}
	}
	inspect(lead.ID)
	audit, err := s.ReviewMemory(ctx, "u1", "audit", "")
	if err != nil || audit.SourceCandidates != 1 || audit.SourceActive != 0 || audit.Sources == nil || audit.Sources.Literal != 0 {
		t.Fatal(err, audit)
	}
	inspect(lead.ID)
	noteBatch, err := s.ReviewMemory(ctx, "u1", "apply", "")
	if err != nil || noteBatch.SourceActive != 0 {
		t.Fatal("note migration changed the reference", noteBatch, err)
	}
	applied, err := s.ReviewMemory(ctx, "u1", "apply-sources", "")
	if err != nil || applied.SourceChanges != 1 || applied.SourceActive != 1 || applied.Changed != 0 || applied.Batch == "" {
		t.Fatal(applied, err)
	}
	inspect(old.ID)
	again, err := s.ReviewMemory(ctx, "u1", "apply-sources", "")
	if err != nil || again.SourceChanges != 0 || again.Batch != "" {
		t.Fatal("not idempotent", again, err)
	}
	audit, err = s.ReviewMemory(ctx, "u1", "audit", "")
	if err != nil || audit.SourceCandidates != 0 || audit.SourceActive != 1 || audit.Sources.Literal != 1 {
		t.Fatal(err, audit)
	}
	foreign, err := s.ReviewMemory(ctx, "u2", "restore", applied.Batch)
	if err != nil || foreign.SourceChanges != 0 {
		t.Fatal(err, foreign)
	}
	inspect(old.ID)
	restored, err := s.ReviewMemory(ctx, "u1", "restore", applied.Batch)
	if err != nil || restored.SourceChanges != 1 || restored.SourceActive != 0 {
		t.Fatal(restored, err)
	}
	inspect(lead.ID)
	if _, err = s.d.DB.Exec(ctx, `UPDATE dot_case_log SET undone_at=1 WHERE run_id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	again, err = s.ReviewMemory(ctx, "u1", "apply-sources", "")
	if err != nil || again.SourceChanges != 0 {
		t.Fatal("undone entry was changed", err, again)
	}
	inspect(lead.ID)
}

func TestV14FactOriginNeedsUniqueSameAuthorAndDay(t *testing.T) {
	now := time.Date(2026, 12, 4, 0, 0, 5, 0, mskZone).UnixMilli()
	const quote = "проверю экспорт к пятнице"
	head := journalOrigin{id: "head", machine: "m1", connection: "c1", thread: "tg:1", actor: "colleague", body: "конец", at: now, seq: 7}
	candidate := head
	candidate.id, candidate.seq, candidate.body, candidate.at = "prior", 6, quote, now-3000
	for _, name := range []string{"clean", "other account", "different actor", "other owner", "too late", "cross day", "other thread", "other machine", "duplicate", "already supported", "short", "truncated", "missing"} {
		t.Run(name, func(t *testing.T) {
			a, b, q := head, candidate, quote
			ids := []string{"head", "prior"}
			switch name {
			case "other account":
				b.connection = "foreign"
			case "different actor":
				b.actor = "other"
			case "other owner":
				b.mine = 1
			case "too late":
				b.seq++
			case "cross day":
				b.at -= 4000
			case "other thread":
				b.thread = "tg:2"
			case "other machine":
				b.machine = "m2"
			case "duplicate":
				ids = append(ids, "copy")
			case "missing":
				ids = append(ids, "missing")
			case "already supported":
				a.body = quote
			case "short":
				q = "экспорт"
			case "truncated":
				q = strings.Repeat("X", 400)
			}
			got := verifiedOrigin(map[string]journalOrigin{"head": a, "prior": b, "copy": b}, ids, q)
			if (got == candidate.id) != (name == "clean") {
				t.Fatal("incorrect attribution", name, got)
			}
		})
	}
}
