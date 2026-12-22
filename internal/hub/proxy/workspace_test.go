package proxy_test

import (
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
)

// workspaceIndex is the shape of web/dist/index.html: the placeholders the runtime (and the hub) fill in.
const workspaceIndex = `<!doctype html><html><head><base href="/" /><meta name="api-base" content="" />` +
	`<meta name="platform-api" content="/api/platform" /><meta name="hl-config" content="{}" /><title>harnessly</title>` +
	`</head><body><script type="module" src="./assets/app.js"></script></body></html>`

var withWorkspace = hubtest.WithOptions(func(o *api.Options) {
	o.Workspace = fstest.MapFS{
		"index.html":    {Data: []byte(workspaceIndex)},
		"assets/app.js": {Data: []byte("console.log(1)")},
		"sw.js":         {Data: []byte("self")},
	}
})

// pageRuntime is a machine whose page carries settings of its own; everything else tells what reached it.
func pageRuntime(name string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /m/{id}/{$}", func(w http.ResponseWriter, r *http.Request) {
		cfg := `{"productName":"` + name + `","features":{"chats":true},"hubUrl":"https://elsewhere.example.com","workspaceAccess":"/evil","workspaceExtension":{"title":"injected"},"basePath":"/evil","platformApi":"/api/evil"}`
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><head><meta name="platform-api" content="/api/`+strings.ToLower(name)+`" />`+
			`<meta name="hl-config" content="`+html.EscapeString(cfg)+`" /></head></html>`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, name+" "+r.URL.RequestURI())
	})
	return mux
}

// workspace is a person with two machines in two spaces, Acme and Beta; home is the one the fleet lists first.
type workspace struct {
	s                   *hubtest.Stack
	owner               *hubtest.Person
	home, other         string
	homeName, otherName string
}

func setupWorkspace(t *testing.T, opts ...hubtest.Option) *workspace {
	t.Helper()
	w := &workspace{s: hubtest.New(t, append([]hubtest.Option{withWorkspace}, opts...)...)}
	w.owner = w.s.SignIn("owner@example.com")
	first, _ := w.owner.NewSpace("Команда")
	second, _ := w.owner.NewSpace("Вторая")
	a := w.owner.Machine(first, pageRuntime("Acme")).MachineID
	b := w.owner.Machine(second, pageRuntime("Beta")).MachineID
	w.home, w.other, w.homeName, w.otherName = a, b, "Acme", "Beta"
	// Which one is home is the fleet's choice (s.home), not the workspace's: ask it.
	r := w.owner.Do("GET", "/agents/api/which", nil)
	if strings.HasPrefix(string(r.Body), "Beta ") {
		w.home, w.other, w.homeName, w.otherName = b, a, "Beta", "Acme"
	}
	return w
}

var navigate = []string{"Accept", "text/html", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}

func TestWorkspaceIsDarkWithoutTheFlag(t *testing.T) {
	w := setupWorkspace(t)
	// A link the hub gave out still opens: on the person's machine, never the workspace's page.
	if r := w.owner.Do("GET", "/agents/", nil, navigate...); r.Code != 302 || (r.Header.Get("Location") != "/m/"+w.home+"/" && r.Header.Get("Location") != "/m/"+w.other+"/") {
		t.Errorf("page: %s %q", r, r.Header.Get("Location"))
	}
	c := "/agents/?c=" + url.QueryEscape("agent:"+w.other+":tab-1")
	if r := w.owner.Do("GET", c, nil, navigate...); r.Code != 302 || r.Header.Get("Location") != "/m/"+w.other+"/?c="+url.QueryEscape("agent:"+w.other+":tab-1") {
		t.Errorf("chat: %s %q", r, r.Header.Get("Location"))
	}
	if r := w.owner.Do("GET", "/agents/designly/p1?comment=c1", nil, "Accept", "application/json"); r.Code != 302 && r.Code != 404 {
		t.Errorf("design: %s", r)
	}
	if r := w.owner.Do("GET", "/agents/api/platform/bootstrap", nil); r.Code != 404 {
		t.Errorf("bootstrap: %s", r)
	}
	if r := w.owner.Do("GET", "/agents/api/v2/machines", nil); r.Code != 404 {
		t.Errorf("machines: %s", r)
	}
}

func TestWorkspaceServesTheRuntimePageWithTheHomeMachinesSettings(t *testing.T) {
	w := setupWorkspace(t, fleetOn)
	for _, p := range []string{"/agents/", "/agents/chats/42?machine=" + w.other} {
		r := w.owner.Do("GET", p, nil, navigate...)
		if r.Code != 200 || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %s", p, r)
		}
		body := string(r.Body)
		for _, want := range []string{`<base href="/agents/" />`, `<meta name="api-base" content="/agents" />`,
			`<meta name="platform-api" content="/api/` + strings.ToLower(w.homeName) + `" />`, `<title>` + w.homeName + `</title>`, `&#34;chats&#34;:true`,
			`&#34;hubUrl&#34;:&#34;` + w.s.URL + `&#34;`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: no %s in %s", p, want, body)
			}
		}
		for _, bad := range []string{"elsewhere.example.com", "injected", "/evil", "/api/evil"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: the machine's own %s is in the page", p, bad)
			}
		}
		if got := r.Header.Get("X-Frame-Options"); got != "SAMEORIGIN" {
			t.Errorf("%s: X-Frame-Options %q", p, got)
		}
	}
	if r := w.owner.Do("GET", "/agents/assets/app.js", nil); r.Code != 200 || !strings.Contains(r.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("asset: %s %q", r, r.Header.Get("Cache-Control"))
	}
	if r := w.owner.Do("GET", "/agents/sw.js", nil); r.Code != 200 || r.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("service worker: %s", r)
	}
	if r := w.owner.Do("GET", "/agents/nothing.js", nil); r.Code != 404 {
		t.Errorf("a file that is not there: %s", r)
	}
	if r := w.owner.Do("GET", "/agents", nil); r.Code != 302 || r.Header.Get("Location") != "/agents/" {
		t.Errorf("no slash: %s", r)
	}
}

