package dot

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Receipts are bound to an owner and a live run at read time. A source name
// supplied in model output is not itself evidence. A failed or empty read,
// or a quote assembled from several hits, cannot authorize a memory write.
func verifiedReading(run WorkerRun, item dotreport.Item, registry []RunEvidence) string {
	return verifiedFor(run, "", item, registry)
}
func verifiedFor(run WorkerRun, subject string, item dotreport.Item, registry []RunEvidence) string {
	quote := strings.TrimSpace(item.Quote)
	if len([]rune(quote)) < 4 {
		return ""
	}
	for _, r := range registry {
		if r.UserID != run.UserID || r.RunID != run.ID || r.Status != "ok" || r.ID == "" || (item.EvidenceRef != "" && item.EvidenceRef != r.ID) {
			continue
		}
		var w hubproto.ReadWitness
		if json.Unmarshal([]byte(r.PayloadJSON), &w) != nil {
			continue
		}
		if r.SourceKind != "journal" {
			w.Anchor = ""
		}
		if w.ContainsFor(run.ID, subject, quote) {
			return r.ID
		}
	}
	return ""
}

func normalizeEvidence(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// A time or number in the source can describe a different action. Reject
// definite collisions. Unknown verbs remain subject to ordinary quote checks.
var factPredicates = []struct {
	role string
	rx   *regexp.Regexp
}{
	{"created", regexp.MustCompile(`оформ|созда|создан|регистр|подан[аоы]?\b|\b(created|filed|registered|placed)\b`)},
	{"sent", regexp.MustCompile(`отправ|выслан|отгру|передан|\b(sent|shipped|dispatched)\b`)},
	{"arrival", regexp.MustCompile(`достав|привез|привёз|получен|получил|прибыт|\b(deliver(y|ed)|received|arrival)\b`)},
	{"paid", regexp.MustCompile(`опла[тч]|плат[её]ж|\b(paid|payment)\b`)},
	{"refund", regexp.MustCompile(`возвра[тщ]|вернули|\b(refund(ed)?)\b`)},
	{"cancel", regexp.MustCompile(`отмен|аннулир|\bcancel(led|ed)?\b`)},
	{"depart", regexp.MustCompile(`вылет|отъезд|\b(departure|departed)\b`)},
	{"closed", regexp.MustCompile(`решен|решён|закры[тл]|исправ|\b(closed|resolved|fixed)\b`)},
}
var evidenceNegation = regexp.MustCompile(`(^|[\s,])(не|нет|not|never)[\s,]`)
var clauseBreaks = regexp.MustCompile(`[;!?,\n]|\.\s`)

func wrongPredicate(text, quote string) bool {
	text, quote = normalizeEvidence(text), normalizeEvidence(quote)
	if text == "" || strings.Contains(quote, text) && !evidenceNegation.MatchString(quote) {
		return false
	}
	// Compare within the clause that actually contains the value.
	for _, c := range clauseBreaks.Split(text, -1) {
		nums := reNumber.FindAllString(reIdentifier.ReplaceAllString(c, " "), -1)
		for _, n := range nums {
			competing, matched := false, false
			for _, q := range clauseBreaks.Split(quote, -1) {
				if !containsNumber(q, n) {
					continue
				}
				for _, role := range factPredicates {
					if !role.rx.MatchString(q) {
						continue
					}
					if role.rx.MatchString(c) {
						matched = true
					} else {
						competing = true
					}
				}
			}
			if competing && !matched {
				for _, role := range factPredicates {
					if role.rx.MatchString(c) {
						return true
					}
				}
			}
		}
		if !evidenceNegation.MatchString(c) {
			for _, role := range factPredicates {
				if !role.rx.MatchString(c) {
					continue
				}
				for _, q := range clauseBreaks.Split(quote, -1) {
					if role.rx.MatchString(q) && evidenceNegation.MatchString(q) {
						return true
					}
				}
			}
		}
	}
	return false
}
func containsNumber(s, n string) bool {
	for _, v := range reNumber.FindAllString(s, -1) {
		if v == n {
			return true
		}
	}
	return false
}

var explicitDay = regexp.MustCompile(`(?:^|[^0-9])([0-3]?[0-9])[./]([01]?[0-9])(?:[./][0-9]{2,4})?(?:$|[^0-9])`)
var messageInsteadOfRead = regexp.MustCompile(`^\[?-?[0-9]+:[0-9]+\]?$`)

func checkCaseItem(run WorkerRun, item dotreport.Item, evidence string, registry []RunEvidence, temporal bool) (proof, why string) {
	if run.TriggerKind != TriggerDelta {
		return "", uncheckedItem(item, evidence)
	}
	quote := normalizeEvidence(item.Quote)
	if quote == "" {
		return "", "нет цитаты из источника"
	}
	// A bad reference invalidates this write only. Other facts and the
	// outcome of the case must still receive their own independent checks.
	if messageInsteadOfRead.MatchString(strings.TrimSpace(item.EvidenceRef)) {
		return "", "цитата не подтверждена. В evidenceRef передан номер сообщения. Для подтверждения чтения нужен идентификатор хаба."
	}
	if !strings.Contains(normalizeEvidence(evidence), quote) || item.EvidenceRef != "" {
		proof = verifiedReading(run, item, registry)
		if proof == "" {
			return "", "цитата не подтверждена событием или успешным чтением запуска"
		}
	}
	checked := item
	checked.Source = "event"
	if temporal {
		if why := checkTemporalProof(run, checked); why != "" {
			return "", why
		}
		return proof, ""
	}
	why = uncheckedItem(checked, item.Quote)
	if why == "" || wrongPredicate(item.Text, item.Quote) {
		return proof, why
	}
	// A fact can mention a calendar day without creating a time mark.
	// Compare one unambiguous date in two spellings only after verifying
	// the original quote. Recheck all remaining values on the copies.
	anchor := runAnchor(run, time.Time{}).In(markZone(item.TZ))
	description, proposed := proofCalendar(checked.Text, anchor)
	quoteText, cited := proofCalendar(checked.Quote, anchor)
	if len(proposed) == 1 && len(cited) == 1 {
		for day := range proposed {
			if cited[day] {
				checked.Text, checked.Quote = description, quoteText
				return proof, uncheckedItem(checked, quoteText)
			}
		}
	}
	return proof, why
}

// The fact and the corresponding note must either both commit or neither.
// Never write a second note for a removal, a retry, or an unverified claim.
func (s *Service) saveCaseItem(ctx context.Context, run WorkerRun, id string, it dotreport.Item, f CaseFact, layer string, now time.Time, writeNote bool) error {
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		if _, err := s.isCase(ctx, q, run.UserID, id); err != nil {
			return err
		}
		if run.TriggerKind == TriggerDelta && run.SourceKind != SourceOwn {
			f.checkDatesAt = runAnchor(run, now).In(markZone(""))
		}
		factID, err := s.addCaseFact(ctx, q, run.UserID, id, f, run.ID)
		if err != nil {
			return err
		}
		if !writeNote || f.Status == FactRemoved || f.Status == FactDisputed || factID == "" {
			return nil
		}
		var notes, disputed string
		if err := q.QueryRow(ctx, `SELECT w.notes, f.disputed_with FROM dot_watch_items w JOIN dot_case_facts f ON f.case_id=w.id WHERE w.user_id=? AND w.id=? AND f.id=?`, run.UserID, id, factID).Scan(&notes, &disputed); err != nil {
			return err
		}
		if disputed != "" {
			return nil
		}
		line := layerLine(it, layer, now)
		_, body, _ := strings.Cut(line, ": ")
		if strings.Contains(notes, body) {
			return nil
		}
		updated := trimNotes(strings.TrimSpace(notes+"\n"+line), caseNotesMax)
		// Never trim an owner's undated preamble to accommodate generated notes.
		if len([]rune(notes)) >= caseNotesMax && !strings.Contains(notes, " · ") {
			return nil
		}
		res, err := q.Exec(ctx, `UPDATE dot_watch_items SET notes=?,updated_at=? WHERE user_id=? AND id=? AND notes=?`, updated, store.Ms(now), run.UserID, id, notes)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return ErrCaseChanged
		}
		return nil
	})
}

// A hint from a segment, sender or the reporter cannot name a second write
// target. Only already linked cases of this run and new creations are mutable.
func (s *Service) reportTargets(ctx context.Context, r WorkerRun) map[string]bool {
	if r.TriggerKind != TriggerDelta {
		return nil
	}
	out := map[string]bool{}
	if r.WatchItemID != "" {
		out[r.WatchItemID] = true
	}
	rows, err := s.d.DB.Query(ctx, `SELECT case_id FROM dot_case_events WHERE user_id=? AND run_id=? AND removed_at=0`, r.UserID, r.ID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && id != "" {
			out[id] = true
		}
	}
	return out
}
