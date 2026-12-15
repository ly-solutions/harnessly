package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

var (
	numberedMarkName = regexp.MustCompile(`(?:^|[ \t(«])(\p{Lu}{2,8}[ №#-]{0,3}[1-9]\d{0,7})`)
	markCode         = regexp.MustCompile(`^\p{L}{2,8}-?[1-9]\d{0,7}$`)
)

func numberedPrefix(text string, x []int) (string, bool) {
	if len(x) < 4 {
		return "", false
	}
	tail := text[x[3]:]
	if tail != "" && !strings.ContainsAny(tail[:1], " \t:,;)") {
		return "", false
	}
	return canonicalMarkLabel(text[x[2]:x[3]]), true
}

// A numbered task can be named before the clause containing its date.
// Only its exact identifier, also used as the key, may stand outside the
// quote. Never use another message, a second date or a bare number.
func (s *Service) confirmMarkIdentifier(ctx context.Context, r WorkerRun, it dotreport.Item) (dotreport.Item, bool) {
	var ev BusDeltaContext
	if json.Unmarshal([]byte(r.PromptContext), &ev) != nil || ev.EventID == "" || len(ev.Batch) != 0 {
		return it, false
	}
	body := s.eventText(ctx, r.UserID, ev.EventID)
	if body == "" {
		// Avoid combining titles, summaries and the actual message into one
		// source. A summary can also be a duplicate of the body.
		body = firstNonEmpty(ev.Facts["text"], ev.Facts["body"], ev.Facts["message"], ev.Summary)
	}
	quote := normalizeEvidence(it.Quote)
	if quote == "" || len([]rune(body)) > 400 || !strings.Contains(normalizeEvidence(body), quote) {
		return it, false
	}
	anchor := runAnchor(r, time.Time{}).In(markZone(it.TZ))
	_, all := proofCalendar(body, anchor)
	_, cited := proofCalendar(quote, anchor)
	_, proposed := proofCalendar(firstNonEmpty(it.When, it.Due), anchor)
	if len(all) != 1 || len(cited) != 1 || len(proposed) != 1 {
		return it, false
	}
	for day := range proposed {
		if !all[day] || !cited[day] {
			return it, false
		}
	}
	key := canonicalMarkLabel(it.Key)
	if !markCode.MatchString(it.Key) {
		return it, false
	}
	matches := numberedMarkName.FindAllStringSubmatchIndex(body, 2)
	if len(matches) != 1 {
		return it, false
	}
	if k, ok := numberedPrefix(body, matches[0]); !ok || k != key {
		return it, false
	}
	trim := func(v string) string {
		x := numberedMarkName.FindStringSubmatchIndex(v)
		if k, ok := numberedPrefix(v, x); ok && x[2] == 0 && k == key {
			return v[x[3]:]
		}
		return v
	}
	text, label := trim(it.Text), trim(it.Label)
	if text == it.Text && label == it.Label {
		return it, false
	}
	it.Text, it.Label = text, label
	return it, true
}

// These expressions operate on a comparison copy after checking the
// original quote. Keep the two dates separate even when the month is
// spelled only once. Never infer a different month from a descending pair.
const pairDay = `([0-3]?\d)(?:-?(?:го|е)|st|nd|rd|th)?`
const pairSeparator = `(или|or|по|to|на|[-–—/])`

var (
	possibleDays   = regexp.MustCompile(`(\d\d\.\d\d\.\d{4}) (?:или|or) (\d\d\.\d\d\.\d{4})`)
	monthFirstPair = regexp.MustCompile(`\b(` + proofMonth + `) ` + pairDay + ` *(or|to|[-–—]) *` + pairDay + `\b(?:,? ([12]\d{3}))?`)
	monthLastPair  = regexp.MustCompile(`(^|[ (,:])((?:с |from )?)` + pairDay + ` *` + pairSeparator + ` *` + pairDay + `( ` + proofMonth + `(?: [12]\d{3})?|\.\d\d(?:\.(?:[12]\d{3}|\d\d))?)(?:$|[ ,!?:;).])`)
	ordinalDate    = regexp.MustCompile(`(^|[ (,:])` + pairDay + ` (` + proofMonth + `)`)
	ordinalInMonth = regexp.MustCompile(`(^| )(до|на|к|по|вместо|было) ([0-3]?\d)-?(?:го|е)($|[ .,!?:;)])`)
	fullDayPair    = regexp.MustCompile(`^(?:с |from )?(\d\d\.\d\d\.\d{4}) (?:или|or|по|to|[-–—/]) (\d\d\.\d\d\.\d{4})$`)
	spelledClock   = regexp.MustCompile(`(^| )(в|до|к|at) ((?:[01]?\d|2[0-3]))\.((?:1[3-9]|[2-5]\d))($|[ ,.!?;)])`)
)

func calendarExpressions(s string, anchor time.Time) string {
	if !strings.ContainsAny(s, "0123456789") {
		return s
	}
	s = monthFirstPair.ReplaceAllString(s, "$2 $3 $4 $1 $5")
	s = monthLastPair.ReplaceAllStringFunc(s, func(raw string) string {
		m := monthLastPair.FindStringSubmatchIndex(raw)
		get := func(i int) string { return raw[m[i*2]:m[i*2+1]] }
		if get(4) == "на" && get(2) != "с " {
			return raw
		}
		a, b := calendarDay(get(3)+get(6), anchor), calendarDay(get(5)+get(6), anchor)
		if a == "" || b == "" {
			return raw
		}
		return get(1) + get(2) + a + " " + get(4) + " " + b + raw[m[13]:]
	})
	s = ordinalDate.ReplaceAllString(s, "$1$2 $3")
	if !anchor.IsZero() {
		s = ordinalInMonth.ReplaceAllStringFunc(s, func(raw string) string {
			m := ordinalInMonth.FindStringSubmatch(raw)
			day, _ := strconv.Atoi(m[3])
			if day < anchor.Day() || day > time.Date(anchor.Year(), anchor.Month()+1, 0, 0, 0, 0, 0, anchor.Location()).Day() {
				return raw
			}
			return m[1] + m[2] + " " + fmt.Sprintf("%02d.%02d.%04d", day, anchor.Month(), anchor.Year()) + m[4]
		})
	}
	if loc := spelledClock.FindStringSubmatchIndex(s); loc != nil && !moneyOrQuantity.MatchString(s[loc[9]:]) {
		s = spelledClock.ReplaceAllString(s, "$1$2 $3:$4$5")
	}
	return strings.TrimSpace(s)
}

func pairedWindow(raw string, anchor time.Time) (When, bool, error) {
	m := fullDayPair.FindStringSubmatch(calendarExpressions(raw, anchor))
	if m == nil {
		return When{}, false, nil
	}
	first, err := time.ParseInLocation("02.01.2006", m[1], anchor.Location())
	last, err2 := time.ParseInLocation("02.01.2006", m[2], anchor.Location())
	if err != nil || err2 != nil || last.Before(first) {
		return When{}, true, fmt.Errorf("неверный диапазон дат %q", raw)
	}
	return When{At: first.UnixMilli(), End: last.AddDate(0, 0, 1).Add(-time.Minute).UnixMilli(), Precision: PrecDay, Fuzzy: true}, true, nil
}