func TestWorkspaceFilesAreSentGzipped(t *testing.T) {
	script := strings.Repeat("export const answer = 42; // padding padding padding\n", 200)
	w := setupWorkspace(t, fleetOn, hubtest.WithOptions(func(o *api.Options) {
		o.Workspace = fstest.MapFS{
			"index.html":         {Data: []byte(workspaceIndex + strings.Repeat("<!-- padding -->", 200))},
			"assets/app-1a2b.js": {Data: []byte(script)},
		}
	}))
	// An Accept-Encoding the test sets itself is not undone by the HTTP client.
	plain := w.owner.Do("GET", "/agents/assets/app-1a2b.js", nil, "Accept-Encoding", "identity")
	if plain.Code != 200 || plain.Header.Get("Content-Encoding") != "" || string(plain.Body) != script {
		t.Fatalf("plain: %d %q, %d bytes", plain.Code, plain.Header.Get("Content-Encoding"), len(plain.Body))
	}
	zipped := w.owner.Do("GET", "/agents/assets/app-1a2b.js", nil, "Accept-Encoding", "gzip, br")
	if zipped.Code != 200 || zipped.Header.Get("Content-Encoding") != "gzip" || len(zipped.Body)*3 > len(script) {
		t.Fatalf("gzip: %d %q, %d bytes of %d", zipped.Code, zipped.Header.Get("Content-Encoding"), len(zipped.Body), len(script))
	}
	for _, r := range []hubtest.Resp{plain, zipped} {
		if r.Header.Get("Vary") != "Accept-Encoding" || !strings.Contains(r.Header.Get("Cache-Control"), "immutable") ||
			r.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("headers: %v", r.Header)
		}
	}
	if plain.Header.Get("ETag") == zipped.Header.Get("ETag") {
		t.Errorf("one tag for both copies: %q", plain.Header.Get("ETag"))
	}
	if r := w.owner.Do("GET", "/agents/assets/app-1a2b.js", nil, "Accept-Encoding", "gzip", "Range", "bytes=0-9"); r.Code != 206 || r.Header.Get("Content-Encoding") != "" || string(r.Body) != script[:10] {
		t.Errorf("range: %d %q %q", r.Code, r.Header.Get("Content-Encoding"), r.Body)
	}
	page := w.owner.Do("GET", "/agents/", nil, append([]string{"Accept-Encoding", "gzip"}, navigate...)...)
	if page.Code != 200 || page.Header.Get("Content-Encoding") != "gzip" || page.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("page: %d %v", page.Code, page.Header)
	}
	// Hashed build assets under /agents/assets/ are served without requiring a live session.
	if r := w.s.Browser().Do("GET", "/agents/assets/app-1a2b.js", nil); r.Code != 200 || string(r.Body) != script {
		t.Errorf("unauthenticated asset: %d", r.Code)
	}
}

