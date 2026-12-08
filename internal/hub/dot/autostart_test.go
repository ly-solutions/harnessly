package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func reportStart(t *testing.T, s *Service, key, actor string) {
	t.Helper()
	ctx := context.Background()
	promptCtx, _ := json.Marshal(BusDeltaContext{Type: "feed.item", Source: "mcp:yt", Connection: "conn_yt", Actor: actor,
		Ext: "issue.assigned:" + key, URL: "https://tracker.example.com/issue/" + key})
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:yt:"+key, "", string(promptCtx))
	if err != nil {
		t.Fatal(err)
	}
	rawTok, tokHash := newToken()
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, result_token_hash = ?, machine_id = 'm1' WHERE id = ?`, RunRunning, tokHash, run.ID)
	if err := s.takeMachineReport(ctx, "m1", machineReport{RunID: run.ID, ResultToken: rawTok, Summary: "Взял в работу " + key + ": суть.",
		Artifacts: []map[string]any{{"kind": "watch_upsert", "watchKind": "start_task", "title": key + ": суть", "externalRef": key}}}); err != nil {
		t.Fatal(err)
	}
}

// tasks the person gave themselves start no chat, and the feed does not claim «Взял в работу».
func TestAutoStartRefusesThePersonsOwnTask(t *testing.T) {
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	reportStart(t, s, "ACME-1964", "alice")
	if n := startedChats(links); n != 0 {
		t.Fatalf("own task started %d chats", n)
	}
	msgs, _ := s.ListMessages(context.Background(), "u1", 5)
	if len(msgs) != 1 || strings.HasPrefix(msgs[0].Body, "Взял в работу") {
		t.Fatalf("messages %+v", msgs)
	}
	for _, a := range msgs[0].Actions {
		if a.Kind == "not_mine" {
			t.Fatal("«Не моё» on the person's own task")
		}
	}
}

func TestAutoStartHourlyLimit(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	for i := 0; i < autoStartsPerHour+2; i++ {
		reportStart(t, s, "ACME-"+string(rune('A'+i)), "bob")
	}
	if n := startedChats(links); n != autoStartsPerHour {
		t.Fatalf("%d chats started in an hour, want %d", n, autoStartsPerHour)
	}
	*now = now.Add(61 * time.Minute)
	reportStart(t, s, "ACME-Z", "bob")
	if n := startedChats(links); n != autoStartsPerHour+1 {
		t.Fatalf("after the hour: %d chats", n)
	}
}

func TestAutoStartRefusesAReopenedTask(t *testing.T) {
	s := &Service{}
	b, _ := json.Marshal(BusDeltaContext{Facts: map[string]string{"State": "Done → New"}})
	if s.autoStartRefusal(context.Background(), WorkerRun{TriggerKind: TriggerDelta, PromptContext: string(b)}) == "" {
		t.Fatal("a task reopened by a reconciliation starts a chat")
	}
}

// startedChats counts the visible task chats started (a worker's own chat is hidden).
func startedChats(links *fakeLinks) int {
	n := 0
	for _, c := range links.calls {
		if from, _ := c["from"].(map[string]any); from != nil && from["hidden"] == false {
			n++
		}
	}
	return n
}

func TestTaskReconciliationDoesNotPublishOrStartWork(t *testing.T) {
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	event := BusDeltaContext{
		Ext: "issue.assigned:ACME-2011", Actor: "bob",
		URL:   "https://tracker.example.com/issue/ACME-2011",
		Facts: map[string]string{"customFields.State": "Done → New", "changed": "customFields.State"},
	}
	raw, _ := json.Marshal(event)
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "reconciliation", "", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	token, hash := newToken()
	if _, err := s.d.DB.Exec(ctx, "UPDATE dot_worker_runs SET status = ?, result_token_hash = ?, machine_id = 'm1' WHERE id = ?", RunRunning, hash, run.ID); err != nil {
		t.Fatal(err)
	}
	err = s.takeMachineReport(ctx, "m1", machineReport{
		RunID: run.ID, ResultToken: token, Summary: "Взял в работу ACME-2011", Outcome: "start_task",
		Artifacts: []map[string]any{{"kind": "watch_upsert", "watchKind": "start_task", "title": "ACME-2011", "externalRef": "ACME-2011"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	messages, err := s.ListMessages(ctx, "u1", 5)
	if err != nil || len(messages) != 0 || startedChats(links) != 0 {
		t.Fatalf("reconciliation published or started work: %+v, %v", messages, err)
	}
}
