package panel

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

var targets = Targets{
	StandDomain: ".preview.example.org",
	PortalHost:  "a.example.org",
	ReaderHost:  "ai.example.org",
	GitLabHosts: []string{"gitlab.example.org", "gitlab.com"},
	TaskKey:     regexp.MustCompile(`^(PROJ|DEMO|ACME)-\d{1,6}$`),
}

func obj(pairs ...any) *jsvalue.Object { return jsvalue.NewObject(pairs...) }

func parse(t *testing.T, input any) (Command, bool) {
	t.Helper()
	c, err := targets.Parse(input)
	return c, err == ""
}

func open(tab string, target any) *jsvalue.Object {
	o := obj("kind", "open", "tab", tab)
	if target != nil {
		o.Set("target", target)
	}
	return o
}

func wantOpen(t *testing.T, input *jsvalue.Object, tab, target string) {
	t.Helper()
	c, ok := parse(t, input)
	if !ok || c != (Command{Kind: "open", Tab: tab, Target: target}) {
		t.Errorf("%s → %+v %v", jsvalue.Stringify(input, ""), c, ok)
	}
}

func refused(t *testing.T, input any) {
	t.Helper()
	if c, ok := parse(t, input); ok {
		t.Errorf("accepted %v → %+v", input, c)
	}
}

// Ported from the previous runtime's panel command tests (its domains replaced by example ones).
func TestOpenEveryKind(t *testing.T) {
	for _, tab := range TabKinds {
		wantOpen(t, open(tab, nil), tab, "")
	}
}

func TestBrowserPorts(t *testing.T) {
	wantOpen(t, open("browser", "4400"), "browser", "localhost:4400")
	wantOpen(t, open("browser", "localhost:19090/events?x=1"), "browser", "localhost:19090/events?x=1")
	wantOpen(t, open("browser", "http://127.0.0.1:8097/"), "browser", "localhost:8097")
	wantOpen(t, open("browser", "4400/путь"), "browser", "localhost:4400/%D0%BF%D1%83%D1%82%D1%8C")
	wantOpen(t, open("browser", "https://feat-1.preview.example.org/x?y=1"), "browser", "https://feat-1.preview.example.org/x?y=1")
	for _, target := range []string{"example.org", "0", "70000", "localhost", "javascript:alert(1)", "file:///tmp/test", "chrome://gpu",
		"https://user@example.com", "https:///missing-host", "4400 && rm -rf /", "4400/\u001b[201~", "4400/a\nb", "4400/%zz"} {
		refused(t, open("browser", target))
	}
	refused(t, open("browser", float64(4400)))
	refused(t, open("browser", "4400/"+strings.Repeat("a", MaxArg)))
}

func TestBrowserNativeOpen(t *testing.T) {
	native := targets
	native.NativeBrowser = true
	for _, address := range []string{"https://example.org/x?a=1#about", "http://example.org:8080/", "https://ai-1.preview.example.org", "https://auth.preview.example.org"} {
		refused(t, open("browser", address))
		got, why := native.Parse(open("browser", address))
		if why != "" || got != (Command{Kind: "open", Tab: NativeBrowserTab, Target: address}) {
			t.Errorf("%s → %+v %q", address, got, why)
		}
	}
	for _, address := range []string{"javascript:alert(1)", "file:///tmp/test", "chrome://gpu", "https://user@example.com", "https:///missing-host"} {
		if got, why := native.Parse(open("browser", address)); why == "" {
			t.Errorf("accepted %s → %+v", address, got)
		}
	}
}

func TestPaths(t *testing.T) {
	wantOpen(t, open("files", "  /work/report.md "), "files", "/work/report.md")
	wantOpen(t, open("changes", "src/lib/a.ts"), "changes", "src/lib/a.ts")
	for _, target := range []string{"../../etc/passwd", "/work/../etc/passwd", "a\u001b[201~b", "a\rb", "a\u0000b", strings.Repeat("x", MaxArg+1)} {
		refused(t, open("files", target))
	}
	wantOpen(t, open("files", "   "), "files", "")
}

