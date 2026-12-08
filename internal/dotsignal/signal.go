// Package dotsignal finds the signals of potential importance in the text of a message: the first, cheap
// stage of Metis. A signal is a reason to look deeper, never the importance itself: a deadline, a request, a question,
// a decision, a change, a problem. It runs where the text is — on the machine, in the connector, so the text never
// leaves it (a Telegram event carries only the names of its signals) — and in the hub for events whose facts carry
// their text. Deterministic, 0 tokens: the hub drops a message of a group with no signal and no address to the person
// before any model sees it, and the model reads every other message on its own, never folded with other chats.
package dotsignal

import (
	"regexp"
	"sort"
	"strings"
)

// The signals. Their names travel in the event's facts ("signals": "time,cta"), so they are short and stable.
const (
	CallToAction = "cta"          // «пришли отчёт», «посмотри», «please review»
	Time         = "time"         // a deadline, a date, «завтра в 15:00»
	Question     = "question"     // «когда будет?», «можешь…»
	Mention      = "mention"      // addressed to the person: a private chat, a mention, a reply to them
	Commitment   = "commitment"   // «сделаю к пятнице», «I'll send it»
	Decision     = "decision"     // «решили уйти на ClickHouse», «договорились»
	Change       = "change"       // «встречу перенесли», «теперь в 15:00»
	Problem      = "problem"      // «прод упал», «не проходят оплаты»
	Dependency   = "dependency"   // «ждём твоего согласования», «блокирует»
	NewInfo      = "newinfo"      // «вышел релиз», «итоги», an announcement
	Constraint   = "constraint"   // «не позднее», «только после», «нельзя»
	Attention    = "attention"    // «срочно», «важно», «внимание»
	Proposal     = "proposal"     // «предлагаю», «давайте»
	Cancellation = "cancellation" // «отменили», «не состоится»
	Warning      = "warning"      // «напоминаю», «имейте в виду», «риск»
)

// None is the fact of a message checked and found without signals: an event without the fact was not checked (an
// older connector), which is not the same.
const None = "none"

// Fact is the name of the event fact that carries the signals.
const Fact = "signals"

// Pass is the weight from which a message not addressed to the person is worth the sorting step.
const Pass = 2

// weight of each signal for a message not addressed to the person: a strong one passes alone, a weak one (a question
// to someone else, a proposal, a vague «надо») needs a second.
var weight = map[string]int{
	Time: 2, Decision: 2, Change: 2, Problem: 2, Dependency: 2, Attention: 2, Cancellation: 2, Warning: 2, Mention: 2,
	CallToAction: 1, Question: 1, Commitment: 1, NewInfo: 1, Constraint: 1, Proposal: 1,
}

