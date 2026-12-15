package dot

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Time marks of a case (architecture section 2). A case has several; each is one of seven kinds, carries how
// precise it is, where it came from and how sure Metis is, and lives in a time zone. A mark that moves (the flight was
// rescheduled) is not edited in place: the old version becomes «moved» with a link to the new one, so the history of
// the case keeps what was planned before. From the marks the hub derives the alarm of the case (instead of one wake_at
// set by hand), «скоро срок», «просрочено», «так и не ответили» and «пересекается».

// The kinds of a mark.
const (
	MarkDeadline    = "deadline"    // «дз4 до 06.12 23:59»: At
	MarkEvent       = "event"       // «встреча 20:00–22:00»: At … EndAt
	MarkRecurring   = "recurring"   // «теннис по средам 20:00»: RRule from At in TZ, Until, Exdates
	MarkWindow      = "window"      // «на следующей неделе»: At … EndAt, soft edges
	MarkConditional = "conditional" // «через 2 дня после выката»: AnchorMark or AnchorWatch + OffsetMs; At once known
	MarkAwaiting    = "awaiting"    // «спросил Глеба про слоты»: from whom, chat, message, asked At, WaitMs
	MarkDuration    = "duration"    // «поездка 4–5 дней»: DurationMs, optionally after an anchor
)

// The directions of an awaiting mark.
const (
	AwaitIn  = "in"  // the person waits for someone's reply
	AwaitOut = "out" // the person promised someone something by a time («я обещал»)
)

// The statuses of a mark.
const (
	MarkFuture    = "future"
	MarkReached   = "reached" // its time came and nothing closed it: a deadline overdue, a reply that never came
	MarkDone      = "done"
	MarkCancelled = "cancelled"
	MarkMoved     = "moved" // superseded by SupersededBy
)

// The precision of a mark's time.
const (
	PrecMinute = "minute"
	PrecHour   = "hour"
	PrecDay    = "day"
	PrecWeek   = "week"
	PrecMonth  = "month"
)

var markKinds = map[string]bool{MarkDeadline: true, MarkEvent: true, MarkRecurring: true, MarkWindow: true,
	MarkConditional: true, MarkAwaiting: true, MarkDuration: true}

// CaseMark is one time mark of a case.
type CaseMark struct {
	// Input only. Check the latest live deadline inside the write transaction.
	protectDeadline bool
	// The derived message key is stored on the mark and the subscription
	// keeps the source selection. The untrusted report cannot set it.
	replyOrigin *journalKey

	ID           string  `json:"id"`
	CaseID       string  `json:"caseId"`
	UserID       string  `json:"-"`
	Kind         string  `json:"kind"`
	Label        string  `json:"label"`
	Key          string  `json:"key,omitempty"`
	At           int64   `json:"at,omitempty"`
	EndAt        int64   `json:"endAt,omitempty"`
	SoftEdges    bool    `json:"softEdges,omitempty"`
	RRule        string  `json:"rrule,omitempty"`
	Exdates      []int64 `json:"exdates,omitempty"`
	Until        int64   `json:"until,omitempty"`
	AnchorMark   string  `json:"anchorMark,omitempty"`
	AnchorWatch  string  `json:"anchorWatch,omitempty"`
	OffsetMs     int64   `json:"offsetMs,omitempty"`
	AwaitFrom    string  `json:"awaitFrom,omitempty"`
	AwaitThread  string  `json:"awaitThread,omitempty"`
	AwaitMessage string  `json:"awaitMessage,omitempty"`
	AwaitDir     string  `json:"awaitDir,omitempty"` // in: they owe the person a reply; out: the person promised (кому, что, к какому сроку)
	WaitMs       int64   `json:"waitMs,omitempty"`
	DurationMs   int64   `json:"durationMs,omitempty"`
	Precision    string  `json:"precision"`
	TZ           string  `json:"tz,omitempty"`
	SourceKind   string  `json:"sourceKind"`
	SourceRef    string  `json:"sourceRef,omitempty"`
	Confidence   float64 `json:"confidence"`
	Status       string  `json:"status"`
	SupersededBy string  `json:"supersededBy,omitempty"`
	WatcherID    string  `json:"watcherId,omitempty"`
	CreatedBy    string  `json:"createdBy"`
	ReachedAt    int64   `json:"reachedAt,omitempty"`
	DoneAt       int64   `json:"doneAt,omitempty"`
	SeriesID     string  `json:"seriesId,omitempty"`
	EpisodeID    string  `json:"episodeId,omitempty"`
	Revision     int     `json:"revision,omitempty"`
	NeedsReview  bool    `json:"needsReview,omitempty"`
	Stakes       string  `json:"stakes,omitempty"`
	Effort       string  `json:"effort,omitempty"`
	CreatedAt    int64   `json:"createdAt"`
	UpdatedAt    int64   `json:"updatedAt"`
}