func TestDocuments(t *testing.T) {
	wantOpen(t, open("artifacts", "https://a.example.org/a/plan-abc"), "artifacts", "/agents/docs/plan-abc")
	wantOpen(t, open("artifacts", "https://ai.example.org/agents/docs/plan-abc"), "artifacts", "/agents/docs/plan-abc")
	wantOpen(t, open("artifacts", " https://a.example.org/b/board-1 "), "artifacts", "/agents/docs/board-1")
	for _, target := range []string{"https://evil.example/a/plan", "/agents/docs/plan/../../api", "//evil.example/agents/docs/plan",
		"https://a.example.org/b/api", "https://a.example.org/a/x\u001b[201~", "javascript:alert(1)"} {
		refused(t, open("artifacts", target))
	}
	board := "https://a.example.org/b/board-1?k=Key_1"
	wantOpen(t, open("artifacts", board+"&embed=1"), "artifacts", board)
	wantOpen(t, open("artifacts", board), "artifacts", board)
	wantOpen(t, open("artifacts", board+"&at=snap-2"), "artifacts", board+"&at=snap-2")
	refused(t, open("artifacts", "https://evil.example/b/board-1?k=Key_1"))
}

func TestReparse(t *testing.T) {
	for _, input := range []*jsvalue.Object{
		open("artifacts", "https://a.example.org/a/plan-abc"), open("gitlab", "https://gitlab.com/a/b/-/merge_requests/1"),
		open("browser", "4400/events"), open("files", "/work/report.md"), open("terminal", nil),
		obj("kind", "show"), obj("kind", "hide"), obj("kind", "status"),
	} {
		once, ok := parse(t, input)
		if !ok {
			t.Fatalf("%s", jsvalue.Stringify(input, ""))
		}
		if again, ok := parse(t, once.JSON()); !ok || again != once {
			t.Errorf("%+v → %+v", once, again)
		}
	}
}

func TestGitLab(t *testing.T) {
	mr := "https://gitlab.example.org/team/app/-/merge_requests/147"
	commit := "https://gitlab.example.org/team/app/-/commit/35f679ec"
	archived := "https://gitlab.com/old/team/app/-/merge_requests/147"
	for _, target := range []string{mr, commit, archived} {
		wantOpen(t, open("gitlab", target), "gitlab", target)
	}
	for _, target := range []string{"x", "https://evil.example/a/b/-/merge_requests/1", "https://gitlab.com/a/b", "http://gitlab.com/a/b/-/merge_requests/1",
		"http://gitlab.example.org/a/b/-/merge_requests/1", "https://gitlab.example.org.evil.example/a/b/-/merge_requests/1", mr + "\u001b[201~"} {
		refused(t, open("gitlab", target))
	}
}

func TestTasks(t *testing.T) {
	for _, key := range []string{"PROJ-2147", "DEMO-14", "ACME-9"} {
		wantOpen(t, open("task", " "+key+" "), "task", key)
	}
	for _, target := range []any{"ABC-1", "proj-1", "PROJ-", "PROJ-1234567", "PROJ-1/../x", "PROJ-1\u001b[201~", "https://tracker.example.org/issue/PROJ-1",
		strings.Repeat("x", MaxArg+1), float64(5)} {
		refused(t, open("task", target))
	}
	wantOpen(t, open("task", nil), "task", "")
}

func TestKindsAndUnknown(t *testing.T) {
	for _, tab := range []string{"terminal", "tools", "overview", "side-chat", "gallery", "plan"} {
		refused(t, open(tab, "x"))
	}
	for _, tab := range []any{"island", "nope", "__proto__", "constructor", "", float64(5), nil} {
		refused(t, obj("kind", "open", "tab", tab))
	}
	for _, kind := range []string{"show", "hide", "status"} {
		if c, ok := parse(t, obj("kind", kind)); !ok || c.Kind != kind {
			t.Errorf("%s", kind)
		}
	}
	for _, body := range []any{obj("kind", "island", "id", "files"), obj("kind", "mode"), obj("kind", "exec", "cmd", "ls"), nil, "status", []any{}, float64(5)} {
		refused(t, body)
	}
	if c, _ := parse(t, obj("kind", "status", "tabId", "x", "extra", 1)); string(jsvalue.Stringify(c.JSON(), "")) != `{"kind":"status"}` {
		t.Fatal("unknown keys passed on")
	}
	if _, err := targets.Parse(obj("kind", "exec")); !strings.Contains(err, "Неизвестная команда") {
		t.Fatal(err)
	}
}

