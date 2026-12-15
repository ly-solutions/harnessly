package dot

import (
	"context"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

func TestV14SharedCalendarMonth(t *testing.T) {
	anchor := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	for _, text := range []string{"9 или 10 января", "9-го или 10-го января", "9–10.01", "9/10.01", "9th or 10th Jan", "Jan 9 or 10", "9 или 10.01.2027"} {
		t.Run(text, func(t *testing.T) {
			w, err := ResolveWhen(text, anchor, "UTC")
			if err != nil || !w.Fuzzy || time.UnixMilli(w.At).UTC().Format(time.DateOnly) != "2027-01-09" ||
				time.UnixMilli(w.End).UTC().Format("2006-01-02 15:04") != "2027-01-10 23:59" {
				t.Fatal(w, err)
			}
			quote := "Подойдёт " + text + " для поездки"
			r := v14Delta(t, quote)
			it := dotreport.Item{Kind: MarkWindow, Quote: quote, Text: "Отправление 9 или 10 января", Due: "2027-01-09T00:00:00+03:00", End: "2027-01-10T23:59:00+03:00"}
			if _, why := checkCaseItem(r, it, quote, nil, true); why != "" {
				t.Fatal(why)
			}
			it.End = "2027-01-11T23:59:00+03:00"
			if _, why := checkCaseItem(r, it, quote, nil, true); why == "" {
				t.Fatal("unconfirmed end")
			}
		})
	}
	if _, err := ResolveWhen("11 или 10 января", anchor, "UTC"); err == nil {
		t.Fatal("descending range guessed")
	}
	for _, q := range []string{"план до 20го в 23:59", "срок — 20 декабря до 23.59"} {
		it := dotreport.Item{Kind: MarkDeadline, Due: "2026-12-20T23:59:00+03:00", Quote: q, Text: "Сдать до 20 декабря в 23:59"}
		if _, why := checkCaseItem(v14Delta(t, q), it, q, nil, true); why != "" {
			t.Fatal(why, q)
		}
	}
}

func TestV14WindowCaptionMayRepeatTheInterval(t *testing.T) {
	quote := "потом 9 или 10 января в Сингапур"
	r := v14Delta(t, quote)
	it := dotreport.Item{Kind: MarkWindow, Quote: quote, Text: "Сингапур, начало 9 или 10 января",
		Label: "9 или 10 января", Due: "2027-01-09T00:00:00+03:00", End: "2027-01-10T23:59:59+03:00"}
	if _, why := checkCaseItem(r, it, quote, nil, true); why != "" {
		t.Fatal(why)
	}
	it.Kind, it.End = MarkDeadline, ""
	if _, why := checkCaseItem(r, it, quote, nil, true); why == "" {
		t.Fatal("one alternative became a firm deadline")
	}
	// A choice for a second leg cannot invalidate the first leg's firm date.
	quote = "Бали с 27.12, потом 9 или 10 января в Сингапур"
	first := dotreport.Item{Kind: MarkEvent, Quote: quote, Text: "Бали с 27.12", Due: "2026-12-27T00:00:00+08:00"}
	if _, why := checkCaseItem(v14Delta(t, quote), first, quote, nil, true); why != "" {
		t.Fatal(why)
	}
}

func TestV14TemporalEventKeepsExplicitLocalDate(t *testing.T) {
	at := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	for _, zone := range []string{"+08:00", "+05:30", "-09:00"} {
		it := dotreport.Item{Kind: MarkEvent, Due: "2026-12-27T00:00:00" + zone, Text: "Поездка"}
		m, err := markOfItem(it, at)
		if err != nil {
			t.Fatal(err)
		}
		if stamp := time.UnixMilli(m.At).In(markZone(m.TZ)).Format(time.RFC3339); stamp != it.Due {
			t.Errorf("%s became %s", it.Due, stamp)
		}
		it.TZ = "Europe/Moscow"
		m, err = markOfItem(it, at)
		if err != nil || m.TZ != it.TZ {
			t.Fatal("named zone lost", m, err)
		}
	}
}

func TestV14TemporalNameMustBelongToThisEvent(t *testing.T) {
	const q = "сдаём до 20.12, 23:59 по Москве"
	const body = "Выложила ДЗ 5 (hw5), " + q
	s, _, _, _ := setupDot(t)
	one := func(input, key, label string, want bool) {
		t.Helper()
		r := v14Delta(t, input)
		it := dotreport.Item{Kind: MarkDeadline, Case: "dw_work", Key: key, Text: label, Label: "ДЗ 5 до 20 декабря", Quote: q, Due: "2026-12-20T23:59:00+03:00"}
		if _, why := s.checkTemporalItem(context.Background(), r, it, body+" "+input, nil, map[string]bool{"dw_work": true}); (why == "") != want {
			t.Errorf("%s: want accepted %v, got %s", input, want, why)
		}
	}
	one(body, "дз5", "ДЗ 5 сдать до 20.12.2026 23:59", true)
	one(body, "дз6", "ДЗ 5 сдать до 20.12", false)
	one(body, "дз5", "ДЗ 5 за 5 рублей до 20.12", false)
	one(q, "дз5", "ДЗ 5 сдать до 20.12", false)
	one("ДЗ 55, "+q, "дз5", "ДЗ 5 до 20 декабря", false)
	one("ДЗ 5 ДЗ 6, "+q, "дз5", "ДЗ 5 до 20 декабря", false)
	one("ДЗ 5 на 16 декабря, "+q, "дз5", "ДЗ 5 до 20 декабря", false)
}

func TestV14ExplicitReplacementIsDifferentFromANewClaim(t *testing.T) {
	anchor := time.Date(2026, 12, 3, 11, 0, 0, 0, time.UTC)
	for _, q := range []string{
		"Срок сдачи сдвигается на 18 декабря", "Срок 18.12 (вместо 15.12)",
		"Срок — 18.12.2026 (было 15.12.2026)", "Срок сдачи — теперь 18.12, а не 15.12.",
		"дедлайн 18.12 (не 15.12)", "Срок сдвигаем с 15 на 18 декабря", "18 декабря вместо 15-го",
	} {
		if !confirmsDateChange(q, anchor, "18.12.2026") || confirmsDateChange(q, anchor, "15.12.2026") {
			t.Error("wrong direction", q)
		}
	}
	for _, q := range []string{
		"срок сдачи — 18.12", "Срок 18.12 (вместо 15.12)?", "Возможно, срок 18.12 (не 15.12)",
		"Не утверждаем 18.12 (вместо 15.12)", "Срок 15.12 (было 18.12)", "Вместо 18.12 пока ничего",
	} {
		if confirmsDateChange(q, anchor, "18.12.2026") {
			t.Error("unconfirmed change", q)
		}
	}
}
