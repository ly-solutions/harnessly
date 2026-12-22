package dotreport

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Layers is what the sorting of one message extracts, not only «show or stay quiet»:
//
//   - Action: tasks, questions, commitments — what someone has to do;
//   - Temporal: deadlines, events, reminders, each with its due time;
//   - Knowledge: facts, entities, relations, preferences;
//   - State: decisions, changes, risks, blockers — what changed in the world of the person;
//   - Attention: importance, urgency, whether an answer is awaited.
//
// Every value carries its Confidence (is it really so), Novelty (is it new to the person and to Metis) and Relevance
// (does it concern the person's tasks, cases, projects, responsibility, people). Knowledge and State name the case they
// belong to: the hub writes them into it, so a decision without a deadline («решили уйти с PostgreSQL на ClickHouse»)
// changes what Metis knows and recommends, without a card in the feed.
type Layers struct {
	Review    *Review    `json:"review,omitempty"`
	Signals   []string   `json:"signals,omitempty"`
	Context   string     `json:"context,omitempty"` // what was read to judge: «чат 40 сообщений назад до 3.12, поиск HRN-2041»
	Action    []Item     `json:"action,omitempty"`
	Temporal  []Item     `json:"temporal,omitempty"`
	Knowledge []Item     `json:"knowledge,omitempty"`
	State     []Item     `json:"state,omitempty"`
	Attention *Attention `json:"attention,omitempty"`
	// Case is the outcome of a sorting inside a case: what happened to the situation, so the hub updates,
	// resolves or leaves alone the one card of the case.
	Case *CaseOutcome `json:"case,omitempty"`
	// Cases are the outcomes for every case one event touched (a call about two cases): an edit for each, or unchanged.
	Cases []CaseOutcome `json:"cases,omitempty"`
}

// Review is an optional proposal. A request to read grants no privilege to
// notify, execute, modify the case or overwrite an earlier fact.
type Review struct {
	Version     int    `json:"v"`
	Mode        string `json:"mode,omitempty"`
	Need        string `json:"need,omitempty"`
	SubjectRef  string `json:"subjectRef,omitempty"`
	Operation   string `json:"operation,omitempty"`
	Attempt     string `json:"attempt,omitempty"`
	Card        string `json:"card,omitempty"`
	Notify      string `json:"notify,omitempty"`
	Status      string `json:"status,omitempty"`
	Value       string `json:"value,omitempty"`
	NextOwner   string `json:"nextOwner,omitempty"`
	Due         string `json:"due,omitempty"`
	Quote       string `json:"quote,omitempty"`
	EvidenceRef string `json:"evidenceRef,omitempty"`
	StopReason  string `json:"stopReason,omitempty"`
}

// CaseOutcomes is Case and Cases together.
func (l *Layers) CaseOutcomes() []CaseOutcome {
	if l == nil {
		return nil
	}
	var out []CaseOutcome
	if l.Case != nil {
		out = append(out, *l.Case)
	}
	return append(out, l.Cases...)
}

// The outcomes of a sorting inside a case.
const (
	CaseMoved     = "moved"     // the situation moved: the card of the case gets the new text and action
	CaseResolved  = "resolved"  // it is over: the card becomes «было так, решили так» or goes
	CaseNudge     = "nudge"     // someone has to be nudged: a proposal with a draft
	CaseUnchanged = "unchanged" // nothing changed: a line in the history, the card is left alone
)

