package design

import (
	"strings"
	"testing"
)

func deckOf(facts ...slideFacts) []factSlide {
	out := make([]factSlide, len(facts))
	for i, f := range facts {
		out[i] = factSlide{Title: string(rune('A' + i)), Facts: f}
	}
	return out
}

func deckRules(list []SlideFinding) map[string][]string {
	out := map[string][]string{}
	for _, f := range list {
		out[f.Rule] = f.Slides
	}
	return out
}

func TestDeckFindingsCompareSlides(t *testing.T) {
	a := strings.Repeat("T", 12) + strings.Repeat("c", 36) + strings.Repeat(".", 36)
	other := func(ch string, at int) string {
		return strings.Repeat(".", at) + strings.Repeat(ch, 14) + strings.Repeat(".", 70-at)
	}
	varied := deckOf(slideFacts{Cells: other("T", 0)}, slideFacts{Cells: other("t", 20), Cards: 3}, slideFacts{Cells: other("p", 40)}, slideFacts{Cells: other("T", 60), Tinted: true}, slideFacts{Cells: a, Kicker: "x"})
	if got := deckFindings(varied); len(got) != 0 {
		t.Errorf("a varied deck: %+v", got)
	}
	same := slideFacts{Cells: a, Cards: 4, Pills: 1, Kicker: "01 · Market", Tinted: true, TitleX: 106, TitleY: 130, TitleSize: 53}
	off := same
	off.TitleX, off.TitleSize = 160, 80
	got := deckRules(deckFindings(deckOf(same, same, same, off)))
	for _, rule := range []string{"same-layout", "card-grid", "kicker", "pills", "tinted-titles"} {
		if len(got[rule]) != 4 {
			t.Errorf("%s: %v", rule, got[rule])
		}
	}
	for _, rule := range []string{"title-margin", "title-size"} {
		if len(got[rule]) != 1 || got[rule][0] != "D" {
			t.Errorf("%s: %v", rule, got[rule])
		}
	}
	// Three slides are too few to call a deck monotonous.
	if got := deckFindings(deckOf(same, same, same)); len(got) != 0 {
		t.Errorf("three slides: %+v", got)
	}
}

func TestEveryRuleHasWords(t *testing.T) {
	for rule, r := range slideRules {
		if r.en == "" || r.ru == "" || (r.level != SlideError && r.level != SlideWarning) || !strings.Contains(deckLintJS, "'"+rule+"'") {
			t.Errorf("%s: %+v", rule, r)
		}
	}
	if got := sayReading("%[1]v of %[2]v", 15.71, 24); got != "15.7 of 24" {
		t.Error(got)
	}
	if out := wordSlideFindings([]rawFinding{{Rule: "edge"}, {Rule: "nope"}, {Rule: "emoji", Text: "x"}}); len(out) != 2 || out[0].Rule != "emoji" {
		t.Errorf("errors first, unknown rules dropped: %+v", out)
	}
	if out := wordSlideFindings([]rawFinding{{Rule: "small-text", N: 15.7, Limit: 24}, {Rule: "small-text", N: 23.4, Limit: 24}}); out[0].Level != SlideError || out[1].Level != SlideWarning {
		t.Errorf("type a little under the size fails the check: %+v", out)
	}
}
