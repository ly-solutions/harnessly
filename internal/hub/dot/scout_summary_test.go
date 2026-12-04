package dot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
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

func TestScoutPostHogAnswerDoesNotQueueAMachine(t *testing.T) {
	ctx := context.Background()
	db := storetest.Open(t)
	user := store.User{ID: "posthog-owner", Email: "posthog-owner@example.com"}
	if err := db.S().CreateUser(ctx, &user); err != nil {
		t.Fatal(err)
	}
	sourceService := sources.New(sources.Deps{DB: db})
	svc := New(Deps{DB: db, Sources: sourceService})
	conn, err := sourceService.CreateConnection(ctx, sources.Connection{Owner: user.ID, Kind: "mcp", Name: "posthog", Managed: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO connection_bindings (connection_id,machine_id,epoch) VALUES (?,?,1)", conn.ID, "executor"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO connection_tools (connection_id,epoch,hash,tools,updated_at) VALUES (?,1,'catalog','[]',0)", conn.ID); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/dot/messages", strings.NewReader(`{"body":"Почему не следишь за PostHog?"}`))
	if err := svc.handlePostMessage(w, request, &auth.Principal{User: user}); err != nil {
		t.Fatal(err)
	}
	answer := w.Body.String()
	if w.Code != http.StatusCreated || !strings.Contains(answer, "шлюз") || !strings.Contains(answer, "группы ошибок") {
		t.Fatalf("answer: %d %q", w.Code, answer)
	}
	var queued int
	if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM dot_worker_runs WHERE user_id=?", user.ID).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("queued %d: %v", queued, err)
	}
}
