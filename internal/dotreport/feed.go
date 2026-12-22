// Package dotreport defines the contract for an item published in the Metis feed.
package dotreport

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

const PolicyParam = "dotFeedPolicy"
const EnvSuffix = "DOT_FEED_CHECK"
const Exhausted = "invalid_feed_report"
const MetadataKind = "dot_feed"
const MaxAttempts = 3

// Policy supplies the source already known to the Hub. Never pass credentials in it.
type Policy struct {
	// A user workflow already has an authenticated run page and may have
	// no public URL or feed card, e.g. a draft for a private conversation.
	Workflow           bool   `json:"workflow,omitempty"`
	ConditionRef       string `json:"conditionRef,omitempty"`
	Investigation      bool   `json:"investigation,omitempty"`
	Source             string `json:"source,omitempty"`
	At                 string `json:"at,omitempty"`
	AllowImplicitQuiet bool   `json:"allowImplicitQuiet,omitempty"`
	// Layers asks the sorting of an event for its layers and scores; Now is the time a deadline is measured
	// from (RFC3339).
	Layers bool   `json:"layers,omitempty"`
	Now    string `json:"now,omitempty"`
	// Own says the event is a message the person typed themselves; Person is their name. A report of it in
	// the third person is refused.
	Own    bool   `json:"own,omitempty"`
	Person string `json:"person,omitempty"`
	// NoLink says the event has no link to open (a private chat without a name): the report needs no source then,
	// the hub names the chat (a bot's alerts in a private chat were refused until retries ran out, 06.12).
	NoLink bool `json:"noLink,omitempty"`
	// lenient leaves out the checks of form (Salvage).
	lenient bool
}

type Report struct {
	Summary, Outcome, Error string
	Artifacts               []map[string]any
	Importance              int
	HasAction               bool
	// Form is what the CLI found wrong with the report's flags before it could pack them.
	Form []string `json:"formProblems,omitempty"`
}

type Metadata struct {
	Action, Source, SourceName, At string
}

var bannedHeadlines = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:pvc|pods?|backofflimitexceeded|crashloopbackoff|restic|argo[ -]?cd|kubectl|radar-msk|radar-spb)\b`),
	regexp.MustCompile(`(?i)\b(?:postgres-data-[a-z0-9-]+|conn_[a-z0-9_]+|event\.new|[a-f0-9]{12,}|[a-z0-9-]+\.service)\b`),
}

// MaxSummaryRunes is how long the line of a feed item may be: the person reads it in five seconds.
const MaxSummaryRunes = 280

// guess finds the words of a guess in the line the person reads: an item says what was read, not what may be.
var guess = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:возможно|вероятно|видимо|по-видимому|похоже|скорее всего|наверное|предположительно|судя по всему)(?:[^\p{L}]|$)`)

// quoted is somebody's own words, where a «возможно» is theirs.
var quoted = regexp.MustCompile(`«[^»]*»|"[^"]*"`)

// imperative is the verb a feed action opens with: «ты»/«вы» imperative or the infinitive of a button («Ответить
// Тимофею»), for the verbs a person acts with.
var imperative = "(?:" + strings.Join([]string{
	"открой(?:те)?|открыть", "проверь(?:те)?|проверить", "выбери(?:те)?|выбрать", "подтверди(?:те)?|подтвердить",
	"ответь(?:те)?|ответить", "напиши(?:те)?|написать", "согласуй(?:те)?|согласовать", "одобри(?:те)?|одобрить",
	"почини(?:те)?|починить", "посмотри(?:те)?|посмотреть", "прочитай(?:те)?|прочитать", "сверь(?:те)?|сверить",
	"перезапусти(?:те)?|перезапустить", "уточни(?:те)?|уточнить", "реши(?:те)?|решить", "заведи(?:те)?|завести",
	"отправь(?:те)?|отправить", "устрани(?:те)?|устранить", "прими(?:те)?|принять", "перенеси(?:те)?|перенести",
	"обнови(?:те)?|обновить", "освободи(?:те)?|освободить", "расширь(?:те)?|расширить",
	"сдай(?:те)?|сдать", "добавь(?:те)?|добавить", "перепиши(?:те)?|переписать", "поправь(?:те)?|поправить",
	"исправь(?:те)?|исправить", "оплати(?:те)?|оплатить", "забронируй(?:те)?|забронировать", "позвони(?:те)?|позвонить",
	"договорись|договоритесь|договориться", "напомни(?:те)?|напомнить", "подпиши(?:те)?|подписать",
	"верни(?:те)?|вернуть", "отмени(?:те)?|отменить", "запиши(?:те)?|записать", "сравни(?:те)?|сравнить",
	"подготовь(?:те)?|подготовить", "собери(?:те)?|собрать", "закрой(?:те)?|закрыть", "назначь(?:те)?|назначить",
	"спроси(?:те)?|спросить", "скачай(?:те)?|скачать", "загрузи(?:те)?|загрузить", "купи(?:те)?|купить",
	"оформи(?:те)?|оформить", "продли(?:те)?|продлить", "пришли(?:те)?|прислать", "передай(?:те)?|передать",
}, "|") + ")"
var extraAction = regexp.MustCompile(`(?i)(?:^|[.!?:;,\s])` + imperative + `\s+\S`)

