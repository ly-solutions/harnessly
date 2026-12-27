package layoutapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/delivery"
	"github.com/ly-solutions/harnessly/internal/files"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

const agentSession = "pt-ws-1-aaa"

func panelRig(t *testing.T) *rig {
	r := newRig(t)
	r.status.agentTabs[agentSession] = "tab-1"
	return r
}

func (r *rig) ask(body string) answer { return r.do("t", "POST", "/api/cli/panel", body) }

// takeIntents makes an open page apply every intent as it comes.
func (r *rig) takeIntents() {
	r.sync.onEvent = func(e *jsvalue.Object) {
		if e.String("type") != "pane-intents" {
			return
		}
		go func() {
			var ids []string
			for _, it := range r.deps.Intents.List(e.String("tabId")) {
				ids = append(ids, it.String("id"))
			}
			r.deps.Intents.MarkApplied(e.String("tabId"), ids, "desktop")
		}()
	}
}

// Ported from the previous runtime's panel command route tests.
func TestCLIPanel(t *testing.T) {
	r := panelRig(t)
	r.want(r.do("", "POST", "/api/cli/panel", `{"session":"`+agentSession+`","command":{"kind":"status"}}`), 403, `{"error":"Forbidden"}`)
	a := r.do("t", "GET", "/api/cli/panel", "")
	r.want(a, 405, "")
	if a.header.Get("Allow") != "POST" || a.header.Get("Cache-Control") != "no-store" {
		t.Fatal(a.header)
	}
	r.want(r.do("t", "POST", "/api/cli/panel", `{"session":"`+agentSession+`","command":{"kind":"status"}}`, "Content-Type", "text/plain"), 415, `{"error":"Нужен application/json"}`)
	for _, s := range []string{`""`, `5`, `"a b"`, `"x;rm"`, `"` + strings.Repeat("a", 200) + `"`, `"../x"`, `null`} {
		r.want(r.ask(`{"session":`+s+`,"command":{"kind":"status"}}`), 400, `{"error":"Нужна сессия вкладки агента (tmux)"}`)
	}
	a = r.ask(`{"session":"` + agentSession + `","command":{"kind":"exec","cmd":"ls"}}`)
	if a.status != 400 || !strings.Contains(a.body, "Неизвестная команда") {
		t.Fatal(a.body)
	}
	external := r.ask(`{"session":"` + agentSession + `","command":{"kind":"open","tab":"browser","target":"https://example.com"}}`)
	r.want(external, 200, "*")
	if !strings.Contains(external.body, "Harnessly для Mac") {
		t.Fatal(external.body)
	}
	r.want(r.ask(`{"session":"`+agentSession+`","command":{"kind":"open","tab":"browser","target":"chrome://gpu"}}`), 400, "*")
	r.want(r.ask(`{"session":"pt-ws-1-zzz","command":{"kind":"status"}}`), 404, "*")
}

func TestCLIPanelAddressesTheSessionsTab(t *testing.T) {
	r := panelRig(t)
	r.want(r.ask(`{"session":"`+agentSession+`","tabId":"tab-evil","command":{"kind":"show","tabId":"tab-evil"}}`), 200, "*")
	if len(r.deps.Intents.List("tab-1")) != 1 || len(r.deps.Intents.List("tab-evil")) != 0 {
		t.Fatal("the command went to a tab the body names")
	}
}

