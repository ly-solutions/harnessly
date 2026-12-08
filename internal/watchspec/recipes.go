package watchspec

import "encoding/json"

// Recipe is a worked example of a watcher: the person's words and the spec an agent makes of them. The skill
// «наблюдатели» shows them, the tests run them against events, and the evals compare what an agent made with them.
type Recipe struct {
	ID string `json:"id"`
	// Ask is what the person says in the chat.
	Ask string `json:"ask"`
	// Why explains the choices: when the condition is enough, when a model is asked, what goes only after «да».
	Why  string `json:"why"`
	Spec Spec   `json:"spec"`
}

func spec(raw string) Spec {
	var s Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		panic(err)
	}
	return s
}

// Recipes are the worked examples. Their connection ids and chats are placeholders the agent replaces with the
// person's own (from harnessly dot events and the connection cards).
var Recipes = []Recipe{
	{
		ID:  "basketball-poll",
		Ask: "Когда в опросе чата «Баскетбол» наберётся 4 голоса «иду» — забронируй зал на Смольной.",
		Why: "Условия хватает: число голосов есть в событии chat.poll (facts.poll_votes по порядку вариантов). Telegram " +
			"присылает событие опроса не всегда, поэтому запасной опрос раз в 15 минут, только когда событий не было. " +
			"Бронь — действие от имени человека: черновик, уходит только после «да».",
		Spec: spec(`{
  "title": "4 голоса «иду» в опросе Баскетбола → бронь зала",
  "listen": {"types": ["chat.poll"], "sources": ["telegram-account"], "threads": ["tg:-1001234567890"]},
  "steps": [
    {"if": "poll", "then": "read", "else": "from_event"},
    {"id": "from_event", "let": {"going": "num(first(facts.poll_votes))", "closed": "facts.poll_closed"}},
    {"if": "true", "then": "decide"},
    {"id": "read", "if": "!has(state.poll_msg)", "then": "skip"},
    {"id": "read_poll", "call": {"connection": "TELEGRAM", "tool": "poll", "args": {"chat": "-1001234567890", "id": "{{state.poll_msg}}"}}},
    {"let": {"going": "num(steps.read_poll.options[0].votes)", "closed": "steps.read_poll.closed"}},
    {"id": "decide", "set": {"poll_msg": "default(facts.msg, state.poll_msg)", "going": "vars.going"}}
  ],
  "when": "vars.going >= 4",
  "dedupe": "vars.going >= 4",
  "actions": [
    {"kind": "draft", "text": "Бронирую зал на Смольной, 12 на ближайшую игру: «иду» — {{vars.going}}.", "to": "администратор зала"},
    {"kind": "notify", "text": "В опросе Баскетбола {{vars.going}} голоса «иду» — подготовил бронь зала, подтвердите."}
  ],
  "until": {"fires": 1, "when": "vars.closed == true", "at": "2099-12-31"},
  "poll": {"every": "15m", "onlyIfQuiet": true},
  "state": {"poll_msg": ""}
}`),
	},
	{
		ID:  "question-answered",
		Ask: "Я спросил в рабочем чате, кто берёт релиз в пятницу. Скажи, когда кто-то ответит — даже если через много сообщений.",
		Why: "Ответ reply на сам вопрос (facts.reply_to = номер вопроса) закрывает сразу, без модели. Иначе ответ может " +
			"прийти обычным сообщением через десяток других: ключи сужают до чужих сообщений этого чата, «это ответ?» решает " +
			"дешёвая Jev с пятью предыдущими сообщениями чата (кому это ответ, о чём речь), а её «да» подтверждает вторая модель " +
			"(DeepSeek). Порог 0.95: на 261 примере eval'а ложных закрытий 0.8% — ложное закрытие дороже позднего. Неуверенное " +
			"«возможно» (p от 0.3) отмечается в деле один раз, и наблюдатель ждёт дальше. Не ответили за 3 дня — напоминание.",
		Spec: spec(`{
  "title": "Ответ на вопрос «кто берёт релиз в пятницу»",
  "listen": {"types": ["chat.message"], "sources": ["telegram-account"], "threads": ["tg:-1009876543210"], "mine": false},
  "state": {"question_msg": "4512"},
  "steps": [{"id": "reply", "if": "facts.reply_to != null && facts.reply_to == state.question_msg", "then": "accept"}],
  "when": "len(content) > 1",
  "check": {"model": "jev", "confirm": "deepseek", "threshold": 0.95, "maybe": 0.3, "context": 5,
    "question": "Это ответ на вопрос владельца «кто берёт релиз в пятницу?» (называет человека, соглашается взять или отказывается)?",
    "onMaybe": [{"kind": "case", "text": "Возможно, ответил {{actor}}: «{{content}}» — жду дальше"}]},
  "actions": [
    {"kind": "notify", "text": "{{actor}} ответил на вопрос про релиз: «{{content}}»"},
    {"kind": "case", "text": "Ответ получен от {{actor}}"}
  ],
  "until": {"fires": 1, "at": "2099-12-31", "onExpire": [{"kind": "remind", "text": "На вопрос про релиз в пятницу так никто и не ответил"}]}
}`),
	},
	{
		ID:  "meeting-moved",
		Ask: "Если в чате с Тимофеем перенесут встречу — сразу скажи.",
		Why: "Перенос — это правка сообщения (chat.edited, в content новый текст и блок [было]) или новое " +
			"сообщение со временем. Детерминированное условие ловит слова и время, модель отсекает правки опечаток.",
		Spec: spec(`{
  "title": "Перенос встречи в чате с Тимофеем",
  "listen": {"types": ["chat.edited", "chat.message"], "sources": ["telegram-account"], "threads": ["tg:123456789"]},
  "when": "content matches \"(?i)(перен[оеё]|сдвин|переезжа|в \\d{1,2}[:.]\\d{2}|завтра|послезавтра|понедельник|вторник|сред[ау]|четверг|пятниц|суббот|воскресень)\"",
  "check": {"model": "jev", "question": "Сообщение переносит или меняет время или дату встречи?"},
  "actions": [
    {"kind": "notify", "text": "Тимофей меняет встречу: «{{content}}»"},
    {"kind": "case", "text": "Встреча перенесена: {{content}}"}
  ],
  "until": {"forever": true, "at": "2099-12-31"}
}`),
	},
	{
		ID:  "tracker-status",
		Ask: "Скажи, когда HRN-2041 перейдёт в Done.",
		Why: "Хватает условия по статусу. Событие трекера приходит не всегда (опрос MCP раз в полчаса), поэтому запасной " +
			"опрос сам читает задачу тулом get_issue.",
		Spec: spec(`{
  "title": "HRN-2041 → Done",
  "listen": {"sources": ["mcp:youtrack"], "keys": {"task": "HRN-2041"}},
  "steps": [
    {"if": "poll", "then": "read", "else": "event"},
    {"id": "event", "let": {"state_name": "default(facts.state, facts.status)"}},
    {"if": "true", "then": "fire_check"},
    {"id": "read", "call": {"connection": "YOUTRACK", "tool": "get_issue", "args": {"issueId": "HRN-2041"}}},
    {"let": {"state_name": "default(steps.read.state, steps.read.State)"}},
    {"id": "fire_check", "if": "lower(vars.state_name) == \"done\"", "then": "fire", "else": "skip"}
  ],
  "actions": [{"kind": "notify", "text": "HRN-2041 перешла в Done"}],
  "until": {"fires": 1, "at": "2099-12-31"},
  "poll": {"every": "30m", "onlyIfQuiet": true}
}`),
	},
	{
		ID:  "posthog-error-spike",
		Ask: "Следи за всплеском ошибок в PostHog: если за 15 минут ошибок втрое больше обычного — запусти агента разобраться.",
		Why: "Всплеск — это число, модель не нужна. Опрос раз в 15 минут считает исключения запросом HogQL, база — " +
			"скользящая средняя в state. Запуск агента — внутреннее действие, делается сам; dedupe не даёт сработать " +
			"дважды за час.",
		Spec: spec(`{
  "title": "Всплеск ошибок PostHog ×3 → агент разбирается",
  "steps": [
    {"id": "count", "call": {"connection": "POSTHOG", "tool": "exec", "args": {"command": "query {\"kind\":\"HogQLQuery\",\"query\":\"select count() from events where event = '$exception' and timestamp > now() - interval 15 minute\"}"}}},
    {"let": {"n": "num(default(steps.count.results[0][0], steps.count.results[0]))", "base": "default(state.base, 0)"}},
    {"set": {"base": "vars.base == 0 ? vars.n : round(vars.base * 0.9 + vars.n * 0.1)"}}
  ],
  "when": "vars.base > 0 && vars.n >= 3 * vars.base && vars.n >= 20",
  "dedupe": "int(now() / hours(1))",
  "actions": [
    {"kind": "agent", "to": "chat", "text": "Всплеск ошибок в PostHog: {{vars.n}} за 15 минут при обычных {{round(vars.base)}}. Разберись, что падает, и скажи коротко."},
    {"kind": "notify", "text": "Всплеск ошибок PostHog: {{vars.n}} за 15 мин (обычно {{round(vars.base)}}), агент разбирается"}
  ],
  "until": {"forever": true, "at": "2099-12-31"},
  "poll": {"every": "15m"}
}`),
	},
	{
		ID:  "deploy-green",
		Ask: "Скажи, когда пайплайн main в harnessly станет зелёным.",
		Why: "Событие GitLab о пайплайне несёт статус и ветку в facts: хватает ключей и условия.",
		Spec: spec(`{
  "title": "Пайплайн main harnessly зелёный",
  "listen": {"types": ["ci.pipeline"], "sources": ["gitlab"], "facts": {"ref": "main", "project": "harnessly/harnessly"}},
  "when": "facts.status == \"success\"",
  "actions": [{"kind": "notify", "text": "Пайплайн main зелёный: {{event.url}}"}],
  "until": {"fires": 1, "at": "2099-12-31", "onExpire": [{"kind": "remind", "text": "Пайплайн main так и не позеленел"}]}
}`),
	},
	{
		ID:  "read-and-silent",
		Ask: "Если Рома прочитает моё сообщение и не ответит за 4 часа — напомни мне.",
		Why: "Цепочка на состоянии: прочтение (chat.read) запоминает время, ответ Ромы завершает наблюдатель, а опрос " +
			"раз в 30 минут срабатывает, если с прочтения прошло 4 часа и ответа нет. Модель не нужна.",
		Spec: spec(`{
  "title": "Рома прочитал и молчит 4 часа",
  "listen": {"types": ["chat.read", "chat.message"], "sources": ["telegram-account"], "threads": ["tg:555000111"]},
  "steps": [
    {"if": "poll", "then": "wait"},
    {"if": "type == \"chat.message\" && !mine", "then": "done"},
    {"if": "type == \"chat.read\"", "then": "mark", "else": "skip"},
    {"id": "mark", "set": {"read_at": "now()"}},
    {"if": "true", "then": "skip"},
    {"id": "wait", "if": "has(state.read_at) && now() - state.read_at >= hours(4)", "then": "fire", "else": "skip"}
  ],
  "actions": [{"kind": "remind", "text": "Рома прочитал ваше сообщение больше 4 часов назад и не ответил"}],
  "until": {"fires": 1, "at": "2099-12-31"},
  "poll": {"every": "30m"}
}`),
	},
}

// RecipeByID finds a recipe.
func RecipeByID(id string) (Recipe, bool) {
	for _, r := range Recipes {
		if r.ID == id {
			return r, true
		}
	}
	return Recipe{}, false
}
