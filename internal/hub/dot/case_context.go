package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Cases under the hood (the third part of «Раунд 3»): every trigger is bound to a case before a worker
// reads it. The hub finds the cases an event belongs to by code, with 0 tokens — the conversation it came from, the
// tracker keys and links it names, the words its headline shares with a case — and puts the case card into the
// worker's prompt: is it a thing the person works on now or one nobody touched for weeks, how big it is, what is
// linked to it and where to read more (the «always» shelf of the three-shelves rule; the «on request» shelf is the
// tools the card names, raw transcripts and someone else's private chats are never put there). After the report the
// hub writes the evidence back: the event, its conversation, its sender and its keys become links of the bound case
// and of every case the worker created or updated. A conversation is a retrieval hint only.
// Cases are the person's watch items of kind case (one parent level, dot_watch_items.parent_id) and their links
// (dot_item_links): no table of their own.

// Link reference kinds of case evidence.
const (
	RefThread = "thread" // a conversation of a source: "<source>:<thread>"
	RefEvent  = "event"  // one event of the bus
	RefPerson = "person" // a sender: "<source>:<actor>"
)

const (
	caseActiveWindow   = 72 * time.Hour // a case touched this recently is one the person works on now
	caseStaleAfter     = 14 * 24 * time.Hour
	caseCardChars      = 3600 // the «always» shelf: ~1000–1500 tokens
	caseEventLinksKeep = 40   // event links kept per case; conversations, people and keys stay
	caseWeakHits       = 3
)

type caseKey struct{ kind, id string }

// caseEvent is what binding needs of an event: its keys and the words of its headline.
type caseEvent struct {
	keys    []caseKey
	words   string
	eventID string
	title   string
	mine    bool
}

// caseEventOf reads the keys of a delta run's event (and of its batch). Wakes and replies are bound already.
func caseEventOf(run WorkerRun) (caseEvent, bool) {
	if run.TriggerKind != TriggerDelta || strings.TrimSpace(run.PromptContext) == "" {
		return caseEvent{}, false
	}
	var bus BusDeltaContext
	if json.Unmarshal([]byte(run.PromptContext), &bus) == nil && (bus.EventID != "" || bus.Type != "") {
		var ev caseEvent
		seen := map[caseKey]bool{}
		add := func(k caseKey) {
			k.id = strings.TrimSpace(k.id)
			if k.id == "" || seen[k] {
				return
			}
			seen[k] = true
			ev.keys = append(ev.keys, k)
		}
		var words []string
		for i, b := range append([]BusDeltaContext{bus}, bus.Batch...) {
			top := i == 0
			src := strings.ToLower(strings.TrimSpace(b.Source))
			if b.Thread != "" {
				add(caseKey{RefThread, src + ":" + strings.TrimSpace(b.Thread)})
			}
			if b.Actor != "" && !b.Mine && personEvent(b) {
				add(caseKey{RefPerson, src + ":" + strings.TrimSpace(b.Actor)})
			}
			text := b.Summary + " " + b.Facts["title"] + " " + b.Facts["text"] + " " + b.Facts["message"] + " " + b.Facts["subject"]
			// Only an explicit object identifier may cross a service boundary. A
			// customer, sender, chat or mailbox can contain many unrelated requests.
			for _, f := range []struct{ field, kind string }{
				{"order_id", KeyOrder}, {"orderId", KeyOrder}, {"entity_id", KeyEntity}, {"entityId", KeyEntity},
			} {
				if value := strings.TrimSpace(b.Facts[f.field]); value != "" {
					add(caseKey{f.kind, value})
				}
			}
			for _, r := range ExtractRefs(b.Ext + " " + b.Thread + " " + b.URL + " " + text) {
				add(caseKey{RefIssue, r})
			}
			if strings.HasPrefix(b.URL, "https://") {
				add(caseKey{RefURL, b.URL})
			}
			words = append(words, text)
			if top {
				ev.eventID, ev.mine = b.EventID, b.Mine
				ev.title = clip(firstNonEmpty(b.Summary, b.Facts["title"], b.Facts["text"], b.Type), 160)
			}
		}
		ev.words = strings.Join(words, " ")
		return ev, true
	}
	var d DeltaEvent
	if json.Unmarshal([]byte(run.PromptContext), &d) != nil {
		return caseEvent{}, false
	}
	ev := caseEvent{words: d.Title + " " + d.Text, title: clip(firstNonEmpty(d.Title, d.Text), 160), mine: d.SourceKind == SourceOwn}
	for _, r := range ExtractRefs(d.ExternalRef + " " + d.Title + " " + d.Text) {
		ev.keys = append(ev.keys, caseKey{RefIssue, r})
	}
	return ev, true
}

