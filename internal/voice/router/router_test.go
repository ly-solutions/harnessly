package router

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var req = Request{
	Task: "открой настройки",
	Chats: []Chat{
		{ID: "c1", Title: "Лендинг", Current: true, State: "asks", Ask: &Ask{Question: "Какой цвет?", Options: []string{"синий", "красный"}}},
		{ID: "c2", Title: "Бэкенд", State: "needs_permission", Permission: "npm test"},
	},
	Catalog: Catalog{
		Pages:    []Choice{{ID: "home", Label: "Главная"}, {ID: "settings", Label: "Настройки"}},
		Sections: []Choice{{ID: "voice", Label: "Голос"}},
		Themes:   []Choice{{ID: "dark", Label: "Тёмная"}, {ID: "light", Label: "Светлая"}},
		Settings: []Setting{{Key: "enterSends", Label: "Enter отправляет", Values: []string{"on", "off"}}},
	},
}

func TestParseTakesTheFirstObject(t *testing.T) {
	p, err := Parse("```json\n{\"say\":\"ок\",\"actions\":[{\"do\":\"theme\",\"value\":\"light\"}]}\n```{\"say\":\"x\"}")
	if err != nil || p.Say != "ок" || len(p.Actions) != 1 {
		t.Fatalf("got %+v %v", p, err)
	}
	if _, err := Parse("no json here"); err == nil {
		t.Fatal("want an error")
	}
}

func TestCleanKeepsOnlyWhatThePageCanDo(t *testing.T) {
	yes := true
	got := Clean([]Action{
		{Do: DoTheme, Value: "Светлая"},
		{Do: DoTheme, Value: "neon"},
		{Do: DoOpen, Page: "settings", Section: "nope"},
		{Do: DoOpen, Page: "galaxy"},
		{Do: DoAnswer, Chat: "Лендинг", Option: 2},
		{Do: DoAnswer, Chat: "zzz", Option: 1},
		{Do: DoPermit, Chat: "c2", Allow: &yes},
		{Do: DoPermit, Chat: "c2"},
		{Do: DoSend, Chat: "c2", Text: " "},
		{Do: DoSetting, Key: "enterSends", Value: "maybe"},
		{Do: "launch_rockets"},
		{Do: DoMood, Value: "joy"},
	}, req)
	want := []string{"theme:light", "open:settings:", "answer:c1", "permit:c2", "mood:joy"}
	var have []string
	for _, a := range got {
		switch a.Do {
		case DoTheme, DoMood:
			have = append(have, a.Do+":"+a.Value)
		case DoOpen:
			have = append(have, a.Do+":"+a.Page+":"+a.Section)
		default:
			have = append(have, a.Do+":"+a.Chat)
		}
	}
	if strings.Join(have, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", have, want)
	}
}

func TestRouteRecallsInASecondRound(t *testing.T) {
	var prompts []string
	r := Router{
		Ask: func(_ context.Context, _, prompt string) (string, error) {
			prompts = append(prompts, prompt)
			if len(prompts) == 1 {
				return `{"say":"сейчас вспомню","actions":[{"do":"recall","query":"тарифы"}]}`, nil
			}
			return `{"say":"вчера решили три тарифа","mood":"joy","actions":[]}`, nil
		},
		Recall: func(_ context.Context, q string) []string {
			return []string{"тарифы: три тарифа, 0/20/50"}
		},
	}
	p, err := r.Route(context.Background(), Request{Task: "помнишь про тарифы?"})
	if err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "три тарифа, 0/20/50") {
		t.Fatalf("second round did not get the recall: %v", prompts)
	}
	if p.Say != "вчера решили три тарифа" || len(p.Actions) != 0 || len(p.Recalled) != 1 {
		t.Fatalf("got %+v", p)
	}
}

