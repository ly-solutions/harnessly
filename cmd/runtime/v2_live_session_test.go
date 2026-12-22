package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/livesession"
)

func TestLiveURLIsTheLiveRouteOnTheAgentsPort(t *testing.T) {
	if got := liveURL("http://127.0.0.1:4100/mcp?x=1"); got != "http://127.0.0.1:4100"+liveMCPPath {
		t.Fatalf("liveURL = %q", got)
	}
	if got := liveURL(""); got != "" {
		t.Fatalf("no MCP address gives no live route, got %q", got)
	}
}

// The spool holds numbers and ids only: a call record per model call, one session record when the task first spends
// and one when it ends, marked live and under the chat's own session.
func TestLiveSpoolWritesCallsAndTheSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2", "live-usage.jsonl")
	s := &liveSpool{path: path, started: map[string]liveSpent{}}
	payer := livesession.Payer{Provider: "claude", Model: "sonnet"}
	s.add("c1", "lt_a", "parent-session", payer, livesession.Call{Key: "s:1", Model: "sonnet", Input: 10, Output: 2})
	s.add("c1", "lt_a", "parent-session", payer, livesession.Call{Key: "s:2", Model: "sonnet", Input: 5, Output: 1})
	s.end(livesession.Task{ID: "lt_a", Ended: 42})
	s.end(livesession.Task{ID: "lt_none", Ended: 43}) // spent nothing: no record

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if st, _ := f.Stat(); st.Mode().Perm() != 0o600 {
		t.Fatalf("the spool is %v, want 0600", st.Mode().Perm())
	}
	var calls, sessions int
	var ended *int64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r hubproto.UsageRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		switch r.Kind {
		case hubproto.UsageCall:
			calls++
			if r.Call.SessionKey != "live/lt_a" || r.Call.Provider != "claude" {
				t.Fatalf("call record %+v", r.Call)
			}
		case hubproto.UsageSession:
			sessions++
			if r.Session.Via != hubproto.ViaLive || r.Session.ParentKey != "parent-session" || r.Session.SessionKey != "live/lt_a" {
				t.Fatalf("session record %+v", r.Session)
			}
			if r.Session.EndedAt != nil {
				ended = r.Session.EndedAt
			}
		default:
			t.Fatalf("unexpected record kind %q", r.Kind)
		}
	}
	if calls != 2 || sessions != 2 || ended == nil || *ended != 42 {
		t.Fatalf("calls=%d sessions=%d ended=%v", calls, sessions, ended)
	}
}
