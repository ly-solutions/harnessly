package dot

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

// Match complete calendar tokens only. A number in a price, ticket, phone
// number or version is not evidence for a day with that number. Keep dates
// as a single number for the existing number and predicate checks.
const proofMonth = `(?:янв(?:аря|арь)?|фев(?:раля|раль)?|мар(?:та|т)?|апр(?:еля|ель)?|ма[яй]|июн[яь]?|июл[яь]?|авг(?:уста|уст)?|сен(?:тября|тябрь)?|окт(?:ября|ябрь)?|ноя(?:бря|брь)?|дек(?:абря|абрь)?|jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:tember|t)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)`

var proofDate = regexp.MustCompile(`\b(?:[12]\d{3}-\d\d-\d\d|\d{1,2}[./]\d\d(?:[./](?:[12]\d{3}|\d\d))?|\d{1,2} ` + proofMonth + `(?: [12]\d{3})?|` + proofMonth + ` \d{1,2}(?:,? [12]\d{3})?)`)
var moneyOrQuantity = regexp.MustCompile(`^\s*(?:[$€₽£%]|руб(?:\.|л| |$)|usd\b|eur\b|rub\b|(?:шт|кг)(?:\.| |$))`)
var nonCalendarPrefix = regexp.MustCompile(`(?:^|\s)(?:релиз|версия|сборка|release|version|build|цена|стоимость|сумма|курс|price|amount|rate)[:=]? $`)

func calendarDay(raw string, anchor time.Time) string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '-' || r == '.' || r == '/' || r == ',' || r == ' '
	})
	if len(parts) < 2 || len(parts) > 3 {
		return ""
	}
	if len(parts) == 3 && len(parts[0]) == 4 && isDigits(parts[0]) {
		parts[0], parts[2] = parts[2], parts[0]
	} else if !isDigits(parts[0]) {
		parts[0], parts[1] = parts[1], parts[0]
	}
	d, _ := strconv.Atoi(parts[0])
	mo, ok := monthOf(parts[1])
	if !ok {
		m, _ := strconv.Atoi(parts[1])
		mo = time.Month(m)
	}
	if mo < 1 || mo > 12 || d < 1 || d > 31 {
		return ""
	}
	year := ""
	if len(parts) == 3 {
		year = parts[2]
	} else if anchor.IsZero() {
		return ""
	}
	day := dateAhead(anchor, d, mo, year, anchor.Location())
	if day.Month() != mo || day.Day() != d {
		return ""
	}
	return day.Format("02.01.2006")
}

func proofCalendar(raw string, anchor time.Time) (string, map[string]bool) {
	s := calendarExpressions(normalizeEvidence(raw), anchor)
	var out strings.Builder
	days := map[string]bool{}
	start := 0
	for _, span := range proofDate.FindAllStringIndex(s, -1) {
		i, j := span[0], span[1]
		before, _ := utf8.DecodeLastRuneInString(s[:i])
		after, _ := utf8.DecodeRuneInString(s[j:])
		isoClock := j-i == 10 && s[i+4] == '-' && after == 't' && j+3 < len(s) && s[j+3] == ':'
		if unicode.IsLetter(before) || strings.ContainsRune("@#$€₽£", before) ||
			(unicode.IsLetter(after) && !isoClock) || unicode.IsDigit(after) || after == '_' ||
			moneyOrQuantity.MatchString(s[j:]) ||
			(strings.Contains(s[i:j], ".") && nonCalendarPrefix.MatchString(s[max(0, i-26):i])) ||
			(i >= 2 && before == '.' && isDigits(s[i-2:i-1])) ||
			(j+1 < len(s) && after == '.' && isDigits(s[j+1:j+2])) {
			continue
		}
		day := calendarDay(s[i:j], anchor)
		if day == "" {
			continue
		}
		days[day] = true
		out.WriteString(s[start:i])
		out.WriteString(day)
		start = j
		if isoClock {
			// Keep the clock separate. Otherwise the identifier filter
			// could drop the end of "17.12.2026T09:00" as a token.
			out.WriteByte(' ')
			start++
		}
	}
	if start == 0 {
		return s, days
	}
	out.WriteString(s[start:])
	return out.String(), days
}

