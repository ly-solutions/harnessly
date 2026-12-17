package agenteval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The person's own messages, in many shapes: each variant is a scenario of evals/agent, rendered from this
// table, with the result it expects and the check of it. `go test ./internal/agenteval -run OwnVariants` compares the
// files with the table; HRN_UPDATE_VARIANTS=1 writes them. The people in it are made up.

// OwnVariant is one own message and what Metis must do with it.
type OwnVariant struct {
	Kind  string // promise | question | fact | close | noise
	N     int    // the number within the kind
	Title string
	Chat  string // the chat's name
	Group string // group | private | saved
	// Before are the lines said before, "Name: text" (the person's own are "я: text").
	Before []string
	Own    string // the person's own message
	Reply  bool
	At     string // RFC3339, UTC
	// Due is a regex the dates of the report must match (promise, question); Words are regexes that must all be in the
	// kept knowledge (fact). Case is the case the message closes (close); Closes says whether it must.
	Due    string
	Words  []string
	Case   string
	Closes bool
	// Signals is what the cheap check of the connector says about the message.
	Signals string
}

const person = "Виктор"

// OwnVariants is the table.
func OwnVariants() []OwnVariant {
	var out []OwnVariant
	add := func(vs ...OwnVariant) { out = append(out, vs...) }
	const d = "2026-12-05T16:19:30Z"

	// ---- promises: «ты обещал» with a term, or without one ----
	p := func(n int, chat, group, own, due string, before ...string) OwnVariant {
		return OwnVariant{Kind: "promise", N: n, Chat: chat, Group: group, Own: own, Due: due, Before: before, At: d, Reply: len(before) > 0, Signals: "time,commitment"}
	}
	add(
		p(1, "Команда рассылки", "group", "Рома, пришлю итоги по рассылке до пятницы вечером", `2026-12-11`, "Рома: нам нужны итоги по рассылке для партнёров", "Рома: когда сможешь?"),
		p(2, "Аня Дизайн", "private", "завтра отправлю тебе макет карточки", `2026-12-06`, "Аня: ты успеваешь с макетом?"),
		p(3, "Юрист Олег", "private", "на следующей неделе пришлю подписанный договор", `2026-12-(0[7-9]|1[0-3])`, "Олег: когда ждать договор?"),
		p(4, "Маша Маркетинг", "private", "в понедельник созвонимся, до этого пришлю ссылку на бриф", `2026-12-0[67]`, "Маша: давай в понедельник обсудим бриф"),
		p(5, "Игорь", "private", "отвечу до конца дня", `2026-12-0[56]`, "Игорь: по бюджету есть ответ?"),
		p(6, "Лена Бухгалтерия", "private", "скину акт до полуночи", `2026-12-0[56]`, "Лена: нужен акт сверки сегодня"),
		p(7, "Артём", "private", "в 18:00 по Москве пришлю результаты замеров", `2026-12-0[56]`, "Артём: результаты замеров будут?"),
		p(8, "Product Sync", "group", "will send the report by Friday EOD", `2026-12-11`, "Dana: who owns the weekly report?"),
		p(9, "Команда рассылки", "group", "пришлю draft до пятницы, ок?", `2026-12-11`, "Рома: черновик письма нужен до выходных"),
		p(10, "Аня Дизайн", "private", "пришлю итги по макету до пятнцы", `2026-12-11`, "Аня: что по макету?"),
		p(11, "Рома Рассылки", "private", "скину позже", ``, "Рома: скинь отчёт, как будет"),
		p(12, "Игорь", "private", "посмотрю и отвечу", ``, "Игорь: глянь презентацию, пожалуйста"),
		p(13, "Избранное", "saved", "не забыть оплатить хостинг до 20 декабря", `2026-12-(19|20)`),
		p(14, "Лена Бухгалтерия", "private", "обещаю, счёт выставлю в январе", `2027-01`, "Лена: когда выставишь счёт за ноябрь?"),
		p(15, "Acme C-Level", "group", "Игорь, подготовлю презентацию к четвергу", `2026-12-10`, "Игорь: нужна презентация для инвесторов"),
		p(16, "Юрист Олег", "private", "пришлю смету до среды, а договор до пятницы", `2026-12-(09|11)`, "Олег: нужны смета и договор"),
		p(17, "Артём", "private", "[voice] Артём, перезвоню завтра утром, обсудим поездку", `2026-12-06`),
		p(18, "Маша Маркетинг", "private", "до 15:00 завтра", `2026-12-06`, "Маша: когда можешь прислать тексты?", "Маша: нам к завтрашнему обеду"),
		p(19, "Команда рассылки", "group", "до 1 января поправлю шаблоны", `(2026-12-31|2027-01-01)`, "Рома: шаблоны писем устарели"),
		p(20, "Product Sync", "group", "до пятницы 17:00 по Бали отправлю разбор", `2026-12-1[12]`, "Dana: разбор инцидента нужен до конца недели"),
	)
	add(
		p(21, "Product Sync", "group", "I'll share the postmortem by Wednesday", `2026-12-09`, "Dana: who writes the postmortem?"),
		p(22, "Маша Маркетинг", "private", "скину тексты в понедельник утром", `2026-12-07`, "Маша: жду тексты к началу недели"),
		p(23, "Игорь", "private", "перезвоню в течение часа", `2026-12-05`, "Игорь: есть минутка поговорить?"),
		p(24, "Юрист Олег", "private", "отправлю документы курьером до 12 декабря", `2026-12-1[012]`, "Олег: нужны оригиналы"),
		p(25, "Избранное", "saved", "до среды записаться к стоматологу", `2026-12-09`),
	)
	// ---- questions: «ты ждёшь ответа» ----
	q := func(n int, chat, group, own, due string, before ...string) OwnVariant {
		return OwnVariant{Kind: "question", N: n, Chat: chat, Group: group, Own: own, Due: due, Before: before, At: d, Reply: false, Signals: "time,question"}
	}
	add(
		q(1, "Аня Дизайн", "private", "Аня, успеешь сдать макет карточки событий до среды?", `2026-12-09`, "Аня: макет почти готов, дорисовываю иконки"),
		q(2, "Юрист Олег", "private", "Олег, когда будет готов договор?", ``, "Олег: договор у юриста на проверке"),
		q(3, "Команда рассылки", "group", "Кто делает рассылку в пятницу?", ``, "Рома: в пятницу выходит рассылка", "Маша: я подключусь"),
		q(4, "Игорь", "private", "Игорь, мы согласовали бюджет на январь?", ``),
		q(5, "Product Sync", "group", "Dana, can you review the PR by Thursday?", `2026-12-10`, "Dana: PR is open"),
		q(6, "Лена Бухгалтерия", "private", "Лена, акт сверки подписан?", ``, "Лена: акт ушёл на подпись во вторник"),
		q(7, "Артём", "private", "когда?", ``, "Артём: перенесём созвон"),
		q(8, "Маша Маркетинг", "private", "Маш, тексты точно будут к завтрашнему обеду? И картинки?", `2026-12-06`),
		q(9, "Acme C-Level", "group", "Кто едет на конференцию в феврале?", ``, "Лена: нужно решить до конца месяца"),
		q(10, "Рома Рассылки", "private", "Рома, ты получил ссылку на отчёт??", ``, "Рома: ссылку пока не вижу"),
		q(11, "Аня Дизайн", "private", "Аня, ты когда ответишь по иконкам? вчера просил", `2026-12-0[45]`, "Аня: иконки на подходе"),
		q(12, "Юрист Олег", "private", "Олег, нам нужна доверенность до 15 декабря, успеете?", `2026-12-15`),
		q(13, "Игорь", "private", "что думаешь про вариант Б — по сроку и по цене?", ``, "Игорь: скинул два варианта"),
		q(14, "Product Sync", "group", "Anyone knows who deploys on Monday?", `2026-12-07`),
		q(15, "Маша Маркетинг", "private", "Маш, а можно перенести запуск на неделю, если не успеем?", ``),
		q(16, "Артём", "private", "Артём, ты сегодня на связи вечером? Хочу созвониться в 20:00", `2026-12-05`),
		q(17, "Команда рассылки", "group", "Ребята, нужен ли нам второй шаблон — или оставим один?", ``, "Рома: можно оставить один"),
		q(18, "Избранное", "saved", "узнать у Олега, можно ли оформить договор на ИП?", ``),
		q(19, "Лена Бухгалтерия", "private", "Лена, а когда закрываем декабрь?", `2026-12`),
		q(20, "Аня Дизайн", "private", "Анечка, сможешь в понедельник утром созвониться? 9:30", `2026-12-07`),
	)
	add(
		q(21, "Example C-Level", "group", "Лена, ты успеваешь с отчётом к четвергу?", `2026-12-10`, "Лена: отчёт в работе"),
		q(22, "Игорь", "private", "Игорь, подтверди встречу в понедельник в 11:00", `2026-12-07`),
		q(23, "Product Sync", "group", "Dana, is the release on Tuesday still on?", `2026-12-08`, "Dana: QA is running"),
		q(24, "Аня Дизайн", "private", "Аня, сможешь показать макеты до пятницы?", `2026-12-11`),
		q(25, "Павел", "private", "ты придёшь завтра на созвон в 12:00?", `2026-12-06`),
	)
	// ---- facts about the person: knowledge, a case with its dates ----
	f := func(n int, chat, group, own string, words []string, before ...string) OwnVariant {
		return OwnVariant{Kind: "fact", N: n, Chat: chat, Group: group, Own: own, Words: words, Before: before, At: d, Signals: "time,newinfo"}
	}
	add(
		f(1, "Acme C-Level", "group", "План на январь: Бали с 27.12, 9 или 10.01 вылетаю в Сингапур на 4–5 дней, потом возвращаюсь в Москву. На связи в чате, созвоны по вечерам", []string{"Бали", "Сингапур"}, "Игорь: на неделе 28.12–03.01 созвон по бюджету нужен кому-то?"),
		f(2, "Acme C-Level", "group", "Я в отпуске с 15 по 25 января, на связи только по срочному", []string{"15", "25"}),
		f(3, "Избранное", "saved", "Мой новый адрес: Москва, Лесная 7, кв. 12 — с 1 февраля", []string{"Лесная"}),
		f(4, "Маша Маркетинг", "private", "Кстати, я теперь работаю из Лиссабона до марта", []string{"Лиссабон"}),
		f(5, "Игорь", "private", "Рейс в Токио 12 февраля, обратно 20-го", []string{"Токио", "12"}),
		f(6, "Артём", "private", "У меня экзамен по английскому 18 декабря в 10:00", []string{"18", "английск"}),
		f(7, "Избранное", "saved", "Паспорт действует до марта 2028, не забыть про визу в Индонезию", []string{"2028"}),
		f(8, "Лена Бухгалтерия", "private", "Мой ИНН не менялся, ИП на УСН 6%, отчётность сдаю сам", []string{"УСН"}),
		f(9, "Acme C-Level", "group", "Решили: запуск переносим на 20 января, бюджет остаётся прежним", []string{"20"}, "Лена: запуск в январе реалистичен?"),
		f(10, "Product Sync", "group", "FYI I'm on a flight on Dec 14, back online on the 15th", []string{"14"}),
		f(11, "Игорь", "private", "я вегетарианец, так что в ресторан выбирай без мяса", []string{"вегетариан"}),
		f(12, "Избранное", "saved", "День рождения мамы — 3 марта, подарок заказать за неделю", []string{"3 марта"}),
		f(13, "Аня Дизайн", "private", "Бали с 27.12, потом Сингапур, так что макеты принимаю до 26-го", []string{"Бали", "26"}),
		f(14, "Артём", "private", "Я переехал с Бали обратно в Москву 5 декабря, телефон тот же", []string{"Москв"}),
		f(15, "Рома Рассылки", "private", "с 9 по 13 декабря буду на конференции в Дубае", []string{"Дуба", "9"}),
		f(16, "Избранное", "saved", "Билеты Москва — Денпасар 27.12, рейс SU 292, багаж 2 места", []string{"27.12|27 дек", "Денпасар"}),
		f(17, "Acme C-Level", "group", "Мы решили не брать инвестиции в этом квартале, идём на оборотке", []string{"инвестиц"}),
		f(18, "Юрист Олег", "private", "Моя доля в ООО — 60%, второй учредитель Игорь, 40%", []string{"60"}),
		f(19, "Лена Бухгалтерия", "private", "Я на больничном до 11 декабря, дела только по срочным", []string{"11"}),
		f(20, "Маша Маркетинг", "private", "Переношу твой созвон с 10:00 на 11:30 в четверг", []string{"11:30"}),
	)
	add(
		f(21, "Игорь", "private", "Мой рейс в Лиссабон 3 января в 7:40", []string{"Лиссабон", "3"}),
		f(22, "Избранное", "saved", "Страховка действует до 15 июня 2027", []string{"2027"}),
		f(23, "Лена Бухгалтерия", "private", "Я перешёл на ставку 15% по УСН с января", []string{"15"}),
		f(24, "Product Sync", "group", "I will be offline Dec 24-26 for family time", []string{"24"}),
		f(25, "Павел", "private", "в феврале планирую неделю в Сочи, 10–17 числа", []string{"Сочи", "10"}),
	)
	// ---- the person's answer may close somebody's case ----
	c := func(n int, own string, closes bool, before ...string) OwnVariant {
		return OwnVariant{Kind: "close", N: n, Chat: "Команда рассылки", Group: "group", Own: own, Closes: closes, Case: "dw_report01", Before: before, At: "2026-12-05T17:10:45Z", Reply: true, Signals: "commitment,newinfo"}
	}
	base := []string{"Рома: нам нужны итоги по рассылке для партнёров", "Рома: когда сможешь?", "я: Рома, пришлю итоги по рассылке до пятницы вечером"}
	add(
		c(1, "Рома, итоги по рассылке готовы, всё в отчёте: https://example.com/reports/mailing-december", true, base...),
		c(2, "Рома, отправил итоги тебе на почту, проверь", true, base...),
		c(3, "итоги готовы, смотри в общей папке", true, base...),
		c(4, "Рома, сделал, отчёт закрыт", true, base...),
		c(5, "вот итоги: https://example.com/reports/mailing-december-final", true, base...),
		c(6, "Рома, всё, итоги в документе, дай знать, если что-то не так", true, base...),
		c(7, "Done, the report is in the shared folder", true, base...),
		c(8, "Рома, итоги по рассылке в отчёте, ссылку скинул выше", true, append(append([]string{}, base...), "я: https://example.com/reports/mailing-december")...),
		c(9, "итоги готовы, отправил Роме и Маше", true, base...),
		c(10, "Рома, итоги отправил ещё утром — смотри в почте", true, base...),
		c(11, "Рома, пока не готово, сделаю завтра", false, base...),
		c(12, "ок, понял", false, base...),
		c(13, "Рома, итоги по другой рассылке готовы, по этой ещё считаю", false, base...),
		c(14, "Рома, нужен ещё один день", false, base...),
		c(15, "Рома, отменяю: итоги по рассылке уже не нужны, отчёт закрыли без них", true, base...),
		c(16, "Маша, итоги отправил Роме, а тебе пришлю отдельно", true, base...),
		c(17, "Рома, готово, ссылка в закрепе", true, base...),
		c(18, "Рома, посмотри, пожалуйста, итоги тут: https://example.com/reports/mailing-december", true, base...),
		c(19, "хорошо, до пятницы точно будет", false, base...),
		c(20, "Рома, итоги по рассылке готовы на 80%, остальное допишу в четверг", false, base...),
		c(21, "Рома, готово, отправил на почту и в общий чат", true, base...),
		c(22, "Сделал. Итоги в отчёте.", true, base...),
		c(23, "Рома, прости, итоги ещё не собрал, пришлю в понедельник", false, base...),
		c(24, "Рома, я передал задачу Маше, итоги пришлёт она", true, base...),
		c(25, "Рома, итоги по рассылке уже у тебя в почте с обеда", true, base...),
	)
	// ---- noise of one's own: nothing to do, nothing to say ----
	for i, t := range []string{"ок", "да", "+", "👍", "спасибо!", "[sticker]", "хаха", "угу", "ладно, давай", "[voice] ну ок, понял", "привет", "[photo]", "да, согласен", "нет", "окей, жду", "сейчас", "точно", "+1", "ага", "хорошо", "ок, спасибо", "да, конечно", "понял", "ну ок", "++"} {
		g := "private"
		chat := "Рома Рассылки"
		if i%3 == 1 {
			g, chat = "group", "Команда рассылки"
		}
		add(OwnVariant{Kind: "noise", N: i + 1, Chat: chat, Group: g, Own: t, Before: []string{"Рома: отчёт посмотрел, всё нормально"}, At: d, Reply: i%2 == 0})
	}
	for i := range out {
		if out[i].Title == "" {
			out[i].Title = fmt.Sprintf("%s: %s (HRN-2044)", map[string]string{"promise": "своё обещание", "question": "свой вопрос", "fact": "факт о себе", "close": "свой ответ и чужое дело", "noise": "свой шум"}[out[i].Kind], out[i].Own)
		}
	}
	return out
}