func TestParseResult(t *testing.T) {
	if r := ParseResult(obj("ok", true, "message", "Открыто: localhost:4400")); r == nil || !r.OK || r.Message != "Открыто: localhost:4400" || r.State != nil {
		t.Fatal(r)
	}
	r := ParseResult(obj("ok", false, "message", "bad\u001b[2J"+strings.Repeat("x", 2000)))
	if r == nil || r.OK || !strings.HasPrefix(r.Message, "bad␛[2J") || len([]rune(r.Message)) > MaxMessage {
		t.Fatal(r)
	}
	for _, body := range []any{nil, obj("ok", "yes", "message", "x"), obj("ok", true), obj("ok", true, "message", float64(5))} {
		if ParseResult(body) != nil {
			t.Errorf("%v", body)
		}
	}
	r = ParseResult(obj("ok", true, "message", "s", "state", obj("visible", true, "open", []any{"browser", "bogus", "files"}, "active", "browser", "extra", 1)))
	if string(jsvalue.Stringify(r.State, "")) != `{"visible":true,"open":["browser","files"],"active":"browser"}` {
		t.Fatal(string(jsvalue.Stringify(r.State, "")))
	}
	r = ParseResult(obj("ok", true, "message", "x", "state", obj("visible", "yes", "open", "no", "active", "nope")))
	if string(jsvalue.Stringify(r.State, "")) != `{"visible":null,"open":[],"active":null}` {
		t.Fatal(string(jsvalue.Stringify(r.State, "")))
	}
}

func TestRateDecision(t *testing.T) {
	var stamps []int64
	for i := int64(0); i < 12; i++ {
		ok, next := RateDecision(stamps, 1000+i, 12, 60_000)
		if !ok {
			t.Fatal(i)
		}
		stamps = next
	}
	if ok, next := RateDecision(stamps, 1100, 12, 60_000); ok || len(next) != 12 {
		t.Fatal("13th")
	}
	if ok, next := RateDecision(stamps, 62_000, 12, 60_000); !ok || len(next) != 1 || next[0] != 62_000 {
		t.Fatal(next)
	}
}

type harness struct {
	mu        sync.Mutex
	published []*jsvalue.Object
	b         *Bridge
}

func newHarness(subscribers int) *harness {
	h := &harness{}
	h.b = NewBridge(func(e *jsvalue.Object) { h.mu.Lock(); h.published = append(h.published, e); h.mu.Unlock() }, func() int { return subscribers })
	return h
}

func (h *harness) waitPublished(t *testing.T, n int) *jsvalue.Object {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		if len(h.published) >= n {
			e := h.published[n-1]
			h.mu.Unlock()
			return e
		}
		h.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("not published %d", n)
	return nil
}

var status = Command{Kind: "status"}

