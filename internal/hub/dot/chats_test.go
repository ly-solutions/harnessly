package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func putChat(t *testing.T, s *Service, conv, title string, test bool, active time.Time) {
	t.Helper()
	rec, _ := json.Marshal(map[string]any{"id": conv, "title": title, "test": test})
	ms := active.UnixMilli()
	if _, err := s.d.DB.Exec(context.Background(), `INSERT INTO history_conversations
		(machine_id, conv_id, owner_id, record, last_activity_ms, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"m1", conv, "u1", string(rec), ms, ms); err != nil {
		t.Fatal(err)
	}
}

func TestAutoLinkChatsSweep(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	c, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "Дот", ExternalRef: "HRN-1914"})
	if err != nil {
		t.Fatal(err)
	}
	putChat(t, s, "c1", "Делаю HRN-1914", false, *now)
	putChat(t, s, "c2", "Про другое HRN-7", false, *now)
	if err := s.AutoLinkChats(ctx); err != nil {
		t.Fatal(err)
	}
	links, err := s.ListItemLinks(ctx, "u1", c.ID)
	if err != nil || len(links) != 1 || links[0].RefID != "c1" || links[0].RefKind != RefChat {
		t.Fatalf("want c1 linked to the case, got %+v err=%v", links, err)
	}
	items, _ := s.ListWatchItems(ctx, "u1")
	if len(items) != 1 {
		t.Fatalf("sweep must not create cases, got %d items", len(items))
	}
	// The next sweep reads only what changed after the first one.
	*now = now.Add(TickEvery)
	putChat(t, s, "c3", "HRN-1914 ревью", false, *now)
	if err := s.AutoLinkChats(ctx); err != nil {
		t.Fatal(err)
	}
	if links, _ := s.ListItemLinks(ctx, "u1", c.ID); len(links) != 2 {
		t.Fatalf("want 2 links after the second sweep, got %+v", links)
	}
}

func TestActiveChatsContextBlockInWorkerAndDigest(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	insertRich := func(conv, title, cwd, snippet string, test bool, active time.Time) {
		t.Helper()
		rec, _ := json.Marshal(map[string]any{
			"id":       conv,
			"title":    title,
			"cwd":      cwd,
			"test":     test,
			"lastTurn": map[string]any{"snippet": snippet},
		})
		ms := active.UnixMilli()
		if _, err := s.d.DB.Exec(ctx, `INSERT INTO history_conversations
			(machine_id, conv_id, owner_id, record, last_activity_ms, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			"m1", conv, "u1", string(rec), ms, ms); err != nil {
			t.Fatal(err)
		}
	}
	insertRich("tab-slides", "Презентация для защиты", "/work/slides-deck", "Вычистил все 14 слайдов, собираю PDF.", false, now.Add(-5*time.Minute))
	insertRich("tab-hidden", "Внутренний воркер", "/work/tmp", "Скрытый шаг", true, now.Add(-2*time.Minute))
	insertRich("tab-stale", "Старый чат", "/work/old", "Давно закрыто", false, now.Add(-90*time.Hour))

	run := WorkerRun{
		ID:          "dr_test",
		UserID:      "u1",
		TriggerKind: TriggerDelta,
		SourceKind:  SourceExternal,
		SafetyMode:  SafetyReadOnlyDraft,
	}
	prompt := s.buildWorkerPrompt(run)
	for _, want := range []string{"tab-slides", "Презентация для защиты", "slides-deck", "Вычистил все 14 слайдов", "read_conversation"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("worker prompt missing %q", want)
		}
	}
	for _, forbidden := range []string{"tab-hidden", "tab-stale"} {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("worker prompt leaked %q", forbidden)
		}
	}

	digest := s.digestContext(ctx, "u1")
	if !strings.Contains(digest, "tab-slides") || !strings.Contains(digest, "Вычистил все 14 слайдов") {
		t.Fatalf("digestContext missing active chat: %s", digest)
	}
	if strings.Contains(digest, "tab-hidden") || strings.Contains(digest, "tab-stale") {
		t.Fatalf("digestContext leaked hidden/stale chat: %s", digest)
	}
}
