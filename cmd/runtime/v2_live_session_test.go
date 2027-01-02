package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/livesession"
	"github.com/ly-solutions/harnessly/internal/wire"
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

type fakeDirectRun struct {
	mu      sync.Mutex
	sent    []string
	sink    livesession.Sink
	done    chan struct{}
	closed  bool
	started chan struct{}
}

func (r *fakeDirectRun) Send(text string) error {
	r.mu.Lock()
	r.sent = append(r.sent, text)
	r.mu.Unlock()
	return nil
}
func (r *fakeDirectRun) Interrupt() error {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		close(r.done)
	}
	r.mu.Unlock()
	return nil
}
func (r *fakeDirectRun) Close() { _ = r.Interrupt() }

type fakeDirectEngine struct {
	mu  sync.Mutex
	run *fakeDirectRun
}

func (e *fakeDirectEngine) Payer() livesession.Payer   { return livesession.Payer{Provider: "codex"} }
func (e *fakeDirectEngine) Warm(context.Context) error { return nil }
func (e *fakeDirectEngine) Close()                     {}
func (e *fakeDirectEngine) Start(_ context.Context, spec livesession.RunSpec, sink livesession.Sink) (livesession.Run, error) {
	r := &fakeDirectRun{sent: []string{spec.Prompt}, sink: sink, done: make(chan struct{}), started: make(chan struct{})}
	e.mu.Lock()
	e.run = r
	e.mu.Unlock()
	close(r.started)
	go func() {
		<-r.done
		sink.Ended("stopped", nil)
	}()
	return r, nil
}

func TestDirectControlLiveSessionSubmitSteerLongPollStop(t *testing.T) {
	if !wire.ValidConvID(livesession.DirectControlConv) {
		t.Fatalf("DirectControlConv %q must satisfy wire.ValidConvID", livesession.DirectControlConv)
	}
	eng := &fakeDirectEngine{}
	mgr := livesession.New(livesession.Config{
		Devices: func(context.Context) ([]hubproto.DeviceInfo, string) {
			return []hubproto.DeviceInfo{{
				ID:     "dv_desktop1",
				Online: true,
				Grants: hubproto.DeviceGrants{Screen: true, Input: true},
				Tools:  []string{"computer_snapshot", "computer_act", "computer_list_apps"},
			}}, ""
		},
		CallDevice: func(_ context.Context, _, _, _ string, _ *jsvalue.Object) *jsvalue.Object {
			return jsvalue.NewObject("content", []any{jsvalue.NewObject("type", "text", "text", "ok")})
		},
		NewEngine: func(conv, _ string) (livesession.Engine, error) {
			if conv != livesession.DirectControlConv {
				t.Fatalf("unexpected conv %q", conv)
			}
			return eng, nil
		},
	})
	defer mgr.Close()

	v := &v2Live{live: mgr}

	// Submit without any existing chat record.
	req := httptest.NewRequest(http.MethodPost, "/api/v2/conversations/"+livesession.DirectControlConv+"/computer/live",
		bytes.NewBufferString(`{"action":"submit","text":"В Time найди Рому и напиши привет","app":"Time","steerIfBusy":true}`))
	rec := httptest.NewRecorder()
	if err := v.serveComputerLive(rec, req, livesession.DirectControlConv, nil); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct{ Task livesession.Task }
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Task.ID == "" || resp.Task.App != "Time" || resp.Task.State != livesession.StateRunning {
		t.Fatalf("unexpected task: %+v", resp.Task)
	}

	// Wait until the fake engine starts so steer reaches it.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		eng.mu.Lock()
		r := eng.run
		eng.mu.Unlock()
		if r != nil {
			<-r.started
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Second submit with steerIfBusy steers the live turn in-flight.
	steerReq := httptest.NewRequest(http.MethodPost, "/api/v2/conversations/"+livesession.DirectControlConv+"/computer/live",
		bytes.NewBufferString(`{"action":"submit","text":"добавь смайлик","steerIfBusy":true}`))
	steerRec := httptest.NewRecorder()
	if err := v.serveComputerLive(steerRec, steerReq, livesession.DirectControlConv, nil); err != nil {
		t.Fatal(err)
	}
	if steerRec.Code != http.StatusOK {
		t.Fatalf("steer status = %d, body = %s", steerRec.Code, steerRec.Body.String())
	}

	// GET with after=0 returns immediately because entries already exist.
	pollReq := httptest.NewRequest(http.MethodGet, "/api/v2/conversations/"+livesession.DirectControlConv+"/computer/live/"+resp.Task.ID+"?waitMs=5000&after=0", nil)
	pollRec := httptest.NewRecorder()
	t0 := time.Now()
	if err := v.serveComputerLive(pollRec, pollReq, livesession.DirectControlConv, []string{resp.Task.ID}); err != nil {
		t.Fatal(err)
	}
	if pollRec.Code != http.StatusOK || time.Since(t0) > time.Second {
		t.Fatalf("poll status = %d elapsed = %v body = %s", pollRec.Code, time.Since(t0), pollRec.Body.String())
	}

	// Stop without naming task id stops the running direct task.
	stopReq := httptest.NewRequest(http.MethodPost, "/api/v2/conversations/"+livesession.DirectControlConv+"/computer/live",
		bytes.NewBufferString(`{"action":"stop"}`))
	stopRec := httptest.NewRecorder()
	if err := v.serveComputerLive(stopRec, stopReq, livesession.DirectControlConv, nil); err != nil {
		t.Fatal(err)
	}
	if stopRec.Code != http.StatusOK {
		t.Fatalf("stop status = %d, body = %s", stopRec.Code, stopRec.Body.String())
	}
}