// live is a mark that still counts: not done, cancelled or moved.
func (m CaseMark) live() bool { return m.Status == MarkFuture || m.Status == MarkReached }

// defaultTZ is the person's zone when a mark names none: Sergey lives in Moscow time.
const defaultTZ = "Europe/Moscow"

func markZone(tz string) *time.Location {
	if tz == "" {
		tz = defaultTZ
	}
	if strings.HasPrefix(tz, "+") || strings.HasPrefix(tz, "-") {
		if t, err := time.Parse("-07:00", tz); err == nil {
			_, offset := t.Zone()
			if offset >= -12*3600 && offset <= 14*3600 && t.Format("-07:00") == tz {
				return time.FixedZone(tz, offset)
			}
		}
	}
	if loc, err := time.LoadLocation(tz); err == nil {
		return loc
	}
	if tz == defaultTZ || strings.EqualFold(tz, "MSK") {
		return mskZone
	}
	return mskZone
}

// canonicalMarkLabel normalizes a mark's human label for deduplication across noisy punctuation/prefixes:
// strips leading «будильник:», «дедлайн», «срок», replaces ё→е, normalizes «дз-8»/«дз №8»→«дз8».
func canonicalMarkLabel(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "ё", "е")
	for _, pref := range []string{"будильник:", "будильник ", "дедлайн:", "дедлайн ", "срок:", "срок "} {
		if strings.HasPrefix(s, pref) {
			s = strings.TrimSpace(strings.TrimPrefix(s, pref))
		}
	}
	repl := strings.NewReplacer("—", " ", "–", " ", "-", " ", "№", " ", ":", " ", "«", " ", "»", " ", "\"", " ")
	s = repl.Replace(s)
	words := strings.Fields(s)
	// Collapse adjacent «дз» + digits (e.g. «дз 8» -> «дз8») for stable matching.
	var merged []string
	for i := 0; i < len(words); i++ {
		if words[i] == "дз" && i+1 < len(words) && len(words[i+1]) > 0 && words[i+1][0] >= '0' && words[i+1][0] <= '9' {
			merged = append(merged, "дз"+words[i+1])
			i++
			continue
		}
		merged = append(merged, words[i])
	}
	return strings.Join(merged, " ")
}

// markKey is what makes two marks the same episode/plan:
//   - explicit Key wins (preserves explicit single-slot plans and reschedules),
//   - explicit EpisodeID identifies a distinct occurrence inside a series,
//   - SeriesID with a start time scopes the episode key to its local calendar date so multi-session schedules
//     (e.g. 4 trainings on Dec 9/13/16/20 with identical title) remain 4 distinct live episodes instead of collapsing,
//   - an awaiting reply is the same while from the same person in the same chat,
//   - otherwise kind + canonical label matches single-occurrence events (so moving a single flight updates it in place).
func markKey(m CaseMark) string {
	if k := strings.TrimSpace(m.Key); k != "" {
		return strings.ToLower(k)
	}
	if ep := strings.TrimSpace(m.EpisodeID); ep != "" {
		return m.Kind + ":ep:" + strings.ToLower(ep)
	}
	if ser := strings.TrimSpace(m.SeriesID); ser != "" && m.At > 0 {
		day := time.UnixMilli(m.At).In(markZone(m.TZ)).Format("2006-01-02")
		return m.Kind + ":ser:" + strings.ToLower(ser) + "@" + day
	}
	if m.Kind == MarkAwaiting && (m.AwaitFrom != "" || m.AwaitThread != "") {
		k := "await:" + strings.ToLower(m.AwaitThread) + ":" + strings.ToLower(m.AwaitFrom)
		if m.AwaitDir == AwaitOut {
			k = "promise:" + strings.ToLower(m.AwaitFrom) + ":" + canonicalMarkLabel(m.Label)
		}
		return k
	}
	canon := canonicalMarkLabel(m.Label)
	return m.Kind + ":" + canon
}

