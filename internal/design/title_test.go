package design

import (
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestTitleFromBrief(t *testing.T) {
	for _, tc := range []struct {
		brief string
		kind  wire.DesignKind
		want  string
	}{
		{
			brief: "Привет, надо сделать презентацию про продукт для инвесторов на демо день",
			kind:  wire.DesignSlides,
			want:  "Презентацию про продукт для инвесторов на демо",
		},
		{
			brief: "Привет! Помоги пожалуйста нарисовать лендинг кофейни. Там должны быть фото.",
			kind:  wire.DesignSite,
			want:  "Лендинг кофейни",
		},
		{
			brief: "Hi, please create a pitch deck for Acme",
			kind:  wire.DesignSlides,
			want:  "Pitch deck for Acme",
		},
		{
			brief: "   ",
			kind:  wire.DesignSlides,
			want:  defaultKindTitle(wire.DesignSlides),
		},
	} {
		if got := TitleFromBrief(tc.brief, tc.kind); got != tc.want {
			t.Errorf("TitleFromBrief(%q) = %q, want %q", tc.brief, got, tc.want)
		}
	}
}

func TestIsBriefDerivedTitle(t *testing.T) {
	brief := "Привет, надо сделать презентацию про продукт для инвесторов"
	if !IsBriefDerivedTitle("Привет, надо сделать презентацию про проду…", brief, wire.DesignSlides) {
		t.Fatal("truncated brief should be detected as brief-derived")
	}
	if !IsBriefDerivedTitle(TitleFromBrief(brief, wire.DesignSlides), brief, wire.DesignSlides) {
		t.Fatal("TitleFromBrief output should be detected as brief-derived")
	}
	if IsBriefDerivedTitle("Acme Pitch", brief, wire.DesignSlides) {
		t.Fatal("explicit custom title must not be treated as brief-derived")
	}
}
