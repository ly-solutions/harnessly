package dot

import (
	"testing"
	"time"
)

// The roast of 06.12 (D.4): the hub computes the date from what was said and the message's moment; «на следующей
// неделе» is a window, not a deadline. 100+ phrases; false precision (a fuzzy phrase read as a moment) must be 0.
func TestResolveWhenPhrases(t *testing.T) {
	// Saturday 05.12.2026 14:00 MSK.
	sat := mskAt(2026, 12, 5, 14, 0)
	// A message that came at 02:30 MSK on Saturday (23:30 UTC on Friday).
	night := time.Date(2026, 12, 4, 23, 30, 0, 0, time.UTC)
	type want struct {
		at    time.Time
		fuzzy bool
		prec  string
	}
	day := func(y int, m time.Month, d int) want { return want{mskAt(y, m, d, 0, 0), false, PrecDay} }
	at := func(y int, m time.Month, d, h, mi int) want { return want{mskAt(y, m, d, h, mi), false, PrecMinute} }
	win := func(y int, m time.Month, d int, prec string) want { return want{mskAt(y, m, d, 0, 0), true, prec} }
	cases := []struct {
		raw    string
		anchor time.Time
		w      want
	}{
		{"завтра", sat, day(2026, 12, 6)},
		{"tomorrow", sat, day(2026, 12, 6)},
		{"Завтра в 20:00", sat, at(2026, 12, 6, 20, 0)},
		{"завтра 20.00", sat, at(2026, 12, 6, 20, 0)},
		{"tomorrow 9:30", sat, at(2026, 12, 6, 9, 30)},
		{"завтра утром", sat, want{mskAt(2026, 12, 6, 9, 0), false, PrecHour}},
		{"завтра вечером", sat, want{mskAt(2026, 12, 6, 19, 0), false, PrecHour}},
		{"завтра днём", sat, want{mskAt(2026, 12, 6, 14, 0), false, PrecHour}},
		{"tomorrow morning", sat, want{mskAt(2026, 12, 6, 9, 0), false, PrecHour}},
		{"завтра", night, day(2026, 12, 6)}, // 02:30 MSK Saturday: Moscow's tomorrow is Sunday
		{"сегодня", night, day(2026, 12, 5)},
		{"сегодня в 19:00", sat, at(2026, 12, 5, 19, 0)},
		{"today", sat, day(2026, 12, 5)},
		{"tonight", sat, want{mskAt(2026, 12, 5, 19, 0), false, PrecHour}},
		{"послезавтра", sat, day(2026, 12, 7)},
		{"послезавтра в 10:00", sat, at(2026, 12, 7, 10, 0)},
		{"day_after_tomorrow", sat, day(2026, 12, 7)},
		{"в понедельник", sat, day(2026, 12, 7)},
		{"пн 10:00", sat, at(2026, 12, 7, 10, 0)},
		{"mon", sat, day(2026, 12, 7)},
		{"monday 11:00", sat, at(2026, 12, 7, 11, 0)},
		{"во вторник", sat, day(2026, 12, 8)},
		{"tue 18:30", sat, at(2026, 12, 8, 18, 30)},
		{"в среду в 20:00", sat, at(2026, 12, 9, 20, 0)},
		{"wed 20:00", sat, at(2026, 12, 9, 20, 0)},
		{"в четверг", sat, day(2026, 12, 10)},
		{"thursday", sat, day(2026, 12, 10)},
		{"в пятницу", sat, day(2026, 12, 11)},
		{"пт 23:59", sat, at(2026, 12, 11, 23, 59)},
		{"fri", sat, day(2026, 12, 11)},
		{"в субботу", sat, day(2026, 12, 12)},           // today is Saturday: the day without a time is next week's
		{"суббота 20:00", sat, at(2026, 12, 5, 20, 0)},  // today, still ahead
		{"суббота 10:00", sat, at(2026, 12, 12, 10, 0)}, // today, already past
		{"в воскресенье", sat, day(2026, 12, 6)},
		{"sunday 12:00", sat, at(2026, 12, 6, 12, 0)},
		{"next wed", sat, day(2026, 12, 9)}, // on Saturday the next week's Wednesday is the coming one
		{"в следующую среду", sat, day(2026, 12, 9)},
		{"в следующую среду", mskAt(2026, 12, 7, 9, 0), day(2026, 12, 16)},
		{"next monday", sat, day(2026, 12, 7)},
		{"next monday", mskAt(2026, 12, 7, 9, 0), day(2026, 12, 14)},
		{"на следующей неделе", sat, win(2026, 12, 7, PrecWeek)},
		{"next_week", sat, win(2026, 12, 7, PrecWeek)},
		{"next week", sat, win(2026, 12, 7, PrecWeek)},
		{"на след неделе", sat, win(2026, 12, 7, PrecWeek)},
		{"на этой неделе", sat, win(2026, 12, 5, PrecWeek)},
		{"this week", sat, win(2026, 12, 5, PrecWeek)},
		{"в следующем месяце", sat, win(2027, 1, 1, PrecMonth)},
		{"next month", sat, win(2027, 1, 1, PrecMonth)},
		{"на выходных", mskAt(2026, 12, 2, 10, 0), win(2026, 12, 5, PrecDay)},
		{"weekend", mskAt(2026, 12, 2, 10, 0), win(2026, 12, 5, PrecDay)},
		{"в начале января", sat, win(2027, 1, 1, PrecWeek)},
		{"early january", sat, win(2027, 1, 1, PrecWeek)},
		{"в середине января", sat, win(2027, 1, 11, PrecWeek)},
		{"mid jan", sat, win(2027, 1, 11, PrecWeek)},
		{"в конце января", sat, win(2027, 1, 21, PrecWeek)},
		{"late january", sat, win(2027, 1, 21, PrecWeek)},
		{"в январе", sat, win(2027, 1, 1, PrecMonth)},
		{"january", sat, win(2027, 1, 1, PrecMonth)},
		{"в феврале", sat, win(2027, 2, 1, PrecMonth)},
		{"в декабре", sat, win(2026, 12, 1, PrecMonth)},
		{"в начале декабря", mskAt(2026, 11, 20, 10, 0), win(2026, 12, 1, PrecWeek)},
		{"в конце месяца", sat, win(2026, 12, 21, PrecWeek)},
		{"end of month", sat, win(2026, 12, 21, PrecWeek)},
		{"в мае", sat, win(2027, 5, 1, PrecMonth)},
		{"в марте", sat, win(2027, 3, 1, PrecMonth)},
		{"через 2 дня", sat, day(2026, 12, 7)},
		{"через 3 дня в 12:00", sat, at(2026, 12, 8, 12, 0)},
		{"in 2d", sat, day(2026, 12, 7)},
		{"через 5 дней", sat, day(2026, 12, 10)},
		{"через 2 часа", sat, want{sat.Add(2 * time.Hour), false, PrecHour}},
		{"in 3h", sat, want{sat.Add(3 * time.Hour), false, PrecHour}},
		{"через 30 минут", sat, want{sat.Add(30 * time.Minute), false, PrecMinute}},
		{"через неделю", sat, win(2026, 12, 11, PrecDay)},
		{"in 1w", sat, win(2026, 12, 11, PrecDay)},
		{"через 2 недели", sat, win(2026, 12, 18, PrecDay)},
		{"2027-01-09", sat, day(2027, 1, 9)},
		{"2027-01-09 15:40", sat, at(2027, 1, 9, 15, 40)},
		{"09.01", sat, day(2027, 1, 9)},
		{"9.01", sat, day(2027, 1, 9)},
		{"10.01 7:15", sat, at(2027, 1, 10, 7, 15)},
		{"27.12", sat, day(2026, 12, 27)},
		{"27.12.2026", sat, day(2026, 12, 27)},
		{"01.02.27", sat, day(2027, 2, 1)},
		{"9 января", sat, day(2027, 1, 9)},
		{"10 января в 07:15", sat, at(2027, 1, 10, 7, 15)},
		{"27 декабря", sat, day(2026, 12, 27)},
		{"6 декабря 23:59", sat, at(2026, 12, 6, 23, 59)},
		{"1 мая", sat, day(2027, 5, 1)},
		{"14 февраля", sat, day(2027, 2, 14)},
		{"3 december", sat, day(2026, 12, 3)}, // a few days past: the same year
		{"20:00", sat, at(2026, 12, 5, 20, 0)},
		{"10:00", sat, at(2026, 12, 6, 10, 0)}, // past today: tomorrow's
		{"20:00-22:00", sat, at(2026, 12, 5, 20, 0)},
		{"завтра 20:00–22:00", sat, at(2026, 12, 6, 20, 0)},
		{"ср 20:00-22:00", sat, at(2026, 12, 9, 20, 0)},
		{"ЗАВТРА", sat, day(2026, 12, 6)},
		{"  завтра  ", sat, day(2026, 12, 6)},
		{"завтра, после обеда 15:00", sat, at(2026, 12, 6, 15, 0)},
		{"в пт.", sat, day(2026, 12, 11)},
		{"next friday 18:00", mskAt(2026, 12, 8, 9, 0), at(2026, 12, 18, 18, 0)},
		{"в следующую пятницу", mskAt(2026, 12, 7, 9, 0), day(2026, 12, 18)},
		{"в пятницу", mskAt(2026, 12, 7, 9, 0), day(2026, 12, 11)},
		{"через 1 день", sat, day(2026, 12, 6)},
	}
	if len(cases) < 100 {
		t.Fatalf("only %d phrases", len(cases))
	}
	falsePrecision := 0
	for _, c := range cases {
		got, err := ResolveWhen(c.raw, c.anchor, defaultTZ)
		if err != nil {
			t.Errorf("%q: %v", c.raw, err)
			continue
		}
		if got.Fuzzy != c.w.fuzzy {
			if c.w.fuzzy {
				falsePrecision++
			}
			t.Errorf("%q: fuzzy %v, want %v", c.raw, got.Fuzzy, c.w.fuzzy)
		}
		if got.At != c.w.at.UnixMilli() || got.Precision != c.w.prec {
			t.Errorf("%q: %v %s, want %v %s", c.raw, time.UnixMilli(got.At).In(mskLoc), got.Precision, c.w.at, c.w.prec)
		}
	}
	if falsePrecision > 0 {
		t.Fatalf("false precision %d of %d", falsePrecision, len(cases))
	}
	for _, bad := range []string{"", "когда-нибудь", "25:00", "потом как-нибудь"} {
		if _, err := ResolveWhen(bad, sat, defaultTZ); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// Another zone: «завтра 9:00» said in Bali is 9:00 Bali time.
	w, err := ResolveWhen("завтра 9:00", time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC), "Asia/Makassar")
	if err != nil || w.At != time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("bali: %v %v", time.UnixMilli(w.At).UTC(), err)
	}
}