// normalizeMark checks a mark and fixes what would be false precision: a «deadline» of week or month precision is a
// fuzzy window over that week or month; a date without time takes the end (deadline) or the whole day (event). It
// fills the defaults: precision minute, zone Moscow, status future, confidence 0.7.
func normalizeMark(m CaseMark) (CaseMark, error) {
	m.Kind = strings.ToLower(strings.TrimSpace(m.Kind))
	switch m.Kind {
	case "reminder":
		m.Kind = MarkDeadline
	case "period", "interval":
		m.Kind = MarkEvent
	case "recurrence", "repeat":
		m.Kind = MarkRecurring
	case "fuzzy":
		m.Kind = MarkWindow
	case "relative":
		m.Kind = MarkConditional
	case "await", "awaiting_reply", "reply":
		m.Kind = MarkAwaiting
	}
	if !markKinds[m.Kind] {
		return m, fmt.Errorf("вид отметки %q не из списка: deadline, event, recurring, window, conditional, awaiting, duration", m.Kind)
	}
	m.Label = clip(strings.Join(strings.Fields(m.Label), " "), 240)
	if m.Revision <= 0 {
		m.Revision = 1
	}
	m.SeriesID = strings.TrimSpace(m.SeriesID)
	m.EpisodeID = strings.TrimSpace(m.EpisodeID)
	if m.SeriesID != "" && m.EpisodeID == "" && m.At > 0 {
		m.EpisodeID = strings.ToLower(m.SeriesID) + "@" + time.UnixMilli(m.At).In(markZone(m.TZ)).Format("2006-01-02")
	}
	if m.Precision == "" {
		m.Precision = PrecMinute
	}
	switch m.Precision {
	case PrecMinute, PrecHour, PrecDay, PrecWeek, PrecMonth:
	default:
		return m, fmt.Errorf("точность %q: minute, hour, day, week или month", m.Precision)
	}
	if m.TZ == "" {
		m.TZ = defaultTZ
	}
	if m.Status == "" {
		m.Status = MarkFuture
	}
	if m.Confidence <= 0 || m.Confidence > 1 {
		m.Confidence = 0.7
	}
	if m.SourceKind == "" {
		m.SourceKind = "agent"
	}
	if m.CreatedBy == "" {
		m.CreatedBy = "agent"
	}
	loc := markZone(m.TZ)
	if m.Kind == MarkDeadline && (m.Precision == PrecWeek || m.Precision == PrecMonth) && m.At > 0 {
		from, to := precisionSpan(time.UnixMilli(m.At).In(loc), m.Precision)
		m.Kind, m.At, m.EndAt, m.SoftEdges = MarkWindow, from.UnixMilli(), to.UnixMilli(), true
	}
	switch m.Kind {
	case MarkDeadline:
		if m.At <= 0 {
			return m, fmt.Errorf("у срока нет времени")
		}
	case MarkEvent:
		if m.At <= 0 {
			return m, fmt.Errorf("у события нет начала")
		}
		if m.EndAt == 0 && m.DurationMs > 0 {
			m.EndAt = m.At + m.DurationMs
		}
		if m.EndAt != 0 && m.EndAt < m.At {
			return m, fmt.Errorf("событие кончается раньше, чем начинается")
		}
	case MarkWindow:
		if m.At <= 0 || m.EndAt <= m.At {
			if m.At > 0 && (m.Precision == PrecWeek || m.Precision == PrecMonth || m.Precision == PrecDay) {
				from, to := precisionSpan(time.UnixMilli(m.At).In(loc), m.Precision)
				m.At, m.EndAt = from.UnixMilli(), to.UnixMilli()
			} else {
				return m, fmt.Errorf("у окна нужны начало и конец")
			}
		}
		if m.Precision == PrecMinute {
			m.Precision = PrecDay
		}
		m.SoftEdges = true
	case MarkRecurring:
		if m.At <= 0 {
			return m, fmt.Errorf("у повтора нет первого раза")
		}
		if _, err := parseRRule(m.RRule); err != nil {
			return m, err
		}
	case MarkConditional:
		if m.AnchorMark == "" && m.AnchorWatch == "" && m.At == 0 {
			return m, fmt.Errorf("условной отметке нужен якорь: другая отметка или наблюдатель")
		}
	case MarkAwaiting:
		if m.AwaitDir == "" {
			m.AwaitDir = AwaitIn
		}
		if m.AwaitDir != AwaitIn && m.AwaitDir != AwaitOut {
			return m, fmt.Errorf("направление ожидания %q: in (ждём от них) или out (обещал ты)", m.AwaitDir)
		}
		if m.AwaitFrom == "" && m.AwaitThread == "" {
			return m, fmt.Errorf("у ожидания ответа нет ни от кого, ни чата")
		}
		if m.WaitMs <= 0 {
			m.WaitMs = int64(24 * time.Hour / time.Millisecond)
		}
	case MarkDuration:
		if m.DurationMs <= 0 {
			return m, fmt.Errorf("у длительности нет длины")
		}
	}
	return m, nil
}