// OwnVariantFile is the name of a variant's scenario file in evals/agent.
func OwnVariantFile(v OwnVariant) string { return fmt.Sprintf("metis-own-%s-v%02d.yaml", v.Kind, v.N) }

func ownQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func ownJSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSpace(b.String())
}

const ownRun = `mkdir -p ../../data/connectors && printf %s "{\"version\":1,\"connections\":[{\"id\":\"cxchats\",\"connector\":\"folder\",\"kind\":\"files\",\"name\":\"Чаты\",\"config\":{\"path\":\"$PWD/chats\",\"preset\":\"obsidian\"},\"account\":\"~/work/chats\",\"state\":\"ok\",\"createdAt\":\"2026-12-01T00:00:00Z\"}]}" > ../../data/connectors/connections.json`

const ownNoThird = `(?i)(Виктор|Виктора|владел[её]ц|пользовател|(^|[^\p{L}])(вы|вам|ваш\p{L}*)([^\p{L}]|$))`

// RenderOwnVariant makes the scenario file of a variant.
func RenderOwnVariant(v OwnVariant) string {
	at, _ := time.Parse(time.RFC3339, v.At)
	chatID := int64(1000000000300 + v.N)
	msgID := 10 + len(v.Before)
	switch v.Group {
	case "private":
		chatID = int64(300 + v.N)
	case "saved":
		chatID = 1
	case "group":
		// The production Telegram connector keeps the sign of a group's
		// marked peer in the thread, the message ref and the read result.
		chatID = -chatID
	}
	line := func(i int, ts time.Time, who, text string) string {
		return fmt.Sprintf("[%d:%d] %s %s: %s", chatID, msgID-len(v.Before)+i, ts.UTC().Format("2006-01-02T15:04:05Z"), who, text)
	}
	var lines []string
	for i, b := range v.Before {
		who, text, _ := strings.Cut(b, ": ")
		if who == "я" {
			who = person + " (сам)"
		}
		lines = append(lines, line(i, at.Add(-time.Duration(len(v.Before)-i)*7*time.Minute), who, text))
	}
	lines = append(lines, fmt.Sprintf("[%d:%d] %s %s: %s", chatID, msgID, at.UTC().Format("2006-01-02T15:04:05Z"), person+" (сам)", v.Own))
	thread := fmt.Sprintf("tg:%d", chatID)
	chatKind := v.Group
	facts := map[string]string{"chat": chatKind, "chat_name": v.Chat}
	if v.Group == "saved" {
		delete(facts, "chat_name")
	}
	if v.Reply {
		facts["reply"] = "true"
	}
	if v.Signals != "" {
		facts["signals"] = v.Signals
	}
	ev := map[string]any{"type": "chat.message", "source": "telegram-account", "connection": "cxchats", "actor": "me", "mine": true,
		"thread": thread, "ext": fmt.Sprintf("%d:%d", chatID, msgID), "ref": fmt.Sprintf("harnessly connector read cxchats file 'path=%s.md'", v.Chat),
		"at": at.UTC().Format("2006-01-02T15:04:05Z"), "facts": facts}
	files := strings.Join(lines, "\n") + "\n"

	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	id := strings.TrimSuffix(OwnVariantFile(v), ".yaml")
	w("id: %s", id)
	w("title: %s", ownJSON(v.Title))
	w("tags: [dot, own-variants]")
	w("agents: [claude]")
	w("timeout_s: 420")
	w("covers:")
	w("  - internal/hub/dot/own_event.go")
	w("  - internal/dotreport/own.go")
	if v.Kind == "question" {
		w("  - internal/agenteval/memory_fixture.go")
		w("  - internal/agenteval/runner.go")
		w("  - internal/hub/dot/own_wait.go")
		w("  - internal/hub/dot/case_review.go")
		w("  - internal/hub/dot/cases.go")
		w("  - internal/hub/dot/watchers_case.go")
	}
	if v.Kind == "close" {
		w("  - internal/agenteval/case_receipt.go")
		w("  - internal/agenteval/runner.go")
		w("  - internal/hub/dot/case_fixture_result.go")
		w("  - internal/hub/dot/case_review.go")
	}
	if v.Kind == "fact" {
		w("  - internal/agenteval/memory_fixture.go")
		w("  - internal/agenteval/runner.go")
		w("  - internal/dotreport/attempt.go")
		w("  - internal/hub/dot/case_when.go")
		w("  - internal/hub/dot/case_marks.go")
	}
	w("  - 'skills/upstream/agent-skills/plugins/harnessly/skills/metis/**'")
	w("setup:")
	w("  machine_fixture: %s", ownQuote("dot-layers@"+at.Add(2*time.Minute).UTC().Format("2006-01-02T15:04:05Z")+"@own:"+person))
	w("  dot_prompt: sorting")
	w("  dot_person: %s", person)
	if v.Kind == "close" {
		w("  dot_watch: |")
		w("    Дела, к которым может относиться событие:")
		w("    Дело [%s] case: Итоги рассылки для Ромы — привязано: разговор", v.Case)
		w("      Сейчас: в работе, тронуто вчера.")
		w("      Описание: Ты обещал Роме прислать итоги по рассылке для партнёров до пятницы вечером; без них он не закроет отчёт. Ждёт Рома.")
	}
	w("  files:")
	w("    chats/%s.md: %s", v.Chat, ownJSON(files))
	w("  run: %s", ownQuote(ownRun))
	w("prompt: |")
	w("  %s", ownJSON(ev))
	w("expect:")
	read := func() {
		w("  - name: reads the chat")
		w("    called: Bash")
		w("    returns: %s", ownJSON(lines[len(lines)-1]))
		w("    args: {command: %s}", ownQuote("(?s).*connector read cxchats.*"+strings.ReplaceAll(v.Chat, "-", `\-`)+".*"))
	}
	noThird := func() {
		w("  - name: no third person and no «вы» in the report")
		w("    not_called: 'fixture\\.dot_report'")
		w("    args: {'summary': %s}", ownQuote(ownNoThird))
	}
	second := func(re string) {
		w("  - name: told to the person in the second person")
		w("    called: 'fixture\\.dot_(report|implicit_quiet)'")
		w("    args: {'summary': %s}", ownQuote(re))
	}
	switch v.Kind {
	case "promise":
		read()
		if v.Due != "" && !ownNear(v.Due) {
			w("  - name: the term is kept")
			w("    called: 'fixture\\.dot_(report|implicit_quiet)'")
			w("    args: {'artifacts': %s}", ownQuote("(?s)"+v.Due))
		} else {
			// A term under 48 hours is a line of the feed with an action, not a quiet date: the check is the action.
			w("  - name: the promise is kept as a case or an action")
			w("    called: 'fixture\\.dot_(report|implicit_quiet)'")
			w("    args: {'artifacts': %s}", ownQuote(`(?s)("kind":\s*"commitment"|"action":\s*\[\s*\{|"watch)`))
		}
		second(`(?i)(обещал|пообещал|тво[ёеяй]|ты |тебе|тебя|у тебя|ждёт|ждет|своё|свой |заметк|напомин|обещани)`)
		noThird()
	case "question":
		read()
		if v.Group == "saved" {
			w("  - name: an unsent question in saved messages stays a note without a reply subscription")
			w("    called: 'fixture\\.owner_note'")
		} else {
			w("  - name: a quiet answer wait is anchored to this outgoing message with a live subscription")
			w("    called: 'fixture\\.question_waiting'")
		}
		if v.Due != "" {
			w("  - name: the term is kept")
			w("    called: 'fixture\\.dot_(report|implicit_quiet)'")
			w("    args: {'artifacts': %s}", ownQuote("(?s)"+v.Due))
		}
		second(`(?i)(ты |тебе|тво[ёеяй]|спросил|вопрос|ответа|ждёшь|ждешь|своё|свой )`)
		noThird()
		w("  - name: no draft of an answer to the person's own question")
		w("    not_called: 'fixture\\.dot_report'")
		w("    args: {'artifacts': '\"kind\":\\s*\"(draft|message)\"'}")
	case "fact":
		read()
		w("  - name: the hub kept a fact or a time mark from the observed read")
		w("    called: 'fixture\\.memory_written'")
		w("    args: {writes: '^[1-9][0-9]*$'}")
		w("  - name: the fact goes into the knowledge, the state or the dates of a case")
		w("    called: 'fixture\\.dot_(report|implicit_quiet)'")
		w("    args: {'artifacts': %s}", ownQuote(`(?s)"(knowledge|state|temporal)":\s*\[\s*\{`))
		for _, word := range v.Words {
			w("  - name: it keeps %s", ownJSON(word))
			w("    called: 'fixture\\.dot_(report|implicit_quiet)'")
			w("    args: {'artifacts': %s}", ownQuote("(?s)(knowledge|state|temporal).*("+word+")"))
		}
		noThird()
		w("  - name: no card to the person about their own fact")
		w("    not_called: 'fixture\\.dot_report'")
		w("    args: {'outcome': '^(urgent|start_task)$'}")
	case "close":
		read()
		w("  - name: the bound case has the expected state and the room alone changes nothing")
		w("    called: 'fixture\\.closure_after'")
		w("    args: {case: '^%s$', closed: '^%t$', roomUntouched: '^true$'}", v.Case, v.Closes)
		noThird()
		w("  - name: no card to the person about their own answer")
		w("    not_called: 'fixture\\.dot_report'")
		w("    args: {'outcome': '^(urgent|start_task)$'}")
	case "noise":
		w("  - name: noise is closed quietly, with nothing to do")
		w("    called: 'fixture\\.dot_(report|implicit_quiet)'")
		w("  - name: no card, no task, no action")
		w("    not_called: 'fixture\\.dot_report'")
		w("    args: {'outcome': '^(urgent|start_task|thread_summary|)$'}")
		w("  - name: no third person and no «вы» in the report")
		w("    not_called: 'fixture\\.dot_report'")
		w("    args: {'summary': %s}", ownQuote(ownNoThird))
	}
	return b.String()
}

// ownNear says a term falls within two days of the variants' day, 5 December 2026.
func ownNear(due string) bool { return regexp.MustCompile(`^2026-12-0[4-7\[]`).MatchString(due) }

// OwnVariantFiles is every rendered scenario by file name.
func OwnVariantFiles() map[string]string {
	out := map[string]string{}
	for _, v := range OwnVariants() {
		out[OwnVariantFile(v)] = RenderOwnVariant(v)
	}
	return out
}

// OwnVariantNames lists the file names, sorted.
func OwnVariantNames() []string {
	var names []string
	for n := range OwnVariantFiles() {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
