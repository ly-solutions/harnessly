package dotsignal

import (
	"fmt"
	"strings"
)

// The check «ответили на мой вопрос» of a watcher: the wording the recipes, the cases' watchers and the
// eval (answered_eval_test.go) share, so what is measured is what runs.

// AnsweredText is the text a model judges: the question, the messages of the chat between it and the new one (who
// said what: an answer to someone else, a change of topic), and the new message.
func AnsweredText(question string, between []string, author, message string) string {
	if strings.TrimSpace(author) == "" {
		author = "собеседника"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Вопрос владельца в чате: «%s»\n", strings.TrimSpace(question))
	if len(between) > 0 {
		if len(between) > 8 {
			between = between[len(between)-8:]
		}
		b.WriteString("\nСообщения после вопроса:\n")
		for _, m := range between {
			b.WriteString("- " + strings.TrimSpace(m) + "\n")
		}
	}
	fmt.Fprintf(&b, "\nНовое сообщение от %s: «%s»", strings.TrimSpace(author), strings.TrimSpace(message))
	return b.String()
}

// AnsweredQuestion is the yes-or-no about it. The negatives are the ones a watcher must not close on.
const AnsweredQuestion = "Это сообщение отвечает на вопрос владельца по существу (даёт то, что он спросил: сведения, решение, " +
	"согласие или отказ)? Суди только новое сообщение; сообщения после вопроса — контекст: кому оно отвечает и о чём речь. Нет, если это: только «ок», «+», «понял», «щас гляну» на вопрос, который требует сведений " +
	"(но «ок»/«+»/«да» на вопрос «да или нет», «согласен?», «можно?» — это ответ); встречный вопрос; обещание ответить " +
	"позже; неопределённое «наверное», «посмотрим»; ответ на другой вопрос или другому человеку; другая тема; шутка " +
	"без ответа; голосовое сообщение без расшифровки."

// DefaultCheckThreshold is a watcher check's p of yes (watchspec.Check.Threshold's default).
const DefaultCheckThreshold = 0.5