// precisionSpan is the day, the week (Monday to Sunday) or the month that holds t, in t's zone.
func precisionSpan(t time.Time, precision string) (time.Time, time.Time) {
	y, mo, d := t.Date()
	day := time.Date(y, mo, d, 0, 0, 0, 0, t.Location())
	switch precision {
	case PrecWeek:
		wd := (int(day.Weekday()) + 6) % 7
		from := day.AddDate(0, 0, -wd)
		return from, from.AddDate(0, 0, 7).Add(-time.Minute)
	case PrecMonth:
		from := time.Date(y, mo, 1, 0, 0, 0, 0, t.Location())
		return from, from.AddDate(0, 1, 0).Add(-time.Minute)
	}
	return day, day.AddDate(0, 0, 1).Add(-time.Minute)
}

// ParseMarkTime reads the time of a mark the way a report writes it, in the mark's zone: RFC3339; a local
// «2006-01-02T15:04» or «2006-01-02 15:04»; a bare date (precision day: a deadline takes its 23:59, anything else its
// start); a relative «+2h», «+3d», «+1w». It says the precision it found.
func ParseMarkTime(raw, tz, kind string, now time.Time) (int64, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, "", nil
	}
	loc := markZone(tz)
	if strings.HasPrefix(raw, "+") && len(raw) > 2 {
		n, err := strconv.Atoi(raw[1 : len(raw)-1])
		if err == nil {
			var d time.Duration
			prec := PrecMinute
			switch raw[len(raw)-1] {
			case 'm':
				d = time.Duration(n) * time.Minute
			case 'h':
				d = time.Duration(n) * time.Hour
			case 'd':
				d, prec = time.Duration(n)*24*time.Hour, PrecDay
			case 'w':
				d, prec = time.Duration(n)*7*24*time.Hour, PrecWeek
			}
			if d > 0 {
				return now.Add(d).UnixMilli(), prec, nil
			}
		}
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UnixMilli(), PrecMinute, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return t.UnixMilli(), PrecMinute, nil
		}
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		if kind == MarkDeadline {
			t = t.Add(24*time.Hour - time.Minute)
		}
		return t.UnixMilli(), PrecDay, nil
	}
	if t, err := time.ParseInLocation("2006-01", raw, loc); err == nil {
		return t.UnixMilli(), PrecMonth, nil
	}
	return 0, "", fmt.Errorf("время %q: нужен RFC3339, «2006-01-02T15:04», дата или +2h/+3d", raw)
}

