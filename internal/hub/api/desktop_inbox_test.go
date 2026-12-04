package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/noticehub"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
	"github.com/ly-solutions/harnessly/internal/notices"
)

func TestDesktopInboxUsesOnlyAddressedNotices(t *testing.T) {
	ctx := context.Background()
	hub := noticehub.New(storetest.Open(t), nil)
	add := func(owner, key, title string) {
		t.Helper()
		doc, _ := json.Marshal(map[string]string{"title": title, "link": "https://example.com/doc"})
		if _, err := hub.Notices.Add(ctx, owner, notices.Item{Key: key, At: 10, Doc: doc}, ""); err != nil {
			t.Fatal(err)
		}
	}
	add("first", "mention:my-doc", "Комментарий")
	add("first", "access-request:1", "Запрос доступа")
	add("first", "ordinary:1", "Обычное уведомление")
	add("second", "inbox:2", "Чужая задача")

	feed := desktopInbox(ctx, hub, "first")
	if len(feed) != 2 || feed[0].Kind != "access_request" || feed[1].Kind != "comment" {
		t.Fatalf("unexpected desktop inbox: %+v", feed)
	}
}
