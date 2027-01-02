package remotemcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// MCP 2025 uses separate HTTP requests for subscribing and receiving
// updates. They can land on different replicas. Share only a grant binding
// and two resource watermarks in the hub's expiring challenge store. All
// tools and resource payloads still go through an authenticated SDK request.
type session struct {
	Grant    string
	Watching map[string]string
}

const sessionKind = "mcp-session"

func (a *account) session(ctx context.Context) (session, store.Challenge, error) {
	var v session
	ch, err := a.load(ctx, sessionKind, a.legacyID, &v)
	if err == nil && v.Grant != a.p.Token.ID {
		err = errInvalidGrant
	}
	return v, ch, err
}

// legacy handles session lifecycle and standalone SSE. Return true to dispatch
// a normal POST with the stateless SDK transport on this replica.
func (a *account) legacy(w http.ResponseWriter, r *http.Request) bool {
	ctx := r.Context()
	a.legacyID = r.Header.Get("Mcp-Session-Id")
	if a.legacyID != "" {
		v, ch, err := a.session(ctx)
		if err != nil {
			if v.Grant != "" && v.Grant != a.p.Token.ID {
				http.Error(w, "session grant mismatch", http.StatusForbidden)
			} else {
				http.Error(w, "session not found", http.StatusNotFound)
			}
			return false
		}
		switch r.Method {
		case http.MethodDelete:
			if _, err := a.DB.S().ConsumeChallenge(ctx, ch.ID); err != nil {
				http.Error(w, "session unavailable", http.StatusServiceUnavailable)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
			return false
		case http.MethodGet:
			a.eventsStream(w, r, v)
			return false
		}
		return true
	}
	if r.Method != http.MethodPost {
		return true
	}
	// The stateless SDK also accepts tools-only callers with no session.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		http.Error(w, "invalid or oversized request", http.StatusRequestEntityTooLarge)
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var msg struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(raw, &msg) == nil && msg.Method == "initialize" {
		if ok, _ := a.Limiter.Allow("mcp:init:"+a.p.User.ID, 30, time.Minute); !ok {
			http.Error(w, "too many sessions", http.StatusTooManyRequests)
			return false
		}
		a.legacyID = oauth2.GenerateVerifier()
		if err := save(ctx, a.DB.S(), sessionKind, a.legacyID, session{Grant: a.p.Token.ID, Watching: map[string]string{}}, a.Now(), 24*time.Hour); err != nil {
			http.Error(w, "session unavailable", http.StatusServiceUnavailable)
			return false
		}
		w.Header().Set("Mcp-Session-Id", a.legacyID)
	} else if msg.Method == "resources/subscribe" || msg.Method == "resources/unsubscribe" {
		http.Error(w, "initialize before subscribing", http.StatusBadRequest)
		return false
	}
	return true
}

func (a *account) changeSubscription(ctx context.Context, uri string, subscribe bool) error {
	// Compare-and-swap keeps concurrent subscriptions on separate replicas.
	for range 4 {
		v, ch, err := a.session(ctx)
		if err != nil {
			return errUnavailable
		}
		_, exists := v.Watching[uri]
		if exists == subscribe {
			return nil
		}
		if subscribe {
			v.Watching[uri], err = a.version(ctx, uri)
			if err != nil {
				return errUnavailable
			}
		} else {
			delete(v.Watching, uri)
		}
		next, _ := json.Marshal(v)
		res, err := a.DB.Exec(ctx, `UPDATE auth_challenges SET data = ? WHERE id = ? AND kind = ? AND data = ?`, string(next), ch.ID, sessionKind, ch.Data)
		if err != nil {
			return errUnavailable
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return nil
		}
	}
	return errors.New("concurrent subscription change, try again")
}

func (a *account) streamSlot() func() {
	s, id := a.service, a.p.User.ID
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streams[id] >= 12 {
		return nil
	}
	s.streams[id]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.streams[id]--
		if s.streams[id] == 0 {
			delete(s.streams, id)
		}
	}
}

func (a *account) eventsStream(w http.ResponseWriter, r *http.Request, v session) {
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		http.Error(w, "expected SSE", http.StatusNotAcceptable)
		return
	}
	release := a.streamSlot()
	if release == nil {
		http.Error(w, "too many streams", http.StatusTooManyRequests)
		return
	}
	defer release()
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/event-stream")
	ctl := http.NewResponseController(w)
	if _, err := io.WriteString(w, ": connected\n\n"); err != nil || ctl.Flush() != nil {
		return
	}
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	last := map[string]string{}
	for {
		for uri := range last {
			if _, ok := v.Watching[uri]; !ok {
				delete(last, uri)
			}
		}
		for uri, baseline := range v.Watching {
			if !a.canStream(uri) {
				return
			}
			prev, ok := last[uri]
			if !ok {
				prev = baseline
			}
			version, err := a.version(ctx, uri)
			if err != nil {
				return
			}
			if version == prev {
				continue
			}
			data, _ := json.Marshal(object{"jsonrpc": "2.0", "method": "notifications/resources/updated", "params": object{"uri": uri}})
			if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", data); err != nil || ctl.Flush() != nil {
				return
			}
			last[uri] = version
		}
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil || ctl.Flush() != nil {
				return
			}
		case <-poll.C:
		}
		var err error
		v, _, err = a.session(ctx)
		if err != nil || !a.active(ctx) {
			return
		}
	}
}
