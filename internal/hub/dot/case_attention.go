package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The attention of a case (Sergey, 06.12: «Сейчас важно» from cases, not from messages). A message is a snapshot no
// one revisits — a card «Глеб переспрашивает…» hung in the focus after Sergey had answered and the chat moved on. The
// hub keeps the state of attention on the case instead and revisits it with every event of the case:
//
//   - waits_me — someone waits for the person, with the reason named; this is «Сейчас важно»;
//   - i_wait — the person waits for someone (an awaited reply mark);
//   - fyi — just to know;
//   - closed — resolved or cancelled.
//
// The attention has a shelf life by kind — a question in a live group lasts hours, a direct message a day, a deadline
// until the deadline — and quietly leaves the focus when it expires without events (something important gets a nudge
// earlier). The person can take it off by hand («уже ответил», «неактуально»), and that is a mark too.

// The states of attention.
const (
	AttnWaitsMe = "waits_me"
	AttnIWait   = "i_wait"
	AttnFYI     = "fyi"
	AttnClosed  = "closed"
)

// The shelf lives of attention.
const (
	attnGroupLife   = 6 * time.Hour
	attnDirectLife  = 24 * time.Hour
	attnDefaultLife = 48 * time.Hour
)

// attentionUntil is when a case's «waits for you» expires: at its nearest deadline when it has one (plus a little, so
// the deadline itself still shows), else by where the question was asked.
func attentionUntil(c Case, e BusDeltaContext, now time.Time) int64 {
	for _, m := range c.Marks {
		if m.live() && m.Kind == MarkDeadline && m.At > now.UnixMilli() {
			return m.At + int64(2*time.Hour/time.Millisecond)
		}
	}
	life := attnDefaultLife
	switch {
	case strings.EqualFold(e.Facts["chat"], "private"):
		life = attnDirectLife
	case e.Type == "chat.message":
		life = attnGroupLife
	}
	return now.Add(life).UnixMilli()
}

// setAttention changes the attention of a case with why, and logs it.
func (s *Service) setAttention(ctx context.Context, userID, caseID, attn, why string, until int64, actor, runID string) error {
	cur, err := s.caseState(ctx, s.d.DB, caseID)
	if err != nil {
		return err
	}
	if cur.Attention == attn && cur.AttentionWhy == why && cur.AttentionUntil == until {
		return nil
	}
	w := clip(strings.TrimSpace(why), 300)
	undo, err := s.patchCaseState(ctx, s.d.DB, caseID, 0, casePatch{Attention: &attn, AttentionWhy: &w, AttentionTill: &until})
	if err != nil {
		return err
	}
	_, err = s.appendCaseLog(ctx, s.d.DB, userID, caseID, CaseLogEntry{Actor: actor, Kind: "attention", Summary: "внимание: " + attentionRu(attn),
		Why: w, RunID: runID}, &undoOp{Restore: []undoRow{undo}})
	return err
}

func attentionRu(a string) string {
	switch a {
	case AttnWaitsMe:
		return "ждут тебя"
	case AttnIWait:
		return "ждёшь ты"
	case AttnFYI:
		return "просто знать"
	case AttnClosed:
		return "решено"
	}
	return a
}