// PreparedAction is a ready-to-execute last-mile action prepared by Metis:
// the worker fills every field, verifies the recipient/channel, and the hub executes only after explicit user confirmation.
type PreparedAction struct {
	ID                string `json:"id,omitempty"`
	Kind              string `json:"kind"` // message | support_ticket | calendar_invite | tracker_update | api_action
	Channel           string `json:"channel,omitempty"`
	Recipient         string `json:"recipient,omitempty"`
	RecipientVerified bool   `json:"recipientVerified,omitempty"`
	Subject           string `json:"subject,omitempty"`
	DraftBody         string `json:"draftBody,omitempty"`
	Summary           string `json:"summary,omitempty"`
	IdempotencyKey    string `json:"idempotencyKey,omitempty"`
	RiskLevel         string `json:"riskLevel,omitempty"` // low | medium | high | money_or_access
	RequiresConfirm   bool   `json:"requiresConfirm,omitempty"`
	// AutoSend asks the hub to send a critical message without the person's tap (hub: dot/auto_send.go decides).
	AutoSend bool           `json:"autoSend,omitempty"`
	Endpoint string         `json:"endpoint,omitempty"`
	Payload  map[string]any `json:"payload,omitempty"`
}

// CaseOutcome is what a sorting inside a case decided about it.
type CaseOutcome struct {
	ID             string          `json:"id,omitempty"`         // the case (dw_…) the run was about; empty: the run's own case
	Outcome        string          `json:"outcome"`              // moved, resolved, nudge, unchanged
	Resolution     string          `json:"resolution,omitempty"` // resolved: «было так, решили так»
	Phase          string          `json:"phase,omitempty"`      // open, in_progress, waiting, dormant, resolved, cancelled
	Lifecycle      string          `json:"lifecycle,omitempty"`  // finite, ongoing
	Importance     int             `json:"importance,omitempty"`
	Why            string          `json:"why,omitempty"`
	Attention      string          `json:"attention,omitempty"`    // waits_me, i_wait, fyi: who waits now
	AttentionWhy   string          `json:"attentionWhy,omitempty"` // waits_me: what exactly the person owes, one line
	CardAction     string          `json:"cardAction,omitempty"`   // keep, hide, replace_with_outcome, update_cta
	CardActionWhy  string          `json:"cardActionWhy,omitempty"`
	PreparedAction *PreparedAction `json:"preparedAction,omitempty"`
	Members        []CaseMember    `json:"members,omitempty"`
	Keys           []CaseKey       `json:"keys,omitempty"`
}

// CaseMember is a person of a case: ref like tg:@kirill or mail:a@example.com, role me|waits_me|i_wait|observer|participant.
type CaseMember struct {
	Ref  string `json:"ref"`
	Name string `json:"name,omitempty"`
	Role string `json:"role,omitempty"`
}

// CaseKey binds events to a case: kind thread|issue|url|entity|order|email|person.
type CaseKey struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type Scores struct {
	Confidence *float64 `json:"confidence,omitempty"`
	Novelty    *float64 `json:"novelty,omitempty"`
	Relevance  *float64 `json:"relevance,omitempty"`
}