// summaryAction finds a call to the person in the text: an imperative only — an infinitive opens narration as often
// («Сверить по Argo нечем», «Проверить не смог»).
var summaryAction = regexp.MustCompile(`(?im)(?:^|[.!?:;]\s*)` + imperativeOnly() + `\s+\S`)

func imperativeOnly() string {
	var verbs []string
	for _, alt := range strings.Split(strings.Trim(imperative, "(?:)"), "|") {
		if !strings.HasSuffix(alt, "ть") && !strings.HasSuffix(alt, "ться") {
			verbs = append(verbs, alt)
		}
	}
	return "(?:" + strings.Join(verbs, "|") + ")"
}

// exampleCard is the shortest card that passes, for the refusals.
const exampleCard = `--result '{"type":"alert","version":1,"props":{"title":"Диск базы почти полон"}}'`

func str(a map[string]any, key string) string {
	s, _ := a[key].(string)
	return strings.TrimSpace(s)
}

// ImplicitQuiet preserves the feed's existing rule for ordinary low-importance deltas without actions.
func ImplicitQuiet(policy Policy, report Report) bool {
	if !policy.AllowImplicitQuiet || report.HasAction || strings.TrimSpace(report.Outcome) != "" {
		return false
	}
	if soonDeadline(policy, report) != nil {
		return false
	}
	importance := report.Importance
	for _, artifact := range report.Artifacts {
		switch str(artifact, "kind") {
		case "area", LayersKind, CapsKind, QuestionKind, AnswersKind:
		case "importance":
			if importance == 0 {
				n, _ := artifact["value"].(float64)
				importance = int(n)
			}
		case MetadataKind:
			if str(artifact, "action") != "" {
				return false
			}
		default:
			return false
		}
	}
	return importance > 0 && importance <= 2
}

// Inspect returns metadata for rendering and concrete corrections. Metadata supplied in the
// event takes precedence over a worker's copy of that information.
func Inspect(policy Policy, report Report) (Metadata, []string) {
	layers := inspectLayers(policy, report)
	layers = append(layers, inspectDecision(policy, report)...)
	meta, problems := inspect(policy, report)
	layers = append(layers, inspectOwn(policy, report)...)
	layers = append(layers, inspectQuestions(report)...)
	return meta, append(layers, problems...)
}

