package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
)

// The recipient opens the signed Store board in an opaque iframe. Only rendering both
// imported JSX components can produce the nested button reported by the board.
func TestRecipientRendersSharedStoreBoard(t *testing.T) {
	chrome := os.Getenv("RUNTIME_DESIGN_CHROME")
	if chrome == "" {
		if os.Getenv("HARNESSLY_REQUIRE_CHROME") == "" {
			t.Skip("set RUNTIME_DESIGN_CHROME to the installed browser")
		}
		var err error
		chrome, err = exec.LookPath("google-chrome")
		if err != nil {
			t.Fatalf("CI requires Chrome: %v", err)
		}
	}
	s := hubtest.New(t, hubtest.Env("HUB_STORE", "on"), hubtest.Env("HUB_ORGS", "on"),
		hubtest.Env("HUB_ACCESS_ENFORCE", "on"), hubtest.Env("HUB_FEATURES_FORCE", "runtime.fleet"),
		hubtest.WithOptions(func(o *api.Options) { o.Workspace = fstest.MapFS{"index.html": {Data: []byte("workspace")}} }))
	owner, recipient := s.SignIn("owner@example.com"), s.SignIn("viewer@example.com")
	space, _ := owner.NewSpace("Studio")
	owner.Join(space, recipient)
	machine, _ := designMachine(t, s, owner, space)
	designMachine(t, s, owner, space) // The workspace can select this machine for the recipient.
	private := map[string]any{"access": []map[string]string{{"kind": "user", "id": owner.ID}}}
	if r := owner.Do("PATCH", "/api/machines/"+machine.MachineID, private); r.Code != http.StatusOK {
		t.Fatalf("limit author machine: %d", r.Code)
	}
	created(machine, "shop", owner.Email)
	s.Eventually("owner recorded", func() bool {
		role, ok := snapshotFor(machine, owner.Email, "shop")
		return ok && role == "owner"
	})

	engine, err := os.ReadFile("../../design/ownengine/support.js")
	if err != nil {
		t.Fatal(err)
	}
	pinned := putStore(t, s, space, "shop", map[string]string{
		"artifact.json":      `{"title":"Shared board"}`,
		"project/support.js": string(engine),
		"project/Main.dc.html": `<!doctype html><html><head><script src="support.js"></script></head><body>
<x-dc><x-import from="components/Panel.jsx" component-from-global-scope="Panel">
  <x-import from="components/Action.jsx" component-from-global-scope="Action"></x-import>
</x-import></x-dc>
<script>
new MutationObserver(() => {
  const button = document.querySelector('#dc-root section[data-panel] button');
  if (button && button.getBoundingClientRect().width) parent.postMessage({renderedButton: button.textContent}, '*');
}).observe(document.body, {subtree: true, childList: true});
</script></body></html>`,
		"project/components/Panel.jsx":  `window.Panel = ({children}) => <section data-panel="true">{children}</section>`,
		"project/components/Action.jsx": `window.Action = () => <button>Choose a delivery time</button>`,
	})
	head := putStore(t, s, space, "shop", map[string]string{
		"project/components/Action.jsx": `window.Action = () => <button>Choose the next delivery time</button>`,
	})
	if head <= pinned {
		t.Fatalf("head %d did not advance beyond revision %d", head, pinned)
	}
	base := "/m/" + machine.MachineID + "/api/platform"
	access := base + "/access/design/shop"
	if r := owner.Do("PUT", access+"/team", map[string]any{"role": nil}); r.Code != http.StatusOK {
		t.Fatalf("close team access: HTTP %d", r.Code)
	}
	if r := owner.Do("PUT", access+"/grants/user/"+recipient.Email, map[string]any{"role": "view"}); r.Code != http.StatusOK {
		t.Fatalf("grant recipient view: HTTP %d", r.Code)
	}
	machine.Close()
	s.Eventually("author offline", func() bool { return s.Hub.Registry.Get(machine.MachineID) == nil })

	// Bootstrap only the recipient's normal local login and the parent frame. The Hub
	// serves /head, the signed board, its compiler, React and the component files.
	hubURL, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	cookies := recipient.Client.Jar.Cookies(hubURL)
	type report struct {
		First, Again []string
		Error        string
	}
	rendered := make(chan report, 1)
	var files = map[string]*atomic.Int32{}
	for _, name := range []string{"support.js", "react@18.3.1.js", "react-dom@18.3.1.js", "Panel.jsx", "Action.jsx"} {
		files[name] = new(atomic.Int32)
	}
	parent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rendered":
			var result report
			if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&result) != nil {
				http.Error(w, "bad render report", http.StatusBadRequest)
				return
			}
			select {
			case rendered <- result:
			default:
			}
			w.WriteHeader(http.StatusNoContent)
			return
		case "/":
		default:
			parts := strings.Split(r.URL.Path, "/")
			if count := files[parts[len(parts)-1]]; count != nil {
				count.Add(1)
			}
			s.Server.Config.Handler.ServeHTTP(w, r)
			return
		}
		for _, cookie := range cookies {
			http.SetCookie(w, cookie)
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><body><script>
const report = data => fetch('/rendered', {method: 'POST', body: JSON.stringify(data)});
function openBoard(address) {
  return new Promise(resolve => {
    const frame = document.createElement('iframe');
    frame.setAttribute('sandbox', 'allow-scripts');
    const onMessage = e => {
      if (e.source !== frame.contentWindow || e.origin !== 'null' || typeof e.data?.renderedButton !== 'string') return;
      window.removeEventListener('message', onMessage);
      frame.remove();
      resolve(e.data.renderedButton);
    };
    window.addEventListener('message', onMessage);
    frame.src = address;
    document.body.append(frame);
  });
}
const base = %q;
fetch(base + '/head').then(async response => {
  if (!response.ok) throw new Error('recipient head: ' + response.status);
  const {key, version} = await response.json();
  if (!key || version !== %d) throw new Error('missing recipient key or wrong head');
  const signed = base + '/k/' + encodeURIComponent(key);
  const addresses = [signed + '/f/Main.dc.html', signed + '/v/%d/f/Main.dc.html'];
  const first = await Promise.all(addresses.map(openBoard));
  const again = await Promise.all(addresses.map(openBoard));
  return report({first, again});
}).catch(e => report({error: e.message}));
</script>`, "/agents/api/platform/design/store/shop", head, pinned)
	}))
	defer parent.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	args := []string{"--headless=new", "--no-first-run", "--disable-background-networking", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1, EXCLUDE localhost", "--user-data-dir=" + t.TempDir()}
	args = append(args, strings.Fields(os.Getenv("RUNTIME_DESIGN_CHROME_ARGS"))...)
	cmd := exec.CommandContext(ctx, chrome, append(args, parent.URL)...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	var runErr error
	go func() { runErr = cmd.Wait(); close(exited) }()
	defer func() { cancel(); <-exited }()
	select {
	case got := <-rendered:
		want := []string{"Choose the next delivery time", "Choose a delivery time"}
		if got.Error != "" || !slices.Equal(got.First, want) || !slices.Equal(got.Again, want) {
			t.Fatalf("recipient's live and pinned boards: first %q, reopened %q, error %q", got.First, got.Again, got.Error)
		}
		t.Logf("HTTP reads of support.js across four board opens: %d", files["support.js"].Load())
	case <-exited:
		t.Fatalf("Chrome exited before the boards finished rendering: %v", runErr)
	case <-ctx.Done():
		for name, count := range files {
			t.Logf("HTTP reads of %s: %d", name, count.Load())
		}
		t.Fatal("no render report from shared boards")
	}
}