type Item struct {
	EvidenceRef string `json:"evidenceRef,omitempty"` // optional source read from this run
	Text        string `json:"text"`
	Kind        string `json:"kind,omitempty"` // decision, change, risk, blocker; fact, entity, relation, preference; deadline, event, reminder; task, question, commitment
	Due         string `json:"due,omitempty"`  // Temporal: RFC3339
	Case        string `json:"case,omitempty"` // Knowledge, State and Temporal: the id of a case (dw_…) or its title, a new one when none matches
	// A Temporal item is a time mark of its case. Kind deadline|event|reminder keep Due as before; the
	// other kinds are recurring (Due = first time, RRule), window (Due … End, fuzzy), conditional (Anchor + Offset),
	// awaiting (From, Thread, Message, Wait) and duration (Duration). Times are RFC3339, a local «2006-01-02T15:04» in
	// TZ, or a date.
	Label         string   `json:"label,omitempty"`
	Key           string   `json:"key,omitempty"` // the same plan: a new time of the same key moves the mark
	End           string   `json:"end,omitempty"`
	RRule         string   `json:"rrule,omitempty"`
	Until         string   `json:"until,omitempty"`
	Except        []string `json:"except,omitempty"`
	Precision     string   `json:"precision,omitempty"` // minute, hour, day, week, month
	TZ            string   `json:"tz,omitempty"`
	Anchor        string   `json:"anchor,omitempty"` // conditional: the key or id of a mark, or a watcher id
	Offset        string   `json:"offset,omitempty"` // conditional: 2d, 3h
	From          string   `json:"from,omitempty"`   // awaiting: from whom
	Thread        string   `json:"thread,omitempty"` // awaiting: the chat
	Message       string   `json:"message,omitempty"`
	Wait          string   `json:"wait,omitempty"`          // awaiting: how long to wait, 24h
	Duration      string   `json:"duration,omitempty"`      // duration: 3h, 5d
	Status        string   `json:"status,omitempty"`        // Temporal: done, cancelled — the mark is over; Knowledge: removed, disputed
	Source        string   `json:"source,omitempty"`        // event, message, document, person
	Subject       string   `json:"subject,omitempty"`       // Knowledge: what it is about; a newer fact of the subject replaces the old
	When          string   `json:"when,omitempty"`          // Temporal: what was said («завтра 20:00», next_week, early january); the hub computes the date from the message's moment
	Dir           string   `json:"dir,omitempty"`           // Temporal awaiting: in (they owe a reply), out (the person promised)
	Quote         string   `json:"quote,omitempty"`         // the words of the event or tool result the item stands on, verbatim
	Why           string   `json:"why,omitempty"`           // supersede, removed: why
	Supersedes    string   `json:"supersedes,omitempty"`    // Temporal: id/key of an existing mark to move atomically
	SeriesID      string   `json:"seriesId,omitempty"`      // Temporal: repeating series identifier
	EpisodeID     string   `json:"episodeId,omitempty"`     // Temporal: concrete occurrence identifier
	Stakes        string   `json:"stakes,omitempty"`        // Temporal: high | normal | low
	Effort        string   `json:"effort,omitempty"`        // Temporal: quick | medium | deep
	CascadeReview bool     `json:"cascadeReview,omitempty"` // Temporal: mark sibling marks needs_review on move
	Scores
}

// MarkKinds are the kinds of a Temporal item that are time marks of a case without the old rule «due is required».
var MarkKinds = map[string]bool{"recurring": true, "window": true, "conditional": true, "awaiting": true, "duration": true}

type Attention struct {
	Importance int    `json:"importance"`
	Urgency    string `json:"urgency,omitempty"` // now, today, days, week, later, none
	Reply      bool   `json:"reply,omitempty"`   // someone waits for the person's answer
	// NoNews: the check failed or found nothing new, so the report is not for the feed.
	NoNews bool `json:"noNews,omitempty"`
	Scores
}

// LayersKind is the artifact of a report that carries the layers; CapsKind marks a report of a CLI that knows them.
const (
	LayersKind = "layers"
	CapsKind   = "report_caps"
)

// SoonWindow is how close a deadline must be to make the message an item of the feed with an action.
const SoonWindow = 48 * time.Hour

