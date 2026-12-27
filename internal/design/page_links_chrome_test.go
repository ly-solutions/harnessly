package design

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBoardLocalLinksInChrome(t *testing.T) {
	if testing.Short() {
		t.Skip("drives a browser")
	}
	l := New(Config{LibraryDir: t.TempDir(), Texts: Texts{Tag: "test-design", CLI: "acme", PagesGlobal: "AcmePages", ArgsGlobal: "__ACME_ARGS"}})
	defer l.StopWatching()
	bin := l.findChrome()
	if bin == "" {
		t.Skip("no browser on this machine")
	}
	b, err := l.launchBrowser(bin)
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	tab, err := (&deckShooter{l: l, br: b}).tab()
	if err != nil {
		t.Fatal(err)
	}
	defer tab.close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case scriptPath:
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = io.WriteString(w, l.clientScript())
		case "/event.dc.html":
			_, _ = io.WriteString(w, `<!doctype html><script data-artifact="demo" data-guest="1" src="`+scriptPath+`"></script>
<a href="#" onclick="window.count++"><span>Choose</span></a>
<a href="">Empty</a><a href="#dates">Dates</a><div id="dates"></div>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	if err := tab.navigate(srv.URL + "/event.dc.html?variant=phone"); err != nil {
		t.Fatal(err)
	}
	got, err := tab.eval(`(async () => {
  window.count = 0;
  const start = location.href, size = history.length;
  document.querySelector("span").click();
  document.links[1].click();
  if (location.href !== start || history.length !== size) return "placeholder navigated";
  const change = () => new Promise(resolve => {
    addEventListener("hashchange", () => resolve(location.hash), {once:true});
    setTimeout(() => resolve("timeout"), 1500);
  });
  const forward = change();
  document.links[2].click();
  if (await forward !== "#dates") return "missing fragment";
  const back = change();
  history.back();
  if (await back !== "" || location.href !== start) return "back failed";
  return window.count;
 })()`)
	if err != nil || got != float64(1) {
		t.Fatalf("expected one click and preserved state, got %v, %v", got, err)
	}
}
