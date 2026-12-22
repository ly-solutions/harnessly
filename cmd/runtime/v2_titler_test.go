package main

import (
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestCleanTitleTakesTheTitleOutOfWhatTheAgentSaid(t *testing.T) {
	for in, want := range map[string]string{
		"Доступ к dev-машине\n":                 "Доступ к dev-машине",
		"\"Редизайн дашборда.\"":                "Редизайн дашборда",
		"Title: «Правки лендинга»\n\nПочему...": "Правки лендинга",
		"## Fix login flow":                     "Fix login flow",
		"  \n\n":                                "",
	} {
		if got := cleanTitle(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := cleanTitle(strings.Repeat("я", 200)); len([]rune(got)) != titleMaxRunes+1 {
		t.Errorf("a long one is cut: %d", len([]rune(got)))
	}
}

func TestCleanSummaryKeepsFourPlainLinesWithoutCode(t *testing.T) {
	for in, want := range map[string]string{
		"Сделал форму.\n\nЖдёт проверки.\n":                 "Сделал форму.\nЖдёт проверки.",
		"- **Сделал** форму\n- проверил `go test`\n":        "Сделал форму\nпроверил go test",
		"Готово.\n```\nexport TOKEN=abc\n```\nЖдёт ответа.": "Готово.\nЖдёт ответа.",
		"раз\nдва\nтри\nчетыре\nпять":                       "раз\nдва\nтри\nчетыре",
		"   \n": "",
	} {
		if got := cleanSummary(in); got != want {
			t.Errorf("cleanSummary(%q) = %q, want %q", in, got, want)
		}
	}
	if !strings.Contains(summaryPrompt("m", []string{"a", "b"}), "Never quote commands") {
		t.Error("the prompt forbids commands and secrets")
	}
}

func TestSummaryModelFallsBackToTheCheapOne(t *testing.T) {
	s := newV2Summarizer(&v2Titler{}, t.TempDir())
	s.models = func(p wire.Provider) []wire.AgentModel {
		return []wire.AgentModel{{ID: "gpt-5"}, {ID: "gpt-5-mini"}}
	}
	for _, c := range []struct {
		p      wire.Provider
		picked string
		want   string
	}{
		{wire.ProviderClaude, "", "haiku"},
		{wire.ProviderClaude, "opus", "opus"},
		{wire.ProviderCodex, "", "gpt-5-mini"},
		{wire.ProviderCodex, "gpt-5", "gpt-5"},
	} {
		if got := s.modelFor(c.p, c.picked); got != c.want {
			t.Errorf("modelFor(%s, %q) = %q, want %q", c.p, c.picked, got, c.want)
		}
	}
	s.models = func(wire.Provider) []wire.AgentModel { return []wire.AgentModel{{ID: "gpt-5"}} }
	if got := s.modelFor(wire.ProviderCodex, ""); got != "" {
		t.Errorf("no mini: %q", got)
	}
}
