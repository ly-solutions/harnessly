package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Upkeep of cases (architecture section 7, the research of HRN-1827: long situations split into a dozen
// cases, and cases that are done stay open). In the hub's tick:
//
//   - carry over: a case from before the case tables gets its state, keys, members, facts and a mark from its wake_at,
//     once, without touching its head or links (attention «просто знать», never «ждут тебя»);
//   - marks and attention: reached marks, expired attention (an important one goes to «могло потеряться»);
//   - daily: duplicates merged only on a sure match (a shared strong key and the same title or the same key set),
//     doubtful pairs left for the cheap model, and cases closed when their result was given (every mark done, the
//     card acted on, nothing new for a week);
//   - weekly: quiet cases closed with the reason written, and the watch items hanging under closed cases cancelled.
//
// Every action is a line of the case's history with why and an undo. The person's own «это то же дело» merges at once.

const (
	caseDailyEvery   = 24 * time.Hour
	caseWeeklyEvery  = 7 * 24 * time.Hour
	caseQuietAfter   = 21 * 24 * time.Hour // a case with no event, mark or edit this long is quiet
	caseResultQuiet  = 7 * 24 * time.Hour  // a case whose result was given and nothing came after this long is done
	carryBatch       = 50
	maintenanceBatch = 500
)

// tickCases is the cases' part of the tick.
func (s *Service) tickCases(ctx context.Context) {
	if s.d.DB == nil {
		return
	}
	if err := s.CarryOverCases(ctx); err != nil && ctx.Err() == nil {
		s.d.Log.Warn("dot carry over cases failed", "error", err)
	}
	if err := s.TickCaseMarks(ctx); err != nil && ctx.Err() == nil {
		s.d.Log.Warn("dot case marks tick failed", "error", err)
	}
	if err := s.TickAttention(ctx); err != nil && ctx.Err() == nil {
		s.d.Log.Warn("dot case attention tick failed", "error", err)
	}
	now := s.d.Now()
	if last := s.caseDaily.Load(); last == 0 || now.Sub(time.UnixMilli(last)) >= caseDailyEvery {
		s.caseDaily.Store(now.UnixMilli())
		if _, err := s.DailyCaseUpkeep(ctx); err != nil && ctx.Err() == nil {
			s.d.Log.Warn("dot daily case upkeep failed", "error", err)
		}
	}
	if last := s.caseWeekly.Load(); last == 0 || now.Sub(time.UnixMilli(last)) >= caseWeeklyEvery {
		s.caseWeekly.Store(now.UnixMilli())
		if _, err := s.WeeklyCaseUpkeep(ctx); err != nil && ctx.Err() == nil {
			s.d.Log.Warn("dot weekly case upkeep failed", "error", err)
		}
	}
}

// CarryOverCases gives the cases from before the case tables their state and what their links and notes already
// say. It is idempotent: a case with a state is left alone; nothing of dot_watch_items or dot_item_links is changed.
func (s *Service) CarryOverCases(ctx context.Context) error {
	rows, err := s.d.DB.Query(ctx, `SELECT w.id FROM dot_watch_items w LEFT JOIN dot_case_state st ON st.case_id = w.id
		WHERE w.kind = ? AND st.case_id IS NULL LIMIT ?`, KindCase, carryBatch)
	if err != nil {
		return err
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
		if err := s.carryOverCase(ctx, id); err != nil {
			s.d.Log.Warn("dot case not carried over", "case", id, "error", err)
		}
	}
	return nil
}

func (s *Service) carryOverCase(ctx context.Context, id string) error {
	var it WatchItem
	if err := s.d.DB.QueryRow(ctx, `SELECT id, user_id, kind, status, title, notes, external_ref, wake_at, created_at FROM dot_watch_items WHERE id = ?`, id).Scan(
		&it.ID, &it.UserID, &it.Kind, &it.Status, &it.Title, &it.Notes, &it.ExternalRef, &it.WakeAt, &it.CreatedAt); err != nil {
		return err
	}
	links, err := s.ListItemLinks(ctx, it.UserID, it.ID)
	if err != nil {
		return err
	}
	now := s.d.Now()
	mirror := s.trackerMirror(ctx, it, links)
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		if err := s.ensureCaseState(ctx, q, it); err != nil {
			return err
		}
		if mirror {
			// Sergey, 06.12: no case mirrors a tracker task; the old mirrors go to the archive by status, nothing deleted.
			reason := "зеркало задачи трекера: дело только когда от тебя что-то нужно или есть сроки и люди"
			if _, err := q.Exec(ctx, `UPDATE dot_case_state SET phase = ?, attention = ?, close_reason = ? WHERE case_id = ?`,
				PhaseCancelled, AttnClosed, reason, it.ID); err != nil {
				return err
			}
			if it.Status == StatusActive || it.Status == StatusFired {
				if _, err := q.Exec(ctx, `UPDATE dot_watch_items SET status = ?, wake_at = 0, updated_at = ? WHERE id = ?`, StatusArchived, store.Ms(now), it.ID); err != nil {
					return err
				}
			}
			_, err := s.appendCaseLog(ctx, q, it.UserID, it.ID, CaseLogEntry{Kind: "close", Summary: "в архив при переносе", Why: reason},
				&undoOp{Restore: []undoRow{{Table: "dot_watch_items", ID: it.ID, Set: map[string]any{"status": it.Status, "wake_at": it.WakeAt}},
					{Table: "dot_case_state", ID: it.ID, Set: map[string]any{"phase": phaseOf(it.Status), "attention": AttnFYI, "close_reason": ""}}}})
			return err
		}
		var keys []CaseKey
		if ref := strings.TrimSpace(it.ExternalRef); ref != "" {
			if strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "http://") {
				keys = append(keys, CaseKey{Kind: KeyURL, Value: ref})
			} else {
				for _, r := range ExtractRefs(ref) {
					keys = append(keys, CaseKey{Kind: KeyIssue, Value: r})
				}
			}
		}
		for _, ln := range links {
			switch ln.RefKind {
			case RefThread:
				keys = append(keys, CaseKey{Kind: KeyThread, Value: ln.RefID})
			case RefIssue:
				keys = append(keys, CaseKey{Kind: KeyIssue, Value: ln.RefID})
			case RefURL:
				keys = append(keys, CaseKey{Kind: KeyURL, Value: ln.RefID})
			case RefPerson:
				if err := s.upsertCaseMember(ctx, q, it.UserID, it.ID, CaseMember{PersonRef: ln.RefID, Name: ln.Title, Via: "перенос"}); err != nil {
					return err
				}
			}
		}
		if _, err := s.addCaseKeys(ctx, q, it.UserID, it.ID, keys); err != nil {
			return err
		}
		for _, f := range factsOfNotes(it.Notes, now) {
			if _, err := s.addCaseFact(ctx, q, it.UserID, it.ID, f, ""); err != nil {
				return err
			}
		}
		if it.WakeAt > now.UnixMilli() && (it.Status == StatusActive || it.Status == StatusFired) {
			if _, _, err := s.upsertMark(ctx, q, it.UserID, it.ID, CaseMark{Kind: MarkDeadline, Label: "будильник: " + it.Title, At: it.WakeAt,
				SourceKind: "agent", SourceRef: "wake_at", Confidence: 0.6, CreatedBy: "hub"}, "перенос будильника дела", ""); err != nil {
				return err
			}
		}
		_, err := s.appendCaseLog(ctx, q, it.UserID, it.ID, CaseLogEntry{Kind: "created", Summary: "дело перенесено в новую модель: ключей " +
			fmt.Sprint(len(keys)) + ", внимание «просто знать»"}, nil)
		return err
	})
}

