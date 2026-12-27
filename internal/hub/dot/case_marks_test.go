package dot

import (
	"fmt"
	"testing"
	"time"
)

var mskLoc = markZone("")

func mskAt(y int, mo time.Month, d, h, mi int) time.Time {
	return time.Date(y, mo, d, h, mi, 0, 0, mskLoc)
}

// every kind of mark normalizes, and false precision is refused: a «deadline» of week precision is a window.
func TestNormalizeMarkKinds(t *testing.T) {
	at := mskAt(2026, 12, 10, 12, 0).UnixMilli()
	cases := []struct {
		in       CaseMark
		wantKind string
		wantErr  bool
	}{
		{CaseMark{Kind: "deadline", At: at}, MarkDeadline, false},
		{CaseMark{Kind: "reminder", At: at}, MarkDeadline, false},
		{CaseMark{Kind: "event", At: at, DurationMs: 3600000}, MarkEvent, false},
		{CaseMark{Kind: "recurring", At: at, RRule: "FREQ=WEEKLY;BYDAY=WE"}, MarkRecurring, false},
		{CaseMark{Kind: "window", At: at, EndAt: at + 86400000}, MarkWindow, false},
		{CaseMark{Kind: "conditional", AnchorMark: "mk_x", OffsetMs: 172800000}, MarkConditional, false},
		{CaseMark{Kind: "awaiting", AwaitFrom: "tg:@kirill", At: at}, MarkAwaiting, false},
		{CaseMark{Kind: "duration", DurationMs: 5 * 86400000}, MarkDuration, false},
		{CaseMark{Kind: "deadline", At: at, Precision: PrecWeek}, MarkWindow, false},
		{CaseMark{Kind: "deadline", At: at, Precision: PrecMonth}, MarkWindow, false},
		{CaseMark{Kind: "deadline"}, "", true},
		{CaseMark{Kind: "recurring", At: at, RRule: "FREQ=HOURLY"}, "", true},
		{CaseMark{Kind: "conditional"}, "", true},
		{CaseMark{Kind: "awaiting"}, "", true},
		{CaseMark{Kind: "duration"}, "", true},
		{CaseMark{Kind: "event", At: at, EndAt: at - 1}, "", true},
		{CaseMark{Kind: "nonsense", At: at}, "", true},
		{CaseMark{Kind: "deadline", At: at, Precision: "year"}, "", true},
		{CaseMark{Kind: "awaiting", AwaitFrom: "x", AwaitDir: "sideways"}, "", true},
	}
	for i, c := range cases {
		got, err := normalizeMark(c.in)
		if (err != nil) != c.wantErr {
			t.Fatalf("%d %+v: err %v", i, c.in, err)
		}
		if err == nil && got.Kind != c.wantKind {
			t.Fatalf("%d: kind %s, want %s", i, got.Kind, c.wantKind)
		}
		if err == nil && (got.TZ == "" || got.Status != MarkFuture || got.Confidence == 0) {
			t.Fatalf("%d: defaults not filled: %+v", i, got)
		}
	}
	w, _ := normalizeMark(CaseMark{Kind: "deadline", At: at, Precision: PrecWeek})
	if time.UnixMilli(w.At).In(mskLoc).Weekday() != time.Monday || !w.SoftEdges {
		t.Fatalf("week window starts on Monday with soft edges: %v", time.UnixMilli(w.At).In(mskLoc))
	}
	a, _ := normalizeMark(CaseMark{Kind: "awaiting", AwaitFrom: "x"})
	if a.WaitMs != int64(24*time.Hour/time.Millisecond) || a.AwaitDir != AwaitIn {
		t.Fatalf("awaiting defaults: %+v", a)
	}
}

