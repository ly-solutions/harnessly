package layoutapi

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/state"
)

func TestAuthAndBodyParsing(t *testing.T) {
	r := newRig(t)
	a := r.do("", "GET", "/api/workspace", "")
	r.want(a, 401, `{"error":"Unauthorized"}`)
	if a.header.Get("Content-Type") != "application/json" || a.header.Get("ETag") != "" {
		t.Fatal(a.header)
	}
	r.want(r.do("t", "GET", "/api/workspace", ""), 200, "*")
	r.want(r.do("s", "GET", "/agents/api/workspace/", ""), 200, "*")
	// A wrong token under the first header decides, even with the right one under the old name.
	r.want(r.do("", "GET", "/api/workspace", "", "X-Tok", "nope", "X-Old-Tok", token), 401, "*")
	r.want(r.do("", "GET", "/api/workspace", "", "X-Old-Tok", token), 200, "*")

	a = r.do("s", "PATCH", "/api/workspace/active", `{"sidebarWidth":`)
	r.want(a, 400, "Invalid JSON")
	if a.header.Get("Content-Type") != "text/plain" {
		t.Fatal(a.header)
	}
	r.want(r.do("s", "PATCH", "/api/workspace/active", `{"x":"`+strings.Repeat("a", 1<<20)+`"}`), 413, "Body exceeded 1mb limit")
	r.want(r.do("s", "PATCH", "/api/workspace/active", ""), 200, `{"ok":true}`)

	a = r.do("s", "GET", "/api/workspace", "")
	if a.header.Get("Content-Type") != "application/json; charset=utf-8" || a.header.Get("ETag") == "" {
		t.Fatal(a.header)
	}
	b := r.do("s", "GET", "/api/workspace", "", "If-None-Match", a.header.Get("ETag"))
	r.want(b, 304, "")
	r.want(r.do("s", "GET", "/api/workspace", "", "If-None-Match", a.header.Get("ETag"), "Cache-Control", "no-cache"), 200, "*")

	// The CLIs' routes are open to the dispatcher and checked by their handlers.
	r.want(r.do("", "GET", "/api/cli/workspaces", ""), 403, `{"error":"Forbidden"}`)
	r.want(r.do("s", "GET", "/api/cli/workspaces", ""), 403, `{"error":"Forbidden"}`)
	// The page's routes want a session: the token alone is not a person.
	r.want(r.do("t", "GET", "/api/platform/pane-intents?tabId=x", ""), 403, `{"error":"Forbidden"}`)
}

func TestWorkspaceRoutes(t *testing.T) {
	r := newRig(t)
	r.want(r.do("s", "POST", "/api/workspace", `{"directory":"/nowhere/at/all"}`), 400, `{"error":"Directory does not exist"}`)
	_ = os.WriteFile(filepath.Join(r.home, "file"), nil, 0o644)
	r.want(r.do("s", "POST", "/api/workspace", `{"directory":"`+filepath.Join(r.home, "file")+`"}`), 400, `{"error":"Please enter a directory path, not a file"}`)
	ws, _, tab := r.workspace("Alpha")
	if e := r.status.registered[tab]; e.CliState != "inactive" || e.WorkspaceID != ws || e.AgentProviderID != "" {
		t.Fatalf("%+v", e)
	}
	// Without a folder, the home.
	a := r.do("s", "POST", "/api/workspace", `{}`)
	r.want(a, 200, "*")
	if dirs := a.json(t).Array("directories"); dirs[0] != r.home {
		t.Fatal(dirs)
	}
	ws2 := a.json(t).String("id")

	r.want(r.do("s", "PATCH", "/api/workspace/active", `{"activeWorkspaceId":"`+ws2+`","sidebarWidth":300}`), 200, `{"ok":true}`)
	view := r.do("s", "GET", "/api/workspace", "").json(t)
	if v, _ := view.Get("activeWorkspaceId"); v != ws2 {
		t.Fatal(string(jsvalue.Stringify(view, "")))
	}
	a = r.do("s", "PUT", "/api/workspace", "")
	r.want(a, 405, `{"error":"Method not allowed"}`)
	if a.header.Get("Allow") != "GET, POST" {
		t.Fatal(a.header)
	}
}

