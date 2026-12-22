// Package runnerwork reads what a runner (an agent's chat) is doing now off its transcript: the plan it
// keeps (Claude Code's TodoWrite, Codex's update_plan), the step at work and its last tool call said in plain words.
// The feed of the hub's assistant and the chat draw the «работа раннера» widget from it.
package runnerwork

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/codemode"
)

// Step is one step of the plan: done, now (the one at work) or next.
type Step struct {
	Text  string `json:"text"`
	State string `json:"state"`
}

// Read is what the transcript says: the plan as last written and the last tool call in words.
type Read struct {
	Plan   []Step `json:"plan"`
	Action string `json:"action,omitempty"`
	// Said is the first line of the agent's last words to the person: what it does when it keeps no plan.
	Said string `json:"said,omitempty"`
	// Derived: the agent kept no plan, the steps are its calls grouped into stages.
	Derived bool `json:"derived,omitempty"`
}

// tailBytes is how much of the transcript's end is read: the plan and the last call are near the end.
const tailBytes = 4 << 20

const maxSteps = 20

// FromFile reads a transcript's tail. A missing file reads as nothing.
func FromFile(path string) Read {
	f, err := os.Open(path)
	if err != nil {
		return Read{}
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > tailBytes {
		_, _ = f.Seek(st.Size()-tailBytes, io.SeekStart)
	}
	raw, _ := io.ReadAll(f)
	if i := bytes.IndexByte(raw, '\n'); i >= 0 && len(raw) == tailBytes {
		raw = raw[i+1:] // a cut line is not JSON
	}
	return FromLines(raw)
}

// FromLines reads JSONL of Claude Code or Codex.
func FromLines(raw []byte) Read {
	var out Read
	calls := 0        // tool calls since the agent last spoke
	var acts []string // the calls of the current turn in words
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if personSpoke(line) {
			acts = acts[:0] // a new turn: its stages start over
		}
		if t := saidOf(line); t != "" {
			out.Said, calls = t, 0
		}
		if !bytes.Contains(line, []byte(`"tool_use"`)) && !bytes.Contains(line, []byte(`function_call`)) && !bytes.Contains(line, []byte(`custom_tool_call`)) {
			continue
		}
		for _, c := range callsOf(line) {
			if plan, ok := planOf(c.name, c.input); ok {
				out.Plan = plan
				continue
			}
			if a := Say(c.name, c.input); a != "" {
				calls++
				out.Action = a
				acts = append(acts, stageOf(a))
			}
		}
	}
	if out.Plan == nil && len(acts) > 0 {
		if st := stagePlan(acts); st != nil {
			out.Plan, out.Derived = st, true
		}
	}
	if calls > staleCalls {
		out.Said = "" // the words were of an older step: the last call says more
	}
	return out
}

// maxStages is how many stages of the calls a plan-less run shows.
const maxStages = 6

// stagePlan groups the turn's calls into at most maxStages stages: the calls are cut into equal windows, each named
// by the stage most of its calls belong to, equal neighbours merged; the last stage is at work.
func stagePlan(acts []string) []Step {
	size := (len(acts) + maxStages - 1) / maxStages
	if size < 3 {
		size = 3
	}
	var out []Step
	for from := 0; from < len(acts); from += size {
		win := acts[from:min(from+size, len(acts))]
		count := map[string]int{}
		top := win[len(win)-1]
		for _, a := range win {
			count[a]++
			if count[a] > count[top] {
				top = a
			}
		}
		if len(out) == 0 || out[len(out)-1].Text != top {
			out = append(out, Step{Text: top, State: "done"})
		}
	}
	if len(out) < 2 {
		return nil // one stage says nothing the headline does not
	}
	out[len(out)-1].State = "now"
	return out
}

// personSpoke is a line where the person (not a tool result) wrote to the agent.
func personSpoke(line []byte) bool {
	if !bytes.Contains(line, []byte(`"type":"user"`)) || bytes.Contains(line, []byte(`tool_result`)) {
		return false
	}
	var v struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &v) != nil || len(v.Message.Content) == 0 {
		return false
	}
	var text string
	if v.Message.Content[0] == '"' {
		_ = json.Unmarshal(v.Message.Content, &text)
	} else {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(v.Message.Content, &parts)
		for _, p := range parts {
			if p.Type == "text" {
				text = p.Text
				break
			}
		}
	}
	// A reminder, a note of another chat or a task's end comes in the person's place: not a new request.
	text = strings.TrimSpace(text)
	return text != "" && !strings.HasPrefix(text, "<")
}