// trackerMirror says a case only mirrors a tracker task: the hub follows its status (dot_case_entities) or it names a
// task and nothing else — no conversation, no person, no notes of its own, no alarm.
func (s *Service) trackerMirror(ctx context.Context, it WatchItem, links []ItemLink) bool {
	var n int
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_case_entities WHERE item_id = ?`, it.ID).Scan(&n)
	for _, ln := range links {
		if ln.RefKind == RefThread || ln.RefKind == RefPerson || ln.RefKind == RefChat {
			return false
		}
	}
	if it.WakeAt > s.d.Now().UnixMilli() || len(factsOfNotes(it.Notes, s.d.Now())) > 0 {
		return false
	}
	return n > 0 || len(ExtractRefs(it.ExternalRef)) > 0
}

// factsOfNotes reads the dated lines of a case's notes («05.12 · решение: …») as facts of the agent; the description
// above them stays in the notes only.
func factsOfNotes(notes string, now time.Time) []CaseFact {
	var out []CaseFact
	for _, ln := range strings.Split(notes, "\n") {
		ln = strings.TrimSpace(ln)
		date, rest, ok := strings.Cut(ln, " · ")
		if !ok || len(date) != 5 {
			continue
		}
		kindRu, text, ok := strings.Cut(rest, ": ")
		if !ok || strings.TrimSpace(text) == "" {
			continue
		}
		at := now.UnixMilli()
		if t, err := time.ParseInLocation("02.01.2006", date+"."+fmt.Sprint(now.Year()), mskZone); err == nil {
			if t.After(now) {
				t = t.AddDate(-1, 0, 0)
			}
			at = t.UnixMilli()
		}
		out = append(out, CaseFact{Kind: layerKindOf(kindRu), Text: text, SourceKind: "agent", Confidence: 0.6, EstablishedAt: at})
	}
	return out
}

func layerKindOf(ru string) string {
	for _, k := range []string{"decision", "change", "risk", "blocker", "fact", "entity", "relation", "preference", "state"} {
		if layerKindRu(k) == strings.TrimSpace(ru) {
			return k
		}
	}
	return "fact"
}

// MergeCases moves everything of a case into another: keys, members, facts, marks, links, child items (watchers and
// expectations among them), the event links and the cards; the merged case keeps its id, gets merged_into and is
// archived, so every old link resolves to the receiver. One line of history in each case, with an undo that puts it
// all back.
func (s *Service) MergeCases(ctx context.Context, userID, fromID, intoID, why, actor string) error {
	fromID, intoID = strings.TrimSpace(fromID), strings.TrimSpace(intoID)
	if fromID == "" || intoID == "" || fromID == intoID {
		return fmt.Errorf("merge: two different cases needed")
	}
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		intoID = s.resolveMerged(ctx, q, intoID)
		if intoID == fromID {
			return fmt.Errorf("merge: %s already holds %s", fromID, intoID)
		}
		from, err := s.isCase(ctx, q, userID, fromID)
		if err != nil {
			return err
		}
		into, err := s.isCase(ctx, q, userID, intoID)
		if err != nil {
			return err
		}
		for _, it := range []WatchItem{from, into} {
			if err := s.ensureCaseState(ctx, q, it); err != nil {
				return err
			}
		}
		st, err := s.caseState(ctx, q, fromID)
		if err != nil {
			return err
		}
		if st.MergedInto != "" {
			return fmt.Errorf("merge: %s is merged already", fromID)
		}
		undo := &undoOp{}
		move := func(table, col, idCol, where string, args ...any) error {
			rows, err := q.Query(ctx, `SELECT `+idCol+` FROM `+table+` WHERE `+where, args...)
			if err != nil {
				return err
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
				if _, err := q.Exec(ctx, `UPDATE `+table+` SET `+col+` = ? WHERE `+idCol+` = ?`, intoID, id); err != nil {
					return err
				}
				undo.Restore = append(undo.Restore, undoRow{Table: table, ID: id, Set: map[string]any{col: fromID}})
			}
			return nil
		}
		// Keys and members the receiver has already stay where they are (unique per case).
		if err := move("dot_case_keys", "case_id", "id", `case_id = ? AND user_id = ? AND NOT EXISTS (SELECT 1 FROM dot_case_keys k2 WHERE k2.case_id = ? AND k2.kind = dot_case_keys.kind AND k2.value = dot_case_keys.value)`,
			fromID, userID, intoID); err != nil {
			return err
		}
		if err := move("dot_case_members", "case_id", "id", `case_id = ? AND user_id = ? AND NOT EXISTS (SELECT 1 FROM dot_case_members m2 WHERE m2.case_id = ? AND m2.person_ref = dot_case_members.person_ref)`,
			fromID, userID, intoID); err != nil {
			return err
		}
		if err := move("dot_case_events", "case_id", "id", `case_id = ? AND user_id = ? AND NOT EXISTS (SELECT 1 FROM dot_case_events e2 WHERE e2.case_id = ? AND e2.event_ref = dot_case_events.event_ref)`,
			fromID, userID, intoID); err != nil {
			return err
		}
		if err := move("dot_case_facts", "case_id", "id", `case_id = ? AND user_id = ?`, fromID, userID); err != nil {
			return err
		}
		// Deduplicate migrated live marks against the receiver's live marks:
		// marks matching by canonical key (or identical kind+label within ±2h) are folded instead of duplicated.
		intoMarks, err := s.caseMarks(ctx, q, intoID)
		if err != nil {
			return err
		}
		fromMarks, err := s.caseMarks(ctx, q, fromID)
		if err != nil {
			return err
		}
		for _, fm := range fromMarks {
			dup := false
			if fm.live() {
				fCanon := canonicalMarkLabel(fm.Label)
				for _, im := range intoMarks {
					if !im.live() {
						continue
					}
					if fm.EpisodeID != "" && im.EpisodeID != "" && fm.EpisodeID != im.EpisodeID {
						continue // never collapse two distinct explicit episodes during merge
					}
					if im.Key != "" && im.Key == fm.Key && sameTime(im, fm) {
						dup = true
						break
					}
					if im.Kind == fm.Kind && fCanon != "" && fCanon == canonicalMarkLabel(im.Label) &&
						fm.At > 0 && im.At > 0 && abs64(fm.At-im.At) <= int64(2*time.Hour/time.Millisecond) {
						dup = true
						break
					}
				}
			}
			if dup {
				if _, err := q.Exec(ctx, `UPDATE dot_case_marks SET status = ?, updated_at = ? WHERE id = ?`, MarkCancelled, store.Ms(s.d.Now()), fm.ID); err != nil {
					return err
				}
				undo.Restore = append(undo.Restore, undoRow{Table: "dot_case_marks", ID: fm.ID, Set: map[string]any{"status": fm.Status}})
				continue
			}
			if _, err := q.Exec(ctx, `UPDATE dot_case_marks SET case_id = ? WHERE id = ?`, intoID, fm.ID); err != nil {
				return err
			}
			undo.Restore = append(undo.Restore, undoRow{Table: "dot_case_marks", ID: fm.ID, Set: map[string]any{"case_id": fromID}})
		}
		if err := move("dot_item_links", "item_id", "id", `item_id = ? AND user_id = ?`, fromID, userID); err != nil {
			return err
		}
		if err := move("dot_watch_items", "parent_id", "id", `parent_id = ? AND user_id = ?`, fromID, userID); err != nil {
			return err
		}
		if err := move("dot_messages", "watch_item_id", "id", `watch_item_id = ? AND user_id = ?`, fromID, userID); err != nil {
			return err
		}
		for _, h := range caseMergeHooks {
			if err := h(ctx, q, userID, fromID, intoID); err != nil {
				return err
			}
		}
		archived := PhaseCancelled
		reason := "слито в " + intoID
		if _, err := q.Exec(ctx, `UPDATE dot_case_state SET merged_into = ?, phase = ?, close_reason = ?, version = version + 1, updated_at = ? WHERE case_id = ?`,
			intoID, archived, reason, store.Ms(s.d.Now()), fromID); err != nil {
			return err
		}
		undo.Restore = append(undo.Restore, undoRow{Table: "dot_case_state", ID: fromID, Set: map[string]any{"merged_into": "", "phase": st.Phase, "close_reason": st.CloseReason}})
		if _, err := q.Exec(ctx, `UPDATE dot_watch_items SET status = ?, wake_at = 0, updated_at = ? WHERE id = ?`, StatusArchived, store.Ms(s.d.Now()), fromID); err != nil {
			return err
		}
		undo.Restore = append(undo.Restore, undoRow{Table: "dot_watch_items", ID: fromID, Set: map[string]any{"status": from.Status, "wake_at": from.WakeAt}})
		if st.CardMessageID != "" {
			into, _ := s.caseState(ctx, q, intoID)
			if into.CardMessageID == "" {
				card := st.CardMessageID
				if u, err := s.patchCaseState(ctx, q, intoID, 0, casePatch{CardMessageID: &card}); err == nil {
					undo.Restore = append(undo.Restore, u)
				}
			}
		}
		if _, err := s.appendCaseLog(ctx, q, userID, intoID, CaseLogEntry{Actor: actor, Kind: "merge", Summary: "принято дело «" + from.Title + "» (" + fromID + ")",
			Why: why, Ref: fromID}, undo); err != nil {
			return err
		}
		_, err = s.appendCaseLog(ctx, q, userID, fromID, CaseLogEntry{Actor: actor, Kind: "merge", Summary: "слито в «" + into.Title + "» (" + intoID + ")",
			Why: why, Ref: intoID}, nil)
		return err
	})
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// caseMergeHooks move what other parts keep per case (the watchers of HRN-2043) inside the merge's transaction.
var caseMergeHooks []func(ctx context.Context, q store.Q, owner, fromID, intoID string) error

// MergeCandidate is a pair of cases that may be one.
type MergeCandidate struct {
	A, B   string
	Score  int
	Why    []string
	Sure   bool // a deterministic merge: no model needed
	TitleA string
	TitleB string
}

// mergeCandidates finds pairs of a person's open cases that share keys, people or rare words. A pair is sure when
// the cases share a strong key (task, order, link, entity) and their titles say the same, or their sets of strong keys
// are equal: then it merges without a model (precision first: a false merge is worse than a duplicate).
func mergeCandidates(cases []Case) []MergeCandidate {
	type info struct {
		strong map[string]bool
		thread map[string]bool
		people map[string]bool
		words  map[string]int
	}
	infos := make([]info, len(cases))
	df := map[string]int{}
	for i, c := range cases {
		in := info{strong: map[string]bool{}, thread: map[string]bool{}, people: map[string]bool{}, words: caseWords(c.Title)}
		for _, k := range c.Keys {
			switch k.Kind {
			case KeyIssue, KeyURL, KeyEntity, KeyOrder, KeyEmail:
				in.strong[k.Kind+":"+k.Value] = true
			case KeyThread:
				in.thread[k.Value] = true
			case KeyPerson:
				in.people[k.Value] = true
			}
		}
		for w := range in.words {
			df[w]++
		}
		infos[i] = in
	}
	var out []MergeCandidate
	for i := range cases {
		for j := i + 1; j < len(cases); j++ {
			a, b := infos[i], infos[j]
			mc := MergeCandidate{A: cases[i].ID, B: cases[j].ID, TitleA: cases[i].Title, TitleB: cases[j].Title}
			sharedStrong := 0
			for k := range a.strong {
				if b.strong[k] {
					sharedStrong++
					mc.Why = append(mc.Why, "общий ключ "+k)
				}
			}
			for k := range a.thread {
				if b.thread[k] {
					mc.Score++
					mc.Why = append(mc.Why, "общий разговор")
					break
				}
			}
			people := 0
			for k := range a.people {
				if b.people[k] {
					people++
				}
			}
			if people > 0 {
				mc.Score++
				mc.Why = append(mc.Why, fmt.Sprintf("общих людей %d", people))
			}
			rare := 0
			for w := range a.words {
				if b.words[w] > 0 && df[w] <= 3 && !caseDomainWords[w] {
					rare++
				}
			}
			if rare >= 2 {
				mc.Score += rare
				mc.Why = append(mc.Why, fmt.Sprintf("общих редких слов в названии %d", rare))
			}
			mc.Score += 3 * sharedStrong
			sameTitle := normTitle(cases[i].Title) == normTitle(cases[j].Title)
			sameKeys := len(a.strong) > 0 && len(a.strong) == len(b.strong) && sharedStrong == len(a.strong)
			// Precision first (≥0.99): one shared key is not enough — a demo and an export may name the same task.
			mc.Sure = sharedStrong > 0 && (sameTitle || (sameKeys && rare >= 2))
			if mc.Score >= 3 || mc.Sure {
				out = append(out, mc)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

func normTitle(t string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.Trim(t, " .!?«»\""))), " ")
}

// UpkeepReport says what an upkeep pass did.
type UpkeepReport struct {
	Merged     []string         `json:"merged,omitempty"`     // "from→into"
	Closed     []string         `json:"closed,omitempty"`     // case ids
	Doubtful   []MergeCandidate `json:"doubtful,omitempty"`   // left for the cheap model or the person
	Released   []string         `json:"released,omitempty"`   // watch items cancelled under closed cases
	TagSignals int              `json:"tagSignals,omitempty"` // settled card reaction signals ready for Sleep-Time Compute (HRN-2097)
}

// DailyCaseUpkeep merges sure duplicates, asks the cheap model about doubtful pairs, and closes cases whose result
// was given, for every person with open cases.
func (s *Service) DailyCaseUpkeep(ctx context.Context) (UpkeepReport, error) {
	var rep UpkeepReport
	users, err := s.caseUsers(ctx)
	if err != nil {
		return rep, err
	}
	for _, u := range users {
		cases, err := s.ListCases(ctx, u, false)
		if err != nil {
			continue
		}
		merged := map[string]bool{}
		for _, mc := range mergeCandidates(cases) {
			if merged[mc.A] || merged[mc.B] {
				continue
			}
			sure := mc.Sure
			if !sure && mc.Score >= 4 {
				sure = s.cheapSameCase(ctx, mc)
			}
			if !sure {
				rep.Doubtful = append(rep.Doubtful, mc)
				continue
			}
			from, into := mc.B, mc.A // the newer goes into the older: cases are listed newest first
			if err := s.MergeCases(ctx, u, from, into, "обслуживание: "+strings.Join(mc.Why, ", "), "maintenance"); err == nil {
				merged[from] = true
				rep.Merged = append(rep.Merged, from+"→"+into)
			}
		}
		for _, c := range cases {
			if merged[c.ID] {
				continue
			}
			if why := resultGiven(c, s.d.Now()); why != "" {
				// Ongoing tracks (sports, study, recurring ops) sleep as dormant instead of resolving.
				if c.State.Lifecycle == LifecycleOngoing {
					if c.State.Phase != PhaseDormant {
						s.noted(s.SetCasePhase(ctx, u, c.ID, PhaseDormant, "", "обслуживание: "+why, "maintenance", 0))
					}
					continue
				}
				if err := s.SetCasePhase(ctx, u, c.ID, PhaseResolved, why, "обслуживание: результат выдан", "maintenance", 0); err == nil {
					s.noted(s.setAttention(ctx, u, c.ID, AttnClosed, why, 0, "maintenance", ""))
					rep.Closed = append(rep.Closed, c.ID)
				}
			}
		}
		// Collect settled (>=60s debounced) card reaction signals for Sleep-Time Compute.
		if sigs, serr := s.PendingSleepTimeTagSignals(ctx, u, TagSignalDebounceSec); serr == nil && len(sigs) > 0 {
			rep.TagSignals += len(sigs)
			if s.d.Log != nil {
				s.d.Log.Info("dot upkeep: settled tag signals ready for sleep-time", "user", u, "count", len(sigs))
			}
		}
	}
	return rep, nil
}

// resultGiven says why a case is done although open: every mark is done or cancelled and nothing happened for a week
// after the last of them; or its card was acted on (draft sent) and a week passed with nothing new.
func resultGiven(c Case, now time.Time) string {
	if c.State.Attention == AttnWaitsMe {
		return ""
	}
	last := max(c.State.LastEventAt, c.State.UpdatedAt, c.UpdatedAt)
	quiet := now.UnixMilli()-last >= int64(caseResultQuiet/time.Millisecond)
	if !quiet || len(c.Marks) == 0 {
		return ""
	}
	for _, m := range c.Marks {
		if m.live() {
			return ""
		}
	}
	return "все отметки выполнены или отменены, неделю ничего нового"
}

// cheapSameCase asks the cheap model whether two cases are one situation; only a sure yes merges.
func (s *Service) cheapSameCase(ctx context.Context, mc MergeCandidate) bool {
	p, err := caseCheapAsk(ctx, s, `Ты решаешь, одна ли это ситуация. Ответь только числом p от 0 до 1. Разные задачи с похожими словами — разные ситуации. Не уверен — меньше 0.5.`,
		"Дело А: "+mc.TitleA+"\nДело Б: "+mc.TitleB+"\nОбщее: "+strings.Join(mc.Why, ", "))
	return err == nil && p >= 0.95
}

// WeeklyCaseUpkeep closes quiet cases with the reason written and cancels the watch items under closed cases.
func (s *Service) WeeklyCaseUpkeep(ctx context.Context) (UpkeepReport, error) {
	var rep UpkeepReport
	users, err := s.caseUsers(ctx)
	if err != nil {
		return rep, err
	}
	now := s.d.Now()
	for _, u := range users {
		cases, err := s.ListCases(ctx, u, false)
		if err != nil {
			continue
		}
		for _, c := range cases {
			// Protect ongoing and dormant tracks from weekly auto-close.
			if c.State.Lifecycle == LifecycleOngoing || c.State.Phase == PhaseDormant {
				continue
			}
			if c.State.Attention == AttnWaitsMe || c.Time.Next != nil {
				continue
			}
			last := max(c.State.LastEventAt, c.State.UpdatedAt, c.UpdatedAt, c.CreatedAt)
			if now.UnixMilli()-last < int64(caseQuietAfter/time.Millisecond) {
				continue
			}
			why := fmt.Sprintf("затихло: ни событий, ни отметок %d дн.", int(now.Sub(time.UnixMilli(last)).Hours()/24))
			if err := s.SetCasePhase(ctx, u, c.ID, PhaseResolved, "закрыто как затихшее", why, "maintenance", 0); err == nil {
				s.noted(s.setAttention(ctx, u, c.ID, AttnClosed, why, 0, "maintenance", ""))
				rep.Closed = append(rep.Closed, c.ID)
			}
		}
		released, err := s.releaseUnderClosed(ctx, u)
		if err == nil {
			rep.Released = append(rep.Released, released...)
		}
	}
	return rep, nil
}

// releaseUnderClosed cancels the active watch items (expectations, watchers, reminders) whose parent case is closed.
func (s *Service) releaseUnderClosed(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT w.id, w.parent_id FROM dot_watch_items w JOIN dot_watch_items p ON p.id = w.parent_id
		WHERE w.user_id = ? AND w.status IN (?, ?) AND p.status IN (?, ?)`, userID, StatusActive, StatusFired, StatusDone, StatusArchived)
	if err != nil {
		return nil, err
	}
	type pair struct{ id, parent string }
	var ps []pair
	for rows.Next() {
		var p pair
		if rows.Scan(&p.id, &p.parent) == nil {
			ps = append(ps, p)
		}
	}
	rows.Close()
	var out []string
	for _, p := range ps {
		st := StatusArchived
		if _, err := s.UpdateWatchItem(ctx, userID, p.id, WatchPatch{Status: &st}); err != nil {
			continue
		}
		s.noted(s.appendCaseLog(ctx, s.d.DB, userID, p.parent, CaseLogEntry{Actor: "maintenance", Kind: "edit", Summary: "снят висящий наблюдатель " + p.id,
			Why: "дело закрыто", Ref: p.id}, &undoOp{Restore: []undoRow{{Table: "dot_watch_items", ID: p.id, Set: map[string]any{"status": StatusActive}}}}))
		out = append(out, p.id)
	}
	return out, nil
}