func TestCLIPanelKeepsOpenWithTheConversation(t *testing.T) {
	r := panelRig(t)
	r.sync.clients = 0
	a := r.ask(`{"session":"` + agentSession + `","command":{"kind":"open","tab":"artifacts","target":"https://a.example.org/a/plan"}}`)
	r.want(a, 200, "*")
	o := a.json(t)
	if applied, _ := o.Get("applied"); applied != false || !strings.Contains(o.String("message"), "откроется, когда человек придёт") {
		t.Fatal(a.body)
	}
	intents := r.deps.Intents.List("tab-1")
	if len(intents) != 1 || string(jsvalue.Stringify(intents[0].Object("command"), "")) != `{"kind":"open","tab":"artifacts","target":"/agents/docs/plan"}` {
		t.Fatal(intents)
	}
	if o.String("message") != "Вкладка «artifacts» (/agents/docs/plan): записано за разговором, откроется, когда человек придёт в разговор" {
		t.Fatal(o.String("message"))
	}
	// The page of the conversation applies it at once; the wait is a real one, long enough for a loaded runner.
	r.deps.PanelWait = 2 * time.Second
	r.takeIntents()
	a = r.ask(`{"session":"` + agentSession + `","command":{"kind":"open","tab":"browser","target":"4400"}}`)
	if o := a.json(t); o.String("message") != "Вкладка «browser» (localhost:4400): открыто у человека" {
		t.Fatal(a.body)
	}
	r.sync.onEvent = nil
	r.sync.events = nil
	r.ask(`{"session":"` + agentSession + `","command":{"kind":"show"}}`)
	if len(r.sync.events) != 1 || string(jsvalue.Stringify(r.sync.events[0], "")) != `{"type":"pane-intents","tabId":"tab-1"}` {
		t.Fatal(r.sync.events)
	}
}

// HRN-943's store carries hide too: no page listens to the sync socket, so a command sent there reached nobody.
func TestCLIPanelHideAndStatus(t *testing.T) {
	r := panelRig(t)
	r.want(r.ask(`{"session":"`+agentSession+`","command":{"kind":"status"}}`), 200,
		`{"ok":true,"message":"Команд панели за сутки не было","intents":["Команд панели за сутки не было"]}`)
	r.deps.Intents.Add("tab-1", jsvalue.NewObject("kind", "open", "tab", "task", "target", "PROJ-3004"))
	unseen := r.ask(`{"session":"` + agentSession + `","command":{"kind":"hide"}}`).json(t)
	if applied, _ := unseen.Get("applied"); applied != false || !strings.Contains(unseen.String("message"), "скрывать нечего") {
		t.Fatal(unseen)
	}
	o := r.ask(`{"session":"` + agentSession + `","command":{"kind":"status"}}`).json(t)
	if m := o.String("message"); !strings.Contains(m, "ждёт") || !strings.Contains(m, "скрыть панель — открытой страницы не нашлось") {
		t.Fatal(m)
	}
	r.deps.PanelWait = 2 * time.Second
	r.takeIntents()
	hidden := r.ask(`{"session":"` + agentSession + `","command":{"kind":"hide"}}`).json(t)
	if applied, _ := hidden.Get("applied"); applied != true || hidden.String("message") != "Панель скрыта" {
		t.Fatal(hidden)
	}
}

func TestCLIPanelRateLimit(t *testing.T) {
	r := panelRig(t)
	last := 0
	for range 13 {
		last = r.ask(`{"session":"` + agentSession + `","command":{"kind":"status"}}`).status
	}
	if last != 429 {
		t.Fatal(last)
	}
}

func TestPaneIntentsRoute(t *testing.T) {
	r := panelRig(t)
	const id = "00000000-0000-4000-8000-000000000000"
	r.want(r.do("", "GET", "/api/platform/pane-intents?tabId=tab-1", ""), 401, "*")
	intent := r.deps.Intents.Add("tab-1", jsvalue.NewObject("kind", "open", "tab", "task", "target", "PROJ-1"))
	listed := r.do("s", "GET", "/api/platform/pane-intents?tabId=tab-1", "")
	r.want(listed, 200, `{"intents":[`+string(jsvalue.Stringify(intent, ""))+`]}`)
	if listed.header.Get("Cache-Control") != "no-store" {
		t.Fatal(listed.header)
	}
	marked := r.do("s", "POST", "/api/platform/pane-intents", `{"tabId":"tab-1","ids":["`+intent.String("id")+`"],"device":"phone"}`)
	if marked.status != 200 || marked.json(t).Array("intents")[0].(*jsvalue.Object).String("appliedOn") != "phone" {
		t.Fatal(marked.body)
	}
	r.want(r.do("s", "GET", "/api/platform/pane-intents?tabId=../x%20y", ""), 400, `{"error":"Нужен tabId"}`)
	r.want(r.do("s", "POST", "/api/platform/pane-intents", `{"tabId":"tab-1","ids":["nope"],"device":"desktop"}`), 400, `{"error":"Нужны id намерений"}`)
	r.want(r.do("s", "POST", "/api/platform/pane-intents", `{"tabId":"tab-1","ids":["`+id+`"],"device":"tv"}`), 400, `{"error":"device: desktop или phone"}`)
	r.want(r.do("s", "DELETE", "/api/platform/pane-intents", ""), 405, "")
}

