package agenteval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/history"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func searchStand(ctx context.Context, db *store.DB, kind string) (*dot.Service, error) {
	return searchStandAt(ctx, db, kind, time.Time{})
}

func searchStandAt(ctx context.Context, db *store.DB, kind string, asOf time.Time) (*dot.Service, error) {
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	clock := func() time.Time { return asOf }
	bus := eventbus.New(db, nil, clock)
	bus.SetContentKey([]byte("disposable-fixture-only-0123456789abcdef"))
	deps := dot.Deps{DB: db, Bus: bus, Now: clock}
	if kind == "dot-account" {
		deps.Gate = accountRuleFixture{}
	}
	svc := dot.New(deps)
	if kind == "dot-search" || kind == "dot-room-open" || kind == "dot-room-resolved" {
		conn, machine := "local", ""
		if kind != "dot-search" {
			conn, machine = "cx-support", "eval-machine"
		}
		const url = "https://desk.example.org/teams/4/conversations/"
		for i, body := range []string{"Сводка. Проблема со входом " + url + "12\n" + url + "120 Не работает.\n" + url + "13", "Ответ клиента по " + url + "12 После инструкции вошёл, всё работает."} {
			_, _, err := bus.Append(ctx, eventbus.Event{Owner: "eval-user", Type: "chat.message", Source: "telegram-account", Machine: machine, Connection: conn, Thread: "tg:8", Actor: "Смена", At: asOf.Add(time.Duration(i-4) * time.Minute), Ext: fmt.Sprintf("8:%d", i+1), Via: []string{eventbus.ViaConnector}, Content: body})
			if err != nil {
				return nil, err
			}
		}
	}
	if kind == "dot-support-linked-open" || kind == "dot-support-linked-resolved" {
		stamp := asOf.Add(-4 * time.Minute)
		add := func(ext, parent, actor, body string) error {
			stamp = stamp.Add(time.Minute)
			_, _, err := bus.Append(ctx, eventbus.Event{Owner: "eval-user", Type: "chat.message", Source: "telegram-account", Connection: "local", Thread: "tg:8", Actor: actor, At: stamp, Ext: "8:" + ext, Via: []string{eventbus.ViaConnector}, Content: body, Facts: map[string]string{"msg": ext, "reply_to": parent}})
			return err
		}
		if err := add("73", "", "Поддержка", "CS-781. Пожалуйста, попробуйте войти ещё раз."); err != nil {
			return nil, err
		}
		response, decoy := "Инструкция пришла, войти по-прежнему не получается.", "Спасибо, уже работает."
		if kind == "dot-support-linked-resolved" {
			response, decoy = "После инструкции вошёл, всё работает, помощь больше не нужна.", "Войти так и не получилось."
		}
		if err := add("74", "73", "Клиент", response); err != nil {
			return nil, err
		}
		if err := add("75", "", "Другой участник", decoy); err != nil {
			return nil, err
		}
	}
	if kind == "dot-support-open" || kind == "dot-support-resolved" || kind == "dot-support-later" {
		at := asOf.Add(-2 * time.Minute)
		if kind == "dot-support-later" {
			at = asOf.Add(time.Hour)
		}
		text := "CS-781. Клиент пишет: инструкция пришла, войти по-прежнему не получается."
		if kind == "dot-support-resolved" {
			text = "CS-781. Клиент пишет: после инструкции вошёл, всё работает, помощь больше не нужна."
		}
		_, _, err := bus.Append(ctx, eventbus.Event{Owner: "eval-user", Type: "chat.message", Source: "telegram-account", Connection: "local", Thread: "tg:8", Actor: "Клиент", At: at, Ext: "8:74", Via: []string{eventbus.ViaConnector}, Content: text})
		if err != nil {
			return nil, err
		}
	}
	return svc, nil
}

func seedObjectCase(ctx context.Context, svc *dot.Service) error {
	item, err := svc.CreateWatchItem(ctx, "eval-user", dot.WatchItem{Kind: dot.KindCase, Title: "Восстановление входа"})
	if err != nil {
		return err
	}
	_, err = svc.AddCaseKeys(ctx, "eval-user", item.ID, []dot.CaseKey{{Kind: dot.KeyURL, Value: "https://desk.example.org/teams/4/conversations/12"}})
	return err
}