func (s *Service) caseUsers(ctx context.Context) ([]string, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT DISTINCT user_id FROM dot_case_state WHERE phase NOT IN (?, ?) AND merged_into = '' LIMIT ?`,
		PhaseResolved, PhaseCancelled, maintenanceBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if rows.Scan(&u) == nil {
			out = append(out, u)
		}
	}
	return out, rows.Err()
}

// CaseQuestions are the open questions of the person's cases: at most one per case (Sergey, 06.12), the conflicts of
// sources of a case joined into it.
func (s *Service) CaseQuestions(ctx context.Context, userID string) ([]CaseQuestion, error) {
	cases, err := s.ListCases(ctx, userID, false)
	if err != nil {
		return nil, err
	}
	var out []CaseQuestion
	for _, c := range cases {
		if q, ok := caseQuestion(c); ok {
			out = append(out, q)
		}
	}
	return out, nil
}

// CaseQuestion is the one question of a case.
type CaseQuestion struct {
	CaseID string   `json:"caseId"`
	Title  string   `json:"title"`
	Text   string   `json:"text"`
	Facts  []string `json:"facts"` // ids of the disputed facts it settles
}

func caseQuestion(c Case) (CaseQuestion, bool) {
	byID := map[string]CaseFact{}
	for _, f := range c.Facts {
		byID[f.ID] = f
	}
	var parts, ids []string
	seen := map[string]bool{}
	for _, f := range c.Facts {
		if f.ReplacedBy != "" || f.DisputedWith == "" || seen[f.ID] {
			continue
		}
		o, ok := byID[f.DisputedWith]
		if !ok || o.ReplacedBy != "" {
			continue
		}
		seen[f.ID], seen[o.ID] = true, true
		ids = append(ids, o.ID, f.ID)
		parts = append(parts, fmt.Sprintf("«%s» (%s) или «%s» (%s)?", o.Text, sourceRu(o.SourceKind), f.Text, sourceRu(f.SourceKind)))
	}
	if len(parts) == 0 {
		return CaseQuestion{}, false
	}
	return CaseQuestion{CaseID: c.ID, Title: c.Title, Text: "По делу «" + c.Title + "» источники расходятся: " + strings.Join(parts, " "), Facts: ids}, true
}

func sourceRu(k string) string {
	switch k {
	case "event":
		return "из события"
	case "message":
		return "из твоего сообщения"
	case "document":
		return "из документа"
	case "meeting":
		return "со созвона"
	case "person":
		return "ты сказал"
	}
	return "по выводу Метиса"
}

// AnswerCaseQuestion settles a case's question with the person's word: the fact they chose stays (confidence 1), the
// others of its conflicts are replaced.
func (s *Service) AnswerCaseQuestion(ctx context.Context, userID, caseID, keepFactID, text string) error {
	c, err := s.GetCase(ctx, userID, caseID)
	if err != nil {
		return err
	}
	q, ok := caseQuestion(c)
	if !ok {
		return fmt.Errorf("у дела нет открытого вопроса")
	}
	now := store.Ms(s.d.Now())
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		db := tx.Q()
		undo := &undoOp{}
		for _, id := range q.Facts {
			if id == keepFactID {
				if _, err := db.Exec(ctx, `UPDATE dot_case_facts SET disputed_with = '', confidence = 1 WHERE id = ?`, id); err != nil {
					return err
				}
				continue
			}
			if _, err := db.Exec(ctx, `UPDATE dot_case_facts SET replaced_by = ?, replaced_at = ? WHERE id = ?`, firstNonEmpty(keepFactID, "answered"), now, id); err != nil {
				return err
			}
			undo.Restore = append(undo.Restore, undoRow{Table: "dot_case_facts", ID: id, Set: map[string]any{"replaced_by": "", "replaced_at": 0}})
		}
		if strings.TrimSpace(text) != "" {
			if _, err := s.addCaseFact(ctx, db, userID, caseID, CaseFact{Kind: "fact", Text: text, SourceKind: "person", CreatedBy: "person"}, ""); err != nil {
				return err
			}
		}
		_, err := s.appendCaseLog(ctx, db, userID, caseID, CaseLogEntry{Actor: "person", Kind: "answer", Summary: "ответ на вопрос дела: " + clip(firstNonEmpty(text, keepFactID), 300)}, undo)
		return err
	})
}

// MissedCases are the important cases whose attention ran out without an answer since a moment: the evening list
// «могло потеряться» (the roast of 06.12, D.6).
func (s *Service) MissedCases(ctx context.Context, userID string, since time.Time) ([]FocusItem, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT l.case_id, l.summary, l.at FROM dot_case_log l WHERE l.user_id = ? AND l.kind = ? AND l.at >= ? ORDER BY l.at`,
		userID, "missed", store.Ms(since))
	if err != nil {
		return nil, err
	}
	type row struct {
		id, summary string
		at          int64
	}
	var rs []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.id, &r.summary, &r.at) == nil {
			rs = append(rs, r)
		}
	}
	rows.Close()
	var out []FocusItem
	for _, r := range rs {
		c, err := s.GetCase(ctx, userID, r.id)
		if err != nil || c.State.Attention == AttnClosed {
			continue
		}
		out = append(out, FocusItem{CaseID: c.ID, Title: c.Title, Why: "ушло без ответа: " + r.summary, Importance: c.State.Importance,
			CardMessageID: c.State.CardMessageID, UpdatedAt: r.at})
	}
	return out, nil
}

var _ = json.Marshal
