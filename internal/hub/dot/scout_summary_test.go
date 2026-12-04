package dot

import (
	"context"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
)

func TestScoutKeyDependsOnToolsRatherThanConnectionVersion(t *testing.T) {
	before := scoutTarget{Connection: "account", Version: 1, CatalogHash: "same"}
	after := before
	after.Version++
	if scoutKey(before) != scoutKey(after) {
		t.Fatal("connection metadata triggered another scout")
	}
	after.CatalogHash = "changed"
	if scoutKey(before) == scoutKey(after) {
		t.Fatal("new tool catalog did not trigger a scout")
	}
}

func TestScoutSummaryReplacesResultsAndHidesLegacyLines(t *testing.T) {
	ctx := context.Background()
	db := storetest.Open(t)
	user := store.User{ID: "scout-owner", Email: "scout@example.com"}
	if err := db.S().CreateUser(ctx, &user); err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: db})
	if _, err := svc.AppendMessage(ctx, Message{UserID: user.ID, Role: RoleDot, SourceKind: SourceExternal,
		Body: "Подключил CRM — слежу за: Новые сделки"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.updateScoutSummary(ctx, user.ID, "one", scoutSummaryEntry{Name: "CRM", Labels: []string{"Сделки"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.updateScoutSummary(ctx, user.ID, "two", scoutSummaryEntry{Name: "PostHog", Reason: "читающий инструмент не найден"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.updateScoutSummary(ctx, user.ID, "one", scoutSummaryEntry{Name: "CRM", Labels: []string{"Задачи"}}); err != nil {
		t.Fatal(err)
	}
	messages, err := svc.ListMessages(ctx, user.ID, 10)
	if err != nil || len(messages) != 1 || !strings.Contains(messages[0].Body, "CRM — Задачи") ||
		!strings.Contains(messages[0].Body, "PostHog") || strings.Contains(messages[0].Body, "Сделки") {
		t.Fatalf("summary: %+v, %v", messages, err)
	}
}
