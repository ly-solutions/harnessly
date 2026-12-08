package agenteval

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// The watcher stand answers what an agent does there: bus events of the scenarios' chats, a test and a create.
func TestWatchersFixtureHoldsTheChatsAndKeepsAWatcher(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	db, err := store.OpenWith(ctx, "sqlite://"+filepath.Join(data, "hub.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc, err := watchersFixture(ctx, db, data)
	if err != nil {
		t.Fatal(err)
	}
	out, err := svc.WatcherCall(ctx, "eval-user", "m", "bus.events", dot.WatcherRequest{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), "tg:123456789") || !strings.Contains(string(raw), "chat.poll") || !strings.Contains(string(raw), "tg:555123") {
		t.Fatalf("bus %s", raw)
	}
	var spec watchspec.Spec
	_ = json.Unmarshal([]byte(`{"title":"Перенос","listen":{"types":["chat.message","chat.edited"],"threads":["tg:123456789"],"mine":false},
		"check":{"model":"jev","question":"Это перенос встречи?"},"actions":[{"kind":"notify","text":"Тимофей перенёс"}],"until":{"at":"2099-01-01"}}`), &spec)
	if _, err := svc.WatcherCall(ctx, "eval-user", "m", "watcher.create", dot.WatcherRequest{Spec: &spec}); err != nil {
		t.Fatal(err)
	}
}