func TestPromptListsChatsQuestionsAndCatalog(t *testing.T) {
	s := Prompt(req, nil)
	for _, w := range []string{"id=c1 «Лендинг» [CURRENT]", "ASKS: Какой цвет?", "2. красный", "WANTS PERMISSION: npm test",
		"settings («Настройки»)", "light («Светлая»)", "setting enterSends"} {
		if !strings.Contains(s, w) {
			t.Errorf("prompt misses %q", w)
		}
	}
}

func TestMemoryRecallerFindsByStems(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "proj", "memory")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("pricing.md", "---\nname: pricing\ndescription: тарифная сетка продукта\n---\nТри тарифа: бесплатный, про, команда.")
	write("other.md", "---\nname: other\ndescription: деплой по пятницам запрещён\n---\nНе катим в пятницу.")
	got := MemoryRecaller(root)(context.Background(), "помнишь, мы обсуждали тарифы?")
	if len(got) != 1 || !strings.Contains(got[0], "Три тарифа") {
		t.Fatalf("got %v", got)
	}

	// Extra memory directory outside <root>/*/memory (e.g. autoMemoryDirectory in settings.json).
	extra := t.TempDir()
	if err := os.WriteFile(filepath.Join(extra, "shared.md"), []byte("---\nname: shared\ndescription: общая память агентов\n---\nПодключена через autoMemoryDirectory."), 0o644); err != nil {
		t.Fatal(err)
	}
	gotExtra := MemoryRecaller(root, extra)(context.Background(), "общая память")
	if len(gotExtra) != 1 || !strings.Contains(gotExtra[0], "autoMemoryDirectory") {
		t.Fatalf("gotExtra %v", gotExtra)
	}
}

func TestAssistantTurnsAgentIntoSendOrNewChat(t *testing.T) {
	a := Request{Mode: ModeAssistant, Focus: "c2", Chats: req.Chats}
	got := Clean([]Action{{Do: DoAgent, Text: "сделай X"}, {Do: DoAgent, Text: " "}}, a)
	if len(got) != 1 || got[0].Do != DoSend || got[0].Chat != "c2" || got[0].Text != "сделай X" {
		t.Fatalf("focus: %+v", got)
	}
	for _, focus := range []string{"", "gone"} {
		a.Focus = focus
		got = Clean([]Action{{Do: DoAgent, Text: "сделай X"}}, a)
		if len(got) != 1 || got[0].Do != DoNewChat || got[0].Text != "сделай X" || got[0].Chat != "" {
			t.Fatalf("focus %q: %+v", focus, got)
		}
	}
	// A chat's own voice keeps its agent action.
	if got = Clean([]Action{{Do: DoAgent, Text: "x"}}, Request{Focus: "c2", Chats: req.Chats}); got[0].Do != DoAgent {
		t.Fatalf("%+v", got)
	}
}

func TestFocusAndStopChatNeedAKnownChat(t *testing.T) {
	got := Clean([]Action{{Do: DoFocus, Chat: "Бэкенд"}, {Do: DoStopChat, Chat: "c1"}, {Do: DoFocus, Chat: "zzz"}, {Do: DoStopChat}}, req)
	if len(got) != 2 || got[0].Chat != "c2" || got[1].Do != DoStopChat || got[1].Chat != "c1" {
		t.Fatalf("%+v", got)
	}
}

func TestAssistantRoutePlansThroughTheRules(t *testing.T) {
	var instr, prompt string
	r := Router{Ask: func(_ context.Context, i, p string) (string, error) {
		instr, prompt = i, p
		return `{"say":"передал","actions":[{"do":"agent","text":"проверь тесты"}]}`, nil
	}}
	p, err := r.Route(context.Background(), Request{Task: "проверь тесты", Mode: ModeAssistant, Focus: "c1", Chats: req.Chats})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Actions) != 1 || p.Actions[0].Do != DoSend || p.Actions[0].Chat != "c1" {
		t.Fatalf("%+v", p.Actions)
	}
	if !strings.Contains(instr, "NEVER plan \"agent\"") || !strings.Contains(instr, `"do":"stop_chat"`) || !strings.Contains(prompt, "Chat in focus: id=c1") {
		t.Fatal("assistant rules or focus missing")
	}
	if i := InstructionsFor(Request{}); strings.Contains(i, "NEVER plan") || !strings.Contains(i, `"do":"focus"`) {
		t.Fatal("chat voice instructions wrong")
	}
}

