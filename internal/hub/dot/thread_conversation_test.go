package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestDotThreadStartsOneOrdinaryConversationAndReadsItsHistory(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	root, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, ReplyTo: "older-question", Body: "Доброе утро!", Result: &Result{
		Kind: "digest", URL: "https://example.com/digest",
		Topics: []ResultTopic{{Title: "Поездка", Lines: []string{"Билеты появились"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.openThread(ctx, "u1", root.ID, "0")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.openThreadConversation(ctx, "u1", thread)
	if err != nil || chat.ConversationID == "" || chat.MachineID != "m1" {
		t.Fatalf("ordinary conversation: %+v, %v", chat, err)
	}
	again, err := s.openThreadConversation(ctx, "u1", thread)
	if err != nil || again.ConversationID != chat.ConversationID || len(links.calls) != 1 {
		t.Fatalf("thread started twice: %+v, %v, %v", again, err, links.ops)
	}
	start := links.calls[0]
	prompt, _ := start["threadContext"].(string)
	legacyPrompt, _ := start["prompt"].(string)
	if start["ordinaryThread"] != true || start["safetyMode"] != nil || !strings.Contains(prompt, "Поездка") ||
		!strings.Contains(prompt, "https://example.com/digest") || !strings.Contains(prompt, root.ID) {
		t.Fatalf("start lost the selected context: %+v", start)
	}
	whole, err := s.openThread(ctx, "u1", root.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.openThreadConversation(ctx, "u1", whole)
	if err != nil || second.ConversationID == chat.ConversationID || second.launchKey == chat.launchKey || len(links.calls) != 2 {
		t.Fatalf("two scopes shared a chat: %+v %+v (%v)", chat, second, err)
	}
	var workers int
	if err := s.d.DB.QueryRow(ctx, "SELECT COUNT(*) FROM dot_worker_runs").Scan(&workers); err != nil || workers != 0 {
		t.Fatalf("opening a thread touched the feed worker: %d, %v", workers, err)
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO history_conversations
		(machine_id,conv_id,owner_id,updated_at) VALUES (?,?,?,?)`, "m1", chat.ConversationID, "u1", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for i, entry := range []struct{ id, kind, key, text string }{
		{"seed", "user", "text", legacyPrompt},
		{"ack", "say", "md", "Контекст принят."},
		{"person", "user", "text", "Проверь билеты"},
		{"reply", "say", "md", "Есть рейс в 09:00."},
	} {
		raw, _ := json.Marshal(map[string]string{entry.key: entry.text})
		if _, err := s.d.DB.Exec(ctx, `INSERT INTO history_entries
			(machine_id,conv_id,entry_id,at_ms,ord,kind,body) VALUES (?,?,?,?,?,?,?)`,
			"m1", chat.ConversationID, entry.id, now.UnixMilli()+int64(i), i, entry.kind, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	summary, err := s.threadSummaries(ctx, "u1", []Message{root})
	if err != nil || len(summary) != 1 || summary[0].Count != 2 || summary[0].Last != "Есть рейс в 09:00." {
		t.Fatalf("ordinary thread history: %+v, %v", summary, err)
	}
	for i := 0; i < 2; i++ {
		if err := s.publishThreadSummary(ctx, "u1", thread); err != nil {
			t.Fatal(err)
		}
	}
	feed, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(feed) != 2 || !strings.Contains(feed[1].Body, "Есть рейс в 09:00.") {
		t.Fatalf("ordinary thread recap: %+v, %v", feed, err)
	}
}

func TestDotThreadPrefersMachineWithHealthyProviderOverLoggedOutOrigin(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()
	if err := s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: "m2", Name: "dev-healthy", KeyPub: "pk-2", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	links.online["m1"] = true
	links.online["m2"] = true
	links.loggedOut = map[string]bool{"m1": true}
	links.agyExec = map[string]bool{"m2": true}
	root, err := s.AppendMessage(ctx, Message{
		UserID: "u1", Role: RoleDot, Body: "Разбор на m1", WorkerMachineID: "m1",
	})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.openThread(ctx, "u1", root.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.openThreadConversation(ctx, "u1", thread)
	if err != nil {
		t.Fatal(err)
	}
	if chat.MachineID != "m2" {
		t.Fatalf("expected thread routed to healthy machine m2, got %q", chat.MachineID)
	}
}