// DismissAttention is the person's own «уже ответил», «неактуально» or «не важно»: the case leaves the focus/alerts;
// «неактуально» also cancels it, «не важно» lowers importance so the alert stops firing in the rail.
func (s *Service) DismissAttention(ctx context.Context, userID, caseID, reason string) error {
	c, err := s.GetCase(ctx, userID, caseID)
	if err != nil {
		return err
	}
	switch reason {
	case "irrelevant", "неактуально":
		if err := s.SetCasePhase(ctx, userID, c.ID, PhaseCancelled, "", "человек: неактуально", "person", 0); err != nil {
			return err
		}
		return s.setAttention(ctx, userID, c.ID, AttnClosed, "человек: неактуально", 0, "person", "")
	case "not_alert", "не важно":
		attn := AttnFYI
		why := alertDismissMarker
		zero := int64(0)
		imp := 2
		undo, err := s.patchCaseState(ctx, s.d.DB, c.ID, 0, casePatch{
			Attention:     &attn,
			AttentionWhy:  &why,
			AttentionTill: &zero,
			Importance:    &imp,
		})
		if err != nil {
			return err
		}
		_, err = s.appendCaseLog(ctx, s.d.DB, userID, c.ID, CaseLogEntry{
			Actor:   "person",
			Kind:    "attention",
			Summary: "убрал из алертов",
			Why:     why,
		}, &undoOp{Restore: []undoRow{undo}})
		return err
	default:
		return s.setAttention(ctx, userID, c.ID, AttnFYI, "человек: уже ответил", 0, "person", "")
	}
}

// TickAttention lets the expired «waits for you» go quietly: the focus is for what still waits.
func (s *Service) TickAttention(ctx context.Context) error {
	now := store.Ms(s.d.Now())
	rows, err := s.d.DB.Query(ctx, `SELECT case_id, user_id, importance, attention_why FROM dot_case_state m WHERE attention = ? AND attention_until > 0 AND attention_until <= ? AND `+activeTimedCase+` LIMIT 200`,
		AttnWaitsMe, now)
	if err != nil {
		return err
	}
	type pair struct {
		c, u, why string
		imp       int
	}
	var due []pair
	for rows.Next() {
		var p pair
		if rows.Scan(&p.c, &p.u, &p.imp, &p.why) == nil {
			due = append(due, p)
		}
	}
	rows.Close()
	for _, p := range due {
		s.noted(s.setAttention(ctx, p.u, p.c, AttnFYI, "срок внимания истёк без событий", 0, "hub", ""))
		// An important one does not vanish quietly: it goes to the evening list «могло потеряться» (roast D.6).
		if p.imp >= 4 {
			s.noted(s.appendCaseLog(ctx, s.d.DB, p.u, p.c, CaseLogEntry{Kind: "missed", Summary: clip(p.why, 300), Why: "ушло без ответа"}, nil))
		}
	}
	return nil
}

// FocusItem is one line of «Сейчас важно»: a case that waits for the person, from its current state.
type FocusItem struct {
	CaseID        string `json:"caseId"`
	Title         string `json:"title"`
	Why           string `json:"why"`
	Importance    int    `json:"importance,omitempty"`
	Due           int64  `json:"due,omitempty"`
	DueLabel      string `json:"dueLabel,omitempty"`
	Overdue       bool   `json:"overdue,omitempty"`
	CardMessageID string `json:"cardMessageId,omitempty"`
	Area          string `json:"area,omitempty"`
	UpdatedAt     int64  `json:"updatedAt"`
}

// Focus is «Сейчас важно» built on the hub from cases: the cases that wait for the person, nearest deadline first,
// then by importance; and the messages of the feed whose case is settled, so the feed can fold them.
type Focus struct {
	Items   []FocusItem       `json:"items"`
	More    int               `json:"more,omitempty"`    // how many more wait and are not listed
	Settled map[string]string `json:"settled,omitempty"` // message id → resolved | cancelled | stale
}

// FocusMax is how many lines «Сейчас важно» shows at most (roast D.10).
const FocusMax = 7

// focusStale is how long after its deadline a case that nothing moved is still «сейчас».
const focusStale = 7 * 24 * time.Hour

// outdated tells a case whose deadline passed long ago and that nothing moved since: it stays open with its overdue
// mark, but is no longer what matters now. A deadline ahead keeps it.
func outdated(c Case, now time.Time) bool {
	old := now.Add(-focusStale).UnixMilli()
	if len(c.Time.Overdue) == 0 || c.State.UpdatedAt > old {
		return false
	}
	for _, m := range c.Time.Timeline {
		if due := m.Due(now); (m.Kind == MarkDeadline || m.Kind == MarkEvent || m.Kind == MarkAwaiting) && due > old {
			return false
		}
	}
	return true
}

