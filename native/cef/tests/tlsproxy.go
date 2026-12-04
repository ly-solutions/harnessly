// The macOS journey puts a disposable TLS terminator in front of its test hub
// so the app and background Agent exercise their production certificate checks.
package main

import (
	"flag"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC | log.Lmicroseconds)
	listen := flag.String("listen", "", "TLS listener")
	target := flag.String("target", "", "HTTP hub URL")
	cert := flag.String("cert", "", "server certificate")
	key := flag.String("key", "", "server key")
	flag.Parse()

	upstream, err := url.Parse(*target)
	if err != nil {
		log.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(upstream)
		r.Out.Host = r.In.Host
		r.SetXForwarded()
	}}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/harnessly", "/api/auth/desktop/authorize", "/api/auth/desktop/exchange", "/api/me", "/", "/agents/":
			log.Printf("%s %s", r.Method, r.URL.Path)
		}
		proxy.ServeHTTP(w, r)
	})
	server := &http.Server{Addr: *listen, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServeTLS(*cert, *key))
}