// «Теннис по средам 20:00» is a repeat; exceptions drop one evening; COUNT and UNTIL end it.
func TestRecurringOccurrences(t *testing.T) {
	first := mskAt(2026, 12, 2, 20, 0) // a Wednesday
	m := CaseMark{Kind: MarkRecurring, At: first.UnixMilli(), RRule: "FREQ=WEEKLY;BYDAY=WE", TZ: defaultTZ, Status: MarkFuture}
	next, ok := m.NextOccurrence(mskAt(2026, 12, 3, 10, 0))
	if !ok || !next.Equal(mskAt(2026, 12, 9, 20, 0)) {
		t.Fatalf("next %v", next)
	}
	m.Exdates = []int64{mskAt(2026, 12, 9, 20, 0).UnixMilli()}
	if next, _ = m.NextOccurrence(mskAt(2026, 12, 3, 10, 0)); !next.Equal(mskAt(2026, 12, 16, 20, 0)) {
		t.Fatalf("exception not skipped: %v", next)
	}
	m.Exdates = nil
	// A repeat that began years ago still has a next time.
	old := CaseMark{Kind: MarkRecurring, At: mskAt(2023, 1, 9, 10, 0).UnixMilli(), RRule: "FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR", TZ: defaultTZ}
	if next, ok = old.NextOccurrence(mskAt(2026, 12, 5, 9, 0)); !ok || !next.Equal(mskAt(2026, 12, 7, 10, 0)) { // from a Saturday to Monday
		t.Fatalf("a workday repeat of years: %v %v", next, ok)
	}
	old.RRule = "FREQ=MONTHLY;BYDAY=1MO"
	if next, _ = old.NextOccurrence(mskAt(2026, 12, 8, 0, 0)); !next.Equal(mskAt(2027, 1, 4, 10, 0)) {
		t.Fatalf("the first Monday of a month: %v", next)
	}
	m.RRule = "FREQ=WEEKLY;BYDAY=MO,WE;COUNT=3"
	occ := m.occurrences(first, mskAt(2027, 6, 1, 0, 0), 100)
	if len(occ) != 3 || !occ[1].Equal(mskAt(2026, 12, 7, 20, 0)) || !occ[2].Equal(mskAt(2026, 12, 9, 20, 0)) {
		t.Fatalf("count: %v", occ)
	}
	m.RRule = "FREQ=DAILY;INTERVAL=2;UNTIL=20261208T000000Z"
	if occ = m.occurrences(first, mskAt(2027, 6, 1, 0, 0), 100); len(occ) != 3 {
		t.Fatalf("until: %v", occ)
	}
	m.RRule = "FREQ=MONTHLY"
	m.At = mskAt(2027, 1, 31, 9, 0).UnixMilli()
	if occ = m.occurrences(first, mskAt(2027, 6, 1, 0, 0), 10); len(occ) != 3 { // Jan, Mar, May: no 31st in Feb, Apr
		t.Fatalf("monthly 31st: %v", occ)
	}
	m.RRule = "FREQ=YEARLY"
	m.At = mskAt(2026, 12, 27, 0, 0).UnixMilli()
	if next, _ = m.NextOccurrence(mskAt(2027, 1, 1, 0, 0)); next.Year() != 2027 || next.Month() != 12 {
		t.Fatalf("yearly %v", next)
	}
	m.Until = mskAt(2027, 6, 1, 0, 0).UnixMilli()
	if _, ok := m.NextOccurrence(mskAt(2027, 1, 1, 0, 0)); ok {
		t.Fatal("until of the mark ends a yearly repeat")
	}
	for _, bad := range []string{"", "FREQ=WEEKLY;BYDAY=XX", "BYDAY=WE", "FREQ=WEEKLY;INTERVAL=0", "FREQ=DAILY;FOO=1", "FREQ=DAILY;COUNT=x"} {
		if _, err := parseRRule(bad); err == nil {
			t.Fatalf("rrule %q accepted", bad)
		}
	}
}

