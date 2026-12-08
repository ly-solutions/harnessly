package dot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// liveSorting is a sorting of chat tg:42 that runs now in conversation hidden-live on m1.
func liveSorting(t *testing.T, s *Service, ext string) WorkerRun {
	t.Helper()
	ctx := context.Background()
	payload, _ := json.Marshal(BusDeltaContext{EventID: ext, Type: "chat.message", Source: "telegram-account", Connection: "tg-1",
		Thread: "tg:42", Ext: ext, MachineID: "m1", Facts: map[string]string{"chat": "private"}})
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:telegram-account:msg:"+ext, "", string(payload))
	if err != nil {
		t.Fatal(err)
	}
	now := store.Ms(s.d.Now())
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, machine_id = 'm1', background_provider = 'claude', conversation_id = 'hidden-live', started_at = ?, timeout_at = ?,
		filter_verdict = '{"rule":"addressed","passed":true,"p":1}' WHERE id = ?`, RunRunning, now, now+600000, run.ID); err != nil {
		t.Fatal(err)
	}
	return run
}

func queueMessage(t *testing.T, s *Service, thread, ext string) WorkerRun {
	t.Helper()
	payload, _ := json.Marshal(BusDeltaContext{EventID: ext, Type: "chat.message", Source: "telegram-account", Connection: "tg-1",
		Thread: thread, Ext: ext, MachineID: "m1", Facts: map[string]string{"chat": "private"}})
	run, err := s.QueueRun(context.Background(), "u1", TriggerDelta, SourceExternal, "bus:telegram-account:msg:"+ext, "", string(payload))
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// a new message of a chat whose sorting runs goes into that run: no pause, no second card.
func TestANewMessageJoinsTheLiveRunOfItsChat(t *testing.T) {
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	live := liveSorting(t, s, "42:1")
	card, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, Body: "Ромыч спрашивает про релиз", WorkerChatID: "hidden-live", Importance: 4})
	if err != nil {
		t.Fatal(err)
	}
	other := queueMessage(t, s, "tg:77", "77:1")
	next := queueMessage(t, s, "tg:42", "42:2")
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	starts := 0
	for i, op := range links.ops {
		switch op {
		case hubproto.OpConversationsSend:
			sent = links.calls[i]
		case opConversationsStart, hubproto.OpConversationsStartReadOnly:
			starts++
		}
	}
	if sent == nil || sent["conversationId"] != "hidden-live" || sent["runId"] != next.ID || !strings.Contains(sent["prompt"].(string), hubproto.RunEnvMark) {
		t.Fatalf("the message did not join the live run: ops %v sent %v", links.ops, sent)
	}
	if starts != 1 {
		t.Fatalf("another chat's message must start on its own, starts %d (ops %v)", starts, links.ops)
	}
	var status, conv, pc string
	_ = s.d.DB.QueryRow(ctx, `SELECT status, conversation_id, prompt_context FROM dot_worker_runs WHERE id = ?`, next.ID).Scan(&status, &conv, &pc)
	if status != RunRunning || conv != "hidden-live" || !strings.Contains(pc, `"joined":"`+live.ID+`"`) {
		t.Fatalf("joined run %s %s %s", status, conv, pc)
	}
	_ = s.d.DB.QueryRow(ctx, `SELECT status FROM dot_worker_runs WHERE id = ?`, other.ID).Scan(&status)
	if status != RunRunning {
		t.Fatalf("other chat's run %s", status)
	}
	// The joined run's report replaces the live run's card (the feed's own checks are not this test's).
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET report_policy = NULL WHERE id = ?`, next.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.HandleReport(ctx, WorkerReport{RunID: next.ID, ResultToken: sent["resultToken"].(string),
		Body: "Ромыч ждёт ответа: релиз перенесли на понедельник", Importance: 4, ImportanceWhy: "ждёт ответа"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ListMessages(ctx, "u1", 20)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range msgs {
		if m.WorkerChatID == "hidden-live" {
			n++
			if m.ID != card.ID || !strings.Contains(m.Body, "перенесли") {
				t.Fatalf("the card was not replaced: %+v", m)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d cards of one chat", n)
	}
}

// A live run whose conversation is gone does not swallow the event: it starts on its own.
func TestAMessageStartsOnItsOwnWhenTheLiveRunCannotTakeIt(t *testing.T) {
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	links.sendErr = errors.New("not_found: chat-gone")
	ctx := context.Background()
	liveSorting(t, s, "42:1")
	next := queueMessage(t, s, "tg:42", "42:2")
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var status, conv, pc, errText string
	_ = s.d.DB.QueryRow(ctx, `SELECT status, conversation_id, prompt_context, error FROM dot_worker_runs WHERE id = ?`, next.ID).Scan(&status, &conv, &pc, &errText)
	if status != RunRunning || conv == "hidden-live" || strings.Contains(pc, `"joined"`) || !strings.HasPrefix(errText, joinFailedPrefix) {
		t.Fatalf("run %s %s %s %q (ops %v)", status, conv, pc, errText, links.ops)
	}
}

// with its key the hub judges itself the events whose text it has; a chat whose text stays on the machine
// is still the machine's.
func TestTheHubJudgesTheEventsItHasTheTextOf(t *testing.T) {
	var prompts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Model    string
			Messages []struct{ Content string }
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		prompts = append(prompts, b.Model+"|"+b.Messages[len(b.Messages)-1].Content)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"p\": 0.05}"}}],"usage":{"cost":0.00007}}`))
	}))
	defer srv.Close()
	old := dotsignal.OpenRouterURL
	dotsignal.OpenRouterURL = srv.URL
	defer func() { dotsignal.OpenRouterURL = old }()

	s, links, _, _ := setupDot(t)
	s.d.FilterKey = "test-key"
	links.online["m1"] = true
	ctx := context.Background()
	queue := func(key string, e BusDeltaContext) WorkerRun {
		b, _ := json.Marshal(e)
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, key, "", string(b))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	withText := queue("t", BusDeltaContext{EventID: "e1", Type: "chat.message", Source: "telegram-account", Thread: "tg:-5", Ext: "-5:9",
		At: "2026-12-05T10:00:00Z", Actor: "Тимофей", MachineID: "m1", Facts: map[string]string{"chat": "group", "text": "кто идёт на обед"}})
	alert := queue("a", BusDeltaContext{EventID: "e2", Type: "alert.state", Source: "mcp:conn_x", MachineID: "m1",
		Facts: map[string]string{"state": "normal → pending"}})
	noText := queue("n", BusDeltaContext{EventID: "e3", Type: "chat.message", Source: "telegram-account", Thread: "tg:-6", Ext: "-6:1",
		MachineID: "m1", Facts: map[string]string{"chat": "group"}})
	left := s.filterQueued(ctx, []WorkerRun{withText, alert, noText})
	// The alert is judged on the hub (and left out, p 0.05); the group messages wait for their chats' batches.
	if len(prompts) != 1 || len(links.gates) != 0 || len(left) != 0 || !strings.Contains(prompts[0], "state: normal → pending") {
		t.Fatalf("hub judged %d, machines %d, left %d: %q", len(prompts), len(links.gates), len(left), prompts)
	}
	var verdict string
	_ = s.d.DB.QueryRow(ctx, `SELECT filter_verdict FROM dot_worker_runs WHERE id = ?`, alert.ID).Scan(&verdict)
	if !strings.Contains(verdict, `"machine":"hub"`) || !strings.Contains(verdict, `"read":"facts"`) || !strings.Contains(verdict, `"costUsd":0.00007`) {
		t.Fatalf("verdict %s", verdict)
	}
	for _, r := range []WorkerRun{withText, noText} {
		_ = s.d.DB.QueryRow(ctx, `SELECT filter_verdict FROM dot_worker_runs WHERE id = ?`, r.ID).Scan(&verdict)
		if !strings.Contains(verdict, `"parked"`) {
			t.Fatalf("a group message must wait for its batch: %s", verdict)
		}
	}
}

func TestUnknownProviderDoesNotJoinLiveSorting(t *testing.T) {
	s, l, _, _ := setupDot(t)
	l.online["m1"] = true
	ctx := context.Background()
	live := liveSorting(t, s, "42:1")
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET background_provider=NULL WHERE id=?`, live.ID); err != nil {
		t.Fatal(err)
	}
	next := queueMessage(t, s, "tg:42", "42:2")
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(l.ops) != 1 || l.ops[0] != hubproto.OpConversationsStartReadOnly || l.calls[0]["runId"] != next.ID {
		t.Fatalf("unexpected dispatch: %v", l.ops)
	}
}
