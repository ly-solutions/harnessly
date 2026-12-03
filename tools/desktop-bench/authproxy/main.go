// Command authproxy stands in front of a local runtime for the desktop bench: it adds the session cookie
// a shell would have after sign-in, so each run opens the same signed-in page, and it logs every request with the
// time it came, which tells when the shell's page started talking to the runtime. Not a product binary.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

func main() {
	upstream := flag.String("upstream", "http://127.0.0.1:8022", "the runtime")
	listen := flag.String("listen", "127.0.0.1:8122", "where the shells connect")
	cookieFile := flag.String("cookie", "", "file with name=value of the session cookie")
	logPath := flag.String("log", "requests.log", "one line per request: unix ms, method, path")
	static := flag.String("static", "", "a folder served as is under /bench-page/ (the CEF test page)")
	flag.Parse()
	target, err := url.Parse(*upstream)
	if err != nil {
		log.Fatal(err)
	}
	raw, err := os.ReadFile(*cookieFile)
	if err != nil {
		log.Fatal(err)
	}
	cookie := strings.TrimSpace(string(raw))
	out, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Fatal(err)
	}
	var mu sync.Mutex
	proxy := httputil.NewSingleHostReverseProxy(target)
	direct := proxy.Director
	proxy.Director = func(r *http.Request) {
		host := r.Host
		direct(r)
		r.Host = host // the runtime compares Origin with Host: keep both the proxy's
		r.Header.Set("Cookie", cookie)
	}
	files := http.StripPrefix("/bench-page/", http.FileServer(http.Dir(*static)))
	log.Fatal(http.ListenAndServe(*listen, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *static != "" && strings.HasPrefix(r.URL.Path, "/bench-page/") {
			files.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		fmt.Fprintf(out, "%d %s %s\n", time.Now().UnixMilli(), r.Method, r.URL.RequestURI())
		mu.Unlock()
		proxy.ServeHTTP(w, r)
	})))
}