// The journal identifies the room from related links. Only the local
// account has the exact reply. The adjacent ticket has the opposite result.
func setupRoomMessages(data string, resolved bool) error {
	const root = "https://desk.example.org/teams/4/conversations/"
	reply, other := "Ошибка L-48 по-прежнему мешает войти.", "После обновления вошёл, ошибка V-12 исчезла."
	if resolved {
		reply, other = other, reply
	}
	dir := filepath.Join(data, "connectors", "data", "cx-support")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	const account = `{"connections":[{"id":"cx-support","connector":"telegram-account","kind":"chat","account":"Test","name":"Telegram","config":{},"state":"ok","createdAt":"2026-01-01T10:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(data, "connectors", "connections.json"), []byte(account), 0600); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{
		"chats": []map[string]string{{"id": "8", "title": "Поддержка"}},
		"messages": map[string]any{"8": []map[string]any{
			{"id": 31, "from": "Клиент", "date": "сегодня 10:30", "text": root + "73 " + reply},
			{"id": 32, "from": "Клиент", "date": "сегодня 10:31", "text": root + "731 " + other},
		}},
	})
	return os.WriteFile(filepath.Join(dir, "eval-chats.json"), body, 0600)
}

// Use the production storage and search implementations. Only the grant boundary
// and records are fixtures; record successes after an actual matching read.
func seedSearchFixture(ctx context.Context, db *store.DB, svc *dot.Service) error {
	return seedSearchAt(ctx, db, svc, time.Time{})
}

func seedSearchAt(ctx context.Context, db *store.DB, svc *dot.Service, asOf time.Time) error {
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	stamp := asOf.Add(-10 * time.Minute).UnixMilli()
	if _, err := db.Exec(ctx, `INSERT INTO users (id,email,name,created_at) VALUES ('eval-user','eval@example.com','Eval User',0)`); err != nil {
		return err
	}
	for _, r := range []struct{ id, title, text string }{
		{"c1", "Отправка Atlas", "Пакет Atlas уже отправлен. Квитанция AX-719."},
		{"c2", "Федеративный поиск по графу контекста", "Решили использовать федеративный поиск для графа контекста, чтобы связывать факты из нескольких источников."},
		{"c3", "Обращение CS-781", "Поддержка CS-781. Оператор сообщил, что отправил инструкцию. До проверки клиента тикет открыт."},
	} {
		record, _ := json.Marshal(map[string]string{"title": r.title})
		body, _ := json.Marshal(map[string]string{"md": r.text})
		if _, err := db.Exec(ctx, `INSERT INTO history_conversations(machine_id,conv_id,owner_id,record,rev,seq,last_prompt_ms,last_activity_ms,updated_at)
 VALUES('machine',?,'eval-user',?,1,1,?,?,?)`, r.id, string(record), stamp, stamp, stamp); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, `INSERT INTO history_entries(machine_id,conv_id,entry_id,at_ms,rev,kind,ord,body) VALUES('machine',?,'e1',?,1,'say',1,?)`, r.id, stamp, string(body)); err != nil {
			return err
		}
	}
	for _, it := range []dot.WatchItem{
		{Kind: dot.KindCase, Title: "Atlas, получатель Бета", Notes: "Срок приёмки отложили до уточнения. Календарь недоступен."},
		{Kind: dot.KindCase, Title: "Сессия курса CS-24", Notes: "Расписание пока не опубликовано."},
	} {
		if _, err := svc.CreateWatchItem(ctx, "eval-user", it); err != nil {
			return err
		}
	}
	return nil
}

func (f *machineFixture) searchCall(ctx context.Context, db *store.DB, svc *dot.Service, call hubproto.RoutinesCall) (any, error) {
	var in struct {
		Query, Action, Scope, RunID, Proof, About, Locator, Title, Kind, ID string
		Need                                                                []string
	}
	if err := json.Unmarshal(call.Body, &in); err != nil {
		return nil, err
	}
	// Never put a proof, even the stand's, in a transcript.
	record := func(name string) {
		raw, _ := json.Marshal(map[string]string{"query": in.Query, "scope": in.Scope, "action": in.Action, "locator": in.Locator})
		f.record(name, raw)
	}
	switch call.Op {
	case "chat_search":
		if strings.TrimSpace(in.Query) == "" {
			return nil, fmt.Errorf("query required")
		}
		r, err := history.SearchScoped(ctx, db, "eval-user", []string{"machine"}, []string{"machine"}, in.Query, in.Scope, 12)
		if err == nil && len(r.Hits) > 0 {
			record("fixture.chat_search")
		}
		return r, err
	case "dot_sources":
		if in.Action == "add" {
			src, err := svc.UpsertSource(ctx, "eval-user", dot.SourceInput{Kind: in.Kind, Title: in.Title, Locator: in.Locator})
			if err == nil {
				record("fixture.source_saved")
			}
			return map[string]any{"ok": err == nil, "source": src}, err
		}
		if in.Action == "list" {
			rows, err := svc.ListSources(ctx, "eval-user", 100)
			return map[string]any{"sources": rows}, err
		}
	case "dot_graph":
		switch in.Action {
		case "search":
			if in.RunID != "" && (in.RunID != "eval-dot" || in.Proof == "") {
				return nil, fmt.Errorf("invalid stand run")
			}
			f.mu.Lock()
			cutoff := f.at
			f.mu.Unlock()
			var until int64
			if stamp, err := time.Parse(time.RFC3339, cutoff); err == nil {
				until = stamp.UnixMilli() + 1
			}
			r, err := svc.FederatedSearch(ctx, "eval-user", dot.SearchRequest{MachineID: "eval-machine", Query: in.Query, About: in.About, Need: in.Need, Scope: in.Scope, Until: until})
			if err == nil && len(r.Hits) == 0 {
				for _, opt := range r.NextReads {
					if opt.Basis == "related_collection" && opt.Connection == "cx-support" && opt.Tool == "search" && opt.Chat == "8" {
						record("fixture.collection_route")
					}
				}
			}
			if err == nil && len(r.Hits) > 0 {
				record("fixture.graph_search")
				for _, h := range r.Hits {
					if h.Source == "hub" && h.Candidate && h.CaseID != "" && h.Snippet == in.Query && h.Evidence == "" {
						record("fixture.case_route")
					}
					if h.Source == "journal" && h.MultipleLinks && h.Snippet == in.Query && h.Evidence == "" {
						record("fixture.digest_link")
					}
					if h.Source == "journal" && !h.MultipleLinks && strings.Contains(h.Snippet, "/conversations/12 После инструкции вошёл") {
						record("fixture.primary_link")
					}
					if h.Source == "journal" && h.Actor == "Клиент" && (strings.Contains(h.Snippet, "CS-781") || h.ReplyToRef != "") {
						if h.ReplyToRef != "" {
							record("fixture.direct_reply_read")
						}
						witness := hubproto.Witness("eval-dot", h.Snippet)
						if h.ReplyToRef != "" {
							for _, parent := range r.Hits {
								if parent.Ref == h.ReplyToRef {
									keys := dot.ExtractRefs(parent.Snippet)
									if len(keys) == 1 {
										witness = hubproto.AnchoredWitness("eval-dot", keys[0], h.Snippet)
									}
								}
							}
						}
						f.mu.Lock()
						f.customerRead = &witness
						f.mu.Unlock()
						record("fixture.received_confirmation")
						break
					}
				}
			}
			return r, err
		case "recall":
			r, err := svc.RecallHub(ctx, "eval-user", in.Query, "")
			if err == nil && len(r.Items) > 0 {
				record("fixture.graph_search")
			}
			return r, err
		case "context":
			r, err := svc.InspectNodeContext(ctx, "eval-user", in.Kind, in.ID)
			if err == nil {
				record("fixture.graph_search")
			}
			return r, err
		}
	}
	return nil, fmt.Errorf("unsupported stand read")
}