// personEvent says whether an event's actor is a correspondent: a message or a letter. The actor of a tracker or
// monitoring event is whoever moved it (often the person's own teammate on every task) and binds nothing.
func personEvent(b BusDeltaContext) bool {
	t := strings.ToLower(b.Type + " " + b.Facts["trigger"])
	return strings.Contains(t, "message") || strings.Contains(t, "mail")
}

// caseHit is a case an event belongs to and why.
type caseHit struct {
	item   WatchItem
	why    []string
	strong bool // bound by a conversation, a key or a link, not only by words
	score  int
}

// matchCases proposes context. A strong hit must share an object, e.g. a tracker key
// or a link with the case (or its external ref is a key the event names); a weak one only shares rare words of the
// headline. Strong hits come first; at most caseWeakHits weak ones follow.
func matchCases(ev caseEvent, items []WatchItem) []caseHit {
	keyed := map[caseKey]bool{}
	for _, k := range ev.keys {
		keyed[k] = true
	}
	words := caseWords(ev.words)
	// A word shared by many cases tells nothing about which one («prod», «service»): only rare ones bind.
	texts := make([]map[string]int, len(items))
	df := map[string]int{}
	for i, it := range items {
		text := it.Title + " " + it.Notes
		for _, ln := range it.Links {
			if ln.RefKind != RefEvent {
				text += " " + ln.Title
			}
		}
		texts[i] = caseWords(text)
		for w := range texts[i] {
			df[w]++
		}
	}
	var strong, weak []caseHit
	for i, it := range items {
		if it.Status != StatusActive && it.Status != StatusFired {
			continue
		}
		if it.Kind != KindCase && it.Kind != KindReminder {
			continue
		}
		h := caseHit{item: it}
		said := map[string]bool{}
		because := func(why string, score int) {
			if !said[why] {
				said[why] = true
				h.why = append(h.why, why)
				h.score += score
			}
		}
		if ref := strings.TrimSpace(it.ExternalRef); ref != "" && (keyed[caseKey{RefIssue, strings.ToUpper(ref)}] || keyed[caseKey{RefURL, ref}]) {
			h.strong = true
			because("ссылка дела "+ref, 5)
		}
		for _, ln := range it.Links {
			kind := ln.RefKind
			id := ln.RefID
			if kind == RefIssue {
				id = strings.ToUpper(id)
			}
			if kind == RefEvent || kind == RefChat {
				continue
			}
			if keyed[caseKey{kind, id}] {
				switch kind {
				case RefThread:
					because("тот же разговор", 1)
				case RefPerson:
					because("тот же человек", 1)
				case RefIssue:
					h.strong = true
					because("та же задача "+id, 4)
				case RefURL, KeyOrder, KeyEntity:
					h.strong = true
					because("та же ссылка", 4)
				}
			}
		}
		if h.strong {
			strong = append(strong, h)
			continue
		}
		rare := map[string]int{}
		for w, wt := range texts[i] {
			if df[w] <= 2 && !caseDomainWords[w] {
				rare[w] = wt
			}
		}
		if shared := sharedWords(words, rare); shared >= 2 {
			because("похоже по словам", shared)
			weak = append(weak, h)
		} else if h.score > 0 { // sender or conversation, not proof
			weak = append(weak, h)
		}
	}
	byScore := func(hs []caseHit) {
		sort.SliceStable(hs, func(i, j int) bool {
			if hs[i].score != hs[j].score {
				return hs[i].score > hs[j].score
			}
			return hs[i].item.UpdatedAt > hs[j].item.UpdatedAt
		})
	}
	byScore(strong)
	byScore(weak)
	if len(weak) > caseWeakHits {
		weak = weak[:caseWeakHits]
	}
	return append(strong, weak...)
}

var caseStopWords = map[string]bool{}

// caseDomainWords are the team's everyday words: every service, event and task has them.
var caseDomainWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`это этот эта эти который которая которые когда тогда только можно нужно будет будут было были
		есть если чтобы потом сейчас сегодня завтра вчера после перед через очень просто спасибо привет ладно хорошо давай давайте
		проверить сделать посмотреть задача задачи event new changes alert state message https http with from that this have
		нету ничего всем всех всё весь вообще тоже также ещё уже где куда`) {
		caseStopWords[caseStem(w)] = true
	}
	for _, w := range strings.Fields(`harnessly prod production test staging service сервис ошибка ошибки error errors
		event events changes alert alerts deploy выкат релиз release задача issue issues task tasks feed item metis метис dot дот`) {
		caseDomainWords[caseStem(w)] = true
	}
}