func TestWorkspaceAPIGoesToTheNamedMachineOrTheHomeOne(t *testing.T) {
	w := setupWorkspace(t, fleetOn)
	if r := w.owner.Do("GET", "/agents/api/platform/bootstrap", nil); r.Code != 200 || string(r.Body) != w.homeName+" /agents/api/platform/bootstrap" {
		t.Errorf("bootstrap goes home: %s", r)
	}
	if r := w.owner.Do("GET", "/agents/api/platform/bootstrap?machine=local&x=1", nil); r.Code != 200 || string(r.Body) != w.homeName+" /agents/api/platform/bootstrap?x=1" {
		t.Errorf("machine=local goes home: %s", r)
	}
	r := w.owner.Do("GET", "/agents/api/platform/design/engine?machine="+w.other, nil)
	if r.Code != 200 || string(r.Body) != w.otherName+" /agents/api/platform/design/engine" {
		t.Errorf("a named machine: %s", r)
	}
	var list fleetItems
	if r := w.owner.Do("GET", "/agents/api/v2/machines", nil); r.Code != 200 {
		t.Fatalf("v2 machines: %s", r)
	} else if r.JSON(&list); len(list) != 2 {
		t.Errorf("v2 machines: %+v", list)
	}
	if r := w.owner.Do("GET", "/agents/api/v2/ping?machine="+w.other, nil); r.Code != 200 || string(r.Body) != w.otherName+" /api/v2/ping" {
		t.Errorf("v2 on a machine: %s", r)
	}
	if r := w.owner.Do("GET", "/agents/api/platform/bootstrap?machine=m_nothing", nil); r.Code != 404 {
		t.Errorf("a machine that is not there: %s", r)
	}
	if r := w.owner.Do("GET", "/agents/api/platform/bootstrap", nil, "Sec-Fetch-Site", "cross-site"); r.Code != 403 || r.Err() != "cross_site" {
		t.Errorf("cross-site: %s", r)
	}
}

// The page calls every machine with the home machine's prefix; another machine gets the call under its own.
func TestWorkspaceAPIUsesTheMachinesOwnPlatformPrefix(t *testing.T) {
	w := setupWorkspace(t, fleetOn)
	if r := w.owner.Do("GET", "/agents/", nil, navigate...); r.Code != 200 {
		t.Fatalf("the page: %s", r)
	}
	home, other := "/api/"+strings.ToLower(w.homeName), "/api/"+strings.ToLower(w.otherName)
	for _, tc := range []struct{ ask, want string }{
		{"/agents" + home + "/notices?machine=" + w.other + "&rev=1", w.otherName + " /agents" + other + "/notices?rev=1"},
		{"/agents" + home + "/notices", w.homeName + " /agents" + home + "/notices"},
		{"/agents" + other + "/notices?machine=" + w.other, w.otherName + " /agents" + other + "/notices"},
		{"/agents/api/platform/notices?machine=" + w.other, w.otherName + " /agents/api/platform/notices"},
		{"/agents/api/status?machine=" + w.other, w.otherName + " /agents/api/status"},
	} {
		if r := w.owner.Do("GET", tc.ask, nil); r.Code != 200 || string(r.Body) != tc.want {
			t.Errorf("%s: want %q, got %s", tc.ask, tc.want, r)
		}
	}
}

