package dot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

func TestV14TemporalCalendarEvidence(t *testing.T) {
	for _, tt := range []struct {
		name, quote, display, due string
		ok                        bool
	}{
		{"year boundary", "Рейс с 09 января перенесли на 10 января, вылет 11:40", "Рейс 10.01.2027, вылет 11:40 (был 9 января)", "2027-01-10T11:40:00+08:00", true},
		{"D M", "Рейс теперь 10.01", "Рейс 10 января 2027", "2027-01-10", true},
		{"English", "Release moved from Dec 15 to Dec 17", "Релиз 17 декабря", "2026-12-17", true},
		{"dot and name", "Новый срок 17 декабря", "Срок 17.12", "2026-12-17", true},
		{"date of a different year", "Срок 17 декабря 2027", "Срок 17 декабря 2026", "2026-12-17", false},
		{"invented due", "Рейс 10 января", "Рейс 10 января", "2027-01-12", false},
		{"mismatched month", "Рейс 10 января", "Рейс 10 февраля", "2027-01-10", false},
		{"amount outside of date", "Встреча 10.01", "Встреча 10 января за 10 рублей", "2027-01-10", false},
		{"decimal amount", "Пример 10.01 руб.", "Встреча 10 января", "2027-01-10", false},
		{"version", "Версия 10.01", "Встреча 10 января", "2027-01-10", false},
		{"external identifier", "ABC10.01", "Встреча 10 января", "2027-01-10", false},
		{"created vs delivered", "Оформлено 15.01, доставка 18.01", "Доставка", "2027-01-15T13:00:00+03:00", false},
		{"wrong predicate across dates", "Оплата 05.01, возврат 09.01", "Оплата 9 января", "2027-01-09", false},
		{"invented time", "Рейс 10 января", "Рейс 10.01 в 11:41", "2027-01-10T11:41:00+08:00", false},
		{"invented handle", "Рейс 10 января", "Рейс 10 января для @example", "2027-01-10", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := v14Delta(t, tt.quote)
			it := dotreport.Item{Kind: MarkEvent, Text: tt.display, Due: tt.due, Quote: tt.quote}
			if _, why := checkCaseItem(r, it, tt.quote, nil, true); (why == "") != tt.ok {
				t.Fatalf("want accepted %v, got %q", tt.ok, why)
			}
		})
	}
	// Calendar equivalence cannot repair a fabricated quote.
	r := v14Delta(t, "Вылет 09 января")
	it := dotreport.Item{Kind: MarkEvent, Text: "Вылет 9 января", Due: "2027-01-09", Quote: "Вылет 9 января"}
	if _, why := checkCaseItem(r, it, "Вылет 09 января", nil, true); why == "" {
		t.Fatal("a paraphrase replaced a literal citation")
	}
}

func TestV14FactsWithCalendarDatesStillNeedLiteralEvidence(t *testing.T) {
	for _, tt := range []struct {
		quote, description string
		ok                 bool
	}{
		{"Билеты 27.12, рейс SU 292, багаж 2 места", "Перелёт 27 декабря, рейс SU 292, багаж 2 места", true},
		{"Flight Dec 27, seat 18", "Рейс 27.12, место 18", true},
		{"Рейс 27.12", "Рейс 28 декабря", false},
		{"Рейс 27.12", "Рейс 27 января", false},
		{"Рейс 27.12", "Рейс 27 декабря, багаж 27 мест", false},
		{"Рейс 27.12", "Рейс 27 декабря в 08:15", false},
		{"Рейс 27.12", "Рейс 27 декабря у @other", false},
		{"Цена 27.12", "Рейс 27 декабря", false},
		{"Цена 27.12 руб.", "Рейс 27 декабря", false},
		{"Сборка 27.12", "Встреча 27 декабря", false},
		{"Встреча в четверг", "Встреча 10 декабря", false},
		{"Оплата 27.12", "Возврат 27 декабря", false},
	} {
		item := dotreport.Item{Kind: "fact", Text: tt.description, Quote: tt.quote}
		if _, why := checkCaseItem(v14Delta(t, tt.quote), item, tt.quote, nil, false); (why == "") != tt.ok {
			t.Errorf("%s to %s: expected %t, reason %q", tt.quote, tt.description, tt.ok, why)
		}
	}
	item := dotreport.Item{Kind: "fact", Text: "Рейс 27.12", Quote: "Рейс 27 декабря"}
	if _, why := checkCaseItem(v14Delta(t, "Рейс 27.12"), item, "Рейс 27.12", nil, false); why == "" {
		t.Fatal("rewrote a missing quote")
	}
}

func TestV14TemporalRescheduleHasADirection(t *testing.T) {
	at := time.Date(2026, 12, 3, 5, 0, 0, 0, time.UTC)
	for _, quote := range []string{"Срок перенесли с 15.12 на 18.12", "Срок 18 декабря вместо 15 декабря",
		"15.12 → 18.12", "New deadline: Dec 18 (was Dec 15)", "срок сдвинули на 18 декабря"} {
		if !confirmsDateChange(quote, at, "18.12.2026") || confirmsDateChange(quote, at, "15.12.2026") {
			t.Errorf("change reversed or lost for %q", quote)
		}
	}
	for _, quote := range []string{"Срок 18.12", "Срок не переносим на 18.12", "Срок перенесли на 18.12?",
		"Если срок сдвинули на 18.12", "Перенесли вылет на 12.12. Срок отчёта 18.12", "Срок 18.12. Переносим созвон на 20.12"} {
		if confirmsDateChange(quote, at, "18.12.2026") {
			t.Errorf("uncertain date taken as an agreement: %q", quote)
		}
	}
}

