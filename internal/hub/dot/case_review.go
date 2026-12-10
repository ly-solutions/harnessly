package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The router and the sorting inside a case (architecture «маршрутизатор»): an event that passed the rules
// and the filter and found no live run of its chat goes to the open case it surely belongs to — the run gets the
// case as its watch item, and the worker reads the whole case (history, knowledge, marks, the card) before the event.
// Binding is only on a sure match: a key of the case (task, order, link, entity) or the conversation of exactly one
// open case; a doubt starts the sorting from scratch, and the daily maintenance merges duplicates later. The outcome of
// a sorting inside a case is one of four: moved (the card gets the new text), resolved («было так, решили так» or the
// card goes), nudge (a proposal with a draft), unchanged (a line of history, no card).

// caseRoute is the case an event goes to and why.
type caseRoute struct {
	caseID string
	why    string
	soft   bool // true for 1:1 DM thread-only matches without a strong key (prevents DM tunnel vision)
}

// isDMThread reports whether a normalized thread key belongs to a 1:1 direct message rather than a group chat.
// Handles all real Telegram connector thread formats:
//   - "telegram:123456", "telegram:tg:123456", "telegram-account:tg:123456", "telegram-account:123456", "tg:123456", "telegram:@user"
//
// Group/supergroup/channel chat IDs are negative integers (-100… or -…) and return false.
func isDMThread(keyValue string) bool {
	v := strings.TrimSpace(strings.ToLower(keyValue))
	for _, pfx := range []string{"telegram-account:tg:", "telegram-account:", "telegram:tg:", "telegram:", "tg:"} {
		if strings.HasPrefix(v, pfx) {
			id := strings.TrimPrefix(v, pfx)
			if id == "" || strings.HasPrefix(id, "-") {
				return false
			}
			return true
		}
	}
	return false
}

// routeCase finds the open cases an event surely belongs to by the keys of the case tables and the links of the
// cases: every case it shares a key with (a call about two tasks touches both), else the one case of its conversation;
// none when the conversation holds several cases and no key decides.
func (s *Service) routeCase(ctx context.Context, run WorkerRun) []caseRoute {
	if run.WatchItemID != "" || run.TriggerKind != TriggerDelta {
		return nil
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(run.PromptContext), &e) == nil && (e.Stage != "" || e.Joined != "") {
		return nil
	}
	ev, ok := caseEventOf(run)
	if !ok || len(ev.keys) == 0 {
		return nil
	}
	hits := map[string][]string{} // case → why, by strong keys
	threads := map[string][]string{}
	dmOnlyThreads := map[string]bool{}
	for _, k := range ev.keys {
		kind, value := k.kind, k.id
		switch kind {
		case RefIssue, RefURL:
		case RefThread:
		default:
			continue
		}
		key, ok := normalizeKey(CaseKey{Kind: kind, Value: value})
		if !ok {
			continue
		}
		rows, err := s.d.DB.Query(ctx, `SELECT k.case_id FROM dot_case_keys k JOIN dot_watch_items w ON w.id = k.case_id
			JOIN dot_case_state st ON st.case_id = k.case_id
			WHERE k.user_id = ? AND k.kind = ? AND k.value = ? AND w.status IN (?, ?) AND st.merged_into = '' AND st.phase NOT IN (?, ?)`,
			run.UserID, key.Kind, key.Value, StatusActive, StatusFired, PhaseResolved, PhaseCancelled)
		if err != nil {
			continue
		}
		isDM := kind == RefThread && isDMThread(key.Value)
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				if kind == RefThread {
					threads[id] = append(threads[id], "тот же разговор")
					if isDM {
						dmOnlyThreads[id] = true
					}
				} else {
					hits[id] = append(hits[id], "тот же ключ "+key.Value)
				}
			}
		}
		rows.Close()
	}
	// An alert binds by its key (argo:app, grafana:rule…): the strongest key there is.
	if a, ok := alertOf(s.runText(ctx, run)); ok {
		if id := s.openAlertCase(ctx, run.UserID, a.Key); id != "" {
			hits[id] = append(hits[id], "тот же алерт "+a.Key)
		}
	}
	// The links of cases from before the case tables (dot_item_links) bind too, by the same strong rule.
	evHasDMThread := false
	for _, k := range ev.keys {
		if k.kind == RefThread && isDMThread(k.id) {
			evHasDMThread = true
			break
		}
	}
	if items, err := s.ListWatchItems(ctx, run.UserID); err == nil {
		for _, h := range matchCases(ev, items) {
			if !h.strong || h.item.Kind != KindCase {
				continue
			}
			if st, err := s.caseState(ctx, s.d.DB, h.item.ID); err == nil && (st.MergedInto != "" || st.Phase == PhaseResolved || st.Phase == PhaseCancelled) {
				continue
			}
			for _, why := range h.why {
				if why == "тот же разговор" {
					threads[h.item.ID] = append(threads[h.item.ID], why)
					if evHasDMThread {
						dmOnlyThreads[h.item.ID] = true
					}
				} else {
					hits[h.item.ID] = append(hits[h.item.ID], why)
				}
			}
		}
	}
	var out []caseRoute
	for id, why := range hits {
		out = append(out, caseRoute{caseID: id, why: strings.Join(dedupe(append(why, threads[id]...)), ", ")})
	}
	if len(out) == 0 && len(threads) == 1 {
		for id, why := range threads {
			out = append(out, caseRoute{caseID: id, why: strings.Join(dedupe(why), ", "), soft: dmOnlyThreads[id]})
		}
	}
	// The case that shares the conversation too, then the most recent, goes first: the run lives in it.
	sort.SliceStable(out, func(i, j int) bool {
		ti, tj := len(threads[out[i].caseID]) > 0, len(threads[out[j].caseID]) > 0
		if ti != tj {
			return ti
		}
		return out[i].caseID < out[j].caseID
	})
	if len(out) > maxCasesPerEvent {
		out = out[:maxCasesPerEvent]
	}
	return out
}

// maxCasesPerEvent bounds how many cases one event is sorted inside at once.
const maxCasesPerEvent = 3