func TestCLIVaultAndResult(t *testing.T) {
	r := panelRig(t)
	r.want(r.do("t", "POST", "/api/cli/vault", `{"session":"`+agentSession+`","origin":"http://x"}`), 400, `{"error":"Адрес сайта: только https://хост[:порт], без пути и логина"}`)
	r.want(r.do("t", "POST", "/api/cli/vault", `{"session":"pt-ws-1-zzz","origin":"https://x.example.org"}`), 404,
		`{"error":"Эта сессия не принадлежит вкладке агента: входить просит агент из своей вкладки"}`)
	r.sync.clients = 0
	r.want(r.do("t", "POST", "/api/cli/vault", `{"session":"`+agentSession+`","origin":"https://x.example.org"}`), 503, "*")
	r.sync.clients = 1
	ids := make(chan string, 1)
	r.sync.onEvent = func(e *jsvalue.Object) {
		if e.String("origin") != "https://x.example.org" {
			t.Error(e)
		}
		ids <- e.String("id")
	}
	done := make(chan answer)
	go func() {
		done <- r.do("t", "POST", "/api/cli/vault", `{"session":"`+agentSession+`","origin":"https://X.example.org/"}`)
	}()
	id := <-ids
	r.want(r.do("s", "POST", "/api/platform/vault-result", `{"id":"`+id+`","status":"hacked","message":"x"}`), 400, `{"error":"Некорректный ответ"}`)
	r.want(r.do("s", "POST", "/api/platform/vault-result", `{"id":"`+id+`","status":"logged-in","message":"Вошёл\n"}`), 200, `{"accepted":true}`)
	r.want(<-done, 200, `{"status":"logged-in","message":"Вошёл"}`)
	r.want(r.do("s", "POST", "/api/platform/vault-result", `{"id":"`+id+`","status":"denied","message":"x"}`), 404, `{"error":"Просьба уже закрыта или не найдена"}`)
}

// "open design" names a design of the machine's library; the intent is kept once and a page applies it once.
func TestCLIPanelOpensADesignOnce(t *testing.T) {
	r := panelRig(t)
	r.sync.clients = 0
	r.deps.Targets.DesignRef = func(text string) string {
		if text == "landing" || text == "/lib/landing/project/Main.dc.html" {
			return "landing"
		}
		return ""
	}
	a := r.ask(`{"session":"` + agentSession + `","command":{"kind":"open","tab":"design","target":"/lib/landing/project/Main.dc.html"}}`)
	r.want(a, 200, "*")
	if o := a.json(t); o.String("message") != "Вкладка «design» (landing): записано за разговором, откроется, когда человек придёт в разговор" {
		t.Fatal(a.body)
	}
	a = r.ask(`{"session":"` + agentSession + `","command":{"kind":"open","tab":"design","target":"nothing"}}`)
	if a.status != 400 || !strings.Contains(a.body, "open design") {
		t.Fatal(a.body)
	}
	intents := r.deps.Intents.List("tab-1")
	if len(intents) != 1 || string(jsvalue.Stringify(intents[0].Object("command"), "")) != `{"kind":"open","tab":"design","target":"landing"}` {
		t.Fatal(intents)
	}
	id := intents[0].String("id")
	first := r.do("s", "POST", "/api/platform/pane-intents", `{"tabId":"tab-1","ids":["`+id+`"],"device":"desktop"}`)
	r.want(first, 200, "*")
	at, _ := r.deps.Intents.List("tab-1")[0].Number("appliedAt")
	time.Sleep(2 * time.Millisecond)
	r.do("s", "POST", "/api/platform/pane-intents", `{"tabId":"tab-1","ids":["`+id+`"],"device":"phone"}`)
	again := r.deps.Intents.List("tab-1")[0]
	if at2, _ := again.Number("appliedAt"); at2 != at || again.String("appliedOn") != "desktop" {
		t.Fatal(jsvalue.Stringify(again, ""))
	}
	got := r.do("s", "GET", "/api/platform/pane-intents?tabId=tab-1", "")
	if got.status != 200 || !strings.Contains(got.body, `"target":"landing"`) || !strings.Contains(got.body, `"appliedOn":"desktop"`) {
		t.Fatal(got.body)
	}
}

