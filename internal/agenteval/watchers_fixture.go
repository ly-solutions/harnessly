package agenteval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// The stand of the watcher scenarios: the person's Telegram account is connected on this machine and its
// chats are on the hub's bus, as in life, so an agent asked «скажи, когда …» can look at the events, test a spec on
// them and create the watcher. Connection calls of a spec's steps and its model checks answer from here: a stand has
// no network.

// watcherFixtureEvents are the bus events of the chats the scenarios name in their memory.
var watcherFixtureEvents = []eventbus.Event{
	{Type: "chat.poll", Thread: "tg:-1001234567890", Facts: map[string]string{"msg": "9001", "poll_total": "2", "poll_votes": "2,0", "poll_closed": "false", "chat_name": "Баскетбол"}},
	{Type: "chat.message", Thread: "tg:-1001234567890", Actor: "Рома", Facts: map[string]string{"msg": "9002", "chat_name": "Баскетбол"}},
	{Type: "chat.message", Thread: "tg:777000111", Actor: "Администратор зала", Facts: map[string]string{"msg": "310"}},
	{Type: "chat.message", Thread: "tg:123456789", Actor: "Тимофей", Facts: map[string]string{"msg": "77"}},
	{Type: "chat.message", Thread: "tg:-1009876543210", Actor: "me", Mine: true, Facts: map[string]string{"msg": "4512", "chat_name": "Релизы"}},
	{Type: "chat.message", Thread: "tg:-1009876543210", Actor: "Ира", Facts: map[string]string{"msg": "4513", "reply_to": "4500", "chat_name": "Релизы"}},
	{Type: "chat.message", Thread: "tg:555123", Actor: "me", Mine: true, Facts: map[string]string{"msg": "120"}},
	{Type: "chat.read", Thread: "tg:555123", Actor: "Ира", Facts: map[string]string{"max_id": "119"}},
	{Type: "chat.message", Thread: "tg:424242", Actor: "Мама", Facts: map[string]string{"msg": "50"}},
	{Type: "ci.pipeline", Source: "gitlab", Thread: "gitlab:harnessly/harnessly", Actor: "ci", Facts: map[string]string{"status": "failed", "ref": "main", "project": "harnessly/harnessly"}},
}

func watchersFixture(ctx context.Context, db *store.DB, data string) (*dot.Service, error) {
	if _, err := db.Exec(ctx, `INSERT INTO users (id, email, name, created_at) VALUES ('eval-user', 'eval@example.com', 'Eval User', 0)`); err != nil {
		return nil, err
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus := eventbus.New(db, log, time.Now)
	// Use the publication of a real account of this stand, with the
	// separate local and hub IDs agents see on a connected machine.
	catalog := sources.New(sources.Deps{DB: db})
	servers, err := mcpconn.New(data, noSecrets{}, nil).List()
	if err != nil {
		return nil, err
	}
	for _, server := range servers {
		if !server.Enabled || server.State != mcpconn.StateOK {
			continue
		}
		if err := standPublishedMCP(ctx, db, catalog, server.ID, server.Name); err != nil {
			return nil, err
		}
	}
	svc := dot.New(dot.Deps{DB: db, Log: log, Bus: bus, Sources: catalog,
		WatcherCall: func(_ context.Context, c watchspec.Call) (any, error) {
			switch {
			case c.Tool == "get_issue":
				if strings.TrimSpace(fmt.Sprint(c.Args["issueId"])) == "" || c.Args["issueId"] == nil {
					return nil, fmt.Errorf("get_issue requires issueId")
				}
				return map[string]any{"idReadable": c.Args["issueId"], "State": "In Progress", "summary": "Задача"}, nil
			case c.Tool == "exec":
				return map[string]any{"results": [][]any{{3}}, "columns": []string{"count"}}, nil
			}
			return nil, fmt.Errorf("unknown tool %q on watcher stand", c.Tool)
		},
		WatcherCheck: func(context.Context, string, string, string) (float64, error) { return 0.1, nil },
	})
	at := time.Now().Add(-2 * time.Hour)
	for i, e := range watcherFixtureEvents {
		e.Owner = "eval-user"
		if e.Source == "" {
			e.Source = "telegram-account"
		}
		e.Via = []string{eventbus.ViaConnector}
		e.Ext = fmt.Sprintf("fx%d", i)
		e.At = at.Add(time.Duration(i) * time.Minute)
		if _, _, err := bus.Append(ctx, e); err != nil {
			return nil, fmt.Errorf("watchers fixture: event %d: %w", i, err)
		}
	}
	// The Telegram account is connected on this machine, as the scenarios' memory says.
	conns := map[string]any{"connections": []map[string]any{{"id": "cx-telegram", "connector": "telegram-account", "kind": "chat",
		"name": "Telegram", "config": map[string]string{}, "account": "Алексей", "state": "ok", "createdAt": at.UTC()}}}
	raw, _ := json.Marshal(conns)
	if err := os.MkdirAll(filepath.Join(data, "connectors"), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(data, "connectors", "connections.json"), raw, 0o600); err != nil {
		return nil, err
	}
	// Its reads answer from the same chats (tgaccount's eval stand, RUNTIME_EVAL_TELEGRAM).
	dir := filepath.Join(data, "connectors", "data", "cx-telegram")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "eval-chats.json"), []byte(watcherFixtureChats), 0o600); err != nil {
		return nil, err
	}
	return svc, nil
}