// focusKeys are what makes two cases one line: the same words of the title, or the same task or link.
func focusKeys(c Case) []string {
	keys := []string{"title:" + canonicalMarkLabel(c.Title)}
	if ref := strings.ToLower(strings.TrimSpace(c.ExternalRef)); ref != "" {
		keys = append(keys, "ref:"+ref)
	}
	return keys
}

// CaseFocus builds «Сейчас важно».
func (s *Service) CaseFocus(ctx context.Context, userID string) (Focus, error) {
	now := s.d.Now()
	cases, err := s.ListCases(ctx, userID, false)
	if err != nil {
		return Focus{}, err
	}
	out := Focus{Items: []FocusItem{}}
	keys := map[string][]string{}
	for _, c := range cases {
		if c.State.Attention != AttnWaitsMe || (c.State.AttentionUntil > 0 && c.State.AttentionUntil <= now.UnixMilli()) || outdated(c, now) {
			continue
		}
		keys[c.ID] = focusKeys(c)
		it := FocusItem{CaseID: c.ID, Title: c.Title, Why: firstNonEmpty(c.State.AttentionWhy, c.Title), Importance: c.State.Importance,
			CardMessageID: c.State.CardMessageID, UpdatedAt: c.State.UpdatedAt}
		var due *CaseMark
		for i := range c.Time.Overdue {
			due = &c.Time.Overdue[i]
			it.Overdue = true
			break
		}
		if due == nil {
			for i := range c.Time.Timeline {
				m := c.Time.Timeline[i]
				if m.Kind == MarkDeadline || m.Kind == MarkEvent || m.Kind == MarkAwaiting {
					if d := m.Due(now); d > now.UnixMilli() {
						due = &c.Time.Timeline[i]
						break
					}
				}
			}
		}
		if due != nil {
			it.Due = due.Due(now)
			it.DueLabel = describeMark(*due, now)
		}
		out.Items = append(out.Items, it)
	}
	sort.SliceStable(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if a.Overdue != b.Overdue {
			return a.Overdue
		}
		if (a.Due > 0) != (b.Due > 0) {
			return a.Due > 0
		}
		if a.Due != b.Due {
			return a.Due < b.Due
		}
		if a.Importance != b.Importance {
			return a.Importance > b.Importance
		}
		return a.UpdatedAt > b.UpdatedAt
	})
	// Of two lines about the same thing the first one stays: the nearer deadline, then the more important.
	seen := map[string]bool{}
	out.Items = slices.DeleteFunc(out.Items, func(it FocusItem) bool {
		double := slices.ContainsFunc(keys[it.CaseID], func(k string) bool { return seen[k] })
		for _, k := range keys[it.CaseID] {
			seen[k] = true
		}
		return double
	})
	if len(out.Items) > FocusMax {
		out.More = len(out.Items) - FocusMax
		out.Items = out.Items[:FocusMax]
	}
	out.Settled, err = s.settledMessages(ctx, userID)
	return out, err
}

// settledMessages are the feed's messages of the last two weeks whose case is resolved, cancelled or merged away.
func (s *Service) settledMessages(ctx context.Context, userID string) (map[string]string, error) {
	since := store.Ms(s.d.Now().Add(-14 * 24 * time.Hour))
	rows, err := s.d.DB.Query(ctx, `SELECT m.id, st.phase, st.merged_into FROM dot_messages m JOIN dot_case_state st ON st.case_id = m.watch_item_id
		WHERE m.user_id = ? AND m.created_at >= ? AND (st.phase IN (?, ?) OR st.merged_into <> '')`, userID, since, PhaseResolved, PhaseCancelled)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, phase, merged string
		if rows.Scan(&id, &phase, &merged) == nil {
			switch {
			case merged != "":
				out[id] = "merged"
			default:
				out[id] = phase
			}
		}
	}
	return out, rows.Err()
}

