package runnerwork

import (
	"strings"
	"testing"
)

func TestClaudePlanAndAction(t *testing.T) {
	lines := strings.Join([]string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TodoWrite","input":{"todos":[{"content":"Найти, где сравниваются события","status":"completed"},{"content":"Сделать ключ","activeForm":"Делаю ключ без счётчика","status":"in_progress"},{"content":"Тесты","status":"pending"}]}}]}}`,
		`{"type":"user","message":{"content":"ok"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/w/internal/dot/scout.go"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./internal/dot","description":"Гоняю тесты dot"}}]}}`,
	}, "\n")
	r := FromLines([]byte(lines))
	if len(r.Plan) != 3 || r.Plan[0].State != "done" || r.Plan[1].State != "now" || r.Plan[1].Text != "Делаю ключ без счётчика" || r.Plan[2].State != "next" {
		t.Fatalf("plan: %+v", r.Plan)
	}
	if r.Said != "" {
		t.Fatalf("said: %q", r.Said)
	}
	if r.Action != "гоняю тесты dot" {
		t.Fatalf("action: %q", r.Action)
	}
}

func TestCodexPlan(t *testing.T) {
	line := `{"type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{\"plan\":[{\"step\":\"Собрать даты\",\"status\":\"completed\"},{\"step\":\"Сравнить цены\",\"status\":\"in_progress\"}]}"}}` + "\n" +
		`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"cd /w && go test ./...\"}"}}`
	r := FromLines([]byte(line))
	if len(r.Plan) != 2 || r.Plan[1].State != "now" || r.Action != "гоняю тесты" {
		t.Fatalf("codex: %+v", r)
	}
}

func TestSay(t *testing.T) {
	for _, c := range []struct {
		name string
		in   map[string]any
		want string
	}{
		{"Edit", map[string]any{"file_path": "/a/b/feed.go"}, "правлю feed.go"},
		{"WebSearch", map[string]any{"query": "билеты DPS SIN"}, "ищу в интернете: билеты DPS SIN"},
		{"WebFetch", map[string]any{"url": "https://www.aviasales.ru/x?y"}, "читаю страницу www.aviasales.ru"},
		{"mcp__harnessly-hub__call", map[string]any{"connection": "youtrack", "tool": "get_issue"}, "youtrack: issue"},
		{"Bash", map[string]any{"command": "git push origin HEAD:main"}, "пушу изменения"},
		{"Bash", map[string]any{"description": "Проверить пайплайн"}, "проверить пайплайн"},
		{"ToolSearch", nil, ""},
		{"Bash", map[string]any{"command": "harnessly secret ask apple-p12 --why x"}, "прошу у человека ключ"},
		{"Bash", map[string]any{"command": "cat > a/zz_test.go <<'EOF'"}, "пишу тест"},
		{"mcp__harnessly-hub__call", map[string]any{"connection": "mcp-m1c66a0420081", "tool": "get_events"}, "смотрю данные сервиса: events"},
		{"Bash", map[string]any{"command": `harnessly heavy --skip /x go test ./a`}, "гоняю тесты"},
		{"Bash", map[string]any{"command": `harnessly secret run --env T=t -- git push origin HEAD:main`}, "пушу изменения"},
		{"Bash", map[string]any{"command": `harnessly connector read cxffe44a738023 search query=хакатон`}, "ищу «хакатон» в подключении"},
		{"Bash", map[string]any{"command": `harnessly connector read tg-abc search_messages query="хакатон" limit=5`}, "ищу «хакатон» в tg"},
		{"Bash", map[string]any{"command": `F="Дот — тихий (пузыри).dc.html"; grep -n wk "$F" | head`}, "смотрю файлы"},
		{"Bash", map[string]any{"command": "harnessly dot report --help | head"}, "читаю справку harnessly"},
		{"mcp__mcp-m1c66a0420081__get_pod_logs", nil, "сервис: get pod logs"},
		{"Bash", map[string]any{"command": "harnessly issues --open", "description": "send final report"}, "ищу задачи в трекере"},
		{"Bash", map[string]any{"command": "cd /w && mv a.go b.go && gofmt -w . ; go vet ./x && go test ./x | tail -3"}, "гоняю тесты"},
		{"Bash", map[string]any{"command": "harnessly dot report --task HRN-1985 --quiet"}, "отправляю отчёт HRN-1985"},
		{"Bash", map[string]any{"command": "python3 - <<'EOF'\ns=open(p).read(); open(p,'w').write(s.replace(a,b))\nEOF"}, "правлю файлы"},
		{"Bash", map[string]any{"command": "cat out.txt | tail -5"}, "смотрю файлы"},
	} {
		if got := Say(c.name, c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSaid(t *testing.T) {
	r := FromLines([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"**Хаб помнит раннера.** Перехожу к [вебу](tab-x): примитив work.\nДальше."}]}}`))
	if r.Said != "Хаб помнит раннера. Перехожу к вебу" {
		t.Fatalf("said: %q", r.Said)
	}
}

func TestSaidIsPlainRussian(t *testing.T) {
	for _, in := range []string{"Same function already exists — removing mine", "Готово", "Изменения в main"} {
		if got := firstSentence(in); got != "" && in != "Изменения в main" {
			t.Errorf("%q kept as %q", in, got)
		}
	}
}

func TestStagesFromCalls(t *testing.T) {
	var b strings.Builder
	for _, c := range []string{
		`{"name":"Read","input":{"file_path":"/a/x.go"}}`,
		`{"name":"Grep","input":{"pattern":"stableKey"}}`,
		`{"name":"Edit","input":{"file_path":"/a/x.go"}}`,
		`{"name":"Bash","input":{"command":"go test ./a"}}`,
	} {
		b.WriteString(`{"type":"assistant","message":{"content":[{"type":"tool_use",` + c[1:len(c)-1] + `}]}}` + "\n")
	}
	r := FromLines([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"git push"}}]}}` + "\n" + `{"type":"user","message":{"content":"новая задача"}}` + "\n" + b.String() + b.String()[:0]))
	if !r.Derived || len(r.Plan) != 2 || r.Plan[0].Text != "Изучаю файлы и контекст" || r.Plan[1].State != "now" {
		t.Fatalf("stages: %+v", r)
	}
}