func dedupe(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// eventOfOpenCase says an event surely belongs to an open case: such an event goes past the cheap filter (Sergey,
// 06.12: «события дел мимо фильтра»), the sorting inside its case decides.
func (s *Service) eventOfOpenCase(ctx context.Context, run WorkerRun) bool {
	return len(s.routeCase(ctx, run)) > 0
}

// routeToCase binds a queued event run to its cases (after the filter and the live-run join of HRN-2041): the first
// becomes the run's own case, every one gets the event in its history and a link event ↔ case with why. An own message
// of the person in the chat of a case that waits for them goes to the cheap check first: closes the question — no
// sorting at all. It returns the run with its case and whether the run still has to be sorted.
func (s *Service) routeToCase(ctx context.Context, run WorkerRun) (WorkerRun, bool) {
	if run.WatchItemID != "" {
		// A run placed in its case already (a segment HRN-2041 routed): its other cases get the event too.
		if c, ok := s.caseOfRun(ctx, run); ok {
			ev, _ := caseEventOf(run)
			bare := run
			bare.WatchItemID = ""
			s.linkCaseEvent(ctx, run, c.ID, ev, "сегмент чата", 1)
			for _, r := range s.routeCase(ctx, bare) {
				s.linkCaseEvent(ctx, run, r.caseID, ev, r.why, 1)
			}
		}
		return run, true
	}
	routes := s.routeCase(ctx, run)
	if len(routes) == 0 {
		return run, true
	}
	ev, _ := caseEventOf(run)
	var e BusDeltaContext
	_ = json.Unmarshal([]byte(run.PromptContext), &e)
	if len(routes) == 1 {
		// Avoid DM tunnel vision: check soft BEFORE answeredClosesCase so a mixed 1:1 DM message
		// with no strong key NEVER silently closes an unrelated open case or hard-locks WatchItemID.
		if routes[0].soft {
			return run, true
		}
		if c, err := s.GetCase(ctx, run.UserID, routes[0].caseID); err == nil && s.answeredClosesCase(ctx, run, c, e) {
			s.linkCaseEvent(ctx, run, c.ID, ev, routes[0].why, 1)
			return run, false
		}
	}
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET watch_item_id = ? WHERE id = ? AND watch_item_id = ''`, routes[0].caseID, run.ID); err != nil {
		return run, true
	}
	run.WatchItemID = routes[0].caseID
	for _, r := range routes {
		s.linkCaseEvent(ctx, run, r.caseID, ev, r.why, 1)
	}
	return run, true
}

// linkCaseEvent writes that an event belongs to a case (once) and the event into the case's history.
func (s *Service) linkCaseEvent(ctx context.Context, run WorkerRun, caseID string, ev caseEvent, why string, conf float64) {
	ref := firstNonEmpty(ev.eventID, run.ID)
	now := store.Ms(s.d.Now())
	res, err := s.d.DB.Exec(ctx, `INSERT INTO dot_case_events (id, case_id, user_id, event_ref, run_id, confidence, why, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (case_id, event_ref) DO NOTHING`, newID("ce"), caseID, run.UserID, ref, run.ID, conf, clip(why, 300), now)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	_, _ = s.appendCaseLog(ctx, s.d.DB, run.UserID, caseID, CaseLogEntry{Kind: "event", Summary: "событие: " + clip(ev.title, 300),
		Why: why, Ref: ref, RunID: run.ID}, nil)
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_case_state SET last_event_at = ?, updated_at = ? WHERE case_id = ?`, now, now, caseID)
}

// casesOfRun are the cases a run sorts inside: its own and the others its event is linked to.
func (s *Service) casesOfRun(ctx context.Context, run WorkerRun) []Case {
	own, ok := s.caseOfRun(ctx, run)
	if !ok {
		return nil
	}
	out := []Case{own}
	rows, err := s.d.DB.Query(ctx, `SELECT case_id FROM dot_case_events WHERE user_id = ? AND run_id = ? AND removed_at = 0 AND case_id <> ?`, run.UserID, run.ID, own.ID)
	if err != nil {
		return out
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if c, err := s.GetCase(ctx, run.UserID, id); err == nil {
			out = append(out, c)
		}
	}
	return out
}

// UnlinkCaseEvent takes a wrong link event ↔ case off (the maintenance or the person's «не про это») and rolls back
// what the run of that event changed in the case.
func (s *Service) UnlinkCaseEvent(ctx context.Context, userID, caseID, eventRef, why string) (int, error) {
	var runID string
	if err := s.d.DB.QueryRow(ctx, `SELECT run_id FROM dot_case_events WHERE user_id = ? AND case_id = ? AND event_ref = ? AND removed_at = 0`,
		userID, caseID, eventRef).Scan(&runID); err != nil {
		return 0, err
	}
	now := store.Ms(s.d.Now())
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_case_events SET removed_at = ? WHERE user_id = ? AND case_id = ? AND event_ref = ?`, now, userID, caseID, eventRef); err != nil {
		return 0, err
	}
	undone := 0
	if runID != "" {
		log, err := s.CaseLog(ctx, userID, caseID, 500)
		if err != nil {
			return 0, err
		}
		for i := len(log) - 1; i >= 0; i-- {
			if log[i].RunID == runID && log[i].Undoable {
				if err := s.UndoCaseLog(ctx, userID, log[i].ID, "hub"); err == nil {
					undone++
				}
			}
		}
	}
	_, err := s.appendCaseLog(ctx, s.d.DB, userID, caseID, CaseLogEntry{Kind: "unlink", Summary: fmt.Sprintf("событие отвязано, откатано правок: %d", undone),
		Why: why, Ref: eventRef}, nil)
	return undone, err
}

// caseOfRun is the case a run works inside: its watch item when that is a case.
func (s *Service) caseOfRun(ctx context.Context, run WorkerRun) (Case, bool) {
	if run.WatchItemID == "" || (run.TriggerKind != TriggerDelta && run.TriggerKind != TriggerWake) {
		return Case{}, false
	}
	c, err := s.GetCase(ctx, run.UserID, run.WatchItemID)
	if err != nil {
		return Case{}, false
	}
	return c, true
}

// caseReviewBlock is the whole case a worker reads when it sorts inside it: the state, who is in it, what is known
// and from where, the marks with what they say now, the last lines of history, the card the person sees.
func (s *Service) caseReviewBlock(run WorkerRun) string {
	if s.d.DB == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cases := s.casesOfRun(ctx, run)
	if len(cases) == 0 {
		return ""
	}
	var parts []string
	for i, c := range cases {
		parts = append(parts, formatCaseReview(c, s.cardText(ctx, run.UserID, c.State.CardMessageID), s.d.Now(), run.TriggerKind == TriggerWake && i == 0))
	}
	out := strings.Join(parts, "\n\n")
	if len(cases) > 1 {
		out += "\nСобытие касается нескольких дел: в слое \"cases\" верни исход для каждого (правку или unchanged), карточки обновятся по отдельности."
	}
	return out + "\n" + caseReviewRule
}

func (s *Service) cardText(ctx context.Context, userID, id string) string {
	if id == "" {
		return ""
	}
	m, err := s.getMessage(ctx, userID, id)
	if err != nil {
		return ""
	}
	return m.Body
}

func formatCaseReview(c Case, card string, now time.Time, wake bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Разбор внутри дела %s «%s» (состояние: %s", c.ID, c.Title, phaseRu(c.State.Phase))
	if c.State.WaitingOn != "" {
		fmt.Fprintf(&b, ", ждёт: %s", map[string]string{"me": "тебя", "others": "других"}[c.State.WaitingOn])
	}
	if c.State.Importance > 0 {
		fmt.Fprintf(&b, ", важность %d", c.State.Importance)
	}
	b.WriteString(").\n")
	if wake {
		if why := caseWakeReason(c, now); why != "" {
			b.WriteString("Дело проснулось по времени:\n" + why + "\n")
		}
	}
	if len(c.Members) > 0 {
		b.WriteString("Люди:")
		for _, m := range c.Members {
			fmt.Fprintf(&b, " %s (%s)", firstNonEmpty(m.Name, m.PersonRef), roleRu(m.Role))
		}
		b.WriteString("\n")
	}
	if len(c.Keys) > 0 {
		b.WriteString("Ключи:")
		for _, k := range c.Keys {
			fmt.Fprintf(&b, " %s:%s", k.Kind, k.Value)
		}
		b.WriteString("\n")
	}
	var live []CaseFact
	for _, f := range c.Facts {
		if f.ReplacedBy == "" {
			live = append(live, f)
		}
	}
	if len(live) > 0 {
		b.WriteString("Что известно (источник, уверенность):\n")
		for _, f := range tail(live, 15) {
			fmt.Fprintf(&b, "- %s: %s (%s, %.1f, %s)\n", layerKindRu(f.Kind), f.Text, f.SourceKind, f.Confidence,
				time.UnixMilli(f.EstablishedAt).In(mskZone).Format("02.01"))
		}
	}
	if len(c.Time.Timeline) > 0 {
		b.WriteString("Отметки времени (id — чтобы перенести через supersedes или закрыть):\n")
		for _, m := range c.Time.Timeline {
			extra := ""
			if m.EpisodeID != "" {
				extra += ", episode " + m.EpisodeID
			}
			if m.NeedsReview {
				extra += ", needs_review=true"
			}
			fmt.Fprintf(&b, "- %s [%s, key %q%s]\n", describeMark(m, now), m.ID, m.Key, extra)
		}
	}
	for _, m := range c.Time.Overdue {
		fmt.Fprintf(&b, "Просрочено: %s\n", describeMark(m, now))
	}
	for _, m := range c.Time.Unanswered {
		fmt.Fprintf(&b, "Так и не ответили: %s\n", describeMark(m, now))
	}
	if len(c.Log) > 0 {
		b.WriteString("История (последнее внизу):\n")
		for _, e := range tail(c.Log, 10) {
			line := time.UnixMilli(e.At).In(mskZone).Format("02.01 15:04") + " " + e.Summary
			if e.Why != "" {
				line += " — " + e.Why
			}
			b.WriteString("- " + clip(line, 300) + "\n")
		}
	}
	if card != "" {
		b.WriteString("Карточка, которую человек видит сейчас:\n" + clip(card, 800) + "\n")
	}
	if wake {
		b.WriteString("Перед обновлением карточки: поресёрчи в сторону (соседние чаты, почту, Drive, календарь и другие дела на этот день), закрой неизвестные сам вместо ленивых вопросов, и если нужен ответ/шаг — отдай явный CTA через case.preparedAction (с payload.chatId для Telegram) или очисти устаревшую карточку через cardAction=hide|replace_with_outcome.\n")
	}
	return b.String()
}

func tail[T any](xs []T, n int) []T {
	if len(xs) > n {
		return xs[len(xs)-n:]
	}
	return xs
}

func roleRu(r string) string {
	switch r {
	case RoleMe:
		return "ты"
	case RoleWaitsForMe:
		return "ждёт от тебя"
	case RoleIWaitFor:
		return "ты ждёшь от него"
	case RoleObserver:
		return "наблюдает"
	}
	return "участник"
}

// caseReviewRule tells a worker what to do inside a case.
const caseReviewRule = `Ты разбираешь событие внутри этого дела: сравни его с историей, знаниями и отметками и реши, что изменилось. В --layers добавь слой "case": {"id":"<id дела>","outcome":"moved|resolved|nudge|unchanged","resolution":"…","phase":"…","why":"…","members":[{"ref":"tg:@имя","name":"…","role":"waits_me|i_wait|observer"}],"keys":[{"kind":"issue|thread|url|order|entity","value":"…"}]}.
- moved — ситуация сдвинулась: --summary — новый текст карточки дела целиком, от второго лица («Тимофей ответил: …, тебе осталось …»), с действием или черновиком, если надо ответить. Карточка дела обновится, новая не появится.
- nudge — пора пнуть (ответа нет, срок близко): предложение с черновиком (--result kind=message); отправит человек сам.
- resolved — всё решено: в resolution «было так, решили так» одной-двумя фразами; карточка станет итогом или исчезнет, если дело мелкое.
- unchanged — ничего нового для человека: --outcome quiet, хаб только запишет строку в историю, карточку не тронет.
Время дела — пункты слоя temporal с "case":"<id дела>": новый срок, событие, повтор (rrule), нечёткое окно («на следующей неделе» — window с precision week, не срок), условная (anchor+offset), ожидание ответа (awaiting: from, thread, wait), длительность. Перенесли — тот же key (или label) с новым временем: хаб сдвинет отметку, а не заведёт новую. Закончилась или отменилась — тот же key со status done или cancelled. Новое знание — knowledge с case и subject; противоречит старому — тот же subject, хаб пересмотрит. У каждого пункта temporal, knowledge и state — "quote": слова события, скопированные дословно; без цитаты хаб пункт не примет. Нечего процитировать — не пиши пункт. Повтор того же (тот же алерт с тем же состоянием, то же напоминание) — unchanged. От имени человека ничего не отправляй — только черновик.`

// reportCase is what a report did to the case it was about, for the card.
type reportCase struct {
	caseID         string
	outcome        string
	cardAction     string
	preparedAction *dotreport.PreparedAction
}

// settleCaseCards handles the cards a report's outcomes settle before its message is made: a case where nothing
// changed keeps its card and the report goes quiet; resolved cases and the other cases of the event are redrawn now.
// The run's own case that moved is left for later — its card takes the report's message with its actions.
func (s *Service) settleCaseCards(ctx context.Context, run WorkerRun, rcs []reportCase, rep *WorkerReport) (string, error) {
	var primary string
	for _, rc := range rcs {
		if rc.caseID == run.WatchItemID && rc.outcome == dotreport.CaseUnchanged && run.TriggerKind != TriggerUserReply {
			rep.Quiet = true
		}
	}
	for _, rc := range rcs {
		if rc.caseID == run.WatchItemID && !rep.Quiet {
			primary = rc.outcome
			continue
		}
		switch rc.outcome {
		case dotreport.CaseResolved, dotreport.CaseMoved, dotreport.CaseNudge:
			c, err := s.GetCase(ctx, run.UserID, rc.caseID)
			if err != nil {
				return "", err
			}
			outcome := rc.outcome
			if rep.Quiet && rc.caseID == run.WatchItemID && outcome == dotreport.CaseResolved {
				outcome = quietCaseResolution
			}
			cardIn := Message{
				Body:           rep.Body,
				CardAction:     rc.cardAction,
				CardHidden:     strings.EqualFold(rc.cardAction, CardActionHide),
				PreparedAction: rc.preparedAction,
			}
			_, err = s.publishCaseCard(ctx, run, c, cardIn, outcome, false, false)
			if err != nil {
				return "", err
			}
		}
	}
	return primary, nil
}

// applyCaseReport writes what a report says into cases: time marks from Temporal, facts with source and confidence
// from Knowledge and State, members and keys and the outcome from the case layer. It runs for any event, wake or
// reply sorting with layers.
func (s *Service) applyCaseReport(ctx context.Context, run WorkerRun, rep *WorkerReport) []reportCase {
	l, ok := dotreport.ParseLayers(rep.RoutineArtifacts)
	if !ok {
		return nil
	}
	now := s.d.Now()
	runCase := ""
	if c, ok := s.caseOfRun(ctx, run); ok {
		runCase = c.ID
	}
	src, ref := markSourceOf(run)
	anchor, evidence := runAnchor(run, now), s.runEvidence(ctx, run)
	caseFor := func(name string, fallbackTitle string) string {
		name = strings.TrimSpace(name)
		if name == "" {
			if runCase != "" {
				return runCase
			}
			name = fallbackTitle
		}
		id := s.layerCase(ctx, run, name)
		if id != "" {
			id = s.resolveMerged(ctx, s.d.DB, id)
		}
		return id
	}
	written := 0
	for _, it := range l.Temporal {
		// Generous safety cap (64 instead of 8): monthly multi-session schedules never silently truncate.
		if written >= 64 || it.C() < 0.5 || (strings.TrimSpace(it.Case) == "" && runCase == "" && it.R() < 0.5) {
			continue
		}
		caseID := caseFor(it.Case, firstNonEmpty(it.Label, it.Text))
		if caseID == "" {
			continue
		}
		if !s.firstEdit(ctx, run, caseID) {
			continue
		}
		if err := s.applyMarkItem(ctx, run, caseID, it, src, ref, anchor); err != nil {
			s.d.Log.Warn("dot case mark not written", "run", run.ID, "case", caseID, "error", err)
			continue
		}
		written++
	}
	for _, layer := range [][]dotreport.Item{l.Knowledge, l.State} {
		for _, it := range layer {
			if !worthKeeping(it) && (runCase == "" || it.C() < 0.6) {
				continue
			}
			caseID := caseFor(it.Case, "")
			if caseID == "" {
				continue
			}
			if !s.firstEdit(ctx, run, caseID) {
				continue
			}
			if why := uncheckedItem(it, evidence); why != "" {
				_, _ = s.appendCaseLog(ctx, s.d.DB, run.UserID, caseID, CaseLogEntry{Actor: "hub", Kind: "rejected", Summary: "правка не принята: " + clip(it.Text, 200),
					Why: why, RunID: run.ID}, nil)
				continue
			}
			fsrc := firstNonEmpty(it.Source, src)
			if _, err := s.AddCaseFact(ctx, run.UserID, caseID, CaseFact{Kind: it.Kind, Subject: it.Subject, Text: it.Text, SourceKind: fsrc,
				SourceRef: ref, Confidence: it.C(), Status: strings.ToLower(strings.TrimSpace(it.Status)), Quote: it.Quote, Why: it.Why}, run.ID); err != nil {
				s.d.Log.Warn("dot case fact not written", "run", run.ID, "error", err)
			}
		}
	}
	defer s.markEditsApplied(ctx, run)
	var out []reportCase
	for _, o := range l.CaseOutcomes() {
		caseID := runCase
		if id := strings.TrimSpace(o.ID); id != "" {
			if c, err := s.GetCase(ctx, run.UserID, id); err == nil {
				caseID = c.ID
			} else {
				continue
			}
		}
		if caseID == "" {
			continue
		}
		if !s.firstEdit(ctx, run, caseID) {
			// Another run applied this event to the case already: for this case the report is a repeat.
			outcome := dotreport.CaseUnchanged
			if workStage(run) && o.Outcome != dotreport.CaseUnchanged {
				outcome = ""
			} // Work may enrich the card without replaying sorting edits.
			rc := reportCase{caseID: caseID, outcome: outcome}
			if workStage(run) && caseID == runCase {
				// The draft is the work step's own: the sorting has only looked at the event.
				rc.preparedAction = s.normalizePreparedActionForUser(ctx, run.UserID, o.PreparedAction)
			}
			out = append(out, rc)
			continue
		}
		reply := l.Attention != nil && l.Attention.Reply && caseID == runCase
		s.applyCaseOutcome(ctx, run, caseID, o, rep.Body, reply)
		// Cross-case isolation: only the run's own case may mutate its feed cardAction / preparedAction.
		var cardAction string
		var preparedAction *dotreport.PreparedAction
		if caseID == runCase {
			cardAction = o.CardAction
			preparedAction = s.normalizePreparedActionForUser(ctx, run.UserID, o.PreparedAction)
			// Guard high-importance / waits_me cards from being silently hidden by untrusted/non-resolved events.
			if strings.EqualFold(cardAction, CardActionHide) {
				if cur, err := s.GetCase(ctx, run.UserID, caseID); err == nil {
					if (cur.State.Importance >= 4 || cur.State.Attention == AttnWaitsMe) && !(o.Outcome == dotreport.CaseResolved && reply) {
						cardAction = CardActionKeep
					}
				}
			}
		}
		out = append(out, reportCase{
			caseID:         caseID,
			outcome:        o.Outcome,
			cardAction:     cardAction,
			preparedAction: preparedAction,
		})
	}
	if len(out) == 0 && runCase != "" {
		rc := reportCase{caseID: runCase}
		if !workStage(run) && !s.firstEdit(ctx, run, runCase) {
			rc.outcome = dotreport.CaseUnchanged
		}
		reviewed := store.Ms(now)
		_, _ = s.patchCaseState(ctx, s.d.DB, runCase, 0, casePatch{ReviewedAt: &reviewed})
		out = append(out, rc)
	}
	return out
}

// applyCaseOutcome writes one outcome into its case: members, keys, importance, phase, attention and history.
func (s *Service) applyCaseOutcome(ctx context.Context, run WorkerRun, caseID string, o dotreport.CaseOutcome, body string, reply bool) {
	_, ref := markSourceOf(run)
	for _, m := range o.Members {
		_ = s.UpsertCaseMember(ctx, run.UserID, caseID, CaseMember{PersonRef: m.Ref, Name: m.Name, Role: m.Role, Via: ref})
	}
	var keys []CaseKey
	for _, k := range o.Keys {
		keys = append(keys, CaseKey{Kind: k.Kind, Value: k.Value})
	}
	_, _ = s.AddCaseKeys(ctx, run.UserID, caseID, keys)
	// Deterministic hub-side importance_caps override (Red-Team R05/R05b):
	// if objective failure telemetry is present, floor importance at 5 and force waits_me regardless of profile caps.
	telemetryHit := ShouldOverrideImportanceCap(ExtractTelemetryOverride(run.PromptContext + " " + body + " " + o.Why))
	if o.Importance >= 1 && o.Importance <= 5 {
		imp := o.Importance
		if telemetryHit && imp < 5 {
			imp = 5
		}
		_, _ = s.patchCaseState(ctx, s.d.DB, caseID, 0, casePatch{Importance: &imp})
	} else if telemetryHit {
		imp := 5
		_, _ = s.patchCaseState(ctx, s.d.DB, caseID, 0, casePatch{Importance: &imp})
	}
	if telemetryHit {
		o.Attention = AttnWaitsMe
	}
	if lc := strings.ToLower(strings.TrimSpace(o.Lifecycle)); lc == LifecycleFinite || lc == LifecycleOngoing {
		_, _ = s.patchCaseState(ctx, s.d.DB, caseID, 0, casePatch{Lifecycle: &lc})
	}
	switch o.Outcome {
	case dotreport.CaseResolved:
		_ = s.d.DB.Tx(ctx, func(tx store.Store) error {
			return s.setCasePhase(ctx, tx.Q(), run.UserID, caseID, PhaseResolved, o.Resolution, o.Why, "agent", 0, run.ID)
		})
	case dotreport.CaseUnchanged:
		_, _ = s.appendCaseLog(ctx, s.d.DB, run.UserID, caseID, CaseLogEntry{Actor: "agent", Kind: "unchanged",
			Summary: "ничего не изменилось: " + clip(firstNonEmpty(o.Why, body), 300), RunID: run.ID}, nil)
	default:
		phase := strings.TrimSpace(o.Phase)
		if phase == "" && o.Outcome == dotreport.CaseNudge {
			phase = PhaseWaiting
		}
		var p casePatch
		if phase == PhaseOpen || phase == PhaseInProgress || phase == PhaseWaiting || phase == PhaseDormant {
			p.Phase = &phase
		}
		_, _ = s.patchCaseState(ctx, s.d.DB, caseID, 0, p)
		_, _ = s.appendCaseLog(ctx, s.d.DB, run.UserID, caseID, CaseLogEntry{Actor: "agent", Kind: "decision",
			Summary: map[string]string{dotreport.CaseMoved: "сдвинулось: ", dotreport.CaseNudge: "пора пнуть: "}[o.Outcome] + clip(firstNonEmpty(o.Why, body), 300),
			RunID:   run.ID}, nil)
	}
	s.attentionFromReport(ctx, run, caseID, o.Outcome, o.Attention, firstNonEmpty(o.AttentionWhy, o.Why), reply)
	mach, conv := run.MachineID, run.ConversationID
	reviewed := store.Ms(s.d.Now())
	_, _ = s.patchCaseState(ctx, s.d.DB, caseID, 0, casePatch{LastMachine: &mach, LastConv: &conv, ReviewedAt: &reviewed})
	s.refreshCaseAlarm(ctx, run.UserID, caseID)
}

// markSourceOf says where a run's marks come from: the event (and its id), the person's own message, a wake.
func markSourceOf(run WorkerRun) (string, string) {
	var e BusDeltaContext
	if json.Unmarshal([]byte(run.PromptContext), &e) == nil && e.EventID != "" {
		ref := e.EventID
		if e.URL != "" {
			ref = e.URL
		}
		if e.Mine {
			return "message", ref
		}
		return "event", ref
	}
	if run.TriggerKind == TriggerUserReply {
		return "person", run.DedupeKey
	}
	return "agent", run.ID
}

// applyMarkItem turns one Temporal item into a mark of the case (or closes a mark of its key).
func (s *Service) applyMarkItem(ctx context.Context, run WorkerRun, caseID string, it dotreport.Item, src, ref string, now time.Time) error {
	if st := strings.ToLower(strings.TrimSpace(it.Status)); st == MarkDone || st == MarkCancelled {
		return s.closeMarkOfItem(ctx, run, caseID, it, st)
	}
	m, err := markOfItem(it, now)
	if err == nil && it.Quote == "" && run.TriggerKind == TriggerDelta && m.Confidence > 0.6 {
		m.Confidence = 0.6 // a mark without the words it stands on is a guess
	}
	if err != nil {
		return err
	}
	m.SourceKind, m.SourceRef = firstNonEmpty(it.Source, src), ref
	if run.TriggerKind == TriggerUserReply {
		m.SourceKind, m.Confidence, m.CreatedBy = "person", 1, "person"
	}
	if anchor := strings.TrimSpace(it.Anchor); anchor != "" && m.Kind == MarkConditional {
		c, err := s.GetCase(ctx, run.UserID, caseID)
		if err != nil {
			return err
		}
		for _, x := range c.Marks {
			if x.live() && (x.ID == anchor || strings.EqualFold(x.Key, anchor) || strings.EqualFold(x.Label, anchor)) {
				m.AnchorMark = x.ID
				if x.Status == MarkDone || x.Status == MarkReached {
					m.At = max(x.DoneAt, x.ReachedAt) + m.OffsetMs
				}
				break
			}
		}
		if m.AnchorMark == "" {
			m.AnchorWatch = anchor
		}
	}
	var writtenMark CaseMark
	// Atomic reschedule: when the item explicitly names an existing mark to supersede, move it in one TX.
	if sup := strings.TrimSpace(it.Supersedes); sup != "" {
		if c, err := s.GetCase(ctx, run.UserID, caseID); err == nil {
			for _, x := range c.Marks {
				if !x.live() {
					continue
				}
				if x.ID == sup || strings.EqualFold(x.Key, sup) || strings.EqualFold(x.EpisodeID, sup) ||
					(canonicalMarkLabel(sup) != "" && canonicalMarkLabel(x.Label) == canonicalMarkLabel(sup)) {
					writtenMark, err = s.MoveMark(ctx, run.UserID, x.ID, m, clip(firstNonEmpty(it.Why, it.Text), 300), run.ID, it.CascadeReview)
					if err == nil {
						s.recordUTCSlotOverlapWarning(ctx, run.UserID, caseID, writtenMark, run.ID)
					}
					return err
				}
			}
		}
	}
	writtenMark, _, err = s.UpsertMark(ctx, run.UserID, caseID, m, clip(it.Text, 300), run.ID)
	if err == nil {
		s.recordUTCSlotOverlapWarning(ctx, run.UserID, caseID, writtenMark, run.ID)
	}
	return err
}

// recordUTCSlotOverlapWarning runs deterministic UTC cross-TZ overlap checking on newly written event marks.
func (s *Service) recordUTCSlotOverlapWarning(ctx context.Context, userID, caseID string, m CaseMark, runID string) {
	if (m.Kind != MarkEvent && m.Kind != MarkRecurring) || m.At <= 0 {
		return
	}
	partialCal, missingCal := s.calendarCoverage(ctx, userID)
	check, err := s.checkUTCSlotOverlapsWithCoverage(ctx, userID, m.At, m.EndAt, m.ID, partialCal, missingCal)
	if err != nil || check.Status != "overlap" || len(check.Overlaps) == 0 {
		return
	}
	var names []string
	for _, ov := range check.Overlaps {
		names = append(names, fmt.Sprintf("«%s» (%s)", ov.Label, ov.CaseTitle))
	}
	_, _ = s.appendCaseLog(ctx, s.d.DB, userID, caseID, CaseLogEntry{
		Actor:   "hub",
		Kind:    "utc_slot_conflict",
		Summary: "пересечение по времени в UTC: " + strings.Join(names, ", "),
		Ref:     m.ID,
		RunID:   runID,
	}, nil)
}

// closeMarkOfItem closes the live mark an item names: by its id or key, by its label, or the only live mark of its kind.
func (s *Service) closeMarkOfItem(ctx context.Context, run WorkerRun, caseID string, it dotreport.Item, st string) error {
	c, err := s.GetCase(ctx, run.UserID, caseID)
	if err != nil {
		return err
	}
	key := strings.ToLower(strings.TrimSpace(it.Key))
	ep := strings.ToLower(strings.TrimSpace(it.EpisodeID))
	label := normTitle(firstNonEmpty(it.Label, it.Text))
	kind := strings.ToLower(strings.TrimSpace(it.Kind))
	var pick *CaseMark
	var sameKind []CaseMark
	for i, x := range c.Marks {
		if !x.live() {
			continue
		}
		if (ep != "" && strings.EqualFold(x.EpisodeID, ep)) ||
			(key != "" && (x.ID == strings.TrimSpace(it.Key) || x.Key == key)) ||
			(ep == "" && label != "" && normTitle(x.Label) == label) {
			pick = &c.Marks[i]
			break
		}
		if x.Kind == kind || (kind == "reply" && x.Kind == MarkAwaiting) {
			sameKind = append(sameKind, x)
		}
	}
	if pick == nil && len(sameKind) == 1 {
		pick = &sameKind[0]
	}
	if pick == nil {
		return nil
	}
	_, err = s.SetMarkStatus(ctx, run.UserID, pick.ID, st, clip(it.Text, 300), "agent")
	return err
}

// markOfItem reads a Temporal item of a report as a mark.
func markOfItem(it dotreport.Item, now time.Time) (CaseMark, error) {
	kind := strings.ToLower(strings.TrimSpace(it.Kind))
	switch kind {
	case "", "reminder":
		kind = MarkDeadline
	}
	m := CaseMark{
		Kind:       kind,
		Label:      firstNonEmpty(it.Label, it.Text),
		Key:        it.Key,
		SeriesID:   strings.TrimSpace(it.SeriesID),
		EpisodeID:  strings.TrimSpace(it.EpisodeID),
		Stakes:     strings.ToLower(strings.TrimSpace(it.Stakes)),
		Effort:     strings.ToLower(strings.TrimSpace(it.Effort)),
		TZ:         it.TZ,
		RRule:      it.RRule,
		Confidence: it.C(),
	}
	nm, err := normalizeMark(CaseMark{Kind: kind, Label: "x", AwaitFrom: "x", DurationMs: 1, At: 1, EndAt: 2, RRule: "FREQ=DAILY", AnchorMark: "x"})
	if err == nil {
		m.Kind = nm.Kind
	}
	if when := strings.TrimSpace(it.When); when != "" {
		// The hub computes the date from what was said and the moment of the message (roast D.4).
		w, err := ResolveWhen(when, now, it.TZ)
		if err != nil {
			return m, err
		}
		m.At, m.Precision = w.At, w.Precision
		switch {
		case w.Fuzzy && (m.Kind == MarkDeadline || m.Kind == MarkEvent):
			m.Kind, m.EndAt = MarkWindow, w.End
		case m.Kind == MarkWindow:
			m.EndAt = w.End
		case m.Kind == MarkEvent && w.End > w.At && w.Precision != PrecDay:
			m.EndAt = w.End
		case m.Kind == MarkDeadline && w.Precision == PrecDay:
			m.At = w.End
		}
	} else {
		at, prec, err := ParseMarkTime(it.Due, it.TZ, m.Kind, now)
		if err != nil {
			return m, err
		}
		m.At = at
		m.Precision = prec
	}
	if p := strings.ToLower(strings.TrimSpace(it.Precision)); p != "" {
		m.Precision = p
	}
	if it.End != "" {
		end, _, err := ParseMarkTime(it.End, it.TZ, MarkDeadline, now)
		if err != nil {
			return m, err
		}
		m.EndAt = end
	}
	if it.Until != "" {
		until, _, err := ParseMarkTime(it.Until, it.TZ, MarkDeadline, now)
		if err != nil {
			return m, err
		}
		m.Until = until
	}
	for _, x := range it.Except {
		t, _, err := ParseMarkTime(x, it.TZ, MarkEvent, now)
		if err == nil {
			m.Exdates = append(m.Exdates, t)
		}
	}
	if m.OffsetMs, err = ParseDuration(it.Offset); err != nil {
		return m, err
	}
	if m.WaitMs, err = ParseDuration(it.Wait); err != nil {
		return m, err
	}
	if m.DurationMs, err = ParseDuration(it.Duration); err != nil {
		return m, err
	}
	m.AwaitFrom, m.AwaitThread, m.AwaitMessage = strings.TrimSpace(it.From), strings.TrimSpace(it.Thread), strings.TrimSpace(it.Message)
	m.AwaitDir = strings.ToLower(strings.TrimSpace(it.Dir))
	if m.Kind == MarkAwaiting {
		if m.AwaitDir == AwaitOut && m.At > 0 && m.WaitMs == 0 {
			// «я обещал к пятнице»: the time said is the end of the wait, counted from the message.
			m.WaitMs, m.At = m.At-now.UnixMilli(), now.UnixMilli()
		}
		if m.At == 0 {
			m.At = now.UnixMilli()
		}
	}
	if m.Kind == MarkConditional {
		m.AnchorMark = "" // resolved by the caller against the case's marks
		if m.At != 0 && it.Anchor == "" {
			m.Kind = MarkDeadline
		}
	}
	return m, nil
}

// Keep the full case and its version history in storage. The feed is a decision brief,
// not a replay of every surviving fact and time mark. A delivery time is not new content.
func renderCaseCard(c Case, change, _ string, _ time.Time) string {
	lines := []string{}
	add := func(label, text string) {
		text = strings.TrimSpace(text)
		if text != "" && !strings.Contains(strings.Join(lines, "\n"), text) {
			lines = append(lines, label+text)
		}
	}
	add("", change)
	for i := len(c.Facts) - 1; i >= 0; i-- {
		f := c.Facts[i]
		if f.ReplacedBy != "" || f.Text == "" {
			continue
		}
		text := f.Text
		if f.DisputedWith != "" {
			text += " — источники расходятся"
		}
		add("", text)
		break
	}
	switch {
	case c.State.Attention == AttnWaitsMe && c.State.AttentionWhy != "":
		add("Твой шаг: ", c.State.AttentionWhy)
	case c.State.Attention == AttnIWait && c.State.AttentionWhy != "":
		add("Ждём: ", c.State.AttentionWhy)
	case len(c.Time.Overdue) > 0:
		add("Срок прошёл: ", describeMarkShort(c.Time.Overdue[0]))
	case len(c.Time.Unanswered) > 0:
		add("Пока без ответа: ", describeMarkShort(c.Time.Unanswered[0]))
	case c.Time.Next != nil:
		add("Дальше: ", describeMarkShort(*c.Time.Next))
	}
	return strings.Join(lines, "\n")
}

// describeMarkShort is a mark for a person: its label and time, without the bookkeeping.
func describeMarkShort(m CaseMark) string {
	loc := markZone(m.TZ)
	when := ""
	switch {
	case m.Kind == MarkAwaiting && m.At > 0:
		when = "ждём до " + formatAtPrecision(time.UnixMilli(m.At+m.WaitMs).In(loc), PrecMinute)
	case m.Kind == MarkWindow:
		when = "примерно " + formatAtPrecision(time.UnixMilli(m.At).In(loc), m.Precision) + " — " + formatAtPrecision(time.UnixMilli(m.EndAt).In(loc), m.Precision)
	case m.At > 0:
		when = formatAtPrecision(time.UnixMilli(m.At).In(loc), m.Precision)
	}
	return strings.TrimSpace(firstNonEmpty(m.Label, markKindRu(m.Kind)) + " " + when)
}

// afterLabel says what an event was, for «Обновлено после …»: a call, a message of a chat, a letter, a task.
func afterLabel(e BusDeltaContext, now time.Time) string {
	at := now.In(mskZone).Format("15:04")
	src := strings.ToLower(e.Source + " " + e.Type)
	switch {
	case strings.Contains(src, "granola") || strings.Contains(src, "meeting") || strings.Contains(src, "call"):
		return "созвона " + at
	case strings.Contains(src, "mail"):
		return "письма " + at
	case strings.Contains(src, "message") || strings.Contains(src, "telegram"):
		return "сообщения " + at
	case strings.Contains(src, "issue") || strings.Contains(src, "tracker") || strings.Contains(src, "youtrack"):
		return "изменения задачи " + at
	}
	return "события " + at
}

func lastDecision(c Case) string {
	for i := len(c.Log) - 1; i >= 0; i-- {
		if c.Log[i].Kind == "decision" {
			return c.Log[i].Summary
		}
	}
	return ""
}

// runAnchor is the moment a run's event was said: «завтра» is counted from it, not from when the run came.
func runAnchor(run WorkerRun, now time.Time) time.Time {
	var e BusDeltaContext
	if json.Unmarshal([]byte(run.PromptContext), &e) == nil && e.At != "" {
		if t, err := time.Parse(time.RFC3339, e.At); err == nil {
			return t
		}
	}
	if run.CreatedAt > 0 {
		return time.UnixMilli(run.CreatedAt)
	}
	return now
}

// runEvidence is the text a run's edits must quote: the words of its event and of the events of its batch, when the
// bus carries them; "" when only the machine has the text (then a quote is required but cannot be checked here).
func (s *Service) runEvidence(ctx context.Context, run WorkerRun) string {
	return s.runText(ctx, run)
}

var (
	reNumber = regexp.MustCompile(`\d+(?:[.,:]\d+)*`)
	reHandle = regexp.MustCompile(`@[\p{L}\d_]+`)
)

// uncheckedItem checks an edit of a case without a model (roast D.3): it stands on a quote found word for word in the
// event (when the hub has its text); its numbers, dates and @-names are in the quote; a removal or replacement says
// why. "" when it passes.
func uncheckedItem(it dotreport.Item, evidence string) string {
	st := strings.ToLower(strings.TrimSpace(it.Status))
	if (st == FactRemoved || st == FactSupersede) && strings.TrimSpace(it.Why) == "" {
		return "снятие или замена без причины"
	}
	if st == FactRemoved {
		return ""
	}
	quote := strings.TrimSpace(it.Quote)
	if quote == "" {
		if evidence == "" {
			return ""
		}
		return "нет цитаты из источника"
	}
	norm := func(x string) string { return strings.ToLower(strings.Join(strings.Fields(x), " ")) }
	if evidence != "" && !strings.Contains(norm(evidence), norm(quote)) {
		return "цитаты нет в событии: «" + clip(quote, 120) + "»"
	}
	src := norm(quote + " " + evidence)
	for _, n := range reNumber.FindAllString(it.Text, -1) {
		if !strings.Contains(src, n) {
			return "число или дата «" + n + "» не из источника"
		}
	}
	for _, h := range reHandle.FindAllString(it.Text, -1) {
		if !strings.Contains(src, strings.ToLower(h)) {
			return "имя «" + h + "» не из источника"
		}
	}
	return ""
}

// firstEdit is the idempotency of the edits of an event (roast D.2): an event edits a case once — a report that
// comes again (a retry, a joined run) for the same (event, case) changes nothing.
func (s *Service) firstEdit(ctx context.Context, run WorkerRun, caseID string) bool {
	ev, _ := caseEventOf(run)
	if ev.eventID == "" {
		return true
	}
	var applied int64
	var runID string
	err := s.d.DB.QueryRow(ctx, `SELECT applied_at, run_id FROM dot_case_events WHERE case_id = ? AND event_ref = ?`, caseID, ev.eventID).Scan(&applied, &runID)
	return err != nil || applied == 0 || runID == run.ID
}

// markEditsApplied closes the edits of a run's event for the cases it touched.
func (s *Service) markEditsApplied(ctx context.Context, run WorkerRun) {
	ev, _ := caseEventOf(run)
	if ev.eventID == "" {
		return
	}
	now := store.Ms(s.d.Now())
	rows, err := s.d.DB.Query(ctx, `SELECT DISTINCT case_id FROM dot_case_log WHERE run_id = ? AND user_id = ?`, run.ID, run.UserID)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		_, _ = s.d.DB.Exec(ctx, `INSERT INTO dot_case_events (id, case_id, user_id, event_ref, run_id, why, applied_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (case_id, event_ref) DO UPDATE SET applied_at = excluded.applied_at, run_id = excluded.run_id`,
			newID("ce"), id, run.UserID, ev.eventID, run.ID, "правка разбора", now, now)
	}
}

// CaseFixture is a case as an eval scenario writes it (dot_prompt case): the cases a message is sorted inside, the
// card the person sees of each, and whether the first woke by time.
type CaseFixture struct {
	Cases []Case            `json:"cases"`
	Cards map[string]string `json:"cards,omitempty"` // case id → the card text
	Wake  bool              `json:"wake,omitempty"`
}

// RenderCaseReview is the block of cases a sorting inside cases reads, from a fixture: the same text the hub builds
// from its tables (caseReviewBlock), so an eval checks the real prompt.
func RenderCaseReview(raw string, now time.Time) (string, error) {
	var f CaseFixture
	if err := json.Unmarshal([]byte(fixtureTimes(raw)), &f); err != nil {
		return "", err
	}
	var parts []string
	for i, c := range f.Cases {
		if c.State.Phase == "" {
			c.State.Phase = PhaseOpen
		}
		if c.State.Attention == "" {
			c.State.Attention = AttnFYI
		}
		for j := range c.Marks {
			if c.Marks[j].Status == "" {
				c.Marks[j].Status = MarkFuture
			}
			if c.Marks[j].Key == "" {
				c.Marks[j].Key = markKey(c.Marks[j])
			}
		}
		resolved := c.State.Phase == PhaseResolved || c.State.Phase == PhaseCancelled
		c.Time = DeriveTimeState(c.Marks, c.State.Importance, resolved, now)
		parts = append(parts, formatCaseReview(c, f.Cards[c.ID], now, f.Wake && i == 0))
	}
	out := strings.Join(parts, "\n\n")
	if len(f.Cases) > 1 {
		out += "\nСобытие касается нескольких дел: в слое \"cases\" верни исход для каждого (правку или unchanged), карточки обновятся по отдельности."
	}
	return out + "\n" + caseReviewRule, nil
}

// fixtureTimes lets a fixture write the times of marks, facts and log lines as RFC3339 strings: they become Unix ms.
func fixtureTimes(raw string) string {
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return raw
	}
	var walk func(x any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if str, ok := val.(string); ok {
					switch k {
					case "at", "endAt", "until", "establishedAt", "updatedAt", "createdAt", "lastEventAt", "attentionUntil":
						if tm, err := time.Parse(time.RFC3339, str); err == nil {
							t[k] = tm.UnixMilli()
						}
					}
				}
				walk(val)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	b, _ := json.Marshal(v)
	return string(b)
}

// SegmentRoute is where a segment of a chat's batch goes (HRN-2041 cuts a batch of one chat into segments, each of
// them routed on its own: one batch may touch several cases).
type SegmentRoute struct {
	CaseIDs []string `json:"caseIds,omitempty"` // the open cases the segment surely belongs to, the run's own first
	Why     []string `json:"why,omitempty"`
}

// RouteSegment routes several messages of one chat at once, by the keys of all of them: the cases they surely belong
// to, the same rule as one event (routeCase). Empty: no sure case — a new sorting.
func (s *Service) RouteSegment(ctx context.Context, userID string, msgs []BusDeltaContext) SegmentRoute {
	if len(msgs) == 0 {
		return SegmentRoute{}
	}
	head := msgs[0]
	head.Batch = append([]BusDeltaContext(nil), msgs[1:]...)
	raw, err := json.Marshal(head)
	if err != nil {
		return SegmentRoute{}
	}
	var out SegmentRoute
	for _, r := range s.routeCase(ctx, WorkerRun{UserID: userID, TriggerKind: TriggerDelta, PromptContext: string(raw)}) {
		out.CaseIDs = append(out.CaseIDs, r.caseID)
		out.Why = append(out.Why, r.why)
	}
	return out
}
