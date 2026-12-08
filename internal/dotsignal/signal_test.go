package dotsignal

import (
	"slices"
	"testing"
)

func TestDetectFindsTheSignalsOfMessagesThatMatter(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		// The message 357215 of 05.12, as Telegram gave it: it must pass.
		{"Дедлайны\n    \n    • дз4 — Software Engineering 1: многопоточное программирование (2026/2027 модули: 1,2)\n      2026-12-06 23:59 (1 дн.)\n    • дз5 — Software Engineering 1: многопоточное программирование (2026/2027 модули: 1,2)\n      2026-12-08 23:59 (3 дн.)\n    • дз8 — штиль\n      2026-12-08 23:59 (3 дн.)\n    • дз 4 — data engineering 2\n      2026-12-09 22:00 (4 дн.)", []string{Time}},
		{"Решили отказаться от PostgreSQL в пользу ClickHouse", []string{Decision}},
		{"По HRN-2041 ждём твоего согласования", []string{Dependency}},
		{"Встречу перенесли на четверг", []string{Change}},
		{"Прод упал, не проходят оплаты", []string{Problem}},
		{"Срочно глянь, плиз", []string{Attention, CallToAction}},
		{"Созвон отменили", []string{Cancellation}},
		{"Пришли отчёт завтра", []string{CallToAction, Time}},
		{"Напоминаю: сдача до пятницы", []string{Time, Warning}},
	} {
		got := Detect(c.text)
		for _, w := range c.want {
			if !slices.Contains(got, w) {
				t.Errorf("%q: %v lacks %s", c.text, got, w)
			}
		}
		if !Worth(got, false) {
			t.Errorf("%q must pass the stage even in a group: %v", c.text, got)
		}
	}
}

func TestDetectLeavesChatterOfAGroupOut(t *testing.T) {
	for _, text := range []string{"ахаха", "Да", "соннет 5>астра6 и сол 6.2", "у меня все грузит вроде", "а насколько вы опытный",
		"Я тоже хостел на распбери, нормально, 30-40 игроков (1.20.1 фабрик было)", "Это как?)", "без проблем", "🤨", ""} {
		if got := Detect(text); Worth(got, false) {
			t.Errorf("%q is chatter, yet %v", text, got)
		}
	}
	if !Worth(nil, true) {
		t.Error("a message addressed to the person always passes")
	}
}

func TestFactRoundTrip(t *testing.T) {
	if s, ok := Decode(""); ok || s != nil {
		t.Error("no fact is not checked")
	}
	if s, ok := Decode(None); !ok || len(s) != 0 {
		t.Error("none is checked, without signals")
	}
	if s, ok := Decode(Encode([]string{Time, CallToAction, "bogus"})); !ok || !slices.Equal(s, []string{Time, CallToAction}) {
		t.Errorf("round trip: %v", s)
	}
}