func inspect(policy Policy, report Report) (Metadata, []string) {
	if ImplicitQuiet(policy, report) {
		return Metadata{}, nil
	}
	var meta Metadata
	if ValidSource(policy.Source) {
		meta.Source = policy.Source
	}
	if _, err := time.Parse(time.RFC3339, policy.At); err == nil {
		meta.At = policy.At
	}
	var problems []string
	var areas, cards, actions int
	var invalidResult bool
	for _, a := range report.Artifacts {
		switch str(a, "kind") {
		case MetadataKind:
			if meta.Source == "" {
				meta.Source = str(a, "source")
			}
			if meta.SourceName == "" {
				meta.SourceName = str(a, "sourceName")
			}
			if meta.At == "" {
				meta.At = str(a, "at")
			}
			if action := str(a, "action"); action != "" {
				actions++
				meta.Action = action
			}
		case "area":
			if area := str(a, "value"); area == "work" || area == "life" {
				areas++
			}
		case "doc":
			cards++
			if !ValidSource(str(a, "url")) {
				problems = append(problems, Problem("--doc", "карточка документа требует корректную HTTPS-ссылку", "--doc https://docs.example.com/a/itogi"))
			}
		case "dot_result":
			cards++
			obj, ok := a["result"].(map[string]any)
			if str(obj, "kind") == "tree" {
				obj, ok = obj["tree"].(map[string]any)
			}
			switch {
			case !ok:
				invalidResult = true
			case widgetcatalog.IsTree(obj):
				if issues := widgetcatalog.CheckTree(obj); len(issues) != 0 {
					problems = append(problems, Problem("--result", "карточка с ошибками, исправь: "+widgetcatalog.Format(issues), exampleCard))
				}
			case widgetcatalog.Envelope(obj):
				if issues := widgetcatalog.Check(obj); len(issues) != 0 {
					problems = append(problems, Problem("--result", "карточка с ошибками, исправь: "+widgetcatalog.Format(issues), exampleCard))
				}
			default:
				problems = append(problems, Problem("--result", "карточка — блок каталога или дерево виджета, которые проходят harnessly widget check", exampleCard))
			}
		case "dot_invalid_result":
			cards++
			invalidResult = true
		}
	}
	if invalidResult {
		problems = append(problems, Problem("--result", "один корректный JSON-объект карточки", exampleCard))
	}
	if strings.EqualFold(strings.TrimSpace(report.Outcome), "quiet") {
		if cards != 0 {
			problems = append(problems, Problem("--outcome, --result", "тихий отчёт не может содержать карточку: убери одно из двух", "--outcome quiet"))
		}
		return meta, problems
	}
	if strings.TrimSpace(report.Error) != "" {
		return meta, problems
	}
	if IsFailureText(report.Summary) {
		problems = append(problems, Problem("--outcome", "служебный сбой проверки закрывается тихо", "--outcome quiet"))
	}
	head, _, _ := strings.Cut(strings.TrimSpace(report.Summary), "\n")
	if head == "" {
		problems = append(problems, Problem("--summary", "нет первой строки: назови событие простыми словами", "--summary 'Олег ждёт итог по рассылке, ты обещал до вечера.'"))
	}
	for _, pattern := range bannedHeadlines {
		if word := pattern.FindString(head); word != "" {
			problems = append(problems, Problem("--summary", fmt.Sprintf("заголовок содержит внутреннее имя или термин %q, скажи, что это значит для человека", word), "--summary 'Диск базы входа почти полон.'"))
		}
	}
	if !policy.lenient {
		if word := strings.TrimSpace(guess.FindString(quoted.ReplaceAllString(report.Summary, "«»"))); word != "" {
			problems = append(problems, Problem("--summary", fmt.Sprintf("догадка («%s»): скажи только то, что прочитал и проверил, остальное убери или проверь", word), "--summary 'Макс прислал фото с подписью «Деньги без билетов».'"))
		}
		if n := utf8.RuneCountInString(strings.TrimSpace(report.Summary)); n > MaxSummaryRunes {
			problems = append(problems, Problem("--summary", fmt.Sprintf("%d знаков, а нужно до %d: одна мысль, что случилось и кто ждёт; подробности — в --body", n, MaxSummaryRunes), "--summary 'Олег ждёт итог по рассылке, ты обещал до вечера.'"))
		}
	}
	if meta.Source == "" {
		for _, artifact := range report.Artifacts {
			var candidate string
			switch str(artifact, "kind") {
			case "doc":
				candidate = str(artifact, "url")
			case "dot_result":
				card, _ := artifact["result"].(map[string]any)
				candidate = str(card, "url")
				if candidate == "" {
					props, _ := card["props"].(map[string]any)
					candidate = str(props, "url")
				}
			}
			if ValidSource(candidate) {
				meta.Source = candidate
				break
			}
		}
	}
	if !ValidSource(meta.Source) && !policy.NoLink {
		problems = append(problems, Problem("--source", "нет источника: передай проверенную HTTPS-ссылку", "--source https://t.me/c/123/45"))
	}
	if _, err := time.Parse(time.RFC3339, meta.At); err != nil {
		problems = append(problems, Problem("--source-at", "нет времени источника: передай его в RFC3339, хаб покажет по Москве", "--source-at 2026-12-04T21:07:00Z"))
	}
	if policy.lenient {
		return meta, problems
	}
	switch {
	case actions == 0 && summaryAction.MatchString(report.Summary):
		problems = append(problems, Problem("--summary, --action", "призыв в --summary: шаг, который может сделать только человек, передай в --action, а проверку и починку сделай сам", "--summary 'Олег ждёт итог.' --action 'Ответь Олегу'"))
	case actions == 0:
		// Nothing for the person to do is a fine report: what broke, what Metis found, what it already does.
	case actions > 1 || len(extraAction.FindAllStringIndex(meta.Action, 2)) > 1 || summaryAction.MatchString(report.Summary):
		problems = append(problems, Problem("--action", "два действия вместо одного: оставь один призыв и только здесь", "--action 'Ответь Олегу'"))
	case utf8.RuneCountInString(meta.Action) > 140 || strings.ContainsAny(meta.Action, "\r\n") || len(strings.Fields(meta.Action)) < 2:
		problems = append(problems, Problem("--action", "действие должно быть коротким и конкретным, одной строкой до 140 знаков и с глагола", "--action 'Выбери день выката'"))
	}
	if areas != 1 {
		problems = append(problems, Problem("--area", "нет одной метки Работа/Жизнь: work или life", "--area work"))
	}
	// The person's own message needs no card: a promise or a plan told back to them is a line with its action,
	// not a document; a card, when there is one, must be exactly one.
	if cards > 1 || (cards == 0 && !policy.Own && !policy.Workflow) {
		problems = append(problems, Problem("--result", "приложи одну подходящую карточку", exampleCard))
	}
	return meta, problems
}

