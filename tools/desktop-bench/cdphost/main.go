// Command cdphost serves the runtime's own chrome_* tools over MCP for one chat, on a browser it does not own: the CDP
// endpoint of the desktop app's Chromium helper (CEF). It is the stage-0 prototype: the same tool code the
// runtime runs, without the runtime's tmux-based check of which chat calls (that check reads /proc and so works on
// Linux only). Not a product binary.
package main

import (
	"flag"
	"io"
	"log"
	"net/http"
	"os"

	"github.com/ly-solutions/harnessly/internal/agentbrowser"
	browsertools "github.com/ly-solutions/harnessly/internal/agentbrowser/tools"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
)

func main() {
	cdp := flag.String("cdp", "http://127.0.0.1:9222", "the helper's CDP endpoint")
	listen := flag.String("listen", "127.0.0.1:9300", "where to serve MCP")
	data := flag.String("data", os.TempDir(), "data folder for snapshots and recordings")
	flag.Parse()
	m := agentbrowser.New(agentbrowser.Config{DataDir: *data, CDP: *cdp})
	defer m.Close()
	service := &browsertools.Service{Manager: m}
	srv := mcpserver.Server{Name: "desktop-bench", Sets: []mcpserver.Toolset{browsertools.Tools{S: service, Caller: "bench", Cwd: *data}}}
	http.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read", http.StatusBadRequest)
			return
		}
		v, e := jsvalue.Parse(raw)
		if e != nil {
			http.Error(w, "parse", http.StatusBadRequest)
			return
		}
		status, body := srv.Handle(r.Context(), v)
		w.Header().Set("Content-Type", "application/json")
		if status != 0 {
			w.WriteHeader(status)
		}
		_, _ = w.Write(body)
	})
	log.Printf("chrome_* tools on http://%s/mcp over %s", *listen, *cdp)
	log.Fatal(http.ListenAndServe(*listen, nil))
}