func TestStageAfterOldCommentary(t *testing.T) {
	r := FromLines([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Собираю промпты для ревью"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/w/prompt.md"}}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/w/skills.md"}}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Grep","input":{"pattern":"widget"}}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./internal/runnerwork"}}]}}`))
	if !r.Derived || r.Said != "Собираю промпты для ревью" || r.Action != "гоняю тесты" ||
		len(r.Plan) != 2 || r.Plan[1] != (Step{Text: "Проверяю: тесты и сборка", State: "now"}) {
		t.Fatalf("stage after commentary: %+v", r)
	}
}

func TestCodexCodeModePlanAndAction(t *testing.T) {
	r := FromLines([]byte(`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"await Promise.allSettled([tools.exec_command({cmd:\"rg --files internal/runnerwork\"}), tools.update_plan({plan:[{step:\"Изучить раннер\",status:\"completed\"},{step:\"Проверяю раннер\",status:\"in_progress\"}]}), tools.mcp__harnessly__chrome_snapshot({})]);"}}
{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"const result = await tools.exec_command({cmd:\"go test ./internal/runnerwork\"}); text(result.output);"}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["bash","-lc","go test ./internal/runnerwork"],"exit_code":0}}}`))
	if len(r.Plan) != 2 || r.Plan[1] != (Step{Text: "Проверяю раннер", State: "now"}) || r.Action != "гоняю тесты" {
		t.Fatalf("code mode: %+v", r)
	}
}

func TestCodexUnknownCallsKeepCommentary(t *testing.T) {
	message := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Собираю контекст для проверки"}]}}` + "\n"
	unknown := `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"text(load('stored')); await tools.unknown({});"}}` + "\n"
	r := FromLines([]byte(message + strings.Repeat(unknown, staleCalls+1)))
	if r.Said != "Собираю контекст для проверки" || r.Action != "" {
		t.Fatalf("after unknown calls: %+v", r)
	}
}