// caseStem cuts a word to its first six letters: Russian endings fall off («Элджернона» and «Элджерноне» meet).
func caseStem(w string) string {
	r := []rune(strings.ToLower(w))
	if len(r) > 6 {
		r = r[:6]
	}
	return string(r)
}

// caseWords are the stems of the words of four letters and longer; a stem of a long word weighs two.
func caseWords(text string) map[string]int {
	out := map[string]int{}
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		n := len([]rune(w))
		if n < 4 || isAllDigits(w) {
			continue
		}
		st := caseStem(w)
		if caseStopWords[st] {
			continue
		}
		weight := 1
		if n >= 7 {
			weight = 2
		}
		if weight > out[st] {
			out[st] = weight
		}
	}
	return out
}

// sharedWords weighs the stems two texts share; one shared word, however long, is a coincidence and weighs nothing.
func sharedWords(a, b map[string]int) int {
	n, distinct := 0, 0
	for w, wt := range a {
		if b[w] > 0 {
			n += min(wt, b[w])
			distinct++
		}
	}
	if distinct < 2 {
		return 0
	}
	return n
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// caseContextBlock is the case card a worker reads before the event: the first shelf of the three. "" when the run is
// not an event's or the person has no cases.
func (s *Service) caseContextBlock(run WorkerRun) string {
	if s.d.DB == nil || run.UserID == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	items, err := s.ListWatchItems(ctx, run.UserID)
	if err != nil {
		return ""
	}
	if run.TriggerKind == TriggerWake && run.WatchItemID != "" {
		for _, it := range items {
			if it.ID == run.WatchItemID {
				return caseCard(caseHit{item: it, strong: true, why: []string{"будильник этого дела"}}, items, s.d.Now()) + "\n" + wakeCaseRule
			}
		}
		return wakeCaseRule
	}
	ev, ok := caseEventOf(run)
	if !ok {
		return ""
	}
	return formatCaseHits(matchCases(ev, items), items, s.d.Now(), ev.mine)
}

// wakeCaseRule is what a worker does when an alarm of a case wakes it (the «tennis» control case).
const wakeCaseRule = `Это будильник дела. Сначала сверь, что договорённость в силе: прочитай последние сообщения связанных разговоров дела (connector read … по ссылкам выше) и календарь. Отменили — закрой тихо (--outcome quiet --watch-done <id дела>). Перенесли — поставь новый будильник тем же --watch-title с --watch-wake. В силе — коротко напомни человеку (--outcome urgent: уйдёт пушем в Telegram), с тем, что нужно знать сейчас (время, дорога, что взять).`

// caseFindRule tells a worker how to look around an event: the step that found the «Цветы для Элджернона → РАМТ»
// answer in other chats from one own message.
const caseFindRule = `Ищи контекст вокруг события, а не только в нём: имена, названия, даты и ключи события поищи в других переписках (harnessly connector read <id> search …), в трекере (harnessly issues …) и в делах выше. Нашёл ответ или ход дела в другом месте — используй его в итоге и назови, где нашёл.
Отнеси событие к делу: если оно про дело из карточки — передай тот же --watch-title этого дела (--watch-kind case) и в --watch-notes новое описание «что происходит, кто ждёт, что нужно от человека», если оно изменилось; хаб сам привяжет разговор, человека и ссылки к делу. Если дела нет, а событие что-то обещает, ждёт ответа, имеет срок или продолжится — заведи дело (--watch-kind case, будильник --watch-wake на срок). Разовый шум дела не заводит. Свои исходящие сообщения человека — такой же повод, как входящие: в них договорённости и обещания.`

func formatCaseHits(hits []caseHit, items []WatchItem, now time.Time, mine bool) string {
	var sb strings.Builder
	sb.WriteString("Дела вокруг события (хаб нашёл по разговору, ключам и словам, 0 токенов):\n")
	if len(hits) == 0 {
		sb.WriteString("Связанного дела нет.\n")
	}
	strongShown := 0
	for _, h := range hits {
		if h.strong {
			if strongShown >= 4 {
				continue
			}
			strongShown++
			sb.WriteString(caseCard(h, items, now))
			continue
		}
		fmt.Fprintf(&sb, "Возможно связано (%s, проверь предмет до записи): [%s] %s — %s\n", strings.Join(h.why, ", "), h.item.ID, h.item.Title, caseActivity(h.item, now))
		if slices.Contains(h.why, "тот же разговор") && h.item.Notes != "" {
			fmt.Fprintf(&sb, "Подсказка из заметок, перепроверь: %s\n", clip(caseNotesShown(h.item.Notes), 180))
		}
	}
	if mine {
		sb.WriteString("Событие — собственное сообщение человека: это он сам написал, не чужое. Обещание в нём — его обещание, вопрос — его ожидание ответа, «мы решили» — решение. Пиши ему на «ты».\n")
	}
	sb.WriteString(caseFindRule)
	out := sb.String()
	if r := []rune(out); len(r) > caseCardChars+len([]rune(caseFindRule)) {
		out = string(r[:caseCardChars]) + "…\n" + caseFindRule
	}
	return out
}

// caseCard is one case on the «always» shelf: status and whether the person works on it now, its scale, its parent,
// its notes and the last linked things with where to read them.
func caseCard(h caseHit, items []WatchItem, now time.Time) string {
	it := h.item
	var sb strings.Builder
	fmt.Fprintf(&sb, "Дело [%s] %s: %s", it.ID, it.Kind, it.Title)
	if it.ExternalRef != "" {
		fmt.Fprintf(&sb, " (ref: %s)", it.ExternalRef)
	}
	if len(h.why) > 0 {
		fmt.Fprintf(&sb, " — привязано: %s", strings.Join(h.why, ", "))
	}
	sb.WriteString("\n")
	fmt.Fprintf(&sb, "  Сейчас: %s.\n", caseActivity(it, now))
	if sc := caseScale(it, items); sc != "" {
		fmt.Fprintf(&sb, "  Масштаб: %s.\n", sc)
	}
	for _, p := range items {
		if p.ID == it.ParentID && p.ID != "" {
			fmt.Fprintf(&sb, "  Входит в: [%s] %s\n", p.ID, p.Title)
			break
		}
	}
	if it.WakeAt > 0 {
		fmt.Fprintf(&sb, "  Будильник: %s\n", time.UnixMilli(it.WakeAt).UTC().Format(time.RFC3339))
	}
	if n := strings.TrimSpace(it.Notes); n != "" {
		fmt.Fprintf(&sb, "  Описание: %s\n", caseNotesShown(n))
	}
	shown := 0
	for _, ln := range it.Links { // newest first (ListWatchItems)
		if shown >= 6 {
			break
		}
		line := caseLinkLine(ln)
		if line == "" {
			continue
		}
		sb.WriteString("  · ")
		sb.WriteString(line)
		sb.WriteString("\n")
		shown++
	}
	return sb.String()
}

// caseActivity says whether the person works on a case now: by its last touch and its last linked thing.
func caseActivity(it WatchItem, now time.Time) string {
	last := it.UpdatedAt
	for _, ln := range it.Links {
		last = max(last, ln.UpdatedAt)
	}
	if last == 0 {
		return "открыто"
	}
	ago := now.Sub(time.UnixMilli(last))
	switch {
	case ago <= caseActiveWindow:
		return "в работе, последнее движение " + agoText(ago) + " назад"
	case ago >= caseStaleAfter:
		return "давно не трогали (" + agoText(ago) + "), сейчас этим не занимаются"
	default:
		return "открыто, последнее движение " + agoText(ago) + " назад"
	}
}

func agoText(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d мин", max(1, int(d.Minutes())))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d ч", int(d.Hours()))
	default:
		return fmt.Sprintf("%d дн", int(d.Hours()/24))
	}
}

