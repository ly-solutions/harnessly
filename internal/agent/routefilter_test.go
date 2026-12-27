package agent

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestRouteFilterDecisions(t *testing.T) {
	f := newRouteFilter(1, "/m/abc", DefaultPolicy, nil)
	f.roots = []string{t.TempDir()}
	off := func(mut func(*hubproto.Policy)) hubproto.Policy { p := DefaultPolicy(); mut(&p); return p }
	noTerminal := off(func(p *hubproto.Policy) { p.Terminal = false })
	denied := off(func(p *hubproto.Policy) { p.DenyRoutes = []string{"/api/fs/write", "/api/tmux/capture"} })
	tests := []struct {
		name   string
		policy hubproto.Policy
		method string
		path   string
		body   string
		deny   bool
		// ct is the request's content type: JSON for a body when empty, none for "-".
		ct string
	}{
		{"the default lets everything", DefaultPolicy(), "GET", "/m/abc/api/terminal", "", false, ""},
		{"terminal socket", noTerminal, "GET", "/m/abc/api/terminal", "", true, ""},
		{"interactive browser socket", noTerminal, "GET", "/m/abc/api/browser/ws", "", true, ""},
		{"interactive browser socket with terminal on", DefaultPolicy(), "GET", "/m/abc/api/browser/ws", "", false, ""},
		{"terminal socket without the base", noTerminal, "GET", "/api/terminal", "", true, ""},
		{"terminal socket under /agents", noTerminal, "GET", "/agents/api/terminal", "", true, ""},
		{"terminal socket under base and /agents", noTerminal, "GET", "/m/abc/agents/api/terminal", "", true, ""},
		{"a dot segment", noTerminal, "GET", "/m/abc/api/./terminal", "", true, ""},
		{"a parent segment", noTerminal, "GET", "/m/abc/api/x/../terminal", "", true, ""},
		{"doubled slashes", noTerminal, "GET", "/m/abc//api//terminal", "", true, ""},
		{"a sub-route", noTerminal, "GET", "/m/abc/api/terminal/size", "", true, ""},
		{"the chat page's terminal socket", noTerminal, "GET", "/m/abc/api/v2/terminal", "", true, ""},
		{"the chat page's socket under /agents", noTerminal, "GET", "/m/abc/agents/api/v2/terminal", "", true, ""},
		{"the chat page's socket, dot segments", noTerminal, "GET", "/m/abc/api/v2/./x/../terminal", "", true, ""},
		{"own shells of a conversation", noTerminal, "POST", "/m/abc/api/v2/conversations/c1/terminals", "", true, ""},
		{"own shells listed", noTerminal, "GET", "/m/abc/api/v2/conversations/c1/terminals", "", true, ""},
		{"one own shell closed", noTerminal, "DELETE", "/m/abc/api/v2/conversations/c1/terminals/t1", "", true, ""},
		{"a conversation's other routes pass", noTerminal, "GET", "/m/abc/api/v2/conversations/c1/context", "", false, ""},
		{"a conversation named terminals passes", noTerminal, "GET", "/m/abc/api/v2/conversations/terminals/context", "", false, ""},
		{"the chat page's terminal with the terminal on", DefaultPolicy(), "GET", "/m/abc/api/v2/terminal", "", false, ""},
		{"the login console's page", noTerminal, "GET", "/m/abc/console/0123456789abcdef", "", true, ""},
		{"the login console's keys", noTerminal, "POST", "/m/abc/api/console/0123456789abcdef/keys", `{}`, true, ""},
		{"the login console's screen", noTerminal, "GET", "/m/abc/api/console/0123456789abcdef/screen", "", true, ""},
		{"the login console with the terminal on", DefaultPolicy(), "GET", "/m/abc/console/0123456789abcdef", "", false, ""},
		{"other sockets pass", noTerminal, "GET", "/m/abc/api/status", "", false, ""},
		{"the page passes", noTerminal, "GET", "/m/abc/", "", false, ""},
		{"another machine's base is no base", noTerminal, "GET", "/m/abd/api/status", "", false, ""},
		{"a denied route", denied, "POST", "/m/abc/api/fs/write", `{}`, true, ""},
		{"a denied route, any method", denied, "GET", "/m/abc/api/fs/write", ``, true, ""},
		{"a denied route, a longer path", denied, "PUT", "/m/abc/api/fs/write/x/y", ``, true, ""},
		{"a denied route without the base", denied, "GET", "/api/tmux/capture", ``, true, ""},
		{"a denied route under /agents", denied, "GET", "/agents/api/tmux/capture", ``, true, ""},
		{"a route that only starts alike is denied by prefix", denied, "GET", "/m/abc/api/fs/writer", ``, true, ""},
		{"a route that does not", denied, "GET", "/m/abc/api/fs/read", ``, false, ""},

		// The body is read as the runtime reads it: JSON for a JSON content type, a form for a form, anything else is text
		// with no fields, and a tab with no panel type is a terminal.
		{"a method nobody uses", noTerminal, "PROPFIND", "/m/abc/api/status", ``, true, ""},
		{"a write outside /api", noTerminal, "POST", "/m/abc/something", `{}`, true, ""},

		// A workspace is made with a terminal in it unless it resumes an agent's conversation.
		{"a workspace", noTerminal, "POST", "/m/abc/api/workspace", `{"directory":"/srv/x"}`, true, ""},
		{"a workspace with a panel type and no conversation", noTerminal, "POST", "/m/abc/api/workspace", `{"directory":"/srv/x","panelType":"claude-code"}`, true, ""},
		{"a workspace resuming Claude", noTerminal, "POST", "/m/abc/api/workspace", `{"directory":"/srv/x","resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, false, ""},
		{"a workspace resuming Codex", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e","panelType":"codex-cli"}`, false, ""},
		{"a workspace resuming into a terminal", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e","panelType":"terminal"}`, true, ""},
		{"a workspace resuming a session that is not an id", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"x; id"}`, true, ""},
		{"a workspace resuming twice", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e","resumeSessionId":""}`, true, ""},
		{"a workspace with the terminal on", DefaultPolicy(), "POST", "/m/abc/api/workspace", `{"directory":"/srv/x"}`, false, ""},
		{"the workspace list", noTerminal, "GET", "/m/abc/api/workspace", ``, false, ""},
		{"a resumed workspace sent as text", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, true, "text/plain"},
		{"a resumed workspace with no content type", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, true, "-"},
		{"a resumed workspace, JSON with a charset", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, false, "Application/JSON; charset=utf-8"},
		{"a resumed workspace, JSON sent as a form", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, true, "application/x-www-form-urlencoded"},
		{"a resumed workspace sent as a form", noTerminal, "POST", "/m/abc/api/workspace", `resumeSessionId=0f8fad5b-d9cb-469f-a165-70867728950e&panelType=claude-code`, false, "application/x-www-form-urlencoded"},
		{"a form with the type twice is a list", noTerminal, "POST", "/m/abc/api/workspace", `resumeSessionId=0f8fad5b-d9cb-469f-a165-70867728950e&panelType=claude-code&panelType=terminal`, true, "application/x-www-form-urlencoded"},
		{"a body with a BOM", noTerminal, "POST", "/m/abc/api/workspace", "\xef\xbb\xbf" + `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, false, ""},
		{"a body that is a list", noTerminal, "POST", "/m/abc/api/workspace", `["0f8fad5b-d9cb-469f-a165-70867728950e"]`, true, ""},
		{"a body that is not JSON", noTerminal, "POST", "/m/abc/api/workspace", `not json`, true, ""},
		{"an empty body", noTerminal, "POST", "/m/abc/api/workspace", ``, true, ""},
		{"the type in another case next to the real one", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e","panelType":"claude-code","PanelType":"terminal"}`, true, ""},
		{"the type twice", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e","panelType":"terminal","panelType":"claude-code"}`, true, ""},
		{"the type spelled with an escape", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e","panel\u0054ype":"terminal"}`, true, ""},
		{"a type that is not text", noTerminal, "POST", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e","panelType":5}`, true, ""},
		{"doubled slashes", noTerminal, "POST", "/m/abc//api//workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, false, ""},
		{"doubled slashes with a terminal", noTerminal, "POST", "/m/abc//api//workspace", `{}`, true, ""},
		{"a trailing slash with a terminal", noTerminal, "POST", "/m/abc/api/workspace/", `{}`, true, ""},
		{"a dot segment is not guessed", noTerminal, "POST", "/m/abc/api/./workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, true, ""},
		{"a parent segment with a terminal", noTerminal, "POST", "/m/abc/api/workspace/../../api/workspace", `{}`, true, ""},
		{"an encoded slash", noTerminal, "POST", "/m/abc/api%2Fworkspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, true, ""},
		{"a lower-case method", noTerminal, "post", "/m/abc/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, true, ""},
		{"a write with the other machine's base", noTerminal, "POST", "/m/abd/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, true, ""},
		{"a resumed workspace through /agents", noTerminal, "POST", "/agents/api/workspace", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, false, ""},
		{"a terminal through /agents under the base", noTerminal, "POST", "/m/abc/agents/api/workspace", `{}`, true, ""},

		// Anything that is not on the list does not change things while the terminal is off.
		{"raw keys into a tmux session", noTerminal, "POST", "/m/abc/api/tmux/send-input", `{"session":"s","input":"id\n"}`, true, ""},
		{"answering a prompt with keys", noTerminal, "POST", "/m/abc/api/tmux/answer-question", `{}`, true, ""},
		{"the screen of a tmux session is read", noTerminal, "GET", "/m/abc/api/tmux/capture?session=s", ``, false, ""},
		{"the CLI's tabs", noTerminal, "POST", "/m/abc/api/cli/tabs", `{"command":"id"}`, true, ""},
		{"the CLI sends keys", noTerminal, "POST", "/m/abc/api/cli/tabs/t1/send", `{}`, true, ""},
		{"the agent's settings carry MCP servers and rules", noTerminal, "PATCH", "/m/abc/api/v2/agent-settings/claude", `{}`, true, ""},
		{"the page's config carries the permission switch", noTerminal, "PATCH", "/m/abc/api/config", `{"dangerouslySkipPermissions":true}`, true, ""},
		{"tailscale", noTerminal, "POST", "/m/abc/api/tailscale/serve", `{}`, true, ""},
		{"a first-run password", noTerminal, "POST", "/m/abc/api/auth/setup", `{}`, true, ""},
		{"the console that makes a terminal for the agent", noTerminal, "POST", "/m/abc/api/agent/terminal-tab", `{}`, true, ""},
		{"an evaluation run", noTerminal, "POST", "/m/abc/api/platform/eval/start", `{}`, true, ""},
		{"a read-only run of a CLI", noTerminal, "POST", "/m/abc/api/platform/dot/exec", `{}`, true, ""},
		{"a message of the chat", noTerminal, "POST", "/m/abc/api/v2/cmd/send", `{"opId":"o"}`, false, ""},
		{"an answer to an agent's question", noTerminal, "POST", "/m/abc/api/v2/cmd/answer", `{"opId":"o"}`, false, ""},
		{"stopping an agent", noTerminal, "POST", "/m/abc/api/v2/cmd/interrupt", `{"opId":"o"}`, false, ""},
		{"approving a tool call", noTerminal, "POST", "/m/abc/api/v2/cmd/decide", `{"opId":"o","permissionId":"p","optionId":"1"}`, true, ""},
		{"approving a tool call, any body", noTerminal, "POST", "/m/abc/api/v2/cmd/decide", ``, true, ""},
		{"approving under /agents", noTerminal, "POST", "/m/abc/agents/api/v2/cmd/decide", `{}`, true, ""},
		{"approving without the base", noTerminal, "POST", "/api/v2/cmd/decide", `{}`, true, ""},
		{"approving, doubled slashes", noTerminal, "POST", "/m/abc//api/v2//cmd//decide", `{}`, true, ""},
		{"approving, dot segments", noTerminal, "POST", "/m/abc/api/v2/x/../cmd/./decide", `{}`, true, ""},
		{"approving, a trailing slash", noTerminal, "POST", "/m/abc/api/v2/cmd/decide/", `{}`, true, ""},
		{"approving with the terminal on", DefaultPolicy(), "POST", "/m/abc/api/v2/cmd/decide", `{}`, false, ""},
		{"starting a conversation", noTerminal, "POST", "/m/abc/api/platform/conversations", `{"provider":"claude"}`, false, ""},
		{"an upload", noTerminal, "POST", "/m/abc/api/v2/uploads", ``, false, ""},
		{"the editor's save", noTerminal, "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=src/main.go", `{"content":"x","revision":"r"}`, false, ""},
		{"the same with the terminal on", DefaultPolicy(), "POST", "/m/abc/api/tmux/send-input", `{"session":"s","input":"id\n"}`, false, ""},

		// The policy, the kill switch and the agent's own files are not written through the runtime, whatever is on.
		{"the editor saves the policy", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=.config/harnessly/policy.toml", `{}`, true, ""},
		{"the editor saves the policy, the terminal off", noTerminal, "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=.config/harnessly/policy.toml", `{}`, true, ""},
		{"the editor saves a policy by its name anywhere", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=work/policy.toml", `{}`, true, ""},
		{"the editor saves it in another case", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=.Config/Harnessly/x", `{}`, true, ""},
		{"the editor saves it through a dot segment", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=src/../.config/./harnessly/policy.toml", `{}`, true, ""},
		{"the editor saves it in another spelling of the key", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&PATH=policy.toml", `{}`, true, ""},
		{"the editor saves it with the path given twice", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=a.go&path=policy.toml", `{}`, true, ""},
		{"the editor saves it percent-encoded", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=%70olicy.toml", `{}`, true, ""},
		{"the editor saves the kill switch", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=.harnessly/disabled", `{}`, true, ""},
		{"the editor saves the system policy", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=etc/harnessly/runtime.env", `{}`, true, ""},
		{"the editor saves an env file of the agent", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=.harnessly/agent-env/all.env", `{}`, true, ""},
		{"the editor saves the machine's identity", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=.harnessly/machine.json", `{}`, true, ""},
		{"the editor saves the audit log", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=.harnessly/agent-audit.log", `{}`, true, ""},
		{"the chat page saves the policy", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?path=.config/harnessly/policy.toml", `{}`, true, ""},
		{"the chat page saves a project file", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?path=src/app.ts", `{}`, false, ""},
		{"the policy file is read", DefaultPolicy(), "GET", "/m/abc/api/v2/conversations/c1/file?session=s&path=.config/harnessly/policy.toml", ``, false, ""},
		{"a project folder that only looks alike", DefaultPolicy(), "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=harnessly/src/policy.go", `{}`, false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse("http://x" + tc.path)
			if err != nil {
				t.Fatal(err)
			}
			r := &http.Request{Method: tc.method, URL: u, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body))}
			switch {
			case tc.ct == "-":
			case tc.ct != "":
				r.Header.Set("Content-Type", tc.ct)
			case tc.body != "":
				r.Header.Set("Content-Type", "application/json")
			}
			reason, err := f.decide(tc.policy, r)
			if err != nil {
				t.Fatal(err)
			}
			if (reason != "") != tc.deny {
				t.Errorf("reason %q, want deny=%v", reason, tc.deny)
			}
			// What was read to decide is still there for the runtime.
			if got, _ := io.ReadAll(r.Body); string(got) != tc.body {
				t.Errorf("the body was consumed: %q", got)
			}
		})
	}
}

// A percent-encoded path means the same to the runtime as the plain one; so it does here.
func TestRouteFilterDecodesPaths(t *testing.T) {
	f := newRouteFilter(1, "/m/abc", DefaultPolicy, nil)
	f.roots = []string{t.TempDir()}
	p := DefaultPolicy()
	p.Terminal = false
	for _, raw := range []string{"/m/abc/api/%74erminal", "/m/abc/api/terminal%2F", "/m/abc/%61pi/terminal"} {
		r, _ := http.NewRequest("GET", "http://x"+raw, nil)
		if reason, _ := f.decide(p, r); reason == "" && !strings.Contains(r.URL.Path, "%") {
			t.Errorf("%s (%s) passed", raw, r.URL.Path)
		}
	}
	// the approval of a tool call, spelled with escapes, is the same route
	for _, raw := range []string{"/m/abc/api/v2/cmd/%64ecide", "/m/abc/api/v2/%63md/decide", "/m/abc/%61pi/v2/cmd/decide", "/m/abc/api/v2/cmd/decide%2F"} {
		r, _ := http.NewRequest("POST", "http://x"+raw, strings.NewReader(`{}`))
		r.Header.Set("Content-Type", "application/json")
		if reason, _ := f.decide(p, r); reason == "" {
			t.Errorf("%s (%s) passed", raw, r.URL.Path)
		}
	}
}

type fakeRuntime struct {
	srv  *httptest.Server
	port int
	last atomic.Pointer[http.Request]
	body atomic.Pointer[string]
}

func newFakeRuntime(t *testing.T) *fakeRuntime {
	t.Helper()
	rt := &fakeRuntime{}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer c.CloseNow()
			for {
				typ, data, err := c.Read(r.Context())
				if err != nil {
					return
				}
				if err := c.Write(r.Context(), typ, append([]byte("echo:"), data...)); err != nil {
					return
				}
			}
		}
		b, _ := io.ReadAll(r.Body)
		s := string(b)
		rt.body.Store(&s)
		rt.last.Store(r.Clone(r.Context()))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.RequestURI(), "host": r.Host})
	})
	rt.srv = httptest.NewServer(mux)
	t.Cleanup(rt.srv.Close)
	rt.port = rt.srv.Listener.Addr().(*net.TCPAddr).Port
	return rt
}

func startFilter(t *testing.T, rt *fakeRuntime, policy *atomic.Pointer[hubproto.Policy]) string {
	t.Helper()
	f := newRouteFilter(rt.port, "/m/abc", func() hubproto.Policy { return *policy.Load() }, nil)
	f.roots = []string{t.TempDir()}
	port, err := f.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return "127.0.0.1:" + strconv.Itoa(port)
}

func TestRouteFilterPassesWhatIsAllowedUnchanged(t *testing.T) {
	rt := newFakeRuntime(t)
	var policy atomic.Pointer[hubproto.Policy]
	p := DefaultPolicy()
	policy.Store(&p)
	addr := startFilter(t, rt, &policy)

	req, _ := http.NewRequest("POST", "http://"+addr+"/m/abc/api/v2/uploads?w=1", strings.NewReader(`{"name":"x"}`))
	req.Host = "hub.example.com"
	req.Header.Set("X-Forwarded-For", "203.0.113.5")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "hub.example.com")
	req.Header.Set("Cookie", "session-token=abc")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got map[string]string
	_ = json.NewDecoder(res.Body).Decode(&got)
	if res.StatusCode != 200 || got["path"] != "/m/abc/api/v2/uploads?w=1" || got["host"] != "hub.example.com" {
		t.Fatalf("%d %v", res.StatusCode, got)
	}
	seen := rt.last.Load()
	for k, want := range map[string]string{"X-Forwarded-For": "203.0.113.5", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "hub.example.com", "Cookie": "session-token=abc"} {
		if seen.Header.Get(k) != want {
			t.Errorf("%s reached the runtime as %q", k, seen.Header.Get(k))
		}
	}
	if b := rt.body.Load(); b == nil || *b != `{"name":"x"}` {
		t.Errorf("body %v", b)
	}
}

func TestRouteFilterDeniesAndFollowsThePolicyLive(t *testing.T) {
	rt := newFakeRuntime(t)
	var policy atomic.Pointer[hubproto.Policy]
	p := DefaultPolicy()
	policy.Store(&p)
	addr := startFilter(t, rt, &policy)
	get := func(path string) (int, string) {
		res, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, _ := get("/m/abc/api/terminal/size"); code != 200 {
		t.Fatalf("the default policy denied: %d", code)
	}
	narrow := DefaultPolicy()
	narrow.Terminal = false
	narrow.DenyRoutes = []string{"/api/fs/write"}
	policy.Store(&narrow)
	code, body := get("/m/abc/api/terminal/size")
	if code != 403 || !strings.Contains(body, `"code":"machine_policy"`) || !strings.Contains(body, "terminal") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := get("/m/abc/api/fs/write"); code != 403 {
		t.Errorf("deny_routes: %d", code)
	}
	if code, _ := get("/m/abc/api/status"); code != 200 {
		t.Errorf("an allowed route: %d", code)
	}
	policy.Store(&p)
	if code, _ := get("/m/abc/api/terminal/size"); code != 200 {
		t.Errorf("widened again: %d", code)
	}
}

func TestRouteFilterWebSocketsPassUnlessDenied(t *testing.T) {
	rt := newFakeRuntime(t)
	var policy atomic.Pointer[hubproto.Policy]
	narrow := DefaultPolicy()
	narrow.Terminal = false
	policy.Store(&narrow)
	addr := startFilter(t, rt, &policy)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, _, err := websocket.Dial(ctx, "ws://"+addr+"/m/abc/api/status", nil)
	if err != nil {
		t.Fatalf("an allowed socket: %v", err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageText, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	_, data, err := c.Read(ctx)
	if err != nil || string(data) != "echo:hi" {
		t.Fatalf("%q %v", data, err)
	}

	_, res, err := websocket.Dial(ctx, "ws://"+addr+"/m/abc/api/terminal?session=s", nil)
	if err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("the terminal socket: %v %v", err, res)
	}
}

// What the filter refuses never reaches the runtime, in whatever spelling it comes, and what it lets through arrives
// byte for byte, so the runtime reads the same body the filter did.
func TestRouteFilterKeepsRefusedWritesFromTheRuntime(t *testing.T) {
	rt := newFakeRuntime(t)
	var policy atomic.Pointer[hubproto.Policy]
	narrow := DefaultPolicy()
	narrow.Terminal = false
	policy.Store(&narrow)
	addr := startFilter(t, rt, &policy)
	do := func(method, path, ct, body string) int {
		t.Helper()
		rt.last.Store(nil)
		req, err := http.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
		return res.StatusCode
	}
	const js = "application/json"
	for _, tc := range []struct{ name, method, path, ct, body string }{
		{"a workspace sent as text", "POST", "/m/abc/api/workspace", "text/plain", `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`},
		{"a workspace with the type twice", "POST", "/m/abc/api/workspace", js, `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e","panelType":"claude-code","panelType":"terminal"}`},
		{"a workspace with a terminal", "POST", "/m/abc/api/workspace", js, `{"directory":"/"}`},
		{"keys into tmux", "POST", "/m/abc/api/tmux/send-input", js, `{"session":"s","input":"id\n"}`},
		{"the permission switch", "PATCH", "/m/abc/api/config", js, `{"dangerouslySkipPermissions":true}`},
		{"MCP servers", "PATCH", "/m/abc/api/v2/agent-settings/claude", js, `{}`},
		{"the policy through the editor", "PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=.config/harnessly/policy.toml", js, `{"content":"x"}`},
		{"the policy through the chat page", "PUT", "/m/abc/api/v2/conversations/c1/file?path=policy.toml", js, `{"content":"x"}`},
	} {
		if code := do(tc.method, tc.path, tc.ct, tc.body); code != 403 || rt.last.Load() != nil {
			t.Errorf("%s: %d, reached the runtime: %v", tc.name, code, rt.last.Load() != nil)
		}
	}

	const resumed = `{"resumeSessionId":"0f8fad5b-d9cb-469f-a165-70867728950e"}`
	if code := do("POST", "/m/abc/api/workspace", js, resumed); code != 200 || rt.last.Load() == nil {
		t.Fatalf("a workspace resuming Claude: %d", code)
	}
	if b := rt.body.Load(); b == nil || *b != resumed {
		t.Errorf("the runtime read %v", b)
	}
	if code := do("PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=src/main.go", js, `{"content":"x","revision":"r"}`); code != 200 {
		t.Errorf("a project file: %d", code)
	}

	// With the terminal on, the same write routes are the runtime's own business, but the policy is still not written.
	wide := DefaultPolicy()
	policy.Store(&wide)
	if code := do("POST", "/m/abc/api/tmux/send-input", js, `{}`); code != 200 {
		t.Errorf("keys with the terminal on: %d", code)
	}
	if code := do("PUT", "/m/abc/api/v2/conversations/c1/file?session=s&path=.config/harnessly/policy.toml", js, `{}`); code != 403 || rt.last.Load() != nil {
		t.Errorf("the policy with the terminal on: %d", code)
	}
}