// The derived states: soon, overdue, unanswered, overlaps; and the alarm is the nearest wake point after now.
func TestDeriveTimeState(t *testing.T) {
	now := mskAt(2026, 12, 5, 12, 0)
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	marks := []CaseMark{
		{ID: "dz4", Kind: MarkDeadline, Label: "дз4", At: ms(mskAt(2026, 12, 6, 23, 59)), Status: MarkFuture, TZ: defaultTZ},
		{ID: "dz3", Kind: MarkDeadline, Label: "дз3", At: ms(mskAt(2026, 12, 4, 23, 59)), Status: MarkFuture, TZ: defaultTZ},
		{ID: "kir", Kind: MarkAwaiting, AwaitFrom: "Глеб", At: ms(mskAt(2026, 12, 3, 10, 0)), WaitMs: 86400000, Status: MarkFuture, TZ: defaultTZ},
		{ID: "e1", Kind: MarkEvent, At: ms(mskAt(2026, 12, 5, 20, 0)), EndAt: ms(mskAt(2026, 12, 5, 22, 0)), Status: MarkFuture, TZ: defaultTZ},
		{ID: "e2", Kind: MarkEvent, At: ms(mskAt(2026, 12, 5, 21, 0)), EndAt: ms(mskAt(2026, 12, 5, 23, 0)), Status: MarkFuture, TZ: defaultTZ},
		{ID: "old", Kind: MarkDeadline, At: ms(mskAt(2026, 12, 1, 0, 0)), Status: MarkMoved, SupersededBy: "dz4", TZ: defaultTZ},
		{ID: "dur", Kind: MarkDuration, DurationMs: 3 * 3600000, Status: MarkFuture},
	}
	st := DeriveTimeState(marks, 4, false, now)
	ids := func(ms []CaseMark) string {
		s := ""
		for _, m := range ms {
			s += m.ID + ","
		}
		return s
	}
	if ids(st.Overdue) != "dz3," || ids(st.Unanswered) != "kir," || ids(st.History) != "old," {
		t.Fatalf("overdue %s unanswered %s history %s", ids(st.Overdue), ids(st.Unanswered), ids(st.History))
	}
	if ids(st.DueSoon) != "dz4,e1,e2," {
		t.Fatalf("soon %s", ids(st.DueSoon))
	}
	if len(st.Overlaps) != 1 || st.Overlaps[0] != [2]string{"e1", "e2"} {
		t.Fatalf("overlaps %v", st.Overlaps)
	}
	if st.Next == nil || st.Next.ID != "e1" {
		t.Fatalf("next %+v", st.Next)
	}
	// Importance 4: an event wakes 2 hours before it.
	if st.Alarm != ms(mskAt(2026, 12, 5, 18, 0)) {
		t.Fatalf("alarm %v", time.UnixMilli(st.Alarm).In(mskLoc))
	}
	if r := DeriveTimeState(marks, 4, true, now); len(r.Overdue) != 0 || len(r.DueSoon) != 0 {
		t.Fatal("a resolved case is never overdue")
	}
}

func TestAlarmLeadByImportance(t *testing.T) {
	now := mskAt(2026, 12, 1, 0, 0)
	at := mskAt(2026, 12, 6, 23, 59)
	for imp, want := range map[int]time.Duration{5: 24 * time.Hour, 4: 24 * time.Hour, 3: 12 * time.Hour, 2: 3 * time.Hour, 0: 3 * time.Hour} {
		got := CaseAlarm([]CaseMark{{Kind: MarkDeadline, At: at.UnixMilli(), Status: MarkFuture}}, imp, now)
		if got != at.Add(-want).UnixMilli() {
			t.Fatalf("importance %d: %v", imp, time.UnixMilli(got).In(mskLoc))
		}
	}
	// After the lead point passed, the deadline itself is the next alarm.
	if got := CaseAlarm([]CaseMark{{Kind: MarkDeadline, At: at.UnixMilli(), Status: MarkFuture}}, 4, at.Add(-time.Hour)); got != at.UnixMilli() {
		t.Fatalf("deadline itself: %v", got)
	}
	// Done marks and durations wake nothing.
	if got := CaseAlarm([]CaseMark{{Kind: MarkDeadline, At: at.UnixMilli(), Status: MarkDone}, {Kind: MarkDuration, DurationMs: 1}}, 4, now); got != 0 {
		t.Fatal("no alarm")
	}
}