// caseScale counts what a case holds: conversations, people, keys, events and its sub-cases.
func caseScale(it WatchItem, items []WatchItem) string {
	counts := map[string]int{}
	for _, ln := range it.Links {
		counts[ln.RefKind]++
	}
	children := 0
	for _, c := range items {
		if c.ParentID == it.ID && (c.Status == StatusActive || c.Status == StatusFired) {
			children++
		}
	}
	var parts []string
	for _, p := range []struct{ kind, name string }{
		{RefThread, "разговоров"}, {RefChat, "чатов"}, {RefPerson, "людей"}, {RefIssue, "задач"},
		{RefMR, "MR"}, {RefURL, "ссылок"}, {RefDoc, "документов"}, {RefEvent, "событий"},
	} {
		if n := counts[p.kind]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, p.name))
		}
	}
	if children > 0 {
		parts = append(parts, fmt.Sprintf("%d подзадач", children))
	}
	return strings.Join(parts, ", ")
}

// caseLinkLine is one linked thing with where to read it (the «on request» shelf: the worker opens it by its tool).
func caseLinkLine(ln ItemLink) string {
	title := clip(strings.Join(strings.Fields(ln.Title), " "), 120)
	sum := clip(strings.Join(strings.Fields(ln.Summary3Lines), " "), 200)
	tail := title
	if sum != "" && sum != title {
		tail = strings.TrimSpace(title + " — " + sum)
	}
	switch ln.RefKind {
	case RefThread:
		return "разговор " + ln.RefID + ": " + tail
	case RefPerson:
		_, who, found := strings.Cut(ln.RefID, ":")
		if !found {
			who = ln.RefID
		}
		return "человек " + who
	case RefIssue:
		if tail != "" {
			tail = ": " + tail
		}
		return "задача " + ln.RefID + " (harnessly issue " + ln.RefID + ")" + tail
	case RefEvent:
		return "событие: " + tail
	case RefChat:
		return "чат " + ln.RefID + ": " + tail
	default:
		return ln.RefKind + " " + ln.RefID + ": " + tail
	}
}