// ParseDuration reads «3h», «90m», «5d», «1w», or an ISO «P4D», «PT3H».
func ParseDuration(raw string) (int64, error) {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return 0, nil
	}
	// A worker can give the redundant duration of a dated window
	// as "11 дней". Accept only a whole, bounded count of days.
	if words := strings.Fields(raw); len(words) == 2 && isDigits(words[0]) {
		switch words[1] {
		case "день", "дня", "дней":
			n, err := strconv.Atoi(words[0])
			if err != nil || n < 1 || n > 100000 {
				return 0, fmt.Errorf("длительность %q", raw)
			}
			return int64(n) * (24 * time.Hour).Milliseconds(), nil
		}
	}
	if strings.HasPrefix(raw, "p") {
		var total time.Duration
		inTime := false
		num := ""
		for _, r := range raw[1:] {
			switch {
			case r == 't':
				inTime = true
			case r >= '0' && r <= '9':
				num += string(r)
			default:
				n, err := strconv.Atoi(num)
				if err != nil {
					return 0, fmt.Errorf("длительность %q", raw)
				}
				num = ""
				switch {
				case r == 'w':
					total += time.Duration(n) * 7 * 24 * time.Hour
				case r == 'd':
					total += time.Duration(n) * 24 * time.Hour
				case r == 'h' && inTime:
					total += time.Duration(n) * time.Hour
				case r == 'm' && inTime:
					total += time.Duration(n) * time.Minute
				default:
					return 0, fmt.Errorf("длительность %q", raw)
				}
			}
		}
		return int64(total / time.Millisecond), nil
	}
	unit := raw[len(raw)-1]
	n, err := strconv.ParseFloat(raw[:len(raw)-1], 64)
	if err != nil {
		if d, derr := time.ParseDuration(raw); derr == nil {
			return int64(d / time.Millisecond), nil
		}
		return 0, fmt.Errorf("длительность %q: 3h, 90m, 5d, 1w или P4D", raw)
	}
	var d float64
	switch unit {
	case 'm':
		d = n * float64(time.Minute)
	case 'h':
		d = n * float64(time.Hour)
	case 'd':
		d = n * 24 * float64(time.Hour)
	case 'w':
		d = n * 7 * 24 * float64(time.Hour)
	default:
		return 0, fmt.Errorf("длительность %q: 3h, 90m, 5d, 1w или P4D", raw)
	}
	return int64(d / float64(time.Millisecond)), nil
}

// rrule is the subset of RFC 5545 a person's plans need: FREQ (DAILY, WEEKLY, MONTHLY, YEARLY), INTERVAL, BYDAY
// (without ordinals), COUNT, UNTIL.
type rrule struct {
	freq     string
	interval int
	byDay    []time.Weekday
	count    int
	until    time.Time
}

var rruleDays = map[string]time.Weekday{"MO": time.Monday, "TU": time.Tuesday, "WE": time.Wednesday, "TH": time.Thursday,
	"FR": time.Friday, "SA": time.Saturday, "SU": time.Sunday}

func parseRRule(raw string) (rrule, error) {
	r := rrule{interval: 1}
	raw = strings.TrimPrefix(strings.TrimSpace(strings.ToUpper(raw)), "RRULE:")
	if raw == "" {
		return r, fmt.Errorf("у повтора нет правила rrule (например FREQ=WEEKLY;BYDAY=WE)")
	}
	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return r, fmt.Errorf("правило повтора %q: часть %q", raw, part)
		}
		switch k {
		case "FREQ":
			switch v {
			case "DAILY", "WEEKLY", "MONTHLY", "YEARLY":
				r.freq = v
			default:
				return r, fmt.Errorf("правило повтора: FREQ=%s не поддерживается", v)
			}
		case "INTERVAL":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return r, fmt.Errorf("правило повтора: INTERVAL=%s", v)
			}
			r.interval = n
		case "BYDAY":
			for _, d := range strings.Split(v, ",") {
				wd, ok := rruleDays[strings.TrimLeft(d, "+-0123456789")]
				if !ok {
					return r, fmt.Errorf("правило повтора: BYDAY=%s", v)
				}
				r.byDay = append(r.byDay, wd)
			}
		case "COUNT":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return r, fmt.Errorf("правило повтора: COUNT=%s", v)
			}
			r.count = n
		case "UNTIL":
			for _, layout := range []string{"20060102T150405Z", "20060102"} {
				if t, err := time.Parse(layout, v); err == nil {
					r.until = t
					break
				}
			}
			if r.until.IsZero() {
				return r, fmt.Errorf("правило повтора: UNTIL=%s", v)
			}
		case "WKST", "BYHOUR", "BYMINUTE":
		default:
			return r, fmt.Errorf("правило повтора: %s не поддерживается", k)
		}
	}
	if r.freq == "" {
		return r, fmt.Errorf("правило повтора без FREQ")
	}
	return r, nil
}