func TestCLIDeliverOpensTheFileOnceAndAnswersTheRecord(t *testing.T) {
	r := panelRig(t)
	root := t.TempDir()
	access := files.NewAccess([]string{root}, nil)
	r.deps.Deliver = func(path, title string) (delivery.Info, *delivery.Refusal) {
		return delivery.Describe(access, path, title)
	}
	p := filepath.Join(root, "notes.md")
	if err := os.WriteFile(p, []byte("# hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	ask := func(path string) answer {
		return r.do("t", "POST", "/api/cli/deliver", `{"session":"`+agentSession+`","path":"`+path+`","title":"Notes"}`)
	}
	r.want(r.do("", "POST", "/api/cli/deliver", `{"session":"`+agentSession+`","path":"`+p+`"}`), 403, `{"error":"Forbidden"}`)
	a := ask(p)
	r.want(a, 200, "*")
	info, ok := delivery.ParseLink(strings.Fields(a.json(t).String("message"))[len(strings.Fields(a.json(t).String("message")))-1])
	if !ok || info.Path != p || info.Title != "Notes" || info.Size != 4 {
		t.Fatal(a.body)
	}
	ask(p)
	intents := r.deps.Intents.List("tab-1")
	if len(intents) != 1 || string(jsvalue.Stringify(intents[0].Object("command"), "")) != `{"kind":"open","tab":"files","target":"`+p+`","auto":true}` {
		t.Fatal(intents)
	}
	// A file outside the workspace is refused, and asks nothing of the pane.
	r.want(ask("/etc/passwd"), 403, "*")
	r.want(r.do("t", "POST", "/api/cli/deliver", `{"session":"pt-ws-1-zzz","path":"`+p+`"}`), 404, "*")
	if len(r.deps.Intents.List("tab-1")) != 1 {
		t.Fatal("a refused file opened something")
	}
}

// each address opens once. The agent's second `open` of the same document is answered with the first one's id
// and keeps no intent; another document, or the same one at another place, is a new one.
func TestCLIPanelOpensTheSameAddressOnce(t *testing.T) {
	r := panelRig(t)
	r.sync.clients = 0
	first := r.ask(`{"session":"` + agentSession + `","command":{"kind":"open","tab":"artifacts","target":"https://a.example.org/a/plan"}}`).json(t)
	again := r.ask(`{"session":"` + agentSession + `","command":{"kind":"open","tab":"artifacts","target":"https://a.example.org/a/plan"}}`)
	r.want(again, 200, "*")
	o := again.json(t)
	if repeat, _ := o.Get("repeat"); repeat != true || o.String("id") != first.String("id") || !strings.Contains(o.String("message"), "повторно не открываю") {
		t.Fatal(again.body)
	}
	r.ask(`{"session":"` + agentSession + `","command":{"kind":"open","tab":"artifacts","target":"https://a.example.org/a/other"}}`)
	if n := len(r.deps.Intents.List("tab-1")); n != 2 {
		t.Fatalf("intents: %d, want 2", n)
	}
}