// The literal quote has already been checked against the event or the
// receipt. Only compare equivalent dates in a copy used for validation.
// The source, the persisted quote and the proposed schedule stay unchanged.
func checkTemporalProof(run WorkerRun, item dotreport.Item) string {
	anchor := runAnchor(run, time.Time{}).In(markZone(item.TZ))
	quoted, days := proofCalendar(item.Quote, anchor)
	text := strings.TrimSpace(item.Text + " " + item.Label)
	// Each field is a complete expression. Joining them first can
	// manufacture a date across two fields or consume a range delimiter.
	description, _ := proofCalendar(item.Text, anchor)
	label, _ := proofCalendar(item.Label, anchor)
	display := strings.TrimSpace(description + " " + label)
	when := firstNonEmpty(item.When, item.Due)
	schedule, written := proofCalendar(when+" "+item.End, anchor)
	if len(days) > 1 && len(written) == 1 {
		for _, pair := range possibleDays.FindAllStringSubmatch(quoted, -1) {
			if written[pair[1]] || written[pair[2]] {
				return "в источнике несколько возможных дат, нужно окно или уточнение"
			}
		}
	}
	if len(days) > 0 {
		for date := range written {
			if !days[date] {
				return "дата не найдена в подтверждённой цитате"
			}
		}
	}
	// Preserve the guard on short dotted dates (including a single digit
	// month) that are ambiguous outside a structured time field.
	for _, stamp := range explicitDay.FindAllStringSubmatch(calendarExpressions(normalizeEvidence(item.When+" "+item.End), anchor), -1) {
		if day := calendarDay(stamp[1]+"."+stamp[2], anchor); day != "" && days[day] {
			continue
		}
		if !sameDayInQuote(stamp, item.Quote) {
			return "дата не найдена в подтверждённой цитате"
		}
	}
	if wrongPredicate(text+" "+item.When+" "+item.Due, item.Quote) || wrongPredicate(display+" "+schedule, quoted) {
		return "дата относится к другому действию"
	}
	item.Text, item.Quote = display, quoted
	return uncheckedItem(item, quoted)
}

func sameDayInQuote(stamp []string, quote string) bool {
	for _, original := range explicitDay.FindAllStringSubmatch(quote, -1) {
		if strings.TrimLeft(original[1], "0") == strings.TrimLeft(stamp[1], "0") &&
			strings.TrimLeft(original[2], "0") == strings.TrimLeft(stamp[2], "0") {
			return true
		}
	}
	return false
}

var versionedEvent = regexp.MustCompile(`^(?:релиз|версия|сборка|release|version|build) v?\d+(?:\.\d+){1,3}$`)

// On an explicit reschedule, the existing name of the event is already
// known. "Move to 17 Dec" need not repeat the version in "Release 3.2".
// Exempt only this literal prefix, never the number elsewhere in a claim.
func (s *Service) checkTemporalItem(ctx context.Context, run WorkerRun, it dotreport.Item, evidence string, registry []RunEvidence, targets map[string]bool) (string, string) {
	proof, why := checkCaseItem(run, it, evidence, registry, true)
	if why == "" || run.TriggerKind != TriggerDelta || (it.Kind != MarkEvent && it.Kind != MarkWindow && it.Kind != MarkDeadline) || it.EndedMark() || !targets[it.Case] {
		return proof, why
	}
	if it.Supersedes == "" && it.Kind == MarkDeadline && it.EvidenceRef == "" && it.Key != "" {
		if named, ok := s.confirmMarkIdentifier(ctx, run, it); ok {
			return checkCaseItem(run, named, evidence, registry, true)
		}
	}
	if !strings.HasPrefix(it.Supersedes, "mk_") {
		return proof, why
	}
	m, err := s.getMark(ctx, s.d.DB, run.UserID, it.Supersedes)
	if err != nil || m.CaseID != it.Case || !m.live() || m.Kind != MarkEvent {
		return proof, why
	}
	label := normalizeEvidence(m.Label)
	if !versionedEvent.MatchString(label) {
		return proof, why
	}
	anchor := runAnchor(run, time.Time{}).In(markZone(it.TZ))
	_, quoted := proofCalendar(it.Quote, anchor)
	_, proposed := proofCalendar(firstNonEmpty(it.When, it.Due), anchor)
	if len(quoted) == 0 || len(proposed) != 1 {
		return proof, why
	}
	trimName := func(value string) string {
		rest, found := strings.CutPrefix(normalizeEvidence(value), label)
		if found && (rest == "" || strings.ContainsAny(rest[:1], " ,:;")) {
			return rest
		}
		return value
	}
	it.Label, it.Text = trimName(it.Label), trimName(it.Text)
	return checkCaseItem(run, it, evidence, registry, true)
}

