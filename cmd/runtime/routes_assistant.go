package main

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/assistant"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
)

// The voice assistant's talk (internal/assistant, HRN-1867, docs/voice-assistant.md): one pinned conversation of the
// person's, the agent chats it runs and the one in focus. Like the ChatGPT integration it is the person's alone: only
// their page (a page session, same origin) gets in, never an agent's cli-token.
//
//	GET    <platform>/assistant                    ?before=<lineId>  -> {talk}
//	POST   <platform>/assistant/lines              {lines: [{role, text, kind?, chat?, detail?}]} -> {lines, rev}
//	DELETE <platform>/assistant/lines              -> {rev}                      (clear the history)
//	PUT    <platform>/assistant/focus              {conv: ConvId | null} -> {rev}
//	POST   <platform>/assistant/chats              {conv, title} -> {rev}        (take under control; idempotent)
//	DELETE <platform>/assistant/chats/<conv>       -> {rev}                      (let go; focus cleared if it was it)
//	GET    <platform>/assistant/stream             text/event-stream: `changed {rev}` on every change, `ping` every 25 s

const (
	assistantBodyMax   = 512 << 10
	assistantHeartbeat = 25 * time.Second
)

var (
	assistantMu  sync.Mutex
	assistantFor = map[string]*assistant.Service{}
)

// assistantService is the one talk of a data folder.
func assistantService(d deps) *assistant.Service {
	assistantMu.Lock()
	defer assistantMu.Unlock()
	if s := assistantFor[d.DataDir]; s != nil {
		return s
	}
	s := assistant.New(filepath.Join(d.DataDir, "assistant"))
	assistantFor[d.DataDir] = s
	return s
}

func assistantRoutes(d deps) []gate.Route {
	var routes []gate.Route
	for _, base := range []string{platformAPI + "/assistant", "/agents" + platformAPI + "/assistant"} {
		routes = append(routes, gate.Route{
			Match: func(r *http.Request) bool { return r.URL.Path == base || strings.HasPrefix(r.URL.Path, base+"/") },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if sameorigin.Refuse(w, r) {
					return
				}
				if !d.SessionOK(r) {
					secretJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
					return
				}
				serveAssistant(assistantService(d), strings.Trim(strings.TrimPrefix(r.URL.Path, base), "/"), w, r)
			}),
		})
	}
	return routes
}

func serveAssistant(s *assistant.Service, rest string, w http.ResponseWriter, r *http.Request) {
	m := r.Method
	switch {
	case rest == "" && m == http.MethodGet:
		secretJSON(w, http.StatusOK, map[string]any{"talk": s.Get(r.URL.Query().Get("before"))})
	case rest == "lines" && m == http.MethodPost:
		var in struct {
			Lines []assistant.NewLine `json:"lines"`
		}
		if !assistantBody(w, r, &in) {
			return
		}
		lines, rev, err := s.Append(in.Lines)
		assistantAnswer(w, err, map[string]any{"lines": lines, "rev": rev})
	case rest == "lines" && m == http.MethodDelete:
		rev, err := s.Clear()
		assistantAnswer(w, err, map[string]any{"rev": rev})
	case rest == "focus" && m == http.MethodPut:
		var in struct {
			Conv *string `json:"conv"`
		}
		if !assistantBody(w, r, &in) {
			return
		}
		conv := ""
		if in.Conv != nil {
			conv = *in.Conv
		}
		rev, err := s.SetFocus(conv)
		assistantAnswer(w, err, map[string]any{"rev": rev})
	case rest == "chats" && m == http.MethodPost:
		var in struct {
			Conv  string `json:"conv"`
			Title string `json:"title"`
		}
		if !assistantBody(w, r, &in) {
			return
		}
		rev, err := s.Follow(in.Conv, in.Title)
		assistantAnswer(w, err, map[string]any{"rev": rev})
	case strings.HasPrefix(rest, "chats/") && m == http.MethodDelete:
		rev, err := s.Unfollow(strings.TrimPrefix(rest, "chats/"))
		assistantAnswer(w, err, map[string]any{"rev": rev})
	case rest == "stream" && m == http.MethodGet:
		serveAssistantStream(s, w, r)
	default:
		secretJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
	}
}

// assistantBody reads a small JSON body; anything else is a 400.
func assistantBody(w http.ResponseWriter, r *http.Request, out any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, assistantBodyMax))
	if err != nil || json.Unmarshal(raw, out) != nil {
		secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return false
	}
	return true
}

// assistantAnswer writes v, or a bad input as 400 {error}; any other failure says only "failed" (its text may name a path).
func assistantAnswer(w http.ResponseWriter, err error, v any) {
	switch {
	case err == nil:
		secretJSON(w, http.StatusOK, v)
	case assistant.IsBadInput(err):
		secretJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		secretJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed"})
	}
}

// serveAssistantStream tells the page of every change (`changed {rev}`) so it re-reads; ping keeps proxies open.
func serveAssistantStream(s *assistant.Service, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	write := func(s string) bool {
		if _, err := io.WriteString(w, s); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	ch, stop := s.Subscribe()
	defer stop()
	if !write(": open\n\n") {
		return
	}
	tick := time.NewTicker(assistantHeartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case rev := <-ch:
			raw, _ := json.Marshal(map[string]int64{"rev": rev})
			if !write("event: changed\ndata: " + string(raw) + "\n\n") {
				return
			}
		case <-tick.C:
			if !write("event: ping\ndata: {}\n\n") {
				return
			}
		}
	}
}
