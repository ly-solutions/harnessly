package watchspec

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// A connection's card says what a watcher can know of its events: the types it gives and what they mean,
// their facts, the keys to pick them by, whether they come by themselves (push) or by the hub's poll and how often,
// and how to expand an event into its full content (a deterministic call of a read-only tool). The hub keeps the
// cards of the person's connections; the built-in ones are here, so the CLI and the MCP tools read them offline.

// ConnectionCard is the card of a source or of one connection.
type ConnectionCard struct {
	// Connection is the connection's id; empty for a built-in card of a source.
	Connection string `json:"connection,omitempty"`
	// Source is the events' source: telegram-account, mcp:youtrack, gitlab…
	Source  string `json:"source"`
	Product string `json:"product,omitempty"`
	// Delivery is push (the source sends its events) or poll (the hub asks every Every).
	Delivery string      `json:"delivery"`
	Every    string      `json:"every,omitempty"`
	Events   []CardEvent `json:"events"`
	// Expand reads an event's full content: a read-only tool with args of {{templates}} over the event, and Pick, an
	// expression over the answer (answer.*) that gives the text. Empty: the event carries all there is.
	Expand *CardExpand `json:"expand,omitempty"`
	Notes  string      `json:"notes,omitempty"`
	// Status: builtin, draft (written, not checked), verified (expanded a real event), failed (Error says why).
	Status    string `json:"status,omitempty"`
	Error     string `json:"error,omitempty"`
	CheckedAt int64  `json:"checkedAt,omitempty"`
}

// CardEvent is one type of event of a card.
type CardEvent struct {
	Type    string `json:"type"`
	Meaning string `json:"meaning"`
	// Facts are the event's facts and what each means.
	Facts map[string]string `json:"facts,omitempty"`
	// Keys are the named keys of a selector that pick these events (chat, poll, task…).
	Keys []string `json:"keys,omitempty"`
	// Content is what the event's content holds when the hub can read it.
	Content string `json:"content,omitempty"`
}

// CardExpand is the expansion of an event.
type CardExpand struct {
	Tool string         `json:"tool,omitempty"`
	Path string         `json:"path,omitempty"`
	Args map[string]any `json:"args,omitempty"`
	Pick string         `json:"pick,omitempty"`
}

// The statuses of a card.
const (
	CardBuiltin  = "builtin"
	CardDraft    = "draft"
	CardVerified = "verified"
	CardFailed   = "failed"
)

// telegramFacts are the facts every Telegram chat event has.
var telegramFacts = map[string]string{"msg": "id сообщения в чате", "chat_type": "private, group, channel",
	"reply_to": "id сообщения, на которое это ответ", "archived": "чат в архиве", "bot": "автор — бот",
	"sent_by": "metis — отправлено Метисом"}