func TestV14TemporalConflictProtectedAtWrite(t *testing.T) {
	for _, tt := range []struct {
		name, quote       string
		byKey, own, moved bool
	}{
		{"explicit ID", "Итоги, срок отчёта 22.12", false, false, false},
		{"implicit key", "По письму срок 22 декабря", true, false, false},
		{"explicit move", "Срок перенесли с 20.12 на 22.12", false, false, true},
		{"owner", "Срок отчёта 22.12", true, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			s, _, _, _ := setupDot(t)
			c := newCase(t, s, "Report")
			r := v14Delta(t, tt.quote)
			r.WatchItemID = c.ID
			if tt.own {
				r.SourceKind = SourceOwn
			}
			m, _, err := s.UpsertMark(ctx, r.UserID, c.ID, CaseMark{Key: "report", Label: "Отчёт", Kind: MarkDeadline,
				At: time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC).UnixMilli()}, "agreed", "")
			if err != nil {
				t.Fatal(err)
			}
			old, err := s.AddCaseFact(ctx, r.UserID, c.ID, CaseFact{Text: "Срок отчёта 20.12", Subject: "срок", SourceKind: "message"}, "")
			if err != nil {
				t.Fatal(err)
			}
			it := dotreport.Item{Case: c.ID, Kind: MarkDeadline, Key: "report", Supersedes: m.ID, Due: "2026-12-22",
				Text: "Отчёт 22 декабря", Quote: tt.quote, Scores: conf(.95)}
			if tt.byKey {
				it.Supersedes = ""
			}
			fact := dotreport.Item{Case: c.ID, Kind: "fact", Subject: "срок", Text: "Срок отчёта 22.12",
				Status: FactSupersede, Why: "модель уверена, что перенесли", Quote: tt.quote, Scores: conf(.95)}
			if strings.Contains(tt.quote, "декабря") {
				fact.Text = "Срок отчёта 22 декабря"
			}
			layers := dotreport.Layers{Temporal: []dotreport.Item{it}, Knowledge: []dotreport.Item{fact}}
			rep := WorkerReport{RunID: r.ID, RoutineArtifacts: []map[string]any{layersArtifact(layers)}}
			s.applyCaseReport(ctx, r, &rep, map[string]bool{})
			got := caseOf(t, s, c.ID)
			active := 0
			for _, mark := range got.Marks {
				if mark.live() {
					active++
					if (mark.ID == m.ID) == tt.moved {
						t.Fatalf("wrong active deadline %+v", mark)
					}
				}
			}
			if active != 1 || len(got.Facts) != 2 {
				t.Fatal("lost history", active, got.Facts, got.Log)
			}
			for _, f := range got.Facts {
				if f.ID == old && (f.ReplacedBy != "") != tt.moved {
					t.Fatal("wrong fact was replaced", f)
				}
				if f.ID != old && (f.DisputedWith != "") == tt.moved {
					t.Fatal("missing or unexpected dispute", f)
				}
			}
			if !tt.moved && strings.Contains(got.Notes, "22") {
				t.Fatal("unconfirmed date copied into memory", got.Notes)
			}
		})
	}
}

func TestV14TemporalInheritedVersionScopedToMark(t *testing.T) {
	ctx := context.Background()
	s, _, _, _ := setupDot(t)
	c, unrelated := newCase(t, s, "Mobile"), newCase(t, s, "Server")
	r := v14Delta(t, "Релиз переносим с 15.12 на 17.12")
	r.WatchItemID = c.ID
	m, _, err := s.UpsertMark(ctx, "u1", c.ID, CaseMark{Kind: MarkEvent, Label: "Релиз 3.2",
		At: time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC).UnixMilli()}, "scheduled", "")
	if err != nil {
		t.Fatal(err)
	}
	it := dotreport.Item{Case: c.ID, Kind: MarkEvent, Label: "Релиз 3.2 · 17.12", Supersedes: m.ID,
		Text: "Релиз 3.2 перенесён на 17 декабря", Quote: "Релиз переносим с 15.12 на 17.12", Due: "2026-12-17", Scores: conf(.95)}
	check := func(next dotreport.Item, want bool) {
		t.Helper()
		if _, why := s.checkTemporalItem(ctx, r, next, it.Quote, nil, map[string]bool{c.ID: true, unrelated.ID: true}); (why == "") != want {
			t.Fatalf("unexpected check: want %v, got %q, item %+v", want, why, next)
		}
	}
	check(it, true)
	for _, text := range []string{"Релиз 3.20", "Релиз 3.2, бюджет 3.2", "Релиз 3.2, бюджет 960", "Релиз 3.2 @unknown"} {
		next := it
		next.Text = text
		check(next, false)
	}
	other := it
	other.Case = unrelated.ID
	check(other, false)
	other = it
	other.Supersedes = "mk_missing"
	check(other, false)
	if err := s.applyBoundMarkItem(ctx, r, c.ID, other, "event", "ev", time.Now(), nil); !errors.Is(err, errAmbiguousMark) {
		t.Fatalf("unknown mark created or matched instead: %v", err)
	}
	rep := WorkerReport{RunID: r.ID, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Temporal: []dotreport.Item{it}})}}
	s.applyCaseReport(ctx, r, &rep, map[string]bool{})
	got := caseOf(t, s, c.ID)
	if len(got.Marks) != 2 {
		t.Fatal(got.Marks, got.Log)
	}
	for _, mark := range got.Marks {
		if mark.live() && (mark.Label != it.Label || time.UnixMilli(mark.At).In(markZone(mark.TZ)).Day() != 17) {
			t.Fatal("stored the normalized proof instead of the original label", mark)
		}
	}
	check(it, false)
}