// stageOf is the stage a call in words belongs to.
func stageOf(action string) string {
	has := func(p ...string) bool {
		for _, x := range p {
			if strings.HasPrefix(action, x) {
				return true
			}
		}
		return false
	}
	switch {
	case has("правлю"):
		return "Вношу правки"
	case has("гоняю тесты", "собираю"):
		return "Проверяю: тесты и сборка"
	case has("пушу", "коммичу"):
		return "Коммичу и выкатываю"
	case has("пишу в другой чат", "поручаю", "жду поручение", "читаю поручение", "смотрю другие чаты", "спрашиваю", "прошу у человека"):
		return "Согласую с другими чатами"
	case has("ищу в интернете", "читаю страницу"):
		return "Ищу в интернете"
	case has("открываю страницу", "смотрю на страницу", "нажимаю", "ввожу"):
		return "Проверяю в браузере"
	case has("читаю задачу", "ищу задачи", "работаю с задачей", "пишу комментарий", "отправляю отчёт"):
		return "Работаю с задачей в трекере"
	case strings.HasPrefix(action, "ищу «") && !strings.HasSuffix(action, "в коде"), strings.HasPrefix(action, "читаю") && strings.Contains(action, ": "),
		action == "читаю переписку", action == "ищу в источнике", action == "читаю источник":
		return "Читаю источники и переписку"
	case strings.Contains(action, ": "), strings.HasPrefix(action, "смотрю подключённые"):
		return "Смотрю данные сервисов"
	}
	return "Изучаю файлы и контекст"
}

// staleCalls is how many calls the agent's last words stay its step.
const staleCalls = 6

type call struct {
	name  string
	input map[string]any
}

// callsOf are the tool calls of one line: Claude's assistant message with tool_use parts, or Codex's response item.
func callsOf(line []byte) []call {
	var v struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type  string         `json:"type"`
				Name  string         `json:"name"`
				Input map[string]any `json:"input"`
			} `json:"content"`
		} `json:"message"`
		Payload struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Input     string `json:"input"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &v) != nil {
		return nil
	}
	var out []call
	for _, c := range v.Message.Content {
		if c.Type == "tool_use" {
			out = append(out, call{c.Name, c.Input})
		}
	}
	switch v.Payload.Type {
	case "function_call":
		var in map[string]any
		_ = json.Unmarshal([]byte(v.Payload.Arguments), &in)
		out = append(out, call{v.Payload.Name, in})
	case "custom_tool_call":
		if v.Payload.Name == "exec" {
			for _, nested := range codemode.Calls(v.Payload.Input) {
				out = append(out, call{nested.Name, nested.Arguments()})
			}
		} else {
			out = append(out, call{v.Payload.Name, map[string]any{"input": v.Payload.Input}})
		}
	}
	return out
}

// saidOf is the first sentence of an assistant's text in a line: Claude's text part or Codex's output_text.
func saidOf(line []byte) string {
	if !bytes.Contains(line, []byte(`"assistant"`)) || !(bytes.Contains(line, []byte(`"text"`)) || bytes.Contains(line, []byte(`output_text`))) {
		return ""
	}
	var v struct {
		Message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Payload struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &v) != nil {
		return ""
	}
	raw := v.Message.Content
	if v.Message.Role != "assistant" {
		if v.Payload.Type != "message" || v.Payload.Role != "assistant" {
			return ""
		}
		raw = v.Payload.Content
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	text := ""
	for _, p := range parts {
		if p.Type == "text" || p.Type == "output_text" {
			text = p.Text
		}
	}
	return firstSentence(text)
}

var mdLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)

// firstSentence is the first line's first sentence, without markdown marks; long ones are cut.
func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = mdLink.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("**", "", "`", "", "#", "").Replace(s)
	// The first end of a sentence after 20 letters: a short opener («Готово.») keeps the next one with it.
	for i, r := range s {
		if (r == '.' || r == ':' || r == '!' || r == '?') && strings.HasPrefix(s[i+1:], " ") && utf8.RuneCountInString(s[:i]) > 20 {
			s = s[:i]
			break
		}
	}
	s = clip(strings.TrimRight(strings.TrimSpace(s), ".:"), 140)
	if !plainRussian(s) {
		return ""
	}
	return s
}