func TestParseMarkTimeAndDuration(t *testing.T) {
	now := mskAt(2026, 12, 5, 2, 30)
	cases := []struct {
		raw, kind, prec string
		want            time.Time
	}{
		{"2026-12-06T20:59:00Z", MarkDeadline, PrecMinute, time.Date(2026, 12, 6, 20, 59, 0, 0, time.UTC)},
		{"2026-12-06T23:59", MarkDeadline, PrecMinute, mskAt(2026, 12, 6, 23, 59)},
		{"2026-12-06 10:00", MarkEvent, PrecMinute, mskAt(2026, 12, 6, 10, 0)},
		{"2026-12-06", MarkDeadline, PrecDay, mskAt(2026, 12, 6, 23, 59)},
		{"2026-12-06", MarkEvent, PrecDay, mskAt(2026, 12, 6, 0, 0)},
		{"2027-01", MarkWindow, PrecMonth, mskAt(2027, 1, 1, 0, 0)},
		{"+2h", MarkDeadline, PrecMinute, now.Add(2 * time.Hour)},
		{"+3d", MarkDeadline, PrecDay, now.Add(72 * time.Hour)},
	}
	for _, c := range cases {
		got, prec, err := ParseMarkTime(c.raw, defaultTZ, c.kind, now)
		if err != nil || got != c.want.UnixMilli() || prec != c.prec {
			t.Fatalf("%q: %v %s %v", c.raw, time.UnixMilli(got).In(mskLoc), prec, err)
		}
	}
	if _, _, err := ParseMarkTime("послезавтра", defaultTZ, MarkDeadline, now); err == nil {
		t.Fatal("words are for ResolveWhen")
	}
	for raw, want := range map[string]time.Duration{"3h": 3 * time.Hour, "90m": 90 * time.Minute, "5d": 120 * time.Hour, "1w": 168 * time.Hour,
		"P4D": 96 * time.Hour, "PT3H": 3 * time.Hour, "P1DT2H": 26 * time.Hour, "1.5h": 90 * time.Minute, "": 0} {
		got, err := ParseDuration(raw)
		if err != nil || got != int64(want/time.Millisecond) {
			t.Fatalf("%q: %d %v", raw, got, err)
		}
	}
	if _, err := ParseDuration("долго"); err == nil {
		t.Fatal("bad duration accepted")
	}
}

func TestDescribeMark(t *testing.T) {
	now := mskAt(2026, 12, 5, 12, 0)
	for _, c := range []struct {
		m    CaseMark
		want string
	}{
		{CaseMark{Kind: MarkDeadline, Label: "дз4", At: mskAt(2026, 12, 6, 23, 59).UnixMilli(), Precision: PrecMinute, Status: MarkFuture, Confidence: 0.9, SourceKind: "message"},
			"срок · дз4 · до 06.12.2026 23:59 (впереди, уверенность 0.9, источник message)"},
		{CaseMark{Kind: MarkWindow, Label: "созвон", At: mskAt(2026, 12, 7, 0, 0).UnixMilli(), EndAt: mskAt(2026, 12, 13, 23, 59).UnixMilli(), Precision: PrecWeek, Status: MarkFuture, Confidence: 0.6},
			"окно · созвон · примерно 07.12.2026 — 13.12.2026 (впереди, уверенность 0.6)"},
		{CaseMark{Kind: MarkAwaiting, Label: "отчёт", AwaitFrom: "Саша", AwaitDir: AwaitOut, At: now.UnixMilli(), WaitMs: 86400000, Status: MarkFuture, Confidence: 1},
			"ждём ответ · отчёт · обещал Саша · до 06.12.2026 12:00 (впереди, уверенность 1.0)"},
	} {
		if got := describeMark(c.m, now); got != c.want {
			t.Fatalf("got  %q\nwant %q", got, c.want)
		}
	}
}

func TestMarkKeySamePlan(t *testing.T) {
	a := markKey(CaseMark{Kind: MarkEvent, Label: "Рейс  в Сингапур"})
	b := markKey(CaseMark{Kind: MarkEvent, Label: "рейс в сингапур"})
	if a != b {
		t.Fatalf("%q != %q", a, b)
	}
	if markKey(CaseMark{Kind: MarkEvent, Key: "Flight-SG", Label: "x"}) != "flight-sg" {
		t.Fatal("explicit key wins")
	}
	in := markKey(CaseMark{Kind: MarkAwaiting, AwaitFrom: "@kirill", AwaitThread: "tg:1"})
	out := markKey(CaseMark{Kind: MarkAwaiting, AwaitFrom: "@kirill", AwaitThread: "tg:1", AwaitDir: AwaitOut, Label: "отчёт"})
	if in == out {
		t.Fatal("a promise is not an awaited reply")
	}
	_ = fmt.Sprint
}