var errConflictingDate = errors.New("новый срок противоречит действующему, в цитате нет подтверждения переноса")

// A date in a newer message can be an inconsistent recollection. A model's
// "supersedes" flag or explanation alone does not establish a change.
var (
	datedCorrection = regexp.MustCompile(`(\d{2}\.\d{2}\.\d{4})\s*,?\s+[(]?(?:вместо|было|ранее|а не|не|was|instead of|not)\s+(\d{2}\.\d{2}\.\d{4})(?:[)]|[.,]|$)`)
	changeClause    = regexp.MustCompile(`[;!\n]|\.\s`)
	possibleChange  = regexp.MustCompile(`\?|(?:^|\s)(?:если|возможно|наверное|может|не|нет|неподтверждён|if|maybe|not|never|might|could|would)(?:[\s,.:]|$)`)
	changedDate     = regexp.MustCompile(`(?:^|[\s:,(])(?:перенесли|перенес[её]н[аоы]?|переносим|сдвинули|сдвинут[аоы]?|сдвигаем|сдвигается|передвинули|продлили|продл[её]н[аоы]?|измен[её]н[аоы]?|срок теперь|новый срок|новый дедлайн|теперь: [^.,!?]{1,48} до|moved|rescheduled|postponed|extended|new deadline)(?:[\s,:.]|$)`)
)

func confirmsDateChange(quote string, anchor time.Time, day string) bool {
	for _, line := range changeClause.Split(strings.ToLower(quote), -1) {
		normalized, days := proofCalendar(line, anchor)
		if len(days) == 2 {
			// A correction can negate the old date without negating the
			// change. Still reject a question or uncertainty elsewhere.
			if pair := datedCorrection.FindStringSubmatch(normalized); pair != nil {
				remaining := strings.Replace(normalized, pair[0], " ", 1)
				if pair[1] == day && days[day] && !possibleChange.MatchString(remaining) {
					return true
				}
				continue
			}
		}
		if possibleChange.MatchString(line) {
			continue
		}
		if !days[day] {
			continue
		}
		if len(days) == 1 {
			if changedDate.MatchString(normalized) {
				return true
			}
			continue
		}
		// In a dated pair use the new side of the change, never the old one.
		for _, separator := range []string{"→", "->", " на ", " to ", " вместо ", " instead of ", " (was ", " (было "} {
			left, right, ok := strings.Cut(normalized, separator)
			if !ok {
				continue
			}
			if separator != "→" && separator != "->" && !changedDate.MatchString(normalized) {
				continue
			}
			if separator == " вместо " || separator == " instead of " || strings.Contains(separator, "(") {
				left, right = right, left
			}
			_, from := proofCalendar(left, anchor)
			_, to := proofCalendar(right, anchor)
			if len(from) == 1 && len(to) == 1 && to[day] {
				return true
			}
		}
	}
	return false
}

func conflictsWithDeadline(old, next CaseMark) bool {
	if !next.protectDeadline || old.Kind != MarkDeadline || old.At <= 0 {
		return false
	}
	zone := markZone(old.TZ)
	return time.UnixMilli(old.At).In(zone).Format(time.DateOnly) != time.UnixMilli(next.At).In(zone).Format(time.DateOnly)
}

func conflictingFactDates(old, next CaseFact) bool {
	if next.checkDatesAt.IsZero() || next.Status != FactSupersede {
		return false
	}
	_, current := proofCalendar(old.Text, next.checkDatesAt)
	_, proposed := proofCalendar(next.Text, next.checkDatesAt)
	if len(current) == 0 || len(proposed) == 0 {
		return false
	}
	for day := range proposed {
		if !current[day] && !confirmsDateChange(next.Quote, next.checkDatesAt, day) {
			return true
		}
	}
	return false
}