func TestResumeIntoANewWorkspaceAndTab(t *testing.T) {
	r := newRig(t)
	const sid = "425055ec-bbc8-4e3c-87d0-36fa74c1cccb"
	dir := r.mkdir("proj")
	r.want(r.do("s", "POST", "/api/workspace", `{"directory":"`+dir+`","resumeSessionId":"`+sid+`","panelType":"terminal"}`), 400, `{"error":"Unknown panel type for resume"}`)
	r.want(r.do("s", "POST", "/api/workspace", `{"directory":"`+dir+`","resumeSessionId":"x"}`), 400, `{"error":"Invalid session ID format"}`)
	r.agents.unavailable["codex-cli"] = &Unavailable{Code: "agent-not-installed", ProviderID: "codex", ProviderDisplayName: "Codex", PanelType: "codex-cli"}
	r.want(r.do("s", "POST", "/api/workspace", `{"directory":"`+dir+`","resumeSessionId":"`+sid+`","panelType":"codex-cli"}`), 409,
		`{"error":"agent-not-installed","providerId":"codex","providerDisplayName":"Codex","panelType":"codex-cli","suggestedCommand":null}`)
	a := r.do("s", "POST", "/api/workspace", `{"directory":"`+dir+`","resumeSessionId":"`+sid+`"}`)
	r.want(a, 200, "*")
	ws := a.json(t).String("id")
	tab := state.Tabs(state.Panes(r.deps.Store.Layout(ws))[0])[0]
	if tab.String("panelType") != "claude-code" || tab.String("claudeSessionId") != sid {
		t.Fatal(string(jsvalue.Stringify(tab, "")))
	}
	if e := r.status.registered[tab.String("id")]; e.AgentProviderID != "claude" || e.AgentSessionID != sid {
		t.Fatalf("%+v", e)
	}
	waitFor(t, func() bool {
		for _, c := range r.tm.took() {
			if c[0] == "send" && c[2] == "claude --resume "+sid {
				return true
			}
		}
		return false
	})
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPlatformRoutes(t *testing.T) {
	r := newRig(t)
	ws, _, _ := r.workspace("Alpha")
	r.want(r.do("t", "POST", "/api/platform/state-changed", `{"name":"x"}`), 400, `{"error":"unknown state file"}`)
	r.want(r.do("s", "POST", "/api/platform/state-changed", `{"name":"workspaces.json"}`), 403, `{"error":"Forbidden"}`)
	r.sync.events = nil
	r.want(r.do("t", "POST", "/api/platform/state-changed", `{"name":"workspaces/`+ws+`/layout.json"}`), 200, `{"ok":true}`)
	r.want(r.do("t", "GET", "/api/platform/state-changed", ""), 405, "*")
}

func TestCLITabRoutes(t *testing.T) {
	r := newRig(t)
	ws, pane, tab := r.workspace("Alpha")
	r.want(r.do("t", "GET", "/api/cli/workspaces", ""), 200, `{"workspaces":[{"id":"`+ws+`","name":"Alpha","directories":["`+filepath.Join(r.home, "Alpha")+`"]}]}`)
	r.want(r.do("t", "POST", "/api/cli/workspaces", ""), 405, "*")
	session := state.Tabs(state.Panes(r.deps.Store.Layout(ws))[0])[0].String("sessionName")
	list := r.do("t", "GET", "/api/cli/tabs", "")
	r.want(list, 200, `{"tabs":[{"tabId":"`+tab+`","workspaceId":"`+ws+`","name":"","sessionName":"`+session+`","agentProviderId":null,"agentSessionId":null}]}`)
	r.want(r.do("t", "GET", "/api/cli/tabs?workspaceId=ws-none", ""), 200, `{"tabs":[]}`)

	r.want(r.do("t", "POST", "/api/cli/tabs", `{}`), 400, `{"error":"workspaceId is required"}`)
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"ws-none"}`), 404, `{"error":"Workspace not found"}`)
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","panelType":"x"}`), 400,
		`{"error":"Invalid panelType","validPanelTypes":["terminal","claude-code","codex-cli","antigravity-cli","agent-sessions","web-browser","diff"]}`)
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","prompt":"hi"}`), 400, `{"error":"prompt, model and effort need a claude-code or codex-cli tab"}`)
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","panelType":"claude-code","model":"bad"}`), 400, `{"error":"Недопустимое имя модели"}`)
	r.agents.start = StartResult{Status: 409, Body: []byte(`{"error":"busy"}`)}
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","panelType":"codex-cli","prompt":"go"}`), 409, `{"error":"busy"}`)
	r.agents.start = StartResult{ConversationID: "tab-new"}
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","panelType":"claude-code","prompt":"go","model":"opus","name":"N"}`), 201,
		`{"tabId":"tab-new","workspaceId":"`+ws+`","paneId":null,"sessionName":null,"name":"N","panelType":"claude-code","agentProviderId":"claude","agentSessionId":null,"launched":true}`)
	if s := r.agents.started[len(r.agents.started)-1]; s.Provider != "claude" || s.Prompt != "go" || *s.Launch.Model != "opus" || s.TabName != "N" {
		t.Fatalf("%+v", s)
	}
	// An agent tab starts its agent without a prompt too, as the page's new conversation does.
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","panelType":"codex-cli"}`), 201, "*")
	if s := r.agents.started[len(r.agents.started)-1]; s.Provider != "codex" || s.Prompt != nil {
		t.Fatalf("%+v", s)
	}
	plain := r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","name":"Shell"}`)
	r.want(plain, 201, "*")
	pt := plain.json(t)
	if pt.String("paneId") != pane || pt.String("panelType") != "terminal" || pt.String("name") != "Shell" {
		t.Fatal(plain.body)
	}
	newTab := pt.String("tabId")
	if _, ok := r.status.registered[newTab]; !ok {
		t.Fatal("a CLI tab is registered at once")
	}

	r.want(r.do("t", "GET", "/api/cli/tabs/"+tab, ""), 400, `{"error":"workspaceId is required"}`)
	r.want(r.do("t", "GET", "/api/cli/tabs/nope?workspaceId="+ws, ""), 404, `{"error":"Tab not found"}`)
	r.want(r.do("t", "GET", "/api/cli/tabs/"+tab+"?workspaceId="+ws, ""), 200,
		`{"tabId":"`+tab+`","workspaceId":"`+ws+`","paneId":"`+pane+`","name":"","sessionName":"`+session+`","agentProviderId":null,"agentSessionId":null}`)

	r.tm.screen = "line\n"
	r.want(r.do("t", "GET", "/api/cli/tabs/"+tab+"/result?workspaceId="+ws, ""), 200, `{"content":"line\n"}`)
	r.want(r.do("t", "POST", "/api/cli/tabs/"+tab+"/result?workspaceId="+ws, ""), 405, "*")
	r.want(r.do("t", "POST", "/api/cli/tabs/"+tab+"/send?workspaceId="+ws, `{"content":""}`), 400, `{"error":"content is required"}`)
	r.tm.took()
	r.want(r.do("t", "POST", "/api/cli/tabs/"+tab+"/send?workspaceId="+ws, `{"content":"echo hi"}`), 200, `{"status":"sent"}`)
	if calls := r.tm.took(); len(calls) != 1 || calls[0][0] != "paste" || calls[0][2] != "echo hi" {
		t.Fatal(calls)
	}
	// Control keys are keys, not text: Ctrl-C alone, or after a pasted line.
	r.want(r.do("t", "POST", "/api/cli/tabs/"+tab+"/send?workspaceId="+ws, `{"keys":["C-c"]}`), 200, `{"status":"sent"}`)
	if calls := r.tm.took(); len(calls) != 1 || strings.Join(calls[0], " ") != "keys "+session+" C-c" {
		t.Fatal(calls)
	}
	r.want(r.do("t", "POST", "/api/cli/tabs/"+tab+"/send?workspaceId="+ws, `{"content":"ls","keys":["Escape","Enter"]}`), 200, `{"status":"sent"}`)
	if calls := r.tm.took(); len(calls) != 2 || calls[0][0] != "paste" || strings.Join(calls[1], " ") != "keys "+session+" Escape Enter" {
		t.Fatal(calls)
	}
	for _, bad := range []string{`{"keys":["-t"]}`, `{"keys":[1]}`, `{"keys":"C-c"}`, `{"keys":["C c"]}`} {
		r.want(r.do("t", "POST", "/api/cli/tabs/"+tab+"/send?workspaceId="+ws, bad), 400, "*")
	}
	if calls := r.tm.took(); len(calls) != 0 {
		t.Fatal(calls)
	}
	alive := r.do("t", "GET", "/api/cli/tabs/"+tab+"/status?workspaceId="+ws, "")
	r.want(alive, 200, `{"tabId":"`+tab+`","workspaceId":"`+ws+`","alive":true,"command":"bash","cliState":null,"agentProviderId":null,"agentSessionId":null,"claudeSessionId":null,"hooksMissing":false}`)
	r.tm.KillSession(session)
	r.want(r.do("t", "GET", "/api/cli/tabs/"+tab+"/status?workspaceId="+ws, ""), 200,
		`{"tabId":"`+tab+`","workspaceId":"`+ws+`","alive":false,"agentProviderId":null,"agentSessionId":null,"claudeSessionId":null}`)
	r.want(r.do("t", "GET", "/api/cli/tabs/"+tab+"/result?workspaceId="+ws, ""), 409, `{"error":"Tab session is not running"}`)
	r.want(r.do("t", "DELETE", "/api/cli/tabs/"+newTab+"?workspaceId="+ws, ""), 200, `{"ok":true}`)
	if r.status.removed[len(r.status.removed)-1] != newTab {
		t.Fatal(r.status.removed)
	}
}