// caseCheapAsk asks a cheap model a yes/no question and gives p; tests replace it. Nil key: no answer.
var caseCheapAsk = func(ctx context.Context, s *Service, system, prompt string) (float64, error) {
	if s.d.FilterKey == "" {
		return 0, fmt.Errorf("no key for the cheap check")
	}
	key := s.d.FilterKey
	m := dotsignal.Machine{NoSubscription: true, Key: func(context.Context) (string, error) { return key, nil }}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), filterCallMax)
	defer cancel()
	ans, err := dotsignal.FirstAnswer(cctx, dotsignal.Chain(dotsignal.ModelHaiku, false, true), func(ctx context.Context, c dotsignal.Choice) (dotsignal.Answer, error) {
		text, _, _, err := m.Ask(ctx, c.Model, c.Think, system, prompt)
		if err != nil {
			return dotsignal.Answer{}, err
		}
		p, ok := dotsignal.ParseP(text)
		if !ok {
			return dotsignal.Answer{}, fmt.Errorf("no p in %q", clip(text, 80))
		}
		return dotsignal.Answer{P: p}, nil
	})
	return ans.P, err
}

const answeredSystem = `Ты проверяешь одно: закрывают ли сообщения человека вопрос, который ему задали. Ответь только числом p от 0 до 1 — вероятность, что вопрос закрыт (человек ответил по существу или переписка ушла дальше так, что ответа больше не ждут). Не уверен — меньше 0.5.`