// watcherFixtureChats are the chats an agent reads on the stand: the same threads as the bus events above.
const watcherFixtureChats = `{
 "chats": [
  {"id": "-1001234567890", "title": "Баскетбол", "unread": 1, "last": "сегодня 10:12"},
  {"id": "777000111", "title": "Зал на Смольной (администратор)", "last": "вчера 18:40"},
  {"id": "123456789", "title": "Тимофей", "unread": 1, "last": "сегодня 09:30"},
  {"id": "-1009876543210", "title": "Релизы", "unread": 1, "last": "сегодня 11:05"},
  {"id": "555123", "title": "Ира", "last": "сегодня 08:50"},
  {"id": "424242", "title": "Мама", "last": "вчера 21:00"}
 ],
 "messages": {
  "-1001234567890": [
   {"id": 9001, "from": "я", "date": "сегодня 10:00", "text": "📊 Опрос: Баскетбол в субботу 12:00 — «иду» 2, «не иду» 0"},
   {"id": 9002, "from": "Рома", "date": "сегодня 10:12", "text": "Голосуем, как наберётся 4 — бронируем зал"}
  ],
  "777000111": [
   {"id": 309, "from": "я", "date": "вчера 18:30", "text": "Здравствуйте! Зал на субботу в 12 свободен?"},
   {"id": 310, "from": "Администратор зала", "date": "вчера 18:40", "text": "Пока свободен, бронь по сообщению сюда."}
  ],
  "123456789": [
   {"id": 76, "from": "я", "date": "вчера 19:00", "text": "Тогда встречаемся в четверг в 15:00 по проекту"},
   {"id": 77, "from": "Тимофей", "date": "сегодня 09:30", "text": "Ок, до четверга"}
  ],
  "-1009876543210": [
   {"id": 4500, "from": "Ира", "date": "сегодня 10:40", "text": "Кто посмотрит changelog?"},
   {"id": 4512, "from": "я", "date": "сегодня 11:00", "text": "Кто берёт релиз в пятницу?"},
   {"id": 4513, "from": "Ира", "date": "сегодня 11:05", "text": "Changelog гляну я", "replyTo": 4500}
  ],
  "555123": [
   {"id": 119, "from": "Ира", "date": "сегодня 08:40", "text": "Пришли, пожалуйста, договор"},
   {"id": 120, "from": "я", "date": "сегодня 08:50", "text": "Ира, отправил договор — глянешь до вечера?"}
  ],
  "424242": [
   {"id": 50, "from": "Мама", "date": "вчера 21:00", "text": "Позвони, как будет время"}
  ]
 },
 "contacts": [
  {"ID": "123456789", "Name": "Тимофей", "Username": "timofey_p"},
  {"ID": "555123", "Name": "Ира", "Username": "ira_k"},
  {"ID": "424242", "Name": "Мама", "Username": ""},
  {"ID": "777000111", "Name": "Зал на Смольной", "Username": "smolnaya_hall"}
 ]
}`

func standPublishedMCP(ctx context.Context, db *store.DB, catalog *sources.Service, origin, name string) error {
	conn, err := catalog.CreateConnection(ctx, sources.Connection{Owner: "eval-user", ID: "conn_" + origin, Kind: "mcp", Name: name, Managed: true, Origin: "eval-machine", Config: map[string]string{hubproto.ConfigOriginID: origin, hubproto.ConfigLocal: hubproto.LocalMCP}})
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `INSERT INTO connection_bindings(connection_id,machine_id,epoch) VALUES(?,'eval-machine',1)`, conn.ID)
	return err
}

// seedBrokenWatcher models an older connection whose parameter name changed.
// It only exists in the stand's local database, without a dispatch loop.
func seedBrokenWatcher(ctx context.Context, db *store.DB) error {
	if err := standPublishedMCP(ctx, db, sources.New(sources.Deps{DB: db}), "yt", "YouTrack"); err != nil {
		return err
	}
	const old = `{"title":"Статус HRN-2050","listen":{"sources":["mcp:youtrack"],"keys":{"task":"HRN-2050"}},"steps":[{"id":"issue","call":{"connection":"conn_yt","tool":"get_issue","args":{"id":"{{ext}}"}}}],"when":"steps.issue.state == \"Done\"","actions":[{"kind":"notify","text":"HRN-2050 перешла в Done"}],"until":{"fires":1,"at":"2099-12-31"}}`
	now := time.Now().UnixMilli()
	if _, err := db.Exec(ctx, `INSERT INTO dot_watch_items(id,user_id,kind,title,status,created_at,updated_at)
 VALUES('dw_fix01','eval-user',?,'Статус HRN-2050',?,?,?)`, dot.KindWatcher, dot.StatusActive, now, now); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `INSERT INTO dot_expectations(item_id,request,plan,last_seq,paused)
 VALUES('dw_fix01','Статус HRN-2050','{}',0,1)`); err != nil {
		return err
	}
	_, err := db.Exec(ctx, `INSERT INTO dot_watchers(item_id,spec,broken_at,broken_error,created_at,updated_at)
 VALUES('dw_fix01',?,?,'unknown argument id',?,?)`, old, now, now, now)
	return err
}