func TestWorkspaceAsksAStrangerToSignIn(t *testing.T) {
	w := setupWorkspace(t, fleetOn)
	anon := w.s.Browser()
	if r := anon.Do("GET", "/agents/chats", nil, navigate...); r.Code != 302 || r.Header.Get("Location") != "/signin?next=%2Fagents%2Fchats" {
		t.Errorf("page: %s %q", r, r.Header.Get("Location"))
	}
	if r := anon.Do("GET", "/agents/api/platform/bootstrap", nil); r.Code != 401 {
		t.Errorf("bootstrap: %s", r)
	}
	stranger := w.s.SignIn("stranger@example.com")
	stranger.NewSpace("Чужая")
	if r := stranger.Do("GET", "/agents/api/platform/bootstrap?machine="+w.home, nil); r.Code != 403 {
		t.Errorf("someone else's machine: %s", r)
	}
	if r := stranger.Do("GET", "/agents/api/platform/bootstrap", nil); r.Code != 404 {
		t.Errorf("no machine of their own: %s", r)
	}
}

// What a machine answers in the workspace runs on the hub's origin, so a machine the hub does not trust is not there,
// in path mode and in subdomain mode alike (where /api/v2 still lists it: the machine runs on an origin of its own).
func TestWorkspaceLeavesOutMachinesTheHubDoesNotTrust(t *testing.T) {
	for _, mode := range []struct {
		name string
		opts []hubtest.Option
	}{{"path", nil}, {"subdomain", []hubtest.Option{hubtest.Env("HUB_RUNTIME_DOMAIN", runtimeDomain)}}} {
		t.Run(mode.name, func(t *testing.T) {
			w := setupWorkspace(t, append([]hubtest.Option{fleetOn}, mode.opts...)...)
			member := w.s.SignIn("member@example.com")
			space, _ := member.NewSpace("Своя")
			theirs := member.Machine(space, pageRuntime("Gamma")).MachineID

			var list fleetItems
			if r := member.Do("GET", "/agents/api/v2/machines", nil); r.Code != 200 {
				t.Fatalf("workspace machines: %s", r)
			} else if r.JSON(&list); len(list) != 0 {
				t.Errorf("an untrusted machine is in the workspace: %+v", list)
			}
			if r := member.Do("GET", "/agents/api/platform/bootstrap?machine="+theirs, nil); r.Code != 403 || r.Err() != "machine_untrusted" {
				t.Errorf("named: %s", r)
			}
			if r := member.Do("GET", "/agents/api/v2/ping?machine="+theirs, nil); r.Code != 403 || r.Err() != "machine_untrusted" {
				t.Errorf("v2: %s", r)
			}
			if r := member.Do("GET", "/agents/api/platform/bootstrap", nil); r.Code != 404 {
				t.Errorf("no home: %s", r)
			}
			if r := member.Do("GET", "/agents/", nil, navigate...); r.Code != 200 || strings.Contains(string(r.Body), "Gamma") {
				t.Errorf("the page takes no settings from an untrusted machine: %s", r)
			}
			list = nil
			r := member.Do("GET", "/api/v2/machines", nil)
			r.JSON(&list)
			if want := map[string]int{"path": 0, "subdomain": 1}[mode.name]; len(list) != want {
				t.Errorf("/api/v2/machines lists %d, want %d: %s", len(list), want, r)
			}
		})
	}
}

// hangingRuntime is pageRuntime whose runtime stops answering while hang is set, its agent keeping the link.
func hangingRuntime(name string, hang *atomic.Bool) http.Handler {
	page := pageRuntime(name)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hang.Load() {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		page.ServeHTTP(w, r)
	})
}

// a home machine whose runtime hangs while its agent keeps the link held every load of /agents/ for the whole
// wait on its settings, and kept answering for the person (me) with nothing. The page waits a moment once, the
// machine is not asked again for a while, and the person's other machine that is on answers for them meanwhile.
func TestWorkspaceDoesNotWaitOnAHomeMachineThatHangs(t *testing.T) {
	s := hubtest.New(t, withWorkspace, fleetOn)
	owner := s.SignIn("owner@example.com")
	first, _ := owner.NewSpace("Команда")
	second, _ := owner.NewSpace("Вторая")
	var hangA, hangB atomic.Bool
	owner.Machine(first, hangingRuntime("Acme", &hangA))
	owner.Machine(second, hangingRuntime("Beta", &hangB))
	hang, otherName := &hangA, "Beta"
	if r := owner.Do("GET", "/agents/api/which", nil); strings.HasPrefix(string(r.Body), "Beta ") {
		hang, otherName = &hangB, "Acme"
	}
	hang.Store(true)
	defer hang.Store(false)

	start := time.Now()
	if r := owner.Do("GET", "/agents/", nil, navigate...); r.Code != 200 {
		t.Fatalf("page: %s", r)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("the first page waited %s on the machine that hangs", took)
	}
	start = time.Now()
	if r := owner.Do("GET", "/agents/", nil, navigate...); r.Code != 200 {
		t.Fatalf("page again: %s", r)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("the machine that hangs was waited on again: %s", took)
	}
	if r := owner.Do("GET", "/agents/api/which", nil); r.Code != 200 || !strings.HasPrefix(string(r.Body), otherName+" ") {
		t.Errorf("the person's own calls go to the machine that answers: %s", r)
	}
}

