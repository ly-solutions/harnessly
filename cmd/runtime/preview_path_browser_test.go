//go:build linux

package main

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The preview by path in a real browser (GitHub #44 and #45): the bridge takes the prefix off the document's URL for
// the page's router, and the page still gets its relative styles and scripts, the ones a loader writes with
// document.write, and those it adds after pushState on a nested route. What is checked is what the browser made of
// them (computed styles, scripts that ran), not that the files answered 200.
//
// It needs Chrome and the bridge as the page's build makes it (cd web && vite build --config vite.bridge.config.ts,
// or HL_PREVIEW_BRIDGE_JS naming the file).
func TestPreviewByPathInBrowser(t *testing.T) {
	chrome := ""
	for _, name := range []string{os.Getenv("HL_CHROME"), "google-chrome", "chromium", "chromium-browser"} {
		if found, err := exec.LookPath(name); name != "" && err == nil {
			chrome = found
			break
		}
	}
	if chrome == "" {
		t.Skip("no Chrome")
	}
	bridge := os.Getenv("HL_PREVIEW_BRIDGE_JS")
	if bridge == "" {
		bridge, _ = filepath.Abs("../../web/dist/preview-bridge.js")
	}
	if _, err := os.Stat(bridge); err != nil {
		t.Skip("no built bridge: cd web && vite build --config vite.bridge.config.ts")
	}

	var mu sync.Mutex
	asked := map[string]bool{}
	revision := 0
	var docHeads, styleHeads, logoGets, docGets int
	file := func(w http.ResponseWriter, kind, body string) {
		w.Header().Set("Content-Type", kind)
		_, _ = io.WriteString(w, body)
	}
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked[r.URL.Path] = true
		mu.Unlock()
		switch p := r.URL.Path; {
		case p == "/live/" || p == "/live.css":
			mu.Lock()
			defer mu.Unlock()
			if p == "/live/" {
				if r.Method == http.MethodHead {
					docHeads++
				} else {
					docGets++
				}
				n := "1"
				if docHeads >= 2 {
					n = "2"
				}
				w.Header().Set("ETag", `"doc-`+n+`"`)
				file(w, "text/html", `<!doctype html><link rel="stylesheet" href="/live.css"><img src="/cached.svg"><pre id="out"></pre>
<script>setInterval(()=>document.querySelector("pre").textContent=JSON.stringify({rev:`+n+`,color:getComputedStyle(document.body).color}),100)</script>`)
				return
			}
			if r.Method == http.MethodHead {
				styleHeads++
			}
			color := "red"
			if styleHeads >= 4 {
				color = "green"
			}
			w.Header().Set("ETag", `"`+color+`"`)
			w.Header().Set("Cache-Control", "max-age=3600")
			file(w, "text/css", "body {color:"+color+"}")
		case p == "/cached.svg":
			mu.Lock()
			logoGets++
			mu.Unlock()
			w.Header().Set("Cache-Control", "max-age=3600, immutable")
			file(w, "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>`)
		case p == "/docs/library/guide/":
			mu.Lock()
			revision++
			n := revision
			mu.Unlock()
			w.Header().Set("Cache-Control", "public, max-age=3600")
			rev := strconv.Itoa(n)
			file(w, "text/html", `<!doctype html><head><link rel="stylesheet" href="/guide.css">
<style>body { background-color: rgb(4,5,`+rev+`) }</style>
<meta http-equiv="Content-Security-Policy" content="style-src 'none'">
<style>body { color: red }</style></head><body><img id="logo" src="/guide.svg"><img src="/missing-logo.png">
<a href="/docs/library/guide/">reload</a><pre id="out"></pre><script>onload = () => {
  const box = getComputedStyle(document.body);
  const rev = `+rev+`, width = document.getElementById("logo").naturalWidth;
  if (rev === 1 && width === 1 && box.color === "rgb(1, 2, 1)" && box.backgroundColor === "rgb(4, 5, 1)") {
    document.querySelector("a").click();
    return;
  }
  document.getElementById("out").textContent = JSON.stringify({rev, width, color: box.color, bg: box.backgroundColor});
}</script></body>`)
		case p == "/guide.css" || p == "/guide.svg":
			mu.Lock()
			rev := strconv.Itoa(revision)
			mu.Unlock()
			w.Header().Set("Cache-Control", "public, max-age=3600")
			// Regeneration within one second, like a static server with only Last-Modified.
			mod := time.Unix(1700000000, 0)
			if p == "/guide.css" {
				http.ServeContent(w, r, p, mod, strings.NewReader("body { color: rgb(1,2,"+rev+") }"))
			} else {
				http.ServeContent(w, r, p, mod, strings.NewReader(`<svg xmlns="http://www.w3.org/2000/svg" width="`+rev+`" height="1"/>`))
			}
		case p == "/demo/modules/entry.js":
			file(w, "text/javascript", `export {label} from './value.js'`)
		case p == "/demo/modules/value.js":
			file(w, "text/javascript", `export const label = 'rendered'`)
		case p == "/modules/maps/index.html":
			file(w, "text/html", `<!doctype html><script type="importmap">{"imports":{"ui":"../../demo/modules/entry.js"}}</script>
              <pre id="out"></pre><script type="module">const name="ui";const {label}=await import(name);
              document.querySelector('#out').textContent=JSON.stringify({label});</script>`)
		case p == "/modules/nested/frame.html":
			file(w, "text/html", `<!doctype html><base target="_parent"><pre id="out"></pre><script type="module">
              import {label} from '../../demo/modules/entry.js?build=2';
              const chunk = '../../demo/modules/value.js';
              const lazy = await import(chunk);
              document.querySelector('#out').textContent = JSON.stringify({label, lazy: lazy.label});
            </script>`)
		case p == "/demo/style.css":
			file(w, "text/css", `#box{color:rgb(1, 2, 3)} #pic{width:auto}`)
		case p == "/demo/app.js":
			file(w, "text/javascript", `window.appPath = location.pathname;`)
		case p == "/demo/loader.js":
			// As Designly's support loader: its dependencies by document.write, while the page is parsed.
			file(w, "text/javascript", `(function () {
  var own = document.currentScript.src, prefix = new URL(own).pathname.replace(/\/demo\/loader\.js$/, '');
  document.write('<script src="/vendor/dep.js"><\/script>', '<link rel=stylesheet href=/vendor/dep.css>');
  document.writeln("<script src='" + prefix + "/vendor/pre.js'><\/script><script src=lib/near.js><\/script>");
  document.write('<img id="ext" src="https://cdn.example.invalid/x.png" hidden><a id="frag" href="#top">top</a>');
})();`)
		case p == "/vendor/dep.js":
			file(w, "text/javascript", `window.depRan = (window.depRan || 0) + 1;`)
		case p == "/vendor/dep.css":
			file(w, "text/css", `#box{background-color:rgb(4, 5, 6)}`)
		case p == "/vendor/pre.js":
			file(w, "text/javascript", `window.preRan = true;`)
		case strings.HasSuffix(p, "/lib/near.js"):
			file(w, "text/javascript", `window.nearRan = true;`)
		case p == "/demo/users/7/nested.js":
			file(w, "text/javascript", `window.nestedRan = location.pathname;`)
		case p == "/demo/img/dot.svg":
			file(w, "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg" width="3" height="2"></svg>`)
		case p == "/site/based.css":
			file(w, "text/css", `#box{color:rgb(7, 8, 9)}`)
		case p == "/based/index.html":
			file(w, "text/html", `<!doctype html><html><head><base href="/site/"><link rel="stylesheet" href="based.css"></head>`+
				`<body><div id="box">x</div><pre id="out"></pre><script>addEventListener("load", function () {`+
				`document.getElementById("out").textContent = JSON.stringify({color: getComputedStyle(document.getElementById("box")).color,`+
				`path: location.pathname});});</script></body></html>`)
		case strings.HasPrefix(p, "/demo/"):
			// The page, at /demo/index.html and at the nested route /demo/users/7 (a router's).
			file(w, "text/html", `<!doctype html><html><head><link rel="stylesheet" href="`+demoRef(p, "style.css")+`">`+
				`<script src="`+demoRef(p, "app.js")+`"></script><script src="`+demoRef(p, "loader.js")+`"></script>`+
				`</head><body><div id="box">x</div><img id="pic" src="`+demoRef(p, "img/dot.svg")+`"><pre id="out"></pre>`+
				`<script>addEventListener("load", function () {
  var attr = function (id, name) { var el = document.getElementById(id); return el ? el.getAttribute(name) : ""; };
  var box = getComputedStyle(document.getElementById("box")), loaded = location.pathname;
  history.pushState({}, "", "/demo/users/7/edit");
  var pushed = location.pathname;
  history.replaceState({}, "", "/demo/users/7/edit?tab=2");
  var s = document.createElement("script");
  s.src = "nested.js";
  s.onload = s.onerror = function () {
    document.getElementById("out").textContent = JSON.stringify({color: box.color, background: box.backgroundColor,
      picWidth: document.getElementById("pic").naturalWidth, appPath: window.appPath, dep: window.depRan || 0,
      pre: !!window.preRan, near: !!window.nearRan, nested: window.nestedRan || "", loaded: loaded, pushed: pushed,
      replaced: location.pathname + location.search, ext: attr("ext", "src"), frag: attr("frag", "href")});
  };
  document.head.appendChild(s);
});</script></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer dev.Close()
	devPort := portOf(strings.TrimPrefix(dev.URL, "http://"))

	base, session, client := startPathRuntime(t, bridge)
	previous := ""
	open := func(at string) (string, string) {
		t.Helper()
		req, _ := http.NewRequest("POST", base+"/api/preview/open",
			strings.NewReader(`{"target":{"kind":"port","port":`+strconv.Itoa(devPort)+`},"slot":1,"previousPathOrigin":"`+previous+`","path":"`+at+`"}`))
		req.Header.Set("Cookie", session)
		req.Header.Set("Origin", base)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var o struct {
			Origin   string `json:"origin"`
			EnterURL string `json:"enterUrl"`
		}
		raw, _ := io.ReadAll(res.Body)
		if err := json.Unmarshal(raw, &o); err != nil || o.EnterURL == "" {
			t.Fatalf("open %s: %d %s", at, res.StatusCode, raw)
		}
		return o.EnterURL, strings.TrimPrefix(o.Origin, base)
	}

	for _, at := range []string{"/demo/index.html", "/demo/users/7"} {
		enter, prefix := open(at)
		var got struct {
			Color, Background, AppPath, Nested, Loaded, Pushed, Replaced, Ext, Frag string
			PicWidth, Dep                                                           int
			Pre, Near                                                               bool
		}
		readResult(t, runChrome(t, chrome, enter), &got)
		want := struct{ color, background string }{"rgb(1, 2, 3)", "rgb(4, 5, 6)"}
		switch {
		case got.Color != want.color:
			t.Errorf("%s: the relative style did not apply: %+v", at, got)
		case got.Background != want.background || got.Dep != 1 || !got.Pre || !got.Near:
			t.Errorf("%s: what document.write loaded did not run once each: %+v", at, got)
		case got.PicWidth != 3:
			t.Errorf("%s: the relative picture: %+v", at, got)
		case got.AppPath != at || got.Loaded != at:
			t.Errorf("%s: the page sees its path with the prefix: %+v", at, got)
		case got.Pushed != "/demo/users/7/edit" || got.Replaced != "/demo/users/7/edit?tab=2" || got.Nested != "/demo/users/7/edit":
			t.Errorf("%s: pushState, replaceState and a relative script after them: %+v", at, got)
		case got.Ext != "https://cdn.example.invalid/x.png" || got.Frag != "#top":
			t.Errorf("%s: an external address or a fragment was rewritten: %+v", at, got)
		}
		if strings.Contains(prefix, "/demo") || !strings.HasPrefix(prefix, "/agents/__pv/1-") {
			t.Fatalf("prefix: %s", prefix)
		}
	}

	// Revisit the same keyed URL in one browser cache, then reopen in a fresh slot.
	for _, rev := range []int{2, 3} {
		address, prefix := open("/docs/library/guide/")
		var guide struct {
			Rev, Width int
			Color, Bg  string
		}
		readResult(t, runChrome(t, chrome, address), &guide)
		n := strconv.Itoa(rev)
		if guide.Rev != rev || guide.Width != rev || guide.Color != "rgb(1, 2, "+n+")" || guide.Bg != "rgb(4, 5, "+n+")" {
			t.Fatalf("guide revision %d: %+v", rev, guide)
		}
		req, _ := http.NewRequest("GET", base+"/api/platform/preview/devtools?slot="+base+prefix, nil)
		req.Header.Set("Cookie", session)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var snapshot struct{ Console []struct{ Text string } }
		err = json.NewDecoder(res.Body).Decode(&snapshot)
		res.Body.Close()
		var logs string
		for _, line := range snapshot.Console {
			logs += line.Text + "\n"
		}
		if err != nil || !strings.Contains(logs, "Failed to load img: http://localhost:"+strconv.Itoa(devPort)+"/missing-logo.png") ||
			!strings.Contains(logs, "Blocked by CSP style-src") || strings.Contains(logs, prefix) {
			t.Fatalf("guide diagnostics: %d %v %q", res.StatusCode, err, logs)
		}
	}

	// The static server edits HTML, then only CSS. The page itself never navigates.
	live, prefix := open("/live/")
	previous = base + prefix
	reopened, _ := open("/live/")
	previous = ""
	if reopened != live {
		t.Fatal("opening the same port lost its path slot")
	}
	var result struct {
		Rev   int
		Color string
	}
	readResult(t, runChrome(t, chrome, live), &result)
	mu.Lock()
	heads, styles, logos, pages := docHeads, styleHeads, logoGets, docGets
	mu.Unlock()
	if result.Rev != 2 || result.Color != "rgb(0, 128, 0)" || logos != 1 || pages != 2 {
		t.Fatalf("live edits: %+v, document checks %d, style checks %d, logo GETs %d, HTML GETs %d", result, heads, styles, logos, pages)
	}

	moduleURL, _ := open("/modules/nested/frame.html")
	var modules struct{ Label, Lazy string }
	readResult(t, runChrome(t, chrome, moduleURL), &modules)
	if modules.Label != "rendered" || modules.Lazy != "rendered" {
		t.Fatalf("forwarded module graph failed to render: %+v", modules)
	}

	mapURL, _ := open("/modules/maps/index.html")
	var mapped struct{ Label string }
	readResult(t, runChrome(t, chrome, mapURL), &mapped)
	if mapped.Label != "rendered" {
		t.Fatalf("authored import map failed to render: %+v", mapped)
	}

	// A page with a <base href> of its own resolves against it, under the prefix.
	enter, _ := open("/based/index.html")
	var based struct{ Color, Path string }
	readResult(t, runChrome(t, chrome, enter), &based)
	if based.Color != "rgb(7, 8, 9)" || based.Path != "/based/index.html" {
		t.Errorf("explicit base: %+v", based)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, p := range []string{"/demo/style.css", "/vendor/dep.js", "/vendor/dep.css", "/vendor/pre.js", "/demo/lib/near.js",
		"/demo/users/lib/near.js", "/demo/users/7/nested.js", "/site/based.css"} {
		if !asked[p] {
			t.Errorf("the dev server never got %s through the slot: %v", p, asked)
		}
	}
}

// demoRef is how a page of /demo/ names one of its files relatively: `./style.css` from /demo/index.html,
// `../../demo/style.css` from the nested route /demo/users/7.
func demoRef(page, file string) string {
	dir := path.Dir(page)
	if dir == "/demo" {
		return "./" + file
	}
	return strings.Repeat("../", strings.Count(dir, "/")) + "demo/" + file
}

// runChrome loads the page in a headless Chrome until it settles and gives its DOM.
func runChrome(t *testing.T, chrome, address string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nice", chrome, "--headless=new", "--disable-gpu", "--no-sandbox", "--no-first-run",
		"--no-default-browser-check", "--disable-extensions", "--user-data-dir="+t.TempDir(), "--virtual-time-budget=15000",
		"--dump-dom", address)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		t.Fatalf("chrome: %v", err)
	}
	return string(out)
}

var outRe = regexp.MustCompile(`(?s)<pre id="out">(.*?)</pre>`)

func readResult(t *testing.T, dom string, into any) {
	t.Helper()
	m := outRe.FindStringSubmatch(dom)
	if m == nil || m[1] == "" {
		t.Fatalf("the page did not finish: %s", tail(dom, 3000))
	}
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), into); err != nil {
		t.Fatalf("result: %v %s", err, m[1])
	}
}