func TestV14WholeDayRangesAndDurations(t *testing.T) {
	base := time.Date(2026, 12, 5, 16, 19, 0, 0, time.UTC)
	tz := "Europe/Moscow"
	for _, tc := range []struct{ text, start, end string }{
		{"с 9 по 13 декабря", "2026-12-09 00:00", "2026-12-13 23:59"},
		{"15–25 января", "2027-01-15 00:00", "2027-01-25 23:59"},
		{"с 1 по 9 декабря", "2026-12-01 00:00", "2026-12-09 23:59"},
		{"28—29 февраля 2028", "2028-02-28 00:00", "2028-02-29 23:59"},
	} {
		got, err := ResolveWhen(tc.text, base, tz)
		stamp := func(v int64) string { return time.UnixMilli(v).In(markZone(tz)).Format("2006-01-02 15:04") }
		if err != nil || !got.Fuzzy || got.Precision != PrecDay || stamp(got.At) != tc.start || stamp(got.End) != tc.end {
			t.Fatal(tc.text, got, err)
		}
	}
	for _, bad := range []string{"с 31 по 13 декабря", "с 9 по 30 февраля 2027", "00–10 января", "30-31 апреля"} {
		if _, err := ResolveWhen(bad, base, tz); err == nil {
			t.Fatal("invalid dates wrapped", bad)
		}
	}
	for text, want := range map[string]int64{"1 день": 1, "2 дня": 2, "11 дней": 11} {
		got, err := ParseDuration(text)
		if err != nil || got != want*(24*time.Hour).Milliseconds() {
			t.Fatal(text, got, err)
		}
	}
	for _, bad := range []string{"11 рабочих дней", "11 дней или 12", "1000000000 дней", "0 дней", "-2 дня"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Fatal("ambiguous duration parsed", bad)
		}
	}
}