// The workspace's documents are the hub's own: no machine answers them, and the page may frame what comes back.
func TestWorkspaceDocumentsAreAnsweredByTheHub(t *testing.T) {
	w := setupWorkspace(t, fleetOn, hubtest.Env("HUB_DOCS", "on"))
	r := w.owner.Do("GET", "/agents/api/platform/docs/_status", nil)
	if r.Code != 200 || strings.HasPrefix(string(r.Body), w.homeName+" ") || !strings.Contains(string(r.Body), `"enabled":true`) {
		t.Fatalf("the hub answers the documents' status: %s", r)
	}
	if got := r.Header.Get("X-Frame-Options"); got != "" {
		t.Errorf("a document under the workspace may be framed by it, got X-Frame-Options %q", got)
	}
	if r := w.owner.Do("GET", "/agents/api/platform/docsx", nil); r.Code != 200 || !strings.HasPrefix(string(r.Body), w.homeName+" ") {
		t.Errorf("another path still goes to the machine: %s", r)
	}
}

// The page tells the hub's documents by the hub's own reader, whatever its home machine says of one.
func TestWorkspacePageNamesTheHubsReader(t *testing.T) {
	for name, c := range map[string]struct {
		opts []hubtest.Option
		has  bool
	}{
		"documents": {[]hubtest.Option{fleetOn, hubtest.Env("HUB_DOCS", "on"), hubtest.Env("HUB_ARTIFACTS_URL", "https://docs.example.net"), hubtest.Env("HUB_ARTIFACTS_TOKEN", "a-token-of-the-test")}, true},
		"none":      {[]hubtest.Option{fleetOn}, false},
	} {
		w := setupWorkspace(t, c.opts...)
		r := w.owner.Do("GET", "/agents/", nil, navigate...)
		want := `&#34;readerUrl&#34;:&#34;` + w.s.URL + `/agents/docs/{slug}&#34;`
		if r.Code != 200 || strings.Contains(string(r.Body), want) != c.has {
			t.Errorf("%s: the page's readerUrl: %s", name, r)
		}
	}
}

func TestWorkspaceDocumentsStayWithTheMachineWhenTheHubKeepsNone(t *testing.T) {
	w := setupWorkspace(t, fleetOn)
	if r := w.owner.Do("GET", "/agents/api/platform/docs/_status", nil); r.Code != 200 || !strings.HasPrefix(string(r.Body), w.homeName+" ") {
		t.Errorf("without HUB_DOCS the machine answers: %s", r)
	}
}