func (s Scores) value(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

// C, N and R read the scores, 0 when missing.
func (s Scores) C() float64 { return s.value(s.Confidence) }
func (s Scores) N() float64 { return s.value(s.Novelty) }
func (s Scores) R() float64 { return s.value(s.Relevance) }

func (s Scores) check(where string) []string {
	var out []string
	for _, f := range []struct {
		name string
		v    *float64
	}{{"confidence", s.Confidence}, {"novelty", s.Novelty}, {"relevance", s.Relevance}} {
		if f.v == nil || *f.v < 0 || *f.v > 1 {
			out = append(out, Problem(where, "нет оценки "+f.name+" от 0 до 1", fmt.Sprintf(`"%s":0.8`, f.name)))
		}
	}
	return out
}

// ParseLayers finds the layers of a report among its artifacts.
func ParseLayers(artifacts []map[string]any) (*Layers, bool) {
	l, _, err := parseLayersDetailed(artifacts)
	if err != nil || l == nil {
		return nil, false
	}
	return l, true
}

func parseLayersDetailed(artifacts []map[string]any) (*Layers, bool, error) {
	for _, a := range artifacts {
		if str(a, "kind") != LayersKind {
			continue
		}
		val := a["layers"]
		if m, ok := val.(map[string]any); ok {
			var cp map[string]any
			ensureCopy := func() map[string]any {
				if cp == nil {
					cp = make(map[string]any, len(m))
					for k, v := range m {
						cp[k] = v
					}
				}
				return cp
			}
			if ctxSlice, ok := m["context"].([]any); ok {
				var parts []string
				allStrings := true
				for _, el := range ctxSlice {
					if s, ok := el.(string); ok {
						if s = strings.TrimSpace(s); s != "" {
							parts = append(parts, s)
						}
					} else {
						allStrings = false
						break
					}
				}
				if allStrings {
					ensureCopy()["context"] = strings.Join(parts, "; ")
				}
			}
			// A single case in an array has one unambiguous representation.
			// Keep the ordinary outcome, revision and target validation. Do not
			// guess when both fields exist or an array contains several edits.
			if one, ok := m["case"].([]any); ok && len(one) == 1 && m["cases"] == nil {
				if value, ok := one[0].(map[string]any); ok {
					ensureCopy()["case"] = value
				}
			}
			// Models often mirror item objects into signals; accept {text|name|label} objects alongside plain strings.
			if sigSlice, ok := m["signals"].([]any); ok {
				var sigs []string
				changed := false
				allOk := true
				for _, el := range sigSlice {
					switch v := el.(type) {
					case string:
						if s := strings.TrimSpace(v); s != "" {
							sigs = append(sigs, s)
						}
					case map[string]any:
						s := str(v, "text")
						if s == "" {
							s = str(v, "name")
						}
						if s == "" {
							s = str(v, "label")
						}
						if s == "" {
							allOk = false
						} else {
							sigs = append(sigs, s)
							changed = true
						}
					default:
						allOk = false
					}
					if !allOk {
						break
					}
				}
				if allOk && changed {
					ensureCopy()["signals"] = sigs
				}
			}
			if cp != nil {
				val = cp
			}
		}
		raw, merr := json.Marshal(val)
		if merr != nil {
			return nil, true, merr
		}
		var l Layers
		if uerr := json.Unmarshal(raw, &l); uerr != nil {
			return nil, true, uerr
		}
		return &l, true, nil
	}
	return nil, false, nil
}

// knowsLayers says whether a report came from a CLI that can pass layers: an older machine's cannot, and its report
// is taken without them rather than refused until the event is lost.
func knowsLayers(artifacts []map[string]any) bool {
	for _, a := range artifacts {
		if k := str(a, "kind"); k == CapsKind || k == LayersKind {
			return true
		}
	}
	return false
}

// EndedMark reports whether a temporal item is a change to an existing
// mark. An old due date in such an edit is not a new task for the person.
func (it Item) EndedMark() bool {
	st := strings.ToLower(strings.TrimSpace(it.Status))
	return st == "done" || st == "cancelled"
}

// SoonDeadlines are the Temporal items due within SoonWindow of now (or overdue by less than a day), that Metis is
// sure of and that concern the person.
func (l *Layers) SoonDeadlines(now time.Time) []Item {
	if l == nil {
		return nil
	}
	var out []Item
	for _, it := range l.Temporal {
		if it.EndedMark() {
			continue
		}
		due, err := time.Parse(time.RFC3339, strings.TrimSpace(it.Due))
		if err != nil || it.C() < 0.6 || it.R() < 0.5 {
			continue
		}
		if d := due.Sub(now); d <= SoonWindow && d > -24*time.Hour {
			out = append(out, it)
		}
	}
	return out
}

// soonDeadline is the first close deadline of a report checked against a policy, or nil.
func soonDeadline(policy Policy, report Report) *Item {
	if !policy.Layers {
		return nil
	}
	now, err := time.Parse(time.RFC3339, policy.Now)
	if err != nil {
		return nil
	}
	l, ok := ParseLayers(report.Artifacts)
	if !ok {
		return nil
	}
	if soon := l.SoonDeadlines(now); len(soon) != 0 {
		return &soon[0]
	}
	return nil
}

// inspectLayers checks the layers a policy asks for.
func inspectLayers(policy Policy, report Report) []string {
	if !policy.Layers || strings.TrimSpace(report.Error) != "" || !knowsLayers(report.Artifacts) {
		return nil
	}
	l, present, parseErr := parseLayersDetailed(report.Artifacts)
	if parseErr != nil {
		return []string{fmt.Sprintf("неверный формат --layers (%v): context — строка, signals — массив строк, action/temporal/knowledge/state — массивы объектов {text,confidence,novelty,relevance}, attention — объект {importance:1-5,confidence,novelty,relevance}", parseErr)}
	}
	if !present || l == nil {
		return []string{`нет слоёв разбора: передай --layers '{"signals":["метка"],"context":"что прочитал","action":[],"temporal":[],"knowledge":[],"state":[],"attention":{"importance":1-5,"urgency":"none|today|now","reply":false,"confidence":0.9,"novelty":0.5,"relevance":0.5}}' — signals это массив строк; у каждого элемента action/temporal/knowledge/state нужны text и оценки confidence, novelty, relevance от 0 до 1 (у knowledge/state также case: id дела dw_… или название)`}
	}
	var problems []string
	if l.Attention == nil || l.Attention.Importance < 1 || l.Attention.Importance > 5 {
		problems = append(problems, Problem("слой attention", "нужен importance от 1 до 5", `"attention":{"importance":3,"confidence":0.9,"novelty":0.5,"relevance":0.5}`))
	} else {
		problems = append(problems, l.Attention.check("attention")...)
	}
	for _, layer := range []struct {
		name  string
		items []Item
	}{{"action", l.Action}, {"temporal", l.Temporal}, {"knowledge", l.Knowledge}, {"state", l.State}} {
		for i, it := range layer.items {
			where := fmt.Sprintf("%s[%d]", layer.name, i)
			ended := layer.name == "temporal" && it.EndedMark()
			if strings.TrimSpace(it.Text) == "" && !(ended && strings.TrimSpace(it.Quote) != "" && (strings.TrimSpace(it.Key) != "" || strings.TrimSpace(it.Label) != "")) {
				problems = append(problems, Problem(where, "нет text", `"text":"Олег ждёт итог до вечера"`))
			}
			problems = append(problems, it.check(where)...)
			switch layer.name {
			case "temporal":
				if ended {
					// A mark that is over is named by its key or label, it needs no time.
					if strings.TrimSpace(it.Key) == "" && strings.TrimSpace(it.Label) == "" && strings.TrimSpace(it.Text) == "" {
						problems = append(problems, Problem(where, "key или label отметки, которая закончилась", `"label":"созвон с Олегом"`))
					}
				} else if strings.TrimSpace(it.When) != "" && strings.TrimSpace(it.Due) == "" {
					// the hub computes the date from what was said
				} else if MarkKinds[strings.ToLower(strings.TrimSpace(it.Kind))] {
					problems = append(problems, checkMark(where, it)...)
				} else if _, err := time.Parse(time.RFC3339, strings.TrimSpace(it.Due)); err != nil {
					problems = append(problems, Problem(where, "due — срок в RFC3339 (06.12 23:59 МСК = 2026-12-06T20:59:00Z)", `"due":"2026-12-06T20:59:00Z"`))
				}
			case "knowledge", "state":
				// A sorting inside a case (a case layer) writes into its own case when the item names none.
				if strings.TrimSpace(it.Case) == "" && l.Case == nil {
					problems = append(problems, Problem(where, "case — id дела (dw_…) из блока дел или название дела, хаб запишет туда", `"case":"Рассылка"`))
				}
				if len(l.CaseOutcomes()) > 0 && strings.TrimSpace(it.Quote) == "" && it.Status != "removed" {
					problems = append(problems, Problem(where, "quote — дословная цитата из события или результата тула, на которой стоит пункт", `"quote":"пришлю до вечера"`))
				}
				if (it.Status == "removed" || it.Status == "supersede") && strings.TrimSpace(it.Why) == "" {
					problems = append(problems, Problem(where, "why — почему пункт снят или заменён", `"why":"договорились о другом сроке"`))
				}
			}
		}
	}
	for _, c := range l.CaseOutcomes() {
		switch c.Outcome {
		case CaseMoved, CaseResolved, CaseNudge, CaseUnchanged:
		default:
			problems = append(problems, "слой case: outcome — moved, resolved (тогда обязательно заполни resolution), nudge или unchanged. Для дела из списка нужен id. Отдельный факт передай в knowledge, сохрани его quote. При отсутствии исхода дела пропусти case. Пример: \"case\":{\"id\":\"dw_…\",\"outcome\":\"moved\"}")
		}
		if c.Outcome == CaseResolved && strings.TrimSpace(c.Resolution) == "" {
			problems = append(problems, Problem("слой case", "resolved без resolution — напиши «было так, решили так»", `"resolution":"ждали счёт, счёт оплачен"`))
		}
		if c.Attention == "waits_me" && strings.TrimSpace(c.AttentionWhy) == "" {
			problems = append(problems, Problem("слой case", "attention waits_me без attentionWhy — что именно ждут от человека", `"attentionWhy":"Олег ждёт дату"`))
		}
	}
	if soon := soonDeadline(policy, report); soon != nil && strings.EqualFold(strings.TrimSpace(report.Outcome), "quiet") {
		problems = append(problems, fmt.Sprintf("срок «%s» (%s) меньше чем через 48 часов: это пункт ленты с действием и --area life или work, а не тихо", clipText(soon.Text, 80), soon.Due))
	}
	return problems
}

func clipText(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// checkMark checks a Temporal item of a new kind of time mark.
func checkMark(where string, it Item) []string {
	var problems []string
	need := func(ok bool, what, example string) {
		if !ok {
			problems = append(problems, Problem(where, what, example))
		}
	}
	switch strings.ToLower(strings.TrimSpace(it.Kind)) {
	case "recurring":
		need(strings.TrimSpace(it.Due) != "" || strings.TrimSpace(it.When) != "", "due или when — первый раз повтора", `"when":"в среду в 19:00"`)
		need(strings.Contains(strings.ToUpper(it.RRule), "FREQ="), "rrule — правило повтора", `"rrule":"FREQ=WEEKLY;BYDAY=WE"`)
	case "window":
		need(strings.TrimSpace(it.When) != "" || strings.TrimSpace(it.Due) != "" && (strings.TrimSpace(it.End) != "" || it.Precision == "week" || it.Precision == "month"),
			"окно — when («на следующей неделе») или due (начало) и end (конец)", `"when":"на следующей неделе"`)
	case "conditional":
		need(strings.TrimSpace(it.Anchor) != "", "anchor — ключ отметки или id наблюдателя, после которого считать offset", `"anchor":"dm_…","offset":"2d"`)
	case "awaiting":
		need(strings.TrimSpace(it.From) != "" || strings.TrimSpace(it.Thread) != "", "from или thread — от кого и в каком чате ждём ответ", `"from":"Олег"`)
	case "duration":
		need(strings.TrimSpace(it.Duration) != "", "duration — длительность", `"duration":"5d"`)
	}
	return problems
}