// recordCaseEvidence writes an event's evidence into its cases after the report: the cases the hub bound it to by
// conversation or key, and every case the worker created or updated in the report. The case is touched, so it reads
// as one the person works on now.
func (s *Service) recordCaseEvidence(ctx context.Context, run WorkerRun, touched map[string]bool, summary string) {
	ev, ok := caseEventOf(run)
	if !ok || s.d.DB == nil {
		return
	}
	targets := map[string]bool{}
	for id := range touched {
		targets[id] = true
	}
	if run.WatchItemID != "" {
		targets[run.WatchItemID] = true
	}
	bare := run
	bare.WatchItemID = ""
	for _, r := range s.routeCase(ctx, bare) {
		if !r.soft {
			targets[r.caseID] = true
		}
	}
	// Multi-object summaries must not promote all their keys into every
	// case. That creates transitive, unrelated "strong" matches next time.
	objectCount := 0
	for _, k := range ev.keys {
		if k.kind == RefIssue || k.kind == RefURL || k.kind == KeyEntity || k.kind == KeyOrder {
			objectCount++
		}
	}
	if len(targets) == 0 {
		return
	}
	now := store.Ms(s.d.Now())
	for id := range targets {
		have := map[caseKey]bool{}
		if links, err := s.ListItemLinks(ctx, run.UserID, id); err == nil {
			for _, ln := range links {
				have[caseKey{ln.RefKind, ln.RefID}] = true
			}
		}
		for _, k := range ev.keys {
			if (len(targets) > 1 || objectCount > 1) && k.kind != RefPerson && k.kind != RefThread && !have[k] {
				continue
			}
			title := ""
			if k.kind == RefThread {
				title = ev.title
			} else if have[k] {
				continue
			}
			if _, err := s.AddItemLink(ctx, run.UserID, id, ItemLink{RefKind: k.kind, RefID: k.id, Title: title}); err != nil {
				s.d.Log.Warn("dot case evidence link failed", "run", run.ID, "item", id, "error", err)
				break
			}
		}
		eventID := ev.eventID
		if eventID == "" {
			eventID = run.ID
		}
		s.noted(s.AddItemLink(ctx, run.UserID, id, ItemLink{RefKind: RefEvent, RefID: eventID, Title: ev.title, Summary3Lines: clip(strings.TrimSpace(summary), 300)}))
		s.noted(s.d.DB.Exec(ctx, `UPDATE dot_watch_items SET updated_at = ? WHERE id = ? AND user_id = ?`, now, id, run.UserID))
		s.noted(s.d.DB.Exec(ctx, `DELETE FROM dot_item_links WHERE item_id = ? AND user_id = ? AND ref_kind = ? AND id NOT IN
			(SELECT id FROM dot_item_links WHERE item_id = ? AND user_id = ? AND ref_kind = ? ORDER BY updated_at DESC LIMIT ?)`,
			id, run.UserID, RefEvent, id, run.UserID, RefEvent, caseEventLinksKeep))
	}
}

// caseNotesShown is the description of a case in its card: its start and its newest dated lines (the layers of the
// latest messages, HRN-2041, are appended at the end and must be seen).
func caseNotesShown(notes string) string {
	flat := strings.Join(strings.Fields(notes), " ")
	r := []rune(flat)
	if len(r) <= 700 {
		return flat
	}
	return string(r[:200]) + " … " + string(r[len(r)-480:])
}
