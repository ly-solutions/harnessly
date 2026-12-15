package agentbrowser

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// awaitString evaluates a promise in a tab and gives its value as a string.
func awaitString(t *testing.T, i *Instance, id, expr string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	b, err := i.Call(ctx, id, "Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true,
		"returnByValue": true, "userGesture": true})
	must(t, err)
	var r struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
	}
	must(t, json.Unmarshal(b, &r))
	return fmt.Sprint(r.Result.Value)
}

func portOfURL(t *testing.T, raw string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(raw, "http://"))
	must(t, err)
	return port
}

// The agent's Chrome reaches any port of the machine (the deployment's network, not the browser, says what it reaches),
// opens no dangerous scheme, keeps downloads in its profile within the limit, runs niced with a renderer bound, closes
// itself once no runtime is connected, and keeps the session cookies across that.
func TestChromeNetworkDownloadsAndIdle(t *testing.T) {
	chrome, err := FindChrome()
	if err != nil {
		skipWithoutChrome(t, err)
	}
	if testing.Short() {
		t.Skip("drives Chrome")
	}
	reserved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		fmt.Fprint(w, "local service fixture")
	}))
	defer reserved.Close()
	// A port the deployment keeps from the preview (the runtime's own, say) is still reachable for Chrome.
	t.Setenv("RUNTIME_RESERVED_PORTS", portOfURL(t, reserved.URL))
	big := strings.Repeat("x", 64<<10)
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/small":
			w.Header().Set("Content-Disposition", `attachment; filename="small.txt"`)
			fmt.Fprint(w, "small download")
		case "/big":
			w.Header().Set("Content-Disposition", `attachment; filename="big.txt"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(big)))
			fmt.Fprint(w, big)
		default:
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<body>dev fixture</body>`)
		}
	}))
	defer dev.Close()
	data := t.TempDir()
	exe, err := os.Executable()
	must(t, err)
	cfg := Config{DataDir: data, Executable: exe, Chrome: chrome, Mode: "headless", MaxTabs: 4, Nice: 7,
		DownloadLimit: 16 << 10, Idle: 2 * time.Second}
	dir := filepath.Join(data, "agent-browser", "profiles", DefaultProfile)
	t.Cleanup(func() { cleanupHost(t, dir) })
	m := New(cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	i, err := m.Instance(ctx, DefaultProfile)
	if err != nil {
		log, _ := os.ReadFile(filepath.Join(dir, "host.log"))
		t.Fatalf("startup: %v\n%s", err, log)
	}
	tab, err := i.NewTab(ctx, "chat", "agent", dev.URL)
	must(t, err)
	eventually(t, 15*time.Second, func() bool {
		return strings.Contains(string(evaluate(t, i, tab.ID, "document.body ? document.body.innerText : ''")), "dev fixture")
	})
	// A viewer keeps the runtime from closing the idle browser until the last subtest lets it.
	viewer, err := i.Watch(ctx, tab.ID)
	must(t, err)
	go func() {
		for range viewer.Frames() {
		}
	}()

	t.Run("chrome_flags_and_priority", func(t *testing.T) {
		pid := pidAt(t, dir, "chrome")
		cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		if err != nil {
			t.Skip(err)
		}
		for _, want := range []string{"--renderer-process-limit=4"} {
			if !strings.Contains(string(cmdline), want) {
				t.Fatalf("Chrome runs without %s: %q", want, cmdline)
			}
		}
		niceOf := func(pid string) int {
			stat, err := os.ReadFile("/proc/" + pid + "/stat")
			must(t, err)
			fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
			n, err := strconv.Atoi(fields[16])
			must(t, err)
			return n
		}
		if got, want := niceOf(strconv.Itoa(pid)), min(19, niceOf("self")+7); got != want {
			t.Fatalf("Chrome's nice %d, want %d", got, want)
		}
	})

	t.Run("local_services", func(t *testing.T) {
		for _, target := range []string{reserved.URL, "http://localhost:" + portOfURL(t, reserved.URL)} {
			if got := awaitString(t, i, tab.ID, `fetch(`+strconv.Quote(target)+`).then(r => r.text())`); got != "local service fixture" {
				t.Fatalf("local service %s: %q", target, got)
			}
		}
		_, err := i.Call(ctx, tab.ID, "Page.navigate", map[string]any{"url": reserved.URL})
		must(t, err)
		eventually(t, 15*time.Second, func() bool {
			return strings.Contains(string(evaluate(t, i, tab.ID, "document.documentElement.innerText")), "local service fixture")
		})
	})

	t.Run("dangerous_schemes", func(t *testing.T) {
		for _, raw := range []string{"file:///etc/hostname", "chrome://version", "data:text/html,<b>x</b>", "javascript:document.title='x'"} {
			if _, err := i.Call(ctx, tab.ID, "Page.navigate", map[string]any{"url": raw}); err == nil {
				t.Fatalf("%s opened", raw)
			}
		}
		// A page cannot get there by itself either.
		_, err := i.Call(ctx, tab.ID, "Page.navigate", map[string]any{"url": dev.URL})
		must(t, err)
		time.Sleep(500 * time.Millisecond)
		evaluate(t, i, tab.ID, "location.href = 'file:///etc/hostname'; 1")
		time.Sleep(time.Second)
		if href := string(evaluate(t, i, tab.ID, "location.href")); strings.Contains(href, "file:") {
			t.Fatalf("page navigated to %s", href)
		}
	})

	t.Run("downloads", func(t *testing.T) {
		downloads := filepath.Join(dir, "downloads")
		click := func(path string) {
			evaluate(t, i, tab.ID, `(() => { const a = document.createElement('a'); a.href = '`+path+`'; a.download = ''; document.body.append(a); a.click(); return 1 })()`)
		}
		click("/small")
		eventually(t, 15*time.Second, func() bool {
			entries, _ := os.ReadDir(downloads)
			for _, e := range entries {
				if b, err := os.ReadFile(filepath.Join(downloads, e.Name())); err == nil && string(b) == "small download" {
					return true
				}
			}
			return false
		})
		click("/big")
		time.Sleep(3 * time.Second)
		entries, _ := os.ReadDir(downloads)
		for _, e := range entries {
			if info, err := e.Info(); err == nil && info.Size() > cfg.DownloadLimit {
				t.Fatalf("a download past the limit was kept: %s (%d bytes)", e.Name(), info.Size())
			}
		}
	})

	t.Run("idle_host_closes_and_keeps_session_cookies", func(t *testing.T) {
		evaluate(t, i, tab.ID, "document.cookie = 'kept=yes; path=/'; 1")
		viewer.Close()
		m.Close()
		eventually(t, 20*time.Second, func() bool { return !m.ProfileRunning(DefaultProfile) })
		if _, err := os.Stat(filepath.Join(dir, "session-cookies.json")); err != nil {
			t.Fatalf("session cookies not kept: %v", err)
		}
		again := New(cfg)
		defer again.Close()
		i, err := again.Instance(ctx, DefaultProfile)
		must(t, err)
		next, err := i.NewTab(ctx, "chat", "agent", dev.URL)
		must(t, err)
		eventually(t, 15*time.Second, func() bool {
			return strings.Contains(string(evaluate(t, i, next.ID, "document.cookie")), "kept=yes")
		})
		if again.staleHost(ctx, DefaultProfile) {
			t.Fatal("a host of this build answers as stale")
		}
	})
}

// A proxy can resolve names unavailable on the browser host and serve every request of a page.
func TestChromeConfiguredProxy(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Hostname() != "only-proxy-resolves.invalid" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/resource" {
			fmt.Fprint(w, "proxied resource")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<body>proxied page</body>`)
	}))
	defer proxy.Close()
	t.Setenv("RUNTIME_BROWSER_CHROME_ARGS", os.Getenv("RUNTIME_BROWSER_CHROME_ARGS")+" --proxy-server="+proxy.URL)
	m, _ := lifecycleChrome(t, "headless")
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	i, err := m.Instance(ctx, DefaultProfile)
	must(t, err)
	tab, err := i.NewTab(ctx, "chat", "agent", "http://only-proxy-resolves.invalid/")
	must(t, err)
	eventually(t, 15*time.Second, func() bool {
		return strings.Contains(string(evaluate(t, i, tab.ID, "document.body ? document.body.innerText : ''")), "proxied page")
	})
	if got := awaitString(t, i, tab.ID, `fetch('/resource').then(r => r.text())`); got != "proxied resource" {
		t.Fatalf("page resource through proxy: %q", got)
	}
}