func TestRouteReadsChatsAndAnswersItself(t *testing.T) {
	var prompts []string
	var read []string
	r := Router{
		Ask: func(_ context.Context, _, prompt string) (string, error) {
			prompts = append(prompts, prompt)
			if len(prompts) == 1 {
				return `{"say":"секунду","actions":[{"do":"read_chat","chat":"Лендинг"},{"do":"read_chat","chat":"zzz"},{"do":"recall","query":"лендинг"}]}`, nil
			}
			return `{"say":"В «Лендинге» агент собрал hero и ждёт цвета.","actions":[{"do":"show","what":"chats"}]}`, nil
		},
		Recall: func(_ context.Context, q string) []string { return []string{"лендинг: синий бренд"} },
		ReadChat: func(_ context.Context, id string) (string, error) {
			read = append(read, id)
			return "person: собери hero\nagent: собрал hero, какой цвет?", nil
		},
	}
	p, err := r.Route(context.Background(), Request{Task: "что там с лендингом?", Mode: ModeAssistant,
		Chats: []Chat{{ID: "c1", Title: "Лендинг"}, {ID: "c2", Title: "Бэкенд"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 1 || read[0] != "c1" {
		t.Fatalf("read %v, want the named chat only", read)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "собрал hero, какой цвет?") ||
		!strings.Contains(prompts[1], "синий бренд") || !strings.Contains(prompts[1], "«Лендинг» (id=c1) as read now") {
		t.Fatalf("second round did not get the chat and the memory: %v", prompts)
	}
	if len(p.Read) != 1 || len(p.Recalled) != 1 || len(p.Actions) != 1 || p.Actions[0].Do != DoShow {
		t.Fatalf("got %+v", p)
	}
}

func TestAssistantRulesAnswerQuestionsThemselves(t *testing.T) {
	in := InstructionsFor(Request{Mode: ModeAssistant})
	for _, w := range []string{`{"do":"read_chat"`, "are yours to answer", "Never send a question to an agent"} {
		if !strings.Contains(in, w) {
			t.Errorf("assistant rules miss %q", w)
		}
	}
}

func TestAssistantRouteFallsBackToPlainTextInsteadOf502(t *testing.T) {
	r := Router{Ask: func(_ context.Context, _, _ string) (string, error) {
		return "Решение понадобится, когда разберём варианты по голосу и памяти.", nil
	}}
	p, err := r.Route(context.Background(), Request{Task: "когда от меня нужно решение?", Mode: ModeAssistant})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(p.Say, "Решение понадобится") || len(p.Actions) != 0 {
		t.Fatalf("got %+v", p)
	}
	// Truncated/broken JSON still returns ErrNoPlan so JSON errors are not spoken aloud.
	broken := Router{Ask: func(_ context.Context, _, _ string) (string, error) {
		return `{"say":"обрезалось`, nil
	}}
	if _, err := broken.Route(context.Background(), Request{Task: "тест", Mode: ModeAssistant}); err == nil {
		t.Fatal("broken JSON must still fail")
	}
}

func TestMatchLinesFindsPastTalkByStems(t *testing.T) {
	lines := []string{
		"person: вчера смотрел Голодные игры",
		"assistant: советую Сквозь снег",
		"person: а ещё бегущий в лабиринте",
	}
	got := MatchLines(lines, "что я смотрел про голодные", 2)
	if len(got) != 1 || !strings.Contains(got[0], "Голодные игры") {
		t.Fatalf("got %v", got)
	}
}