// word builds a pattern that matches one of the stems at the start of a word (Go's \b knows no Cyrillic).
func word(stems ...string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(?:` + strings.Join(stems, "|") + `)`)
}

var (
	weekday = `(?:понедельник|вторник|сред[ауы]|четверг|пятниц[аеуы]|суббот[аеуы]|воскресень[еяю]|monday|tuesday|wednesday|thursday|friday|saturday|sunday)`
	// A concrete time: a date, a clock, a deadline word, «до пятницы».
	timeConcrete = []*regexp.Regexp{
		regexp.MustCompile(`(?:^|\D)(?:[0-3]?\d[./][01]\d(?:[./](?:20)?\d\d)?|20\d\d-[01]\d-[0-3]\d)(?:\D|$)`),
		regexp.MustCompile(`(?:^|\D)(?:[01]?\d|2[0-3]):[0-5]\d(?:\D|$)`),
		word(`дедлайн`, `deadline`, `due`, `срок`, `сдать до`, `сдача`, `до конца (?:дня|недели|месяца)`, `eod`, `by (?:monday|tuesday|wednesday|thursday|friday|tomorrow|end of)`,
			`до `+weekday, `к `+weekday, `в `+weekday, `во `+weekday, `послезавтра`,
			`\d+ (?:января|февраля|марта|апреля|мая|июня|июля|августа|сентября|октября|ноября|декабря|янв|фев|мар|апр|июн|июл|авг|сен|окт|ноя|дек)`,
			`через \d+ ?(?:мин|час|дн|недел)`, `in \d+ (?:min|hour|day)`),
	}
	timeVague = word(`завтра`, `сегодня`, `вечером`, `утром`, `на этой неделе`, `на следующей неделе`, `tomorrow`, `today`, `tonight`, `this week`, `next week`)

	patterns = map[string]*regexp.Regexp{
		CallToAction: word(`сделай`, `пришли`, `скинь`, `посмотри`, `глянь`, `проверь`, `ответь`, `напиши`, `позвони`, `подтверди`, `заполни`, `отправь`, `зарегистрир`, `оплати`, `согласуй`,
			`прошу`, `просьба`, `не забудь`, `нужно (?:чтобы|тебе|вам|сделать|сдать)`, `надо (?:сделать|сдать|ответить)`, `please`, `pls`, `can you`, `could you`, `need you to`, `let me know`),
		Question:   regexp.MustCompile(`\?|(?i)(?:^|[^\p{L}])(?:можешь|сможешь|можете|сможете|получится|есть ли|не подскаж|подскажи)`),
		Commitment: word(`сделаю`, `займусь`, `возьму на себя`, `беру на себя`, `пришлю`, `скину`, `отправлю`, `подготовлю`, `обещаю`, `I'll`, `I will`, `will do`, `on it`),
		Decision: word(`решили`, `решено`, `договорились`, `утвердили`, `утверждено`, `приняли решение`, `остановились на`, `переходим на`, `переезжаем на`, `уходим с`, `уйти с`,
			`отказ(?:ались|ываемся|аться) от`, `в пользу`, `decided`, `agreed`, `we'll go with`, `approved`),
		Change: word(`перенес`, `перенос`, `сдвин`, `изменил`, `изменен`, `поменял`, `теперь (?:будет|в |на )`, `moved to`, `rescheduled`, `changed to`, `postponed`),
		Problem: word(`упал`, `упало`, `прод лежит`, `сервер лежит`, `сайт лежит`, `не работает`, `не работают`, `сломал`, `сломан`, `ошибк`, `баг`, `авари`, `инцидент`, `недоступ`, `не проход`, `не груз`, `падает`, `проблема с`, `проблемы с`, `есть проблема`,
			`жалоб`, `crash`, `is down`, `outage`, `broken`, `failed`, `failing`, `error`),
		Dependency: word(`ждём`, `ждем`, `жду (?:тво|ваш|тебя|вас|ответ|соглас|подтвержд|решени)`, `блокир`, `заблокир`, `зависит от`, `без (?:тво|ваш)`, `после (?:тво|ваш)`, `согласовани`, `апрув`,
			`waiting (?:for|on)`, `blocked`, `blocking`, `needs your`, `pending your`),
		NewInfo:      word(`сообщаю`, `информирую`, `новост`, `вышел`, `вышла`, `выпустили`, `релиз`, `запустили`, `опубликовал`, `объявлен`, `итоги`, `результаты`, `announce`, `released`, `launched`, `fyi`),
		Constraint:   word(`нельзя`, `запрещ`, `только (?:до|после|если)`, `не более`, `не позднее`, `не раньше`, `лимит`, `обязательн`, `must`, `cannot`, `can't`, `no later than`, `only if`),
		Attention:    regexp.MustCompile(`❗|‼|🔥|🚨|(?i)(?:^|[^\p{L}])(?:срочно|срочн|важно|внимание|asap|urgent|critical|критично|горит)`),
		Proposal:     word(`предлагаю`, `давай(?:те)? `, `может (?:быть )?(?:стоит|сделаем)`, `как насч[её]т`, `а что если`, `предложени`, `let's`, `how about`, `i suggest`),
		Cancellation: word(`отмен`, `не (?:будет|состоится)`, `cancel`, `called off`),
		Warning:      word(`осторожно`, `предупрежд`, `имейте в виду`, `имей в виду`, `учтите`, `риск`, `не забудьте`, `напоминаю`, `напоминание`, `warning`, `heads up`, `reminder`),
	}
)

// Detect gives the signals of a text, sorted. Time counts only when concrete (a date, a clock, a deadline, a weekday);
// «завтра» or «сегодня» alone is a time only beside a request, a question or a commitment.
func Detect(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	found := map[string]bool{}
	for name, re := range patterns {
		if re.MatchString(text) {
			found[name] = true
		}
	}
	for _, re := range timeConcrete {
		if re.MatchString(text) {
			found[Time] = true
			break
		}
	}
	if !found[Time] && timeVague.MatchString(text) && (found[CallToAction] || found[Question] || found[Commitment] || found[Change]) {
		found[Time] = true
	}
	out := make([]string, 0, len(found))
	for name := range found {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Weight sums the weights of signals.
func Weight(signals []string) int {
	n := 0
	for _, s := range signals {
		n += weight[s]
	}
	return n
}

// Encode is the fact's value: the names joined, or None.
func Encode(signals []string) string {
	if len(signals) == 0 {
		return None
	}
	return strings.Join(signals, ",")
}

// Decode reads the fact. ok is false for an event without the fact (not checked).
func Decode(fact string) (signals []string, ok bool) {
	fact = strings.TrimSpace(fact)
	if fact == "" {
		return nil, false
	}
	if fact == None {
		return nil, true
	}
	for _, s := range strings.Split(fact, ",") {
		if s = strings.TrimSpace(s); s != "" {
			if _, known := weight[s]; known {
				signals = append(signals, s)
			}
		}
	}
	return signals, true
}

// Worth says whether a message is worth the sorting step: one addressed to the person always is (a private chat with
// a human, a mention, a reply to them, the person's own message); any other needs signals of weight Pass.
func Worth(signals []string, addressed bool) bool {
	return addressed || Weight(signals) >= Pass
}