// Salvage is the last word on a report that is out of corrections: what Metis found must reach the person even when
// its form is wrong (on 10.12 sixteen of twenty-one items, outages among them, were lost to a card's schema).
// It drops the cards that do not pass, keeps at most one, and forgives the form: a missing card, the wording of the
// action, the area. A report with no content, an internal term in its headline, or no source is still refused.
func Salvage(policy Policy, report Report) (Report, bool) {
	quiet := strings.EqualFold(strings.TrimSpace(report.Outcome), "quiet")
	kept, carded := make([]map[string]any, 0, len(report.Artifacts)), false
	for _, a := range report.Artifacts {
		switch str(a, "kind") {
		case "doc", "dot_result", "dot_invalid_result":
			if quiet || carded || !validCard(a) {
				continue
			}
			carded = true
		}
		if !quiet {
			a = withoutDuplicateFact(policy, a)
		}
		kept = append(kept, a)
	}
	report.Artifacts = kept
	policy.lenient = true
	_, problems := Inspect(policy, report)
	return report, len(problems) == 0
}

func validCard(a map[string]any) bool {
	switch str(a, "kind") {
	case "doc":
		return ValidSource(str(a, "url"))
	case "dot_result":
		obj, _ := a["result"].(map[string]any)
		if str(obj, "kind") == "tree" {
			obj, _ = obj["tree"].(map[string]any)
		}
		if widgetcatalog.IsTree(obj) {
			return len(widgetcatalog.CheckTree(obj)) == 0
		}
		return widgetcatalog.Envelope(obj) && len(widgetcatalog.Check(obj)) == 0
	}
	return false
}

func ValidSource(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		!strings.ContainsAny(value, " \t\r\n()[]") && len(value) <= 2000
}

// IsFailureText recognizes old generic failure messages so that they cannot reach the feed.
func IsFailureText(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "метис не смог завершить проверку") ||
		strings.Contains(text, "метис не смог выполнить проверку")
}
