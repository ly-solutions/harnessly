package dot

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Dates of marks are computed by the hub, not by the model (the roast of 06.12, D.4): the model gives what was said
// as a structure — «завтра 20:00», «next_week», «early january», «wed 20:00», «in 2d» — and the anchor is the moment
// of the message in the person's zone. «Завтра» in a message that came at 02:30 MSK is the next Moscow day, whatever
// UTC says; «на следующей неделе» is a fuzzy window of that week, never a deadline (no false precision).

// When is what ResolveWhen found.
type When struct {
	At        int64
	End       int64
	Precision string
	Fuzzy     bool // a window, not a moment
}

var (
	reClock    = regexp.MustCompile(`(\d{1,2})[:.](\d{2})(?:\s*[-–]\s*(\d{1,2})[:.](\d{2}))?`)
	reIn       = regexp.MustCompile(`^(?:in|через)\s+(\d+)\s*(d|h|w|m|дн|день|дня|дней|час|часа|часов|ч|недел\S*|нед|мин\S*)`)
	reISO      = regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})`)
	reDotDate  = regexp.MustCompile(`\b(\d{1,2})\.(\d{1,2})(?:\.(\d{2,4}))?\b`)
	reDayMonth = regexp.MustCompile(`\b(\d{1,2})\s+([a-zа-яё]+)`)
	// A single named month applies to both ends of this interval.
	reMonthRange = regexp.MustCompile(`^(?:с )?([0-9]{1,2})(?: по | *[-–—] *)([0-9]{1,2}) (января|февраля|марта|апреля|мая|июня|июля|августа|сентября|октября|ноября|декабря)(?: ([1-9][0-9]{3}))?$`)
)

var weekdayWords = map[string]time.Weekday{
	"mon": time.Monday, "monday": time.Monday, "пн": time.Monday, "понедельник": time.Monday, "понедельникам": time.Monday,
	"tue": time.Tuesday, "tuesday": time.Tuesday, "вт": time.Tuesday, "вторник": time.Tuesday, "вторникам": time.Tuesday,
	"wed": time.Wednesday, "wednesday": time.Wednesday, "ср": time.Wednesday, "среда": time.Wednesday, "среду": time.Wednesday, "средам": time.Wednesday,
	"thu": time.Thursday, "thursday": time.Thursday, "чт": time.Thursday, "четверг": time.Thursday, "четвергам": time.Thursday,
	"fri": time.Friday, "friday": time.Friday, "пт": time.Friday, "пятница": time.Friday, "пятницу": time.Friday, "пятницам": time.Friday,
	"sat": time.Saturday, "saturday": time.Saturday, "сб": time.Saturday, "суббота": time.Saturday, "субботу": time.Saturday, "субботам": time.Saturday,
	"sun": time.Sunday, "sunday": time.Sunday, "вс": time.Sunday, "воскресенье": time.Sunday, "воскресеньям": time.Sunday,
}

// monthOf reads a month name in English or Russian, in any case form («января», «январе», «jan»).
func monthOf(w string) (time.Month, bool) {
	w = strings.ToLower(w)
	stems := []string{"янв", "фев", "мар", "апр", "ма", "июн", "июл", "авг", "сен", "окт", "ноя", "дек"}
	en := []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	for i := range en {
		if strings.HasPrefix(w, en[i]) {
			return time.Month(i + 1), true
		}
	}
	for i, st := range stems {
		if st == "ма" {
			if strings.HasPrefix(w, "мая") || strings.HasPrefix(w, "май") || strings.HasPrefix(w, "мае") {
				return time.May, true
			}
			continue
		}
		if strings.HasPrefix(w, st) {
			return time.Month(i + 1), true
		}
	}
	return 0, false
}

// ResolveWhen computes the time of what was said relative to anchor (the message's moment) in tz.
func ResolveWhen(raw string, anchor time.Time, tz string) (When, error) {
	loc := markZone(tz)
	a := anchor.In(loc)
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return When{}, fmt.Errorf("пустое время")
	}
	if w, matched, err := pairedWindow(s, a); matched {
		return w, err
	}
	if m := reMonthRange.FindStringSubmatch(s); m != nil {
		first, _ := strconv.Atoi(m[1])
		last, _ := strconv.Atoi(m[2])
		month, _ := monthOf(m[3])
		end := dateAhead(a, last, month, m[4], loc)
		if first < 1 || last < first || end.Month() != month || end.Day() != last {
			return When{}, fmt.Errorf("неверный диапазон дат %q", raw)
		}
		start := time.Date(end.Year(), month, first, 0, 0, 0, 0, loc)
		return When{At: start.UnixMilli(), End: end.AddDate(0, 0, 1).Add(-time.Minute).UnixMilli(), Precision: PrecDay, Fuzzy: true}, nil
	}
	day := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, loc)
	}
	// The clock of the phrase: «20:00», «20:00–22:00»; «вечером», «утром».
	h, mi, eh, emi := -1, 0, -1, 0
	if m := pickClock(s); m != nil {
		h, _ = strconv.Atoi(m[1])
		mi, _ = strconv.Atoi(m[2])
		if m[3] != "" {
			eh, _ = strconv.Atoi(m[3])
			emi, _ = strconv.Atoi(m[4])
		}
		s = strings.TrimSpace(strings.Replace(s, m[0], " ", 1))
		if h > 23 || mi > 59 {
			return When{}, fmt.Errorf("время %q", m[0])
		}
	}
	prec := PrecMinute
	switch {
	case strings.Contains(s, "утр") || strings.Contains(s, "morning"):
		if h < 0 {
			h, prec = 9, PrecHour
		}
	case strings.Contains(s, "вечер") || strings.Contains(s, "evening") || strings.Contains(s, "tonight"):
		if h < 0 {
			h, prec = 19, PrecHour
		}
	case strings.Contains(s, "днём") || strings.Contains(s, "днем") || strings.Contains(s, "afternoon"):
		if h < 0 {
			h, prec = 14, PrecHour
		}
	}
	at := func(d time.Time) When {
		if h < 0 {
			return When{At: d.UnixMilli(), End: d.AddDate(0, 0, 1).Add(-time.Minute).UnixMilli(), Precision: PrecDay}
		}
		w := When{At: time.Date(d.Year(), d.Month(), d.Day(), h, mi, 0, 0, loc).UnixMilli(), Precision: prec}
		if eh >= 0 {
			w.End = time.Date(d.Year(), d.Month(), d.Day(), eh, emi, 0, 0, loc).UnixMilli()
		}
		return w
	}
	window := func(from, to time.Time, p string) When {
		return When{At: from.UnixMilli(), End: to.UnixMilli(), Precision: p, Fuzzy: true}
	}
	// Relative: «через 2 дня», «in 3h»; «через неделю», «in a week» are one of it.
	for _, one := range []string{"через неделю", "in a week", "через день", "in a day", "через час", "in an hour", "через месяц", "in a month"} {
		if strings.HasPrefix(s, one) {
			unit := strings.Fields(one)[len(strings.Fields(one))-1]
			switch unit {
			case "неделю", "week":
				s = "через 1 недел" + strings.TrimPrefix(s, one)
			case "день", "day":
				s = "через 1 день" + strings.TrimPrefix(s, one)
			case "час", "hour":
				s = "через 1 час" + strings.TrimPrefix(s, one)
			case "месяц", "month":
				from := time.Date(a.Year(), a.Month()+1, 1, 0, 0, 0, 0, loc)
				return window(from.AddDate(0, 0, a.Day()-4), from.AddDate(0, 0, a.Day()+2).Add(-time.Minute), PrecWeek), nil
			}
			break
		}
	}
	if m := reIn.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		u := m[2]
		switch {
		case u == "h" || strings.HasPrefix(u, "час") || u == "ч":
			return When{At: anchor.Add(time.Duration(n) * time.Hour).UnixMilli(), Precision: PrecHour}, nil
		case u == "m" || strings.HasPrefix(u, "мин"):
			return When{At: anchor.Add(time.Duration(n) * time.Minute).UnixMilli(), Precision: PrecMinute}, nil
		case u == "w" || strings.HasPrefix(u, "нед"):
			from := day(a).AddDate(0, 0, 7*n)
			return window(from.AddDate(0, 0, -1), from.AddDate(0, 0, 2).Add(-time.Minute), PrecDay), nil
		default:
			return at(day(a).AddDate(0, 0, n)), nil
		}
	}
	words := strings.Fields(s)
	has := func(xs ...string) bool {
		for _, x := range xs {
			for _, w := range words {
				if w == x || strings.HasPrefix(w, x) {
					return true
				}
			}
		}
		return false
	}
	switch {
	case has("послезавтра") || s == "day after tomorrow":
		return at(day(a).AddDate(0, 0, 2)), nil
	case has("завтра", "tomorrow"):
		return at(day(a).AddDate(0, 0, 1)), nil
	case has("сегодня", "today", "tonight"):
		return at(day(a)), nil
	}
	weekStart := day(a).AddDate(0, 0, -((int(a.Weekday()) + 6) % 7))
	switch {
	case (has("next", "следующ", "след") && has("week", "недел")) || s == "next week":
		from := weekStart.AddDate(0, 0, 7)
		return window(from, from.AddDate(0, 0, 7).Add(-time.Minute), PrecWeek), nil
	case has("this", "эт") && has("week", "недел"):
		return window(day(a), weekStart.AddDate(0, 0, 7).Add(-time.Minute), PrecWeek), nil
	case (has("next", "следующ", "след") && has("month", "месяц")):
		from := time.Date(a.Year(), a.Month()+1, 1, 0, 0, 0, 0, loc)
		return window(from, from.AddDate(0, 1, 0).Add(-time.Minute), PrecMonth), nil
	case has("weekend", "выходн"):
		sat := weekStart.AddDate(0, 0, 5)
		if !a.Before(weekStart.AddDate(0, 0, 7)) || a.After(sat.AddDate(0, 0, 2)) {
			sat = sat.AddDate(0, 0, 7)
		}
		return window(sat, sat.AddDate(0, 0, 2).Add(-time.Minute), PrecDay), nil
	}
	// A weekday: the next one from the anchor (today's only when its time is still ahead); «next wed» skips this week's.
	for _, w := range words {
		wd, ok := weekdayWords[strings.Trim(w, ".,")]
		if !ok {
			continue
		}
		d := day(a)
		for d.Weekday() != wd {
			d = d.AddDate(0, 0, 1)
		}
		if d.Equal(day(a)) && (h < 0 || time.Date(d.Year(), d.Month(), d.Day(), h, mi, 0, 0, loc).Before(a)) {
			d = d.AddDate(0, 0, 7)
		}
		if has("next", "следующ") && d.Sub(day(a)) < 7*24*time.Hour && d.Before(weekStart.AddDate(0, 0, 7)) {
			d = d.AddDate(0, 0, 7)
		}
		return at(d), nil
	}
	// A part of a month: «в начале января», «early january», «mid feb», «в конце месяца».
	for i, w := range words {
		mo, ok := monthOf(w)
		if !ok || (i > 0 && isDigits(words[i-1])) {
			continue
		}
		y := a.Year()
		if mo < a.Month() || (mo == a.Month() && has("next", "следующ")) {
			y++
		}
		from := time.Date(y, mo, 1, 0, 0, 0, 0, loc)
		end := from.AddDate(0, 1, 0).Add(-time.Minute)
		switch {
		case has("early", "начал", "beginning"):
			return window(from, from.AddDate(0, 0, 10).Add(-time.Minute), PrecWeek), nil
		case has("mid", "середин"):
			return window(from.AddDate(0, 0, 10), from.AddDate(0, 0, 20).Add(-time.Minute), PrecWeek), nil
		case has("late", "end", "конц", "конец"):
			return window(from.AddDate(0, 0, 20), end, PrecWeek), nil
		}
		return window(from, end, PrecMonth), nil
	}
	if has("конц", "конец", "end") && has("месяц", "month") {
		from := time.Date(a.Year(), a.Month(), 1, 0, 0, 0, 0, loc)
		return window(from.AddDate(0, 0, 20), from.AddDate(0, 1, 0).Add(-time.Minute), PrecWeek), nil
	}
	// A date: 2027-01-09, 09.01, 09.01.2027, «9 января».
	if m := reISO.FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		return at(time.Date(y, time.Month(mo), d, 0, 0, 0, 0, loc)), nil
	}
	if m := reDotDate.FindStringSubmatch(s); m != nil {
		d, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if mo >= 1 && mo <= 12 && d >= 1 && d <= 31 {
			return at(dateAhead(a, d, time.Month(mo), m[3], loc)), nil
		}
	}
	if m := reDayMonth.FindStringSubmatch(s); m != nil {
		d, _ := strconv.Atoi(m[1])
		if mo, ok := monthOf(m[2]); ok && d >= 1 && d <= 31 {
			return at(dateAhead(a, d, mo, "", loc)), nil
		}
	}
	if h >= 0 {
		d := day(a)
		if time.Date(d.Year(), d.Month(), d.Day(), h, mi, 0, 0, loc).Before(a) {
			d = d.AddDate(0, 0, 1)
		}
		return at(d), nil
	}
	return When{}, fmt.Errorf("не понял время %q", raw)
}

func isDigits(w string) bool {
	if w == "" {
		return false
	}
	for _, r := range w {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// pickClock finds the time of day in a phrase: «7:15» first; a dotted «20.00» or «12.30» only when it cannot be a
// date (its second part is no month), so «10.01» stays the 10th of January.
func pickClock(s string) []string {
	var dotted []string
	for _, m := range reClock.FindAllStringSubmatch(s, -1) {
		if strings.Contains(m[0], ":") {
			return m
		}
		if dotted == nil {
			if mo, _ := strconv.Atoi(strings.SplitN(m[0], ".", 2)[1][:2]); mo == 0 || mo > 12 {
				dotted = m
			}
		}
	}
	return dotted
}

// dateAhead is the date d.mo in the year given or, without one, the nearest such date not long past the anchor.
func dateAhead(a time.Time, d int, mo time.Month, year string, loc *time.Location) time.Time {
	if year != "" {
		y, _ := strconv.Atoi(year)
		if y < 100 {
			y += 2000
		}
		return time.Date(y, mo, d, 0, 0, 0, 0, loc)
	}
	t := time.Date(a.Year(), mo, d, 0, 0, 0, 0, loc)
	if t.Before(a.AddDate(0, 0, -30)) {
		t = t.AddDate(1, 0, 0)
	}
	return t
}