// occurrences gives the starts of a recurring mark from its first time in its zone, in order, up to limit and not
// after horizon; exdates and Until drop occurrences.
func (m CaseMark) occurrences(horizon time.Time, limit int) []time.Time {
	r, err := parseRRule(m.RRule)
	if err != nil || m.At <= 0 {
		return nil
	}
	loc := markZone(m.TZ)
	start := time.UnixMilli(m.At).In(loc)
	skip := map[int64]bool{}
	for _, x := range m.Exdates {
		skip[x/60000] = true
	}
	until := horizon
	if m.Until > 0 && time.UnixMilli(m.Until).Before(until) {
		until = time.UnixMilli(m.Until)
	}
	if !r.until.IsZero() && r.until.Before(until) {
		until = r.until
	}
	var out []time.Time
	n := 0
	emit := func(t time.Time) bool {
		if t.Before(start) {
			return true
		}
		if t.After(until) {
			return false
		}
		n++
		if r.count > 0 && n > r.count {
			return false
		}
		if !skip[t.UnixMilli()/60000] {
			out = append(out, t)
		}
		return len(out) < limit
	}
	h, mi := start.Hour(), start.Minute()
	at := func(d time.Time) time.Time {
		y, mo, dd := d.Date()
		return time.Date(y, mo, dd, h, mi, 0, 0, loc)
	}
	for i := 0; i < 5000; i++ {
		switch r.freq {
		case "DAILY":
			if !emit(at(start.AddDate(0, 0, i*r.interval))) {
				return out
			}
		case "WEEKLY":
			week := start.AddDate(0, 0, -((int(start.Weekday())+6)%7)+7*i*r.interval)
			days := r.byDay
			if len(days) == 0 {
				days = []time.Weekday{start.Weekday()}
			}
			sorted := append([]time.Weekday(nil), days...)
			sort.Slice(sorted, func(a, b int) bool { return (sorted[a]+6)%7 < (sorted[b]+6)%7 })
			for _, wd := range sorted {
				if !emit(at(week.AddDate(0, 0, (int(wd)+6)%7))) {
					return out
				}
			}
		case "MONTHLY":
			t := time.Date(start.Year(), start.Month()+time.Month(i*r.interval), start.Day(), h, mi, 0, 0, loc)
			if t.Day() != start.Day() {
				continue
			}
			if !emit(t) {
				return out
			}
		case "YEARLY":
			t := time.Date(start.Year()+i*r.interval, start.Month(), start.Day(), h, mi, 0, 0, loc)
			if t.Day() != start.Day() {
				continue
			}
			if !emit(t) {
				return out
			}
		}
	}
	return out
}

// NextOccurrence is the first start of a recurring mark at or after now.
func (m CaseMark) NextOccurrence(now time.Time) (time.Time, bool) {
	for _, t := range m.occurrences(now.AddDate(3, 0, 0), 400) {
		if !t.Before(now) {
			return t, true
		}
	}
	return time.Time{}, false
}

// Due is the moment a mark is about: the deadline, the start of an event or window, the next time of a repeat, the
// resolved time of a conditional mark, the end of the wait of an awaited reply. Zero when it has none yet.
func (m CaseMark) Due(now time.Time) int64 {
	switch m.Kind {
	case MarkDeadline, MarkEvent, MarkWindow:
		return m.At
	case MarkConditional:
		return m.At
	case MarkRecurring:
		if t, ok := m.NextOccurrence(now); ok {
			return t.UnixMilli()
		}
	case MarkAwaiting:
		if m.At > 0 {
			return m.At + m.WaitMs
		}
	}
	return 0
}

// End is when a mark's time is over: an event's or window's end, else its due moment.
func (m CaseMark) End(now time.Time) int64 {
	if (m.Kind == MarkEvent || m.Kind == MarkWindow) && m.EndAt > 0 {
		return m.EndAt
	}
	if m.Kind == MarkRecurring {
		return 0
	}
	return m.Due(now)
}

// alarmLead is how long before a mark the case wakes: earlier for an important case and for a deadline, which needs
// work before it, than for an event, which needs only a reminder.
func alarmLead(kind string, importance int) time.Duration {
	switch kind {
	case MarkDeadline:
		switch {
		case importance >= 4:
			return 24 * time.Hour
		case importance == 3:
			return 12 * time.Hour
		}
		return 3 * time.Hour
	case MarkEvent, MarkRecurring, MarkConditional:
		if importance >= 4 {
			return 2 * time.Hour
		}
		return time.Hour
	}
	return 0
}