// answeredClosesCase is the cheap check before the full sorting (Sergey, 06.12): the person wrote in the chat of a
// case that waits for them, after the message that opened it; a cheap model reads the question and the person's
// message and says whether it closes the question. Sure (p ≥ 0.75) — the case leaves the focus and no sorting runs;
// not sure — the full sorting inside the case.
func (s *Service) answeredClosesCase(ctx context.Context, run WorkerRun, c Case, e BusDeltaContext) bool {
	if !e.Mine || (c.State.Attention != AttnWaitsMe && c.State.CardMessageID == "") || e.Type != "chat.message" {
		return false
	}
	text := eventText(e.Facts)
	if text == "" {
		return false
	}
	prompt := "Вопрос к человеку: " + firstNonEmpty(c.State.AttentionWhy, c.Title) + "\nСообщение человека после него в том же чате: " + clip(text, 800)
	p, err := caseCheapAsk(ctx, s, answeredSystem, prompt)
	if err != nil || p < 0.75 {
		return false
	}
	s.noted(s.setAttention(ctx, run.UserID, c.ID, AttnFYI, fmt.Sprintf("ты ответил в чате (проверка p=%.2f)", p), 0, "hub", run.ID))
	s.noted(s.CloseCaseCard(ctx, run.UserID, c.ID, "ты ответил в чате"))
	s.noted(s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, skip_reason = ?, finished_at = ? WHERE id = ? AND status = ?`,
		RunSkipped, "case_answered:"+c.ID, store.Ms(s.d.Now()), run.ID, RunQueued))
	return true
}

// attentionFromReport sets the attention of a case after a sorting inside it: the outcome's own word when it names
// one; else someone waits for an answer → waits_me with the reason; an awaited reply mark → i_wait; resolved → closed.
func (s *Service) attentionFromReport(ctx context.Context, run WorkerRun, caseID, outcome, attn, why string, reply bool) {
	c, err := s.GetCase(ctx, run.UserID, caseID)
	if err != nil {
		return
	}
	var e BusDeltaContext
	_ = json.Unmarshal([]byte(run.PromptContext), &e)
	now := s.d.Now()
	switch {
	case outcome == "resolved" || c.State.Phase == PhaseResolved || c.State.Phase == PhaseCancelled:
		attn = AttnClosed
	case attn != "":
	case reply || outcome == "nudge":
		attn = AttnWaitsMe
	case outcome == "unchanged":
		return
	default:
		attn = AttnFYI
		for _, m := range c.Marks {
			if m.live() && m.Kind == MarkAwaiting {
				attn = AttnIWait
			}
		}
	}
	var until int64
	if attn == AttnWaitsMe {
		until = attentionUntil(c, e, now)
	}
	s.noted(s.setAttention(ctx, run.UserID, caseID, attn, why, until, "agent", run.ID))
}

// Delivery rules of a case's urgent push (Roma's run, conclusion 3: «порог в доставке, а не в модели»). Events of
// cases go past the filter and every one is sorted inside its case, so without them one case would ring Telegram again
// and again: a repeated urgent push of a case only when its urgency rose; not while the person is in the conversation
// themselves (an own message in its chat within 15 minutes); not more often than every 6 hours; never at night
// (23:00–08:00 in the person's zone) unless it is the highest importance.
const (
	caseRingEvery    = 6 * time.Hour
	caseRingInChat   = 15 * time.Minute
	quietHoursFrom   = 23
	quietHoursTo     = 8
	caseRingOverride = 5
)

// caseRingAllowed says whether a case may ring now. A loud ring (phone, Telegram) is remembered; the silent bell is not,
// or a note nobody heard would mute the important news after it.
func (s *Service) caseRingAllowed(ctx context.Context, userID, caseID string, importance int, loud bool) bool {
	if caseID == "" {
		return true
	}
	var rangAt int64
	var rangImp int
	if err := s.d.DB.QueryRow(ctx, `SELECT rang_at, rang_importance FROM dot_case_state WHERE case_id = ? AND user_id = ?`, caseID, userID).Scan(&rangAt, &rangImp); err != nil {
		return true // not a case of the new model
	}
	now := s.d.Now()
	if h := now.In(markZone("")).Hour(); (h >= quietHoursFrom || h < quietHoursTo) && importance < caseRingOverride {
		return false
	}
	if rangAt > 0 && importance <= rangImp {
		return false
	}
	if rangAt > 0 && now.Sub(time.UnixMilli(rangAt)) < caseRingEvery && importance < caseRingOverride {
		return false
	}
	if s.personInCaseChat(ctx, userID, caseID, now) {
		return false
	}
	if !loud {
		return true
	}
	s.noted(s.d.DB.Exec(ctx, `UPDATE dot_case_state SET rang_at = ?, rang_importance = ? WHERE case_id = ?`, now.UnixMilli(), importance, caseID))
	return true
}

// personInCaseChat says the person wrote in a chat of the case in the last minutes: they are in the conversation.
func (s *Service) personInCaseChat(ctx context.Context, userID, caseID string, now time.Time) bool {
	var n int
	err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM bus_events e JOIN dot_case_keys k ON k.user_id = e.owner_id AND k.kind = ? AND k.value = LOWER(e.source || ':' || e.thread)
		WHERE e.owner_id = ? AND k.case_id = ? AND e.mine = 1 AND e.at >= ?`, KeyThread, userID, caseID, store.Ms(now.Add(-caseRingInChat))).Scan(&n)
	return err == nil && n > 0
}

// caseActedOn writes the person's answer to a case's card into its history and takes the case off the focus when it
// waited for them; false when the watch item is no case of the new model (the old rule closes it then).
func (s *Service) caseActedOn(ctx context.Context, userID, caseID, actionKind string) bool {
	var phase string
	if err := s.d.DB.QueryRow(ctx, `SELECT phase FROM dot_case_state WHERE case_id = ? AND user_id = ?`, caseID, userID).Scan(&phase); err != nil {
		return false
	}
	s.noted(s.appendCaseLog(ctx, s.d.DB, userID, caseID, CaseLogEntry{Actor: "person", Kind: "card", Summary: "человек на карточке: " + actionKind}, nil))
	switch actionKind {
	case "send", "send_tg":
		s.noted(s.setAttention(ctx, userID, caseID, AttnFYI, "ты ответил с карточки", 0, "person", ""))
	case "dismiss":
		s.noted(s.setAttention(ctx, userID, caseID, AttnFYI, "ты пропустил карточку", 0, "person", ""))
	}
	return true
}