var cyrillic = regexp.MustCompile(`[А-Яа-яЁё]`)

// plainRussian is a line a person reads as a step: Russian, at least three words.
func plainRussian(s string) bool {
	words := strings.Fields(s)
	if len(words) < 3 {
		return false
	}
	ru := 0
	for _, w := range words {
		if cyrillic.MatchString(w) {
			ru++
		}
	}
	return ru*2 >= len(words)
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return strings.TrimSpace(s)
}

// planOf reads TodoWrite ({todos:[{content, status, activeForm}]}) and update_plan ({plan:[{step, status}]}).
func planOf(name string, in map[string]any) ([]Step, bool) {
	var items []any
	text, status := "content", "status"
	switch strings.ToLower(name) {
	case "todowrite":
		items, _ = in["todos"].([]any)
	case "update_plan":
		var ok bool
		items, ok = in["plan"].([]any)
		if !ok {
			return nil, false
		}
		text = "step"
	default:
		return nil, false
	}
	out := make([]Step, 0, len(items))
	for _, it := range items {
		m, _ := it.(map[string]any)
		t := str(m, text)
		if t == "" {
			continue
		}
		st := "next"
		switch str(m, status) {
		case "completed":
			st = "done"
		case "in_progress":
			st = "now"
			if a := str(m, "activeForm"); a != "" {
				t = a
			}
		}
		out = append(out, Step{Text: clip(t, 120), State: st})
		if len(out) == maxSteps {
			break
		}
	}
	return out, true
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func base(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Base(p)
}

// Say is a tool call in plain words, without paths and commands where it can: «читаю scout.go», «ищу в интернете:
// цены на билеты», the description a command gave itself. "" for a call not worth a line.
func Say(name string, in map[string]any) string {
	low := strings.ToLower(name)
	if strings.HasPrefix(low, "mcp__") {
		parts := strings.Split(name, "__")
		server, tool := parts[1], parts[len(parts)-1]
		if strings.Contains(server, "harnessly-hub") && (tool == "call" || tool == "api_request") {
			if c := str(in, "connection"); c != "" {
				tool := strings.ReplaceAll(strings.TrimPrefix(strings.TrimPrefix(str(in, "tool"), "get_"), "list_"), "_", " ")
				if hashedServer.MatchString(c) {
					return clip("смотрю данные сервиса: "+tool, 120)
				}
				return clip(c+": "+tool, 120)
			}
		}
		if w, ok := toolWords[tool]; ok {
			return w
		}
		server = strings.TrimPrefix(strings.TrimPrefix(server, "plugin_"), "claude_ai_")
		if hashedServer.MatchString(server) {
			server = "сервис"
		}
		return clip(strings.ReplaceAll(server, "_", " ")+": "+strings.ReplaceAll(tool, "_", " "), 120)
	}
	switch low {
	case "read", "read_file", "view":
		return "читаю " + base(str(in, "file_path")+str(in, "path"))
	case "edit", "multiedit", "write", "write_file", "notebookedit", "str_replace_based_edit_tool":
		return "правлю " + base(str(in, "file_path")+str(in, "path"))
	case "apply_patch":
		return "правлю файлы"
	case "grep", "glob", "search", "list_files":
		if p := str(in, "pattern"); p != "" {
			return clip("ищу «"+p+"» в коде", 120)
		}
		return "ищу в коде"
	case "bash", "shell", "exec_command", "local_shell":
		if d := str(in, "description"); d != "" && cyrillic.MatchString(d) {
			r := []rune(d)
			return clip(strings.ToLower(string(r[:1]))+string(r[1:]), 120)
		}
		if d := str(in, "justification"); d != "" {
			return clip(d, 120)
		}
		return commandWords(str(in, "command") + str(in, "cmd"))
	case "websearch", "web_search":
		return clip("ищу в интернете: "+str(in, "query"), 120)
	case "webfetch":
		if u, err := url.Parse(str(in, "url")); err == nil && u.Host != "" {
			return "читаю страницу " + u.Host
		}
		return "читаю страницу"
	case "task", "agent":
		if d := str(in, "description"); d != "" {
			return clip("помощник: "+d, 120)
		}
		return "отдаю часть помощнику"
	case "skill":
		return clip("открываю скилл "+str(in, "skill"), 120)
	case "askuserquestion":
		return "спрашиваю тебя"
	case "toolsearch", "todowrite", "update_plan":
		return ""
	}
	return ""
}

// toolWords are the platform's own tools in words.
var toolWords = map[string]string{
	"send_to_conversation": "пишу в другой чат",
	"delegate_task":        "поручаю часть другому агенту",
	"wait_conversation":    "жду поручение",
	"read_conversation":    "читаю поручение",
	"answer_gate":          "отвечаю на запрос порученного чата",
	"chrome_navigate":      "открываю страницу в браузере",
	"chrome_screenshot":    "смотрю на страницу",
	"chrome_click":         "нажимаю в браузере",
	"chrome_type":          "ввожу в браузере",
	"generate_images":      "рисую картинку",
	"search_issues":        "ищу задачи в трекере",
	"get_issue":            "читаю задачу",
	"list_children":        "смотрю поручения",
	"add_issue_comment":    "пишу комментарий в задачу",
}

// commandWords names a command by what it does, not its text: of a chain (&&, ;, |) the weightiest part says it —
// tests over a build over a look at files; a script that writes files is an edit.
func commandWords(cmd string) string {
	best, rank := "", -1
	for _, part := range cmdParts.Split(cmd, -1) {
		if w, r := partWords(part, cmd); r > rank {
			best, rank = w, r
		}
	}
	if best == "" {
		return "запускаю команду"
	}
	return best
}

// hashedServer is a server the hub named by its id (mcp-m1c66a0420081): no word for a person.
var hashedServer = regexp.MustCompile(`^mcp-m[0-9a-f]{6,}$`)

// quoted is a quoted argument: one word whatever it holds.
var quoted = regexp.MustCompile(`"[^"]*"|'[^']*'`)

// connectorArg is key=value of `harnessly connector read ID TOOL key=value…`.
var connectorArg = regexp.MustCompile(`\b(query|q|text|search)=("[^"]*"|'[^']*'|\S+)`)

// connectorWords is a read through a connector: «ищу «хакатон» в telegram», «читаю telegram: history».
func connectorWords(part, conn string) string {
	conn = strings.SplitN(conn, "-", 2)[0]
	if opaqueID.MatchString(conn) {
		conn = "подключении"
	}
	if m := connectorArg.FindStringSubmatch(part); m != nil {
		return clip("ищу «"+strings.Trim(m[2], `"'`)+"» в "+conn, 120)
	}
	f := strings.Fields(part)
	for i, w := range f {
		if w == "read" && i+2 < len(f) {
			tool := strings.ReplaceAll(f[i+2], "_", " ")
			switch {
			case strings.Contains(tool, "message") || strings.Contains(tool, "history") || strings.Contains(tool, "chat"):
				return "читаю переписку"
			case strings.Contains(tool, "search"):
				return "ищу в источнике"
			case conn == "подключении":
				return clip("читаю источник: "+tool, 120)
			}
			return clip("читаю "+conn+": "+tool, 120)
		}
	}
	return "читаю источник"
}

// opaqueID is a connection named by its id only (cxffe44a738023).
var opaqueID = regexp.MustCompile(`^[a-z]{0,2}[0-9a-f]{8,}$|^c[x0-9a-f]{10,}$`)

var letters = regexp.MustCompile(`[A-Za-z]`)

var cmdParts = regexp.MustCompile(`&&|\|\||;|\||\n`)

var issueKey = regexp.MustCompile(`\b[A-Z]{2,6}-\d+\b`)

// partWords is one command of a chain in words with its weight: 0 a move about, 9 a push.
func partWords(part, whole string) (string, int) {
	f := strings.Fields(quoted.ReplaceAllString(part, "Q"))
	for len(f) > 0 && (strings.Contains(f[0], "=") || f[0] == "sudo" || f[0] == "timeout" || f[0] == "nohup" || f[0] == "(" || isNumber(f[0])) {
		f = f[1:]
	}
	if len(f) == 0 {
		return "", -1
	}
	c := strings.TrimLeft(filepath.Base(f[0]), "(")
	sub := ""
	if len(f) > 1 {
		sub = f[1]
	}
	key := issueKey.FindString(part)
	if !letters.MatchString(c) {
		return "", -1
	}
	switch {
	case c == "harnessly" && (sub == "heavy" || sub == "secret"):
		// A wrapper: what it runs says it.
		if i := strings.Index(part, " -- "); i >= 0 {
			return partWords(part[i+4:], whole)
		}
		if sub == "heavy" {
			rest := f[2:]
			for len(rest) > 1 && strings.HasPrefix(rest[0], "-") {
				rest = rest[2:]
			}
			return partWords(strings.Join(rest, " "), whole)
		}
		if len(f) > 2 && f[2] == "ask" {
			return "прошу у человека ключ", 6
		}
		return "беру ключ из сейфа", 3
	case c == "harnessly" && sub == "connector" && len(f) > 3:
		return connectorWords(part, f[3]), 5
	case c == "harnessly" && (sub == "connector" || sub == "connectors" || sub == "connections"):
		return "смотрю подключённые сервисы", 4
	case strings.Contains(" "+part+" ", " --help ") || strings.HasSuffix(strings.TrimSpace(part), " -h"):
		return "читаю справку " + c, 5
	case c == "cd" || c == "export" || c == "echo" || c == "true" || c == "sleep" || c == "pkill" || c == "kill":
		return "", -1
	case c == "git" && sub == "push":
		return "пушу изменения", 9
	case c == "git" && sub == "commit":
		return "коммичу", 8
	case c == "cat" && strings.Contains(part, ">") && strings.Contains(part, "_test."):
		return "пишу тест", 5
	case c == "go" && (sub == "test" || sub == "vet"), strings.HasSuffix(c, "vitest"), sub == "vitest", c == "pytest", c == "npm" && sub == "test", strings.HasSuffix(c, "eslint"):
		return "гоняю тесты", 7
	case c == "go" && sub == "build", c == "make", strings.HasSuffix(c, "tsc"), c == "cargo":
		return "собираю", 6
	case c == "harnessly" && sub == "dot" && strings.Contains(part, "report"):
		return strings.TrimSpace("отправляю отчёт " + key), 6
	case c == "for" || c == "while" || c == "if" || c == "do" || c == "then":
		return "запускаю скрипт", 2
	case c == "harnessly" && sub == "issues":
		return "ищу задачи в трекере", 5
	case c == "harnessly" && sub == "peers":
		return "смотрю другие чаты", 4
	case c == "harnessly" && sub == "issue":
		return strings.TrimSpace("читаю задачу " + key), 5
	case c == "harnessly":
		if key != "" {
			return "работаю с задачей " + key, 4
		}
		return clip(c+" "+sub, 60), 3
	case (c == "python3" || c == "python") && (strings.Contains(whole, ".write(") || strings.Contains(whole, "open(p,'w')") || strings.Contains(whole, "replace(")):
		return "правлю файлы", 5
	case c == "python3" || c == "python" || c == "node" || c == "sh" || c == "bash":
		return "запускаю скрипт", 3
	case c == "git":
		return "смотрю историю git", 2
	case c == "curl" || c == "wget":
		return "обращаюсь к сервису", 3
	case c == "sed" && sub == "-i", c == "mv", c == "cp", c == "gofmt", c == "prettier" || strings.HasSuffix(c, "prettier"):
		return "правлю файлы", 4
	case c == "grep", c == "rg", c == "find", c == "ls", c == "cat", c == "sed", c == "head", c == "tail", c == "wc", c == "cut", c == "sort", c == "uniq", c == "awk", c == "jq":
		return "смотрю файлы", 1
	}
	return "запускаю " + c, 2
}

func isNumber(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