// wakePoints are the moments a live mark wakes its case: before it (by the lead) and at it; for an awaited reply
// only when the wait is over; for a window at its start; for an event also at its end, to follow up.
func (m CaseMark) wakePoints(now time.Time, importance int) []int64 {
	if !m.live() {
		return nil
	}
	due := m.Due(now)
	if due <= 0 {
		return nil
	}
	switch m.Kind {
	case MarkAwaiting, MarkWindow:
		return []int64{due}
	case MarkEvent:
		pts := []int64{due - int64(alarmLead(m.Kind, importance)/time.Millisecond)}
		if m.EndAt > 0 {
			pts = append(pts, m.EndAt)
		}
		return pts
	case MarkDuration:
		return nil
	}
	return []int64{due - int64(alarmLead(m.Kind, importance)/time.Millisecond), due}
}

// CaseAlarm is the next moment the case should wake: the earliest wake point of a live mark after now; zero when none.
func CaseAlarm(marks []CaseMark, importance int, now time.Time) int64 {
	var best int64
	cur := now.UnixMilli()
	for _, m := range marks {
		for _, p := range m.wakePoints(now, importance) {
			if p > cur && (best == 0 || p < best) {
				best = p
			}
		}
	}
	return best
}

// TimeState is what the marks of a case say at a moment.
type TimeState struct {
	Next       *CaseMark   `json:"next,omitempty"`       // the nearest future mark
	DueSoon    []CaseMark  `json:"dueSoon,omitempty"`    // a deadline within 48 hours, or an event within 24
	Overdue    []CaseMark  `json:"overdue,omitempty"`    // a deadline that passed while the case is not resolved
	Unanswered []CaseMark  `json:"unanswered,omitempty"` // an awaited reply whose wait is over
	Overlaps   [][2]string `json:"overlaps,omitempty"`   // ids of two live events or windows of the same time
	Alarm      int64       `json:"alarm,omitempty"`
	Timeline   []CaseMark  `json:"timeline,omitempty"` // live marks by time
	History    []CaseMark  `json:"history,omitempty"`  // includes all marks while the case is closed
}

// DueSoonWindow is how far ahead a deadline counts as «скоро срок» (as the feed's SoonDeadlines).
const DueSoonWindow = 48 * time.Hour

// DeriveTimeState keeps the original marks intact. Closing the case
// suspends all of them, including future events and unanswered requests.
func DeriveTimeState(marks []CaseMark, importance int, resolved bool, now time.Time) TimeState {
	if resolved {
		return TimeState{History: append([]CaseMark(nil), marks...)}
	}
	var st TimeState
	cur := now.UnixMilli()
	for _, m := range marks {
		if !m.live() {
			st.History = append(st.History, m)
			continue
		}
		st.Timeline = append(st.Timeline, m)
		due := m.Due(now)
		switch m.Kind {
		case MarkDeadline:
			if due > 0 && due <= cur {
				st.Overdue = append(st.Overdue, m)
			} else if due > cur && due-cur <= int64(DueSoonWindow/time.Millisecond) {
				st.DueSoon = append(st.DueSoon, m)
			}
		case MarkEvent, MarkRecurring:
			if due > cur && due-cur <= int64(24*time.Hour/time.Millisecond) {
				st.DueSoon = append(st.DueSoon, m)
			}
		case MarkAwaiting:
			if due > 0 && due <= cur {
				st.Unanswered = append(st.Unanswered, m)
			}
		}
		if due > cur && (st.Next == nil || due < st.Next.Due(now)) {
			mm := m
			st.Next = &mm
		}
	}
	sort.SliceStable(st.Timeline, func(a, b int) bool { return st.Timeline[a].Due(now) < st.Timeline[b].Due(now) })
	for i := 0; i < len(st.Timeline); i++ {
		for j := i + 1; j < len(st.Timeline); j++ {
			a, b := st.Timeline[i], st.Timeline[j]
			if spans(a) && spans(b) && a.At < b.EndAt && b.At < a.EndAt {
				st.Overlaps = append(st.Overlaps, [2]string{a.ID, b.ID})
			}
		}
	}
	st.Alarm = CaseAlarm(marks, importance, now)
	return st
}