func withFacts(base map[string]string, extra map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// BuiltinCards are the cards of the sources the hub knows.
var BuiltinCards = []ConnectionCard{
	{
		Source: "telegram-account", Product: "Telegram (личный аккаунт)", Delivery: "push", Status: CardBuiltin,
		Notes: "thread — tg:<id чата>, ext и ref — сообщение (ref: message chat=<id> id=<n>); mine=true — своё сообщение. " +
			"Содержимое события хаб хранит зашифрованным и даёт наблюдателю как content.",
		Events: []CardEvent{
			{Type: "chat.message", Meaning: "новое сообщение в чате (и своё тоже)", Facts: telegramFacts,
				Keys: []string{"chat", "message", "reply_to", "person", "mine"}, Content: "текст сообщения"},
			{Type: "chat.edited", Meaning: "сообщение исправили", Facts: withFacts(telegramFacts, map[string]string{"edit": "text, media или other"}),
				Keys: []string{"chat", "message", "person"}, Content: "новый текст; если известен старый — после «\\n\\n[было]\\n»"},
			{Type: "chat.poll", Meaning: "изменились голоса в опросе владельца аккаунта. Номер опроса в facts.msg",
				Facts: withFacts(telegramFacts, map[string]string{"poll_total": "всего голосов", "poll_closed": "опрос закрыт",
					"poll_anon": "анонимный", "poll_votes": "голоса по вариантам по порядку: «3,1,0»"}),
				Keys: []string{"chat", "poll", "message"}, Content: "вопрос и варианты со счётом; кто как голосовал — тул poll"},
			{Type: "chat.reaction", Meaning: "реакции на моё сообщение",
				Facts: withFacts(telegramFacts, map[string]string{"reactions": "«👍2,❤1»", "total": "всего реакций"}),
				Keys:  []string{"chat", "message"}},
			{Type: "chat.deleted", Meaning: "сообщение удалено", Facts: withFacts(telegramFacts, map[string]string{"mine": "было моё"}),
				Keys: []string{"chat", "message"}},
			{Type: "chat.pinned", Meaning: "сообщение закрепили или открепили", Facts: withFacts(telegramFacts, map[string]string{"pinned": "true или false"}),
				Keys: []string{"chat", "message"}},
			{Type: "chat.read", Meaning: "собеседник прочитал мои сообщения в личке", Facts: map[string]string{"max_id": "до какого сообщения прочитано"},
				Keys: []string{"chat", "person"}},
		},
		Expand: &CardExpand{Tool: "message", Args: map[string]any{"chat": "{{last(split(event.thread, \":\"))}}", "id": "{{facts.msg}}"},
			Pick: "default(answer.text, answer)"},
	},
	{
		Source: "mcp:youtrack", Product: "YouTrack", Delivery: "poll", Every: "10m", Status: CardBuiltin,
		Notes: "ext — ключ задачи (HRN-2041); опрос MCP находит новые и изменённые задачи между чтениями.",
		Events: []CardEvent{{Type: "issue.updated", Meaning: "задача создана или изменена (статус, исполнитель, комментарий)",
			Facts: map[string]string{"trigger": "рецепт опроса", "state": "статус, если рецепт его отдаёт"}, Keys: []string{"task"}}},
		Expand: &CardExpand{Tool: "get_issue", Args: map[string]any{"issueId": "{{ext}}"},
			Pick: "join([answer.idReadable, answer.summary, default(answer.state, answer.State)], \" · \")"},
	},
	{
		Source: "mcp:posthog", Product: "PostHog", Delivery: "poll", Every: "15m", Status: CardBuiltin,
		Notes: "Событие несёт только факт новой записи (event.new): содержимое — тулом exec. Для всплесков удобнее опрос " +
			"с подсчётом (рецепт posthog-error-spike), чем события.",
		Events: []CardEvent{{Type: "event.new", Meaning: "новая запись рецепта опроса (группа ошибок, инсайт)",
			Facts: map[string]string{"trigger": "рецепт опроса"}, Keys: []string{"ext"}}},
	},
	{
		Source: "mcp:grafana", Product: "Grafana", Delivery: "poll", Every: "10m", Status: CardBuiltin,
		Notes: "event.new — новая запись опроса: алерт, аннотация, инцидент; детали — тулами get_alert_group, list_incidents.",
		Events: []CardEvent{{Type: "event.new", Meaning: "новая запись рецепта опроса", Facts: map[string]string{"trigger": "рецепт опроса"},
			Keys: []string{"ext"}}},
	},
	{
		Source: "mcp:radar-msk", Product: "Radar (кластер Москвы)", Delivery: "poll", Every: "10m", Status: CardBuiltin,
		Notes: "event.new — новая проблема или изменение кластера; детали — тулами issues, get_events, get_resource.",
		Events: []CardEvent{{Type: "event.new", Meaning: "новая запись рецепта опроса", Facts: map[string]string{"trigger": "рецепт опроса"},
			Keys: []string{"ext"}}},
	},
	{
		Source: "mcp:radar-spb", Product: "Radar (кластер Питера)", Delivery: "poll", Every: "10m", Status: CardBuiltin,
		Notes:  "Как radar-msk.",
		Events: []CardEvent{{Type: "event.new", Meaning: "новая запись рецепта опроса", Facts: map[string]string{"trigger": "рецепт опроса"}}},
	},
	{
		Source: "gitlab", Product: "GitLab", Delivery: "push", Status: CardBuiltin,
		Notes: "Вебхук GitLab: url ведёт на объект.",
		Events: []CardEvent{
			{Type: "ci.pipeline", Meaning: "пайплайн сменил статус", Facts: map[string]string{"status": "running, success, failed…",
				"ref": "ветка", "project": "путь проекта"}},
			{Type: "mr.review_requested", Meaning: "просят ревью", Facts: map[string]string{"project": "путь проекта"}, Keys: []string{"person"}},
			{Type: "mr.merged", Meaning: "MR влит", Facts: map[string]string{"project": "путь проекта", "ref": "целевая ветка"}},
		},
	},
	{
		Source: "harnessly", Product: "harnessly", Delivery: "push", Status: CardBuiltin,
		Notes: "События самого harnessly: чат закончил ход, агент ждёт ответа.",
		Events: []CardEvent{{Type: "harnessly.chat_done", Meaning: "чат закончил ход"},
			{Type: "harnessly.waiting", Meaning: "агент ждёт ответа человека"}},
	},
	{
		Source: "schedule", Product: "Часы хаба", Delivery: "push", Status: CardBuiltin,
		Events: []CardEvent{{Type: "schedule.fired", Meaning: "сработало расписание или ожидание"}},
	},
}

// EventsReference is the reference of events for agents, made of the cards: what each source gives, its facts and
// keys, push or poll, and how its content is read.
func EventsReference(cards []ConnectionCard) string {
	var b strings.Builder
	b.WriteString("# Справочник событий шины\n\nСобран из карточек подключений (`harnessly dot card list`). Ключи селектора: ")
	keys := make([]string, 0, len(KeyNames))
	for k := range KeyNames {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("`" + k + "` — " + KeyNames[k])
	}
	b.WriteString(".\n")
	for _, c := range cards {
		title := c.Source
		if c.Connection != "" {
			title += " · подключение " + c.Connection
		}
		fmt.Fprintf(&b, "\n## %s", title)
		if c.Product != "" {
			fmt.Fprintf(&b, " (%s)", c.Product)
		}
		delivery := "push — события приходят сами"
		if c.Delivery == "poll" {
			delivery = "опрос хабом"
			if c.Every != "" {
				delivery += " раз в " + c.Every
			}
		}
		fmt.Fprintf(&b, "\n\n%s; карточка: %s.", delivery, firstNonEmptyStr(c.Status, CardBuiltin))
		if c.Notes != "" {
			b.WriteString(" " + c.Notes)
		}
		b.WriteString("\n\n")
		for _, e := range c.Events {
			fmt.Fprintf(&b, "- `%s` — %s", e.Type, e.Meaning)
			if len(e.Keys) > 0 {
				b.WriteString(". Ключи: " + strings.Join(e.Keys, ", "))
			}
			if len(e.Facts) > 0 {
				fk := make([]string, 0, len(e.Facts))
				for k := range e.Facts {
					fk = append(fk, k)
				}
				sort.Strings(fk)
				parts := make([]string, len(fk))
				for i, k := range fk {
					parts[i] = "`facts." + k + "` " + e.Facts[k]
				}
				b.WriteString(". Факты: " + strings.Join(parts, "; "))
			}
			if e.Content != "" {
				b.WriteString(". content: " + e.Content)
			}
			b.WriteString(".\n")
		}
		if x := c.Expand; x != nil {
			target := x.Tool
			if target == "" {
				target = "GET " + x.Path
			}
			args, _ := json.Marshal(x.Args)
			fmt.Fprintf(&b, "\nРазвёртка в полное содержимое: `%s` %s", target, string(args))
			if x.Pick != "" {
				fmt.Fprintf(&b, ", текст — `%s`", x.Pick)
			}
			b.WriteString(".\n")
		}
	}
	return b.String()
}

func firstNonEmptyStr(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