func TestBareAgentCommandStartsThePlatformWay(t *testing.T) {
	r := newRig(t)
	ws, pane, _ := r.workspace("Alpha")
	tab, err := r.deps.Store.AddTab(ws, pane, state.TabOptions{PanelType: "claude-code"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = r.deps.Store.UpdateTabMeta(tab.String("sessionName"), jsvalue.NewObject("launch", jsvalue.NewObject("model", "opus", "effort", nil)))
	r.tm.took()
	r.want(r.do("t", "POST", "/api/cli/tabs/"+tab.String("id")+"/send?workspaceId="+ws, `{"content":"claude --verbose\n"}`), 200, `{"status":"sent","launched":"platform"}`)
	calls := r.tm.took()
	if len(calls) != 1 || calls[0][2] != "claude-launch --ws "+ws+" --model opus --verbose" {
		t.Fatal(calls)
	}
	if r.status.launched[len(r.status.launched)-1] != tab.String("id")+":true" {
		t.Fatal(r.status.launched)
	}
	// Into a running agent the text goes as it is.
	r.tm.command = "claude"
	r.want(r.do("t", "POST", "/api/cli/tabs/"+tab.String("id")+"/send?workspaceId="+ws, `{"content":"claude"}`), 200, `{"status":"sent"}`)
}

func TestShadowOnlyForSideEffectFreeGETs(t *testing.T) {
	r := newRig(t)
	for path, want := range map[string]bool{"/api/workspace": true, "/api/cli/workspaces": true,
		"/api/cli/tabs": false, "/api/platform/pane-intents": false} {
		if got := r.shadow.Match(httptest.NewRequest("GET", path, nil)); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
	if r.shadow.Match(httptest.NewRequest("POST", "/api/workspace", nil)) {
		t.Fatal("POST in the shadow")
	}
}

// tab create with a prompt from a chat's terminal hands the task to a chat nested under that chat; from a terminal
// that is no chat's, or by an older CLI, the tab is made as before and the first says why.
func TestCLITabCreateNestsTheAgentUnderTheAskingChat(t *testing.T) {
	r := newRig(t)
	ws, _, tab := r.workspace("Alpha")
	r.agents.start = StartResult{ConversationID: "tab-loose"}
	var got DelegateRequest
	r.deps.Delegate = func(_ context.Context, req DelegateRequest) (DelegateResult, error) {
		got = req
		switch req.Session {
		case "pt-chat":
			return DelegateResult{ChatID: "tab-kid", ParentID: "tab-parent", Provider: req.Provider, Model: req.Model}, nil
		case "pt-full":
			return DelegateResult{}, &DelegateRefused{Msg: "too-many: this chat already has 8 delegated chats"}
		}
		return DelegateResult{}, &ErrNoParent{Reason: "plain terminal"}
	}
	body := func(session string) string {
		return `{"workspaceId":"` + ws + `","panelType":"claude-code","prompt":"say hi","model":"sonnet","effort":"high","name":"Hi","notify":true,"session":"` + session + `"}`
	}

	nested := r.do("t", "POST", "/api/cli/tabs", body("pt-chat"))
	r.want(nested, 201, `{"tabId":"tab-kid","chatId":"tab-kid","workspaceId":"`+ws+`","paneId":null,"sessionName":null,"name":"Hi","panelType":"claude-code","agentProviderId":"claude","agentSessionId":null,"launched":true,"delegated":true,"parentChatId":"tab-parent","model":"sonnet","notify":true}`)
	if got.Provider != "claude" || got.Model != "sonnet" || got.Effort != "high" || got.Prompt != "say hi" || got.Title != "Hi" || !got.Notify {
		t.Fatalf("%+v", got)
	}
	if len(r.agents.started) != 0 {
		t.Fatalf("a loose tab was started too: %+v", r.agents.started)
	}

	r.want(r.do("t", "POST", "/api/cli/tabs", body("pt-full")), 409, `{"error":"too-many: this chat already has 8 delegated chats"}`)
	if len(r.agents.started) != 0 {
		t.Fatal("a refused delegation fell back to a loose tab")
	}

	r.want(r.do("t", "POST", "/api/cli/tabs", body("pt-shell")), 201,
		`{"tabId":"tab-loose","workspaceId":"`+ws+`","paneId":null,"sessionName":null,"name":"Hi","panelType":"claude-code","agentProviderId":"claude","agentSessionId":null,"launched":true,"delegateNote":"plain terminal"}`)
	if len(r.agents.started) != 1 {
		t.Fatalf("started %+v", r.agents.started)
	}

	// No session, or no prompt: nothing to nest under, nothing to say.
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","panelType":"claude-code","prompt":"x"}`), 201,
		`{"tabId":"tab-loose","workspaceId":"`+ws+`","paneId":null,"sessionName":null,"name":null,"panelType":"claude-code","agentProviderId":"claude","agentSessionId":null,"launched":true}`)
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","panelType":"claude-code","session":"pt-chat"}`), 201,
		`{"tabId":"tab-loose","workspaceId":"`+ws+`","paneId":null,"sessionName":null,"name":null,"panelType":"claude-code","agentProviderId":"claude","agentSessionId":null,"launched":true}`)

	// A standalone tab selects the named account, including its namespaced model. Unknown profiles cannot fall back.
	resp := r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","panelType":"claude-code","profile":"personal","model":"example/small"}`)
	r.want(resp, 201, `{"tabId":"tab-loose","workspaceId":"`+ws+`","paneId":null,"sessionName":null,"name":null,"panelType":"claude-code","agentProviderId":"claude","agentSessionId":null,"launched":true}`)
	choice := r.agents.started[len(r.agents.started)-1].Launch
	if choice == nil || choice.Profile != "personal" || choice.Model == nil || *choice.Model != "example/small" {
		t.Fatalf("profile launch: %+v", choice)
	}
	r.want(r.do("t", "POST", "/api/cli/tabs", `{"workspaceId":"`+ws+`","panelType":"claude-code","profile":"missing"}`), 400, `{"error":"profile unavailable"}`)

	// The CLI names the nested chat by its own id; tab status and result find the tab it runs in.
	r.want(r.do("t", "GET", "/api/cli/tabs/tab-kid?workspaceId="+ws, ""), 404, `{"error":"Tab not found"}`)
	r.deps.ChatTab = func(chat string) string {
		if chat == "tab-kid" {
			return tab
		}
		return ""
	}
	if got := r.do("t", "GET", "/api/cli/tabs/tab-kid?workspaceId="+ws, "").json(t); got.String("tabId") != tab {
		t.Fatalf("%v", got)
	}
}