func spans(m CaseMark) bool {
	return (m.Kind == MarkEvent || m.Kind == MarkWindow) && m.At > 0 && m.EndAt > m.At
}

// describeMark is one line of a mark for a person or a prompt, in the mark's zone and to its precision:
// «срок · дз4 · до 06.12 23:59 (уверенность 0.9, из сообщения)».
func describeMark(m CaseMark, now time.Time) string {
	loc := markZone(m.TZ)
	when := func(ms int64) string { return formatAtPrecision(time.UnixMilli(ms).In(loc), m.Precision) }
	var b strings.Builder
	b.WriteString(markKindRu(m.Kind))
	if m.Label != "" {
		b.WriteString(" · " + m.Label)
	}
	switch m.Kind {
	case MarkDeadline:
		b.WriteString(" · до " + when(m.At))
	case MarkEvent:
		b.WriteString(" · " + when(m.At))
		if m.EndAt > 0 {
			b.WriteString("–" + when(m.EndAt))
		}
	case MarkWindow:
		b.WriteString(" · примерно " + when(m.At) + " — " + when(m.EndAt))
	case MarkRecurring:
		b.WriteString(" · " + m.RRule)
		if t, ok := m.NextOccurrence(now); ok {
			b.WriteString(", ближайший " + formatAtPrecision(t, PrecMinute))
		}
	case MarkConditional:
		if m.At > 0 {
			b.WriteString(" · " + when(m.At))
		} else {
			b.WriteString(" · ждёт условия")
		}
		if m.OffsetMs != 0 {
			b.WriteString(fmt.Sprintf(" (+%s)", humanDuration(m.OffsetMs)))
		}
	case MarkAwaiting:
		if m.AwaitDir == AwaitOut {
			if m.AwaitFrom != "" {
				b.WriteString(" · обещал " + m.AwaitFrom)
			}
			if m.At > 0 {
				b.WriteString(" · до " + formatAtPrecision(time.UnixMilli(m.At+m.WaitMs).In(loc), PrecMinute))
			}
			break
		}
		if m.AwaitFrom != "" {
			b.WriteString(" · от " + m.AwaitFrom)
		}
		if m.At > 0 {
			b.WriteString(" · ждём до " + formatAtPrecision(time.UnixMilli(m.At+m.WaitMs).In(loc), PrecMinute))
		}
	case MarkDuration:
		b.WriteString(" · " + humanDuration(m.DurationMs))
	}
	b.WriteString(fmt.Sprintf(" (%s, уверенность %.1f", markStatusRu(m.Status), m.Confidence))
	if m.SourceKind != "" {
		b.WriteString(", источник " + m.SourceKind)
	}
	b.WriteString(")")
	return b.String()
}

func formatAtPrecision(t time.Time, precision string) string {
	switch precision {
	case PrecMonth:
		return t.Format("01.2006")
	case PrecWeek, PrecDay:
		return t.Format("02.01.2006")
	}
	return t.Format("02.01.2006 15:04")
}

func humanDuration(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d >= 24*time.Hour && d%(24*time.Hour) == 0:
		return fmt.Sprintf("%d дн.", d/(24*time.Hour))
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d ч", d/time.Hour)
	}
	return fmt.Sprintf("%d мин", d/time.Minute)
}

func markKindRu(kind string) string {
	switch kind {
	case MarkDeadline:
		return "срок"
	case MarkEvent:
		return "событие"
	case MarkRecurring:
		return "повтор"
	case MarkWindow:
		return "окно"
	case MarkConditional:
		return "после условия"
	case MarkAwaiting:
		return "ждём ответ"
	case MarkDuration:
		return "длительность"
	}
	return kind
}

func markStatusRu(status string) string {
	switch status {
	case MarkFuture:
		return "впереди"
	case MarkReached:
		return "наступила"
	case MarkDone:
		return "выполнена"
	case MarkCancelled:
		return "отменена"
	case MarkMoved:
		return "перенесена"
	}
	return status
}

func encodeExdates(x []int64) string {
	if len(x) == 0 {
		return ""
	}
	b, _ := json.Marshal(x)
	return string(b)
}

func decodeExdates(raw string) []int64 {
	var x []int64
	_ = json.Unmarshal([]byte(raw), &x)
	return x
}