// Ported from the previous runtime's panel bridge tests.
func TestBridge(t *testing.T) {
	h := newHarness(1)
	done := make(chan Outcome)
	go func() { done <- h.b.Dispatch("tab-1", status, 2*time.Second) }()
	e := h.waitPublished(t, 1)
	if e.String("type") != "panel-command" || e.String("tabId") != "tab-1" || string(jsvalue.Stringify(e.Object("command"), "")) != `{"kind":"status"}` {
		t.Fatal(string(jsvalue.Stringify(e, "")))
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(e.String("id")) {
		t.Fatal(e.String("id"))
	}
	// One command per tab at a time; another tab is not held up.
	if o := h.b.Dispatch("tab-1", status, time.Second); o.Kind != "busy" {
		t.Fatal(o)
	}
	if !h.b.Answer(e.String("id"), Result{OK: true, Message: "first"}) || h.b.Answer(e.String("id"), Result{Message: "second"}) {
		t.Fatal("first answer only")
	}
	if o := <-done; o.Kind != "answered" || o.Result.Message != "first" {
		t.Fatal(o)
	}
	if h.b.Answer("00000000-0000-4000-8000-000000000000", Result{}) {
		t.Fatal("unknown id")
	}
	if o := newHarness(0).b.Dispatch("tab-1", status, time.Second); o.Kind != "no-ui" {
		t.Fatal(o)
	}
	h2 := newHarness(1)
	if o := h2.b.Dispatch("tab-1", status, 20*time.Millisecond); o.Kind != "timeout" {
		t.Fatal(o)
	}
	if h2.b.Answer(h2.published[0].String("id"), Result{OK: true}) {
		t.Fatal("a timed-out command is forgotten")
	}
}

func TestBridgeRateLimit(t *testing.T) {
	h := newHarness(1)
	now := time.UnixMilli(1000)
	h.b.Now = func() time.Time { return now }
	for i := 0; i < 12; i++ {
		done := make(chan Outcome)
		go func() { done <- h.b.Dispatch("tab-1", status, 2*time.Second) }()
		e := h.waitPublished(t, i+1)
		h.b.Answer(e.String("id"), Result{OK: true, Message: "ok"})
		if o := <-done; o.Kind != "answered" {
			t.Fatal(o)
		}
	}
	if o := h.b.Dispatch("tab-1", status, time.Second); o.Kind != "rate-limited" || len(h.published) != 12 {
		t.Fatal(o)
	}
}

func TestURI(t *testing.T) {
	for in, want := range map[string]string{"/a b": "/a%20b", "/%D0%BF": "/%D0%BF", "/%3F": "/%253F", "/%25": "/%25", "/x?y=1#z": "/x?y=1#z"} {
		d, ok := decodeURI(in)
		if !ok || encodeURI(d) != want {
			t.Errorf("%s → %s", in, encodeURI(d))
		}
	}
	for _, bad := range []string{"%", "%zz", "%80", "%E2%82"} {
		if _, ok := decodeURI(bad); ok {
			t.Errorf("%s decoded", bad)
		}
	}
}

// A deployment with separate servers for documents and boards, as an open install has: each link is accepted on its own
// server only, a plain-http server on this machine counts, and the board's key stays in the target.
func TestSeparateDocumentAndBoardServers(t *testing.T) {
	split := Targets{ArtifactsHost: "docs.example.com", BoardsHost: "boards.example.com", ReaderPath: "/docs/"}
	for _, c := range []struct {
		target string
		want   string
	}{
		{"https://docs.example.com/a/plan-x1", "/docs/plan-x1"},
		{"https://boards.example.com/b/arch?k=abc123", "https://boards.example.com/b/arch?k=abc123"},
	} {
		cmd, refusal := split.Parse(open("artifacts", c.target))
		if refusal != "" || cmd.Target != c.want {
			t.Errorf("%s: %+v %q", c.target, cmd, refusal)
		}
	}
	for _, bad := range []string{
		"https://boards.example.com/a/plan-x1",     // a document path on the boards server
		"https://docs.example.com/b/arch?k=abc123", // a board path on the documents server
		"https://evil.example.com/a/plan-x1",       // another server
		"http://docs.example.com/a/plan-x1",        // plain http to a remote server
		"https://docs.example.com:8443/a/plan-x1",  // another port
		"https://user@docs.example.com/a/plan-x1",  // with a login
	} {
		if _, refusal := split.Parse(open("artifacts", bad)); refusal == "" {
			t.Errorf("%s should be refused", bad)
		}
	}
	if _, refusal := split.Parse(open("artifacts", "https://x.example.org/a/p")); !strings.Contains(refusal, "docs.example.com or boards.example.com") {
		t.Errorf("the hint names the servers: %q", refusal)
	}

	local := Targets{ArtifactsHost: "localhost:8082", BoardsHost: "localhost:8081", ReaderPath: "/docs/"}
	if cmd, refusal := local.Parse(open("artifacts", "http://localhost:8082/a/plan-x1")); refusal != "" || cmd.Target != "/docs/plan-x1" {
		t.Errorf("local document: %+v %q", cmd, refusal)
	}
	if cmd, refusal := local.Parse(open("artifacts", "http://localhost:8081/b/arch?k=k1")); refusal != "" || cmd.Target != "http://localhost:8081/b/arch?k=k1" {
		t.Errorf("local board: %+v %q", cmd, refusal)
	}
	if _, refusal := local.Parse(open("artifacts", "http://localhost:8082/b/arch?k=k1")); refusal == "" {
		t.Errorf("a board on the documents port is refused")
	}
}

func TestClassifyOpensWhatTheAgentsOpenWould(t *testing.T) {
	tracked := targets
	tracked.TrackerHosts = []string{"tracker.example.org"}
	cases := []struct{ in, tab, target string }{
		{"PROJ-12", "task", "PROJ-12"},
		{"https://tracker.example.org/issue/DEMO-7", "task", "DEMO-7"},
		{"https://tracker.example.org/issue/OTHER-7", "browser", "https://tracker.example.org/issue/OTHER-7"},
		{"https://tracker.example.org/agiles", "browser", "https://tracker.example.org/agiles"},
		{"https://gitlab.example.org/g/p/-/merge_requests/5", "gitlab", "https://gitlab.example.org/g/p/-/merge_requests/5"},
		{"https://gitlab.example.org/g/p/-/commit/abcdef1", "gitlab", "https://gitlab.example.org/g/p/-/commit/abcdef1"},
		{"https://gitlab.example.org/g/p", "browser", "https://gitlab.example.org/g/p"},
		{"https://github.com/ly-solutions/harnessly/pull/12", "gitlab", "https://github.com/ly-solutions/harnessly/pull/12"},
		{"https://github.com/ly-solutions/harnessly/pull/12/files", "gitlab", "https://github.com/ly-solutions/harnessly/pull/12/files"},
		{"https://github.com/ly-solutions/harnessly/commit/0123abc", "gitlab", "https://github.com/ly-solutions/harnessly/commit/0123abc"},
		{"https://github.com/ly-solutions/harnessly/issues/7", "gitlab", "https://github.com/ly-solutions/harnessly/issues/7"},
		{"https://github.com/ly-solutions/harnessly", "browser", "https://github.com/ly-solutions/harnessly"},
		{"https://github.com/ly-solutions/harnessly/pull/x", "browser", "https://github.com/ly-solutions/harnessly/pull/x"},
		{"http://github.com/ly-solutions/harnessly/pull/12", "browser", "http://github.com/ly-solutions/harnessly/pull/12"},
		{"https://github.com:444/ly-solutions/harnessly/pull/12", "browser", "https://github.com:444/ly-solutions/harnessly/pull/12"},
		{"https://a.example.org/a/plan", "artifacts", "/agents/docs/plan"},
		{"https://a.example.org/b/flow?k=key1", "artifacts", "https://a.example.org/b/flow?k=key1"},
		{"https://example.com/x", "browser", "https://example.com/x"},
		{"PROJX-1", "", ""},
		{"javascript:alert(1)", "", ""},
		{"https://user@example.com/", "", ""},
	}
	for _, c := range cases {
		tab, target := tracked.Classify(c.in)
		if tab != c.tab || target != c.target {
			t.Errorf("Classify(%q) = %q %q, want %q %q", c.in, tab, target, c.tab, c.target)
		}
	}
}

func TestDesigns(t *testing.T) {
	refused(t, open("design", "landing"))
	withLibrary := targets
	withLibrary.DesignRef = func(text string) string {
		if text == "landing" || text == "/lib/landing/project/Main.dc.html" || text == "Лендинг" {
			return "landing"
		}
		return ""
	}
	for _, in := range []string{"landing", " /lib/landing/project/Main.dc.html ", "Лендинг"} {
		c, err := withLibrary.Parse(open("design", in))
		if err != "" || c != (Command{Kind: "open", Tab: "design", Target: "landing"}) {
			t.Errorf("%q → %+v %q", in, c, err)
		}
	}
	for _, in := range []string{"other", "landing\u001b[201~"} {
		if c, err := withLibrary.Parse(open("design", in)); err == "" {
			t.Errorf("accepted %q → %+v", in, c)
		}
	}
	if c, err := withLibrary.Parse(open("design", nil)); err != "" || c != (Command{Kind: "open", Tab: "design"}) {
		t.Errorf("the library: %+v %q", c, err)
	}
}

func TestApps(t *testing.T) {
	refused(t, open("app", "acme.demo"))
	withApps := targets
	withApps.AppRef = func(text string) string {
		if text == "acme.demo" || text == "acme.demo/main" {
			return "acme.demo/main"
		}
		return ""
	}
	for _, in := range []string{"acme.demo", " acme.demo/main "} {
		c, err := withApps.Parse(open("app", in))
		if err != "" || c != (Command{Kind: "open", Tab: "app", Target: "acme.demo/main"}) {
			t.Errorf("%q → %+v %q", in, c, err)
		}
	}
	for _, in := range []string{"acme.other", "acme.demo/../x", "acme.demo\u001b[201~"} {
		if c, err := withApps.Parse(open("app", in)); err == "" {
			t.Errorf("accepted %q → %+v", in, c)
		}
	}
	if c, err := withApps.Parse(open("app", nil)); err != "" || c != (Command{Kind: "open", Tab: "app"}) {
		t.Errorf("the list: %+v %q", c, err)
	}
}

// an app that waits for consent says so, not «no such app».
func TestAppWhyNot(t *testing.T) {
	withApps := targets
	withApps.AppRef = func(string) string { return "" }
	withApps.AppWhyNot = func(text string) string {
		if text == "example.waits" {
			return "example.waits waits for the person's consent to its access: ai; the person agrees in harnessly's page"
		}
		return ""
	}
	_, err := withApps.Parse(open("app", "example.waits"))
	if !strings.Contains(err, "waits for the person's consent: ai") && !strings.Contains(err, "waits for the person's consent to its access: ai") {
		t.Errorf("waiting app: %q", err)
	}
	if _, err := withApps.Parse(open("app", "example.other")); strings.Contains(err, "consent") || err == "" {
		t.Errorf("unknown app: %q", err)
	}
}

func TestAutoAndReloadTravel(t *testing.T) {
	got := string(jsvalue.Stringify(Command{Kind: "open", Tab: "artifacts", Target: "/agents/docs/a", Auto: true, Reload: true}.JSON(), ""))
	if got != `{"kind":"open","tab":"artifacts","target":"/agents/docs/a","auto":true,"reload":true}` {
		t.Error(got)
	}
	// An agent cannot set them: unknown keys are not passed on.
	c, ok := parse(t, obj("kind", "open", "tab", "files", "target", "/w/a", "auto", true, "reload", true))
	if !ok || c.Auto || c.Reload {
		t.Errorf("%+v", c)
	}
}

func TestOpenGitHubChangesInTheGitlabTab(t *testing.T) {
	for _, link := range []string{
		"https://github.com/ly-solutions/harnessly/pull/12",
		"https://github.com/ly-solutions/harnessly/commit/0123abcdef",
		"https://github.com/ly-solutions/harnessly/issues/7",
	} {
		wantOpen(t, open("gitlab", link), "gitlab", link)
	}
	for _, link := range []string{"https://github.com/ly-solutions/harnessly", "https://github.com/ly-solutions/harnessly/pulls", "https://gitlab.evil.example/ly/h/pull/1", "https://user@github.com/a/b/pull/1"} {
		refused(t, open("gitlab", link))
	}
	enterprise := targets
	enterprise.GitHubHost = "git.corp.example"
	if tab, _ := enterprise.Classify("https://git.corp.example/a/b/pull/3"); tab != "gitlab" {
		t.Errorf("the deployment's own GitHub is not opened: %q", tab)
	}
	if tab, _ := enterprise.Classify("https://github.com/a/b/pull/3"); tab != "browser" {
		t.Errorf("github.com opened natively though the deployment reads another GitHub: %q", tab)
	}
}

// every kind of address by its exact pattern, as the chat's chips, the agent's `open` and the runtime's own
// opening read it. A document (/a/<slug> of the portal, the platform's reader) is never the browser, so it never opens
// as a stand; a stand is one name under the stands' domain; a dev server a port of this machine.
func TestEveryKindOfAddressByItsExactPattern(t *testing.T) {
	tracked := targets
	tracked.TrackerHosts = []string{"tracker.example.org"}
	cases := []struct{ kind, in, tab, target string }{
		{"document", "https://a.example.org/a/plan", "artifacts", "/agents/docs/plan"},
		{"document", "https://a.example.org/a/plan/", "artifacts", "/agents/docs/plan"},
		{"document", "https://a.example.org/a/plan?v=2#part", "artifacts", "/agents/docs/plan"},
		{"document", "https://A.Example.org/a/plan", "artifacts", "/agents/docs/plan"},
		{"document", "https://ai.example.org/agents/docs/plan", "artifacts", "/agents/docs/plan"},
		{"document", "https://ai.example.org/agents/docs/plan/", "artifacts", "/agents/docs/plan"},
		{"document", "/agents/docs/plan", "artifacts", "/agents/docs/plan"},
		{"board", "https://a.example.org/b/flow?k=key1", "artifacts", "https://a.example.org/b/flow?k=key1"},
		{"board", "https://a.example.org/b/flow", "artifacts", "/agents/docs/flow"},
		{"stand", "https://stand-1.preview.example.org/adminpanel", "browser", "https://stand-1.preview.example.org/adminpanel"},
		{"dev server", "http://localhost:4400/x", "browser", "http://localhost:4400/x"},
		{"merge request", "https://gitlab.example.org/g/p/-/merge_requests/5", "gitlab", "https://gitlab.example.org/g/p/-/merge_requests/5"},
		{"commit", "https://gitlab.example.org/g/p/-/commit/abcdef1", "gitlab", "https://gitlab.example.org/g/p/-/commit/abcdef1"},
		{"task", "PROJ-12", "task", "PROJ-12"},
		{"task", "https://tracker.example.org/issue/DEMO-7", "task", "DEMO-7"},
		// Not a document: the platform itself, a page under the portal that is no /a/ or /b/ slug.
		{"site", "https://ai.example.org/agents/chat/1", "browser", "https://ai.example.org/agents/chat/1"},
		{"site", "https://a.example.org/", "browser", "https://a.example.org/"},
	}
	for _, c := range cases {
		tab, target := tracked.Classify(c.in)
		if tab != c.tab || target != c.target {
			t.Errorf("%s %q = %q %q, want %q %q", c.kind, c.in, tab, target, c.tab, c.target)
		}
	}
	// The stand's own rules (portTarget, what `open browser` takes): one label, https, no port, not the pane's slots.
	for in, want := range map[string]string{
		"https://stand-1.preview.example.org/adminpanel": "https://stand-1.preview.example.org/adminpanel",
		"https://a.b.preview.example.org/":               "",
		"http://stand-1.preview.example.org/":            "",
		"https://ai-slot.preview.example.org/":           "",
		"https://auth.preview.example.org/":              "",
		"https://preview.example.org.evil.io/":           "",
		"4400":                                           "localhost:4400",
		"localhost:4400/x":                               "localhost:4400/x",
	} {
		if got := targets.portTarget(in); got != want {
			t.Errorf("portTarget(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestConnTargetRoundTripKeepsTheKeyAsWritten(t *testing.T) {
	for _, key := range []string{"Ab-Cd-12", "x:y:z", "123"} {
		conn, kind, got, ok := ParseConnTarget(ConnTarget("c-1", "issue", key))
		if !ok || got != key || kind != "issue" || conn != "c-1" {
			t.Errorf("%q round-tripped to %q %q %q %v", key, got, kind, conn, ok)
		}
	}
	for _, bad := range []string{"PROJ-1", "conn:c", "conn:c:board:1", "conn::issue:1", "conn:c:issue:"} {
		if _, _, _, ok := ParseConnTarget(bad); ok {
			t.Errorf("%q parsed as a connection target", bad)
		}
	}
}

func TestClassifyAsksTheResolverBeforeTheBrowserOnly(t *testing.T) {
	tg := targets
	tg.Resolve = func(_ context.Context, text string) Link {
		if strings.Contains(text, "wiki.example.com") {
			return Link{Tab: "task", Target: ConnTarget("w", "page", "9")}
		}
		return Link{}
	}
	if tab, target := tg.Classify("https://wiki.example.com/p/9"); tab != "task" || target != "conn:w:page:9" {
		t.Errorf("resolved link went to %q %q", tab, target)
	}
	if tab, _ := tg.Classify("https://other.example.com/x"); tab != "browser" {
		t.Errorf("unclaimed link went to %q", tab)
	}
	// Modifier-click and fixed rules are untouched: a task key never asks the resolver.
	if tab, _ := tg.Classify("PROJ-12"); tab != "task" {
		t.Errorf("task key went to %q", tab)
	}
}

func TestOpenIssueURLUsesItsConnection(t *testing.T) {
	const issue = "https://jira.example.com/browse/PROJ-12"
	const target = "conn:jira:issue:PROJ-12"
	tg := targets
	tg.Resolve = func(_ context.Context, text string) Link {
		if text == issue {
			return Link{Tab: "task", Target: target}
		}
		return Link{}
	}
	for _, tab := range []string{"task", "browser"} {
		got, refusal := tg.Parse(open(tab, issue))
		if refusal != "" || got != (Command{Kind: "open", Tab: "task", Target: target}) {
			t.Fatalf("open %s: %+v %q", tab, got, refusal)
		}
	}
	if _, refusal := tg.Parse(open("browser", "https://jira.example.com/other")); refusal == "" {
		t.Fatal("an address without a matching connection target was accepted")
	}
}

// a file of a design opens the design, on the board the file is, whatever tab the agent named; any other
// file stays a file.
func TestFileOfADesignOpensTheDesign(t *testing.T) {
	withLibrary := targets
	withLibrary.DesignRef = func(text string) string { return "" }
	withLibrary.DesignBoard = func(p string) (string, string) {
		switch p {
		case "/lib/landing/project/Лимиты — поповер.dc.html":
			return "landing", "Лимиты — поповер.dc.html"
		case "/lib/landing":
			return "landing", ""
		}
		return "", ""
	}
	cases := []struct {
		tab, target string
		want        Command
	}{
		{"files", "/lib/landing/project/Лимиты — поповер.dc.html", Command{Kind: "open", Tab: "design", Target: "landing", Place: "Лимиты — поповер.dc.html"}},
		{"design", "/lib/landing/project/Лимиты — поповер.dc.html", Command{Kind: "open", Tab: "design", Target: "landing", Place: "Лимиты — поповер.dc.html"}},
		{"files", "/lib/landing", Command{Kind: "open", Tab: "design", Target: "landing"}},
		{"files", "/work/report.md", Command{Kind: "open", Tab: "files", Target: "/work/report.md"}},
		{"files", "./page.html", Command{Kind: "open", Tab: "files", Target: "./page.html"}},
	}
	for _, c := range cases {
		got, err := withLibrary.Parse(open(c.tab, c.target))
		if err != "" || got != c.want {
			t.Errorf("%s %q → %+v %q, want %+v", c.tab, c.target, got, err, c.want)
		}
	}
}

// The hub's documents open by the reader's address and by the hub's old ones, as one target; no other site does, and a
// refusal names real addresses only.
func TestDocumentsOfTheHub(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "en")
	env := map[string]string{docsreader.EnvReader: "https://hub.example.com/agents/docs/", docsreader.EnvOldHosts: "old.example.com"}
	hub := func() docsreader.Reader { return docsreader.FromEnv(func(k string) string { return env[k] }) }
	alone := Targets{ReaderPath: "/m/vm-1/docs/", HubReader: hub}
	for _, target := range []string{"https://hub.example.com/agents/docs/plan-x1", "https://hub.example.com/agents/docs/plan-x1?v=2",
		"https://old.example.com/a/plan-x1", "/agents/docs/plan-x1"} {
		cmd, refusal := alone.Parse(open("artifacts", target))
		if refusal != "" || cmd.Target != "/agents/docs/plan-x1" {
			t.Errorf("%s: %+v %q", target, cmd, refusal)
		}
	}
	if cmd, _ := alone.Parse(open("artifacts", "/m/vm-1/docs/plan-x1")); cmd.Target != "/m/vm-1/docs/plan-x1" {
		t.Errorf("the machine's own route: %+v", cmd)
	}
	for _, bad := range []string{"https://evil.example.com/agents/docs/plan-x1", "http://hub.example.com/agents/docs/plan-x1", "https://hub.example.com/agents/chats/plan-x1", "plan-x1"} {
		_, refusal := alone.Parse(open("artifacts", bad))
		if !strings.HasSuffix(refusal, "what opens: https://hub.example.com/agents/docs/<slug>") {
			t.Errorf("%s: %q", bad, refusal)
		}
	}
	// The documents host of the machine and the hub are one store when the hub says it keeps them.
	both := Targets{ArtifactsHost: "docs.example.com", BoardsHost: "boards.example.com", ReaderPath: "/docs/", HubReader: hub}
	if cmd, _ := both.Parse(open("artifacts", "https://docs.example.com/a/plan-x1")); cmd.Target != "/agents/docs/plan-x1" {
		t.Errorf("the documents host: %+v", cmd)
	}
	if cmd, _ := both.Parse(open("artifacts", "https://boards.example.com/b/arch?k=abc123")); cmd.Target != "https://boards.example.com/b/arch?k=abc123" {
		t.Errorf("a board: %+v", cmd)
	}
	// Nothing known: the refusal says so, with no address of an empty host.
	if _, refusal := (Targets{}).Parse(open("artifacts", "https://hub.example.com/agents/docs/plan-x1")); strings.Contains(refusal, "https://") || !strings.Contains(refusal, "knows no documents") {
		t.Errorf("no service: %q", refusal)
	}
}
