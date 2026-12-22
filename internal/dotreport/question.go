package dotreport

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// A question of Metis to the person. A worker that does not know something gathers the context first (the
// chats, the cases and what Metis knows, memory, the tracker; partners in the CRM by contact) and asks only when
// nothing was found and the answer helps later. The hub queues the questions of all runs, merges them into one message
// at most three times a day, one question per case, and writes the answer into the knowledge with confidence 1.

// AskRule is the worker's rule of asking: context first, a question only when it helps later.
const AskRule = `Вопрос человеку — последнее средство. Если чего-то не знаешь (кто это, о чём договорились, в силе ли план, что человек предпочитает), сначала поищи сам: этот чат дальше назад и соседние чаты с теми же людьми, дела и их знания, блок «Что Метис знает», память, трекер; про партнёра или организатора — CRM по контакту (людей и компании), а не новое дело. Нашёл — используй и не спрашивай. Спрашивай (--ask), только если ничего не нашёл И ответ пригодится дальше (кто человек и его роль, договорённость, предпочтение, план), а не ради одной карточки; мелочь на один раз — реши сам и не спрашивай. Никогда не спрашивай про подключения, токены, доступы и сбои коннекторов. Источник сломан или недоступен — это тоже не повод спрашивать человека, что в нём было или кто там пишет: реши по тому, что есть (само сообщение, другие источники), а в --body скажи, что сверить не удалось. Вопрос — одна короткая фраза, с ответом по умолчанию (что считаешь, если человек промолчит) и списком мест, где искал: --ask '{"text":"Кто такой Жорен из чата «Квант x Ладья»?","subject":"Жорен","case":"dw_…","why":"чтобы понимать его сообщения дальше","default":"организатор со стороны партнёра","tried":["чат «Квант x Ладья», 60 сообщений","CRM: контакта нет","дела: нет"],"urgent":false}'. urgent — только если без ответа сегодня что-то сорвётся. По одному делу не больше одного вопроса; хаб сам склеит вопросы в одно сообщение и задаст их не чаще трёх раз в день.`

// QuestionKind is the artifact of a question (--ask).
const QuestionKind = "question"

// AnswersKind is the artifact of the person's answers a reply run read (--answers '{"q_…":"text"}').
const AnswersKind = "answers"

// Question is what a worker asks the person.
type Question struct {
	Text    string   `json:"text"`
	Subject string   `json:"subject,omitempty"` // who or what it is about: «JOHN», «встреча 12.12»
	Case    string   `json:"case,omitempty"`    // the case (dw_…) it belongs to
	Why     string   `json:"why,omitempty"`     // what the answer helps with later
	Default string   `json:"default,omitempty"` // «молчишь — считаю X»
	Tried   []string `json:"tried,omitempty"`   // where the worker looked before asking
	Urgent  bool     `json:"urgent,omitempty"`  // without an answer something breaks today
}

// ParseQuestions reads the questions of a report.
func ParseQuestions(artifacts []map[string]any) []Question {
	var out []Question
	for _, a := range artifacts {
		if str(a, "kind") != QuestionKind {
			continue
		}
		raw, err := json.Marshal(a["question"])
		if err != nil {
			continue
		}
		var q Question
		if json.Unmarshal(raw, &q) == nil && strings.TrimSpace(q.Text) != "" {
			out = append(out, q)
		}
	}
	return out
}

// ParseAnswers reads the answers a reply run took from the person's message: question id → text.
func ParseAnswers(artifacts []map[string]any) map[string]string {
	out := map[string]string{}
	for _, a := range artifacts {
		if str(a, "kind") != AnswersKind {
			continue
		}
		if m, ok := a["answers"].(map[string]any); ok {
			for k, v := range m {
				if s, ok := v.(string); ok && strings.TrimSpace(k) != "" && strings.TrimSpace(s) != "" {
					out[strings.TrimSpace(k)] = strings.TrimSpace(s)
				}
			}
		}
	}
	return out
}

// technical are the words of a question about the machinery — connections, tokens, access, a failing connector. The
// person is never asked those (the roast of 06.12): Metis works around them or says it could not check.
var technical = regexp.MustCompile(`(?i)(переподключ|подключ[а-я]*\s+(коннектор|аккаунт|сервис|интеграц|бота|crm|почт|календар|трекер|telegram|телеграм|google|гугл)|коннектор|connector|токен|token|api[ -]?key|ключ[а-я]* (api|доступ)|доступ[а-я]* к (чат|канал|почт|коннектор|crm|трекер|календар|диск|api)|авториз|логин|пароль|password|oauth|mcp|webhook|вебхук|не (могу|удалось) (прочитать|открыть|получить доступ)|ошибк[а-я]* (подключения|доступа|чтения)|401|403|scope|права доступа|разреш[а-я]* (бот|приложен)|выдай.*доступ|дай.*доступ)`)

// TechnicalQuestion says the question is about connections and access, not about the person's world.
func TechnicalQuestion(text string) bool { return technical.MatchString(text) }

// MaxQuestionRunes keeps a question one short line.
const MaxQuestionRunes = 240

// inspectQuestions are the corrections of the questions of a report.
func inspectQuestions(report Report) []string {
	var problems []string
	for i, q := range ParseQuestions(report.Artifacts) {
		where := fmt.Sprintf("--ask[%d]", i)
		switch {
		case TechnicalQuestion(q.Text):
			problems = append(problems, where+": технические вопросы (подключения, токены, доступы, сбои коннекторов) человеку не задаём — обойдись без этого источника или напиши в --body, что сверить не удалось, и убери --ask")
			continue
		case len([]rune(q.Text)) > MaxQuestionRunes:
			problems = append(problems, Problem(where, fmt.Sprintf("вопрос длиннее %d символов — одна короткая фраза", MaxQuestionRunes), `"text":"Кто такой Жорен из чата «Проект»?"`))
		}
		if strings.TrimSpace(q.Default) == "" {
			problems = append(problems, Problem(where, "default — что считаешь верным, если человек промолчит («молчишь — считаю X»)", `"default":"организатор со стороны партнёра"`))
		}
		if len(q.Tried) == 0 {
			problems = append(problems, Problem(where, "tried — где искал перед вопросом (чат, соседние чаты, дела, память, трекер, CRM по контакту); не искал — сначала поищи", `"tried":["чат, 60 сообщений","CRM: контакта нет"]`))
		}
		if strings.TrimSpace(q.Why) == "" {
			problems = append(problems, Problem(where, "why — чем ответ поможет дальше; если только этой карточке — не спрашивай", `"why":"чтобы понимать его сообщения дальше"`))
		}
	}
	return problems
}
