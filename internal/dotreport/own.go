package dotreport

import (
	"fmt"
	"regexp"
	"strings"
)

// A message the person wrote themselves is read as their own: a promise is «ты обещал», a question «ты
// спросил», a plan «у тебя в планах». A report that tells it in the third person («Виктор написал…», «владелец
// спросил…») is refused: it reads like news about a stranger.

var ownThird = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:владел[её]ц|пользовател[ья]|хозяин|человек|автор)(?:а|у|ом|е)?\s+(?:\S+\s+){0,2}?` + ownVerbs)

var ownYou = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:вы|вам|вас|ваш\p{L}*)(?:[^\p{L}]|$)`)

const ownVerbs = `(?:написал[аи]?|спросил[аи]?|пообещал[аи]?|сообщил[аи]?|ответил[аи]?|отправил[аи]?|решил[аи]?|планирует|собирается|предлагает|просит|попросил[аи]?|договорился|договорилась|обещает|обещал[аи]?|намерен|спрашивает|пишет)`

// inspectOwn finds the third person in the report of an own message.
func inspectOwn(policy Policy, report Report) []string {
	if !policy.Own {
		return nil
	}
	// Every outcome is checked: a quiet one is read too, in the digest of the person's day.
	text := report.Summary
	re := ownThird
	if name := strings.TrimSpace(policy.Person); name != "" {
		first, _, _ := strings.Cut(name, " ")
		re = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:` + regexp.QuoteMeta(first) + `|владел[её]ц|пользовател[ья]|хозяин|человек|автор)(?:а|у|ом|е)?\s+(?:\S+\s+){0,2}?` + ownVerbs)
	}
	var problems []string
	add := func(p string) { problems = append(problems, p) }
	if m := ownYou.FindString(report.Summary); m != "" {
		add(fmt.Sprintf("это собственное сообщение человека, а в итоге он назван на «вы» («%s»): пиши ему на «ты» («ты обещал…», «ты спросил…»)", strings.TrimSpace(m)))
	}
	// «Виктор в чате…: с 27.12 на Бали»: the name opens the line, whatever the verb.
	if lead := ownLead(policy.Person).FindString(strings.TrimSpace(report.Summary)); lead != "" {
		add(fmt.Sprintf("это собственное сообщение человека, а итог начинается с «%s», то есть в третьем лице: начни с сути и пиши ему на «ты» («у тебя в планах Бали с 27.12…», «ты обещал…»)", strings.TrimSpace(lead)))
	} else if m := re.FindString(text); m != "" {
		add(fmt.Sprintf("это собственное сообщение человека, а в итоге он назван в третьем лице («%s»): пиши ему на «ты» («ты обещал…», «ты спросил…», «у тебя в планах…»)", strings.TrimSpace(m)))
	}
	if m := ownSource.FindString(report.Summary); m != "" {
		add(fmt.Sprintf("это собственное сообщение человека, а ты ссылаешься на него в третьем лице («%s»): его слова — не «со слов», а факт; пиши ему на «ты»", strings.TrimSpace(m)))
	}
	if p := inspectOwnClose(report); p != "" {
		add(p)
	}
	return problems
}

// ownLead matches the person's first name, or «владелец», at the start of a line.
func ownLead(person string) *regexp.Regexp {
	names := `владел[её]ц|пользовател[ья]|хозяин`
	if first, _, _ := strings.Cut(strings.TrimSpace(person), " "); first != "" {
		names = regexp.QuoteMeta(first) + `|` + names
	}
	return regexp.MustCompile(`(?i)^(?:` + names + `)(?:а|у|ом|е)?(?:[^\p{L}]|$)`)
}

// ownSource is «со слов Виктора» about the person's own message.
var ownSource = regexp.MustCompile(`(?i)со\s+слов\s+(?:[А-ЯЁ][а-яё]+|владельца|пользователя|человека)`)

// ownDone are the words that say a thing is done.
var ownDone = regexp.MustCompile(`(?i)(?:выполнен|выполнил|готов[оаы]?\b|сделан|сделал|закрыт|отправлен|отправил|передан)`)

// inspectOwnClose catches an own answer that says a case is done and leaves it open: the person's word that a thing is
// done is enough to close its case, so the report either closes it (--watch-done) or does not call it done.
func inspectOwnClose(report Report) string {
	l, present, err := parseLayersDetailed(report.Artifacts)
	if err != nil || !present || l == nil {
		return ""
	}
	closed := map[string]bool{}
	for _, a := range report.Artifacts {
		if str(a, "kind") == "watch_done" {
			closed[str(a, "id")] = true
		}
	}
	for _, it := range l.State {
		id := strings.TrimSpace(it.Case)
		if !strings.HasPrefix(id, "dw_") || closed[id] || !strings.EqualFold(it.Kind, "change") {
			continue
		}
		if ownDone.MatchString(it.Text) || ownDone.MatchString(report.Summary) {
			return fmt.Sprintf("в слое state дело %s названо сделанным, а оно не закрыто: слов самого человека о сделанном достаточно, закрой его --watch-done %s (не проверяй по почте и файлам); если дело не выполнено, не пиши, что оно выполнено", id, id)
		}
	}
	return ""
}