// A board shown from the hub's store runs sandboxed on an opaque origin: Chrome asks for its support.js and styles with
// these headers (Sec-Fetch-Site cross-site, no-cors, Referer the hub's origin under the store's strict-origin). They
// must pass the cross-site refusal, or the board draws as raw markup; the same request from another site, or
// one that writes, is still refused.
func TestWorkspaceLetsASandboxedStoreBoardLoadItsFiles(t *testing.T) {
	w := setupWorkspace(t, fleetOn)
	own := w.s.URL + "/"
	file := "/agents/api/platform/design/store/shop/f/support.js?tkv=1"
	sandbox := func(dest, referer string) []string {
		return []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "no-cors", "Sec-Fetch-Dest", dest, "Referer", referer}
	}
	for _, dest := range []string{"script", "style"} {
		if r := w.owner.Do("GET", file, nil, sandbox(dest, own)...); r.Code == 403 {
			t.Errorf("the board's own %s: %s", dest, r)
		}
	}
	// Chrome sends a sandboxed board's requests without any Referer: they come at the board's keyed address, whose key
	// designaccess checks once the person is known.
	keyed := "/agents/api/platform/design/store/shop/k/mz0b1c2.u1.AbC-d_e/f/lib/support.js"
	for _, dest := range []string{"script", "style", "image"} {
		if r := w.owner.Do("GET", keyed, nil, "Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "no-cors", "Sec-Fetch-Dest", dest); r.Code == 403 && r.Err() == "cross_site" {
			t.Errorf("the board's own %s at its keyed address: %s", dest, r)
		}
	}
	// Without a session only a live key of the hub's own signs the request in: a forged one is still unauthenticated.
	anon, err := http.NewRequest("GET", w.s.URL+keyed, nil)
	if err != nil {
		t.Fatal(err)
	}
	anon.Header.Set("Sec-Fetch-Site", "cross-site")
	anon.Header.Set("Sec-Fetch-Dest", "script")
	if res, err := http.DefaultClient.Do(anon); err != nil || res.StatusCode != 401 {
		t.Errorf("a forged key without a session: %v %v", res, err)
	} else {
		res.Body.Close()
	}
	for name, c := range map[string]struct {
		method, path string
		headers      []string
	}{
		"a keyed address that writes": {"POST", keyed, []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Dest", "empty"}},
		"a key of another shape":      {"GET", "/agents/api/platform/design/store/shop/k/x/f/support.js", []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Dest", "script"}},
		"another site's page":         {"GET", file, sandbox("script", "https://evil.example.com/")},
		"no referer":                  {"GET", file, []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Dest", "script"}},
		"a write":                     {"POST", file, sandbox("empty", own)},
		"not a file of the store":     {"GET", "/agents/api/platform/bootstrap", sandbox("script", own)},
		"the store's events":          {"GET", "/agents/api/platform/design/store/shop/events", sandbox("empty", own)},
	} {
		if r := w.owner.Do(c.method, c.path, nil, c.headers...); r.Code != 403 || r.Err() != "cross_site" {
			t.Errorf("%s: %s", name, r)
		}
	}
}

func TestWorkspaceApprovalNotice(t *testing.T) {
	w := setupWorkspace(t, fleetOn, hubtest.Env("HUB_MACHINE_TRUST", "on"))
	owner := w.s.SignIn("member@example.com")
	space, _ := owner.NewSpace("Team")
	guest := w.s.SignIn("guest@example.com")
	owner.Join(space, guest)
	id := owner.Machine(space, pageRuntime("Gamma")).MachineID
	check := func(p *hubtest.Person, want int) {
		t.Helper()
		r := p.Do("GET", "/api/me/machines?approval=1", nil)
		var got struct {
			AwaitingApproval []struct{ ID string }
			Machines         []struct{ ID string }
		}
		r.JSON(&got)
		if r.Code != 200 || len(got.AwaitingApproval) != want || (want == 1 && (got.AwaitingApproval[0].ID != id || len(got.Machines) != 0)) {
			t.Fatalf("approval list: %s", r)
		}
	}
	check(owner, 1)
	check(guest, 0)
	if r := owner.Do("POST", "/api/machines/"+id+"/trust", map[string]string{}); r.Code != 200 {
		t.Fatal(r)
	}
	check(owner, 0)
}

func TestWorkspaceExtensionWithoutHome(t *testing.T) {
	w := setupWorkspace(t, fleetOn, hubtest.Env("HUB_UI_EXTENSIONS", `{"schemaVersion":1,"messages":{"machines.empty":{"title":"Start here"}}}`))
	member := w.s.SignIn("no-home@example.org")
	member.NewSpace("Team")
	for _, body := range []string{string(member.Do("GET", "/agents/", nil, navigate...).Body), string(w.owner.Do("GET", "/agents/", nil, navigate...).Body)} {
		config := html.UnescapeString(body)
		if !strings.Contains(config, `"workspaceAccess":"/api/me/workspace-access"`) || !strings.Contains(config, `"workspaceExtension":{`) || !strings.Contains(config, "Start here") || strings.Contains(config, "injected") {
			t.Errorf("missing hub-owned config: %s", config)
		}
	}
}
