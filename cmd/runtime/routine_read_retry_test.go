package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestV14RestartDoesNotReplayWrites(t *testing.T) {
	for _, test := range []struct {
		op, json string
		ok       bool
	}{
		{"chat_search", "{}", true}, {"dot_replay_result", "{}", true}, {"dot_replay", "{}", false},
		{"dot_graph", `{"action":"search"}`, true}, {"dot_graph", `{"action":"note"}`, false},
		{"dot_memory", `{"mode":"audit"}`, true}, {"dot_memory", `{"mode":"apply"}`, false},
		{"dot_memory", `{"mode":"restore"}`, false}, {"watchers", `{"op":"bus.events"}`, true},
		{"watchers", `{"op":"watcher.create"}`, false}, {"dot_questions", `{"action":"answer"}`, false},
		{"dot_case", `{"action":"close"}`, false}, {"dot_case", "invalid", false}, {"unknown", `{"action":"list"}`, false},
	} {
		if restartableDotRead(hubproto.RoutinesCall{Op: test.op, Body: []byte(test.json)}) != test.ok {
			t.Errorf("%+v", test)
		}
	}
}
func TestV14RestartOnlyRetriesRefusedDials(t *testing.T) {
	refused := &url.Error{Op: "Post", URL: "http://127.0.0.1:1", Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}
	ctx := context.Background()
	n := 0
	code, res, err := readDuringRestart(ctx, func(context.Context) (int, []byte, error) {
		n++
		if n == 1 {
			return 0, nil, refused
		}
		if n == 2 {
			return 0, nil, agent.ErrNoAgent
		}
		return 200, []byte("ok"), nil
	}, []time.Duration{0, 0})
	if err != nil || n != 3 || code != 200 || string(res) != "ok" {
		t.Fatalf("restart %d %d %v", n, code, err)
	}
	for _, test := range []struct {
		status int
		err    error
		calls  int
	}{
		{0, agent.ErrNoAgent, 1}, {0, context.DeadlineExceeded, 1}, {503, nil, 1}, {403, nil, 1},
		{0, &net.OpError{Op: "write", Err: syscall.ECONNREFUSED}, 1}, {0, refused, 3},
	} {
		n = 0
		_, _, _ = readDuringRestart(ctx, func(context.Context) (int, []byte, error) { n++; return test.status, nil, test.err }, []time.Duration{0, 0})
		if n != test.calls {
			t.Fatalf("%v: %d attempts", test, n)
		}
	}
	cancelled, stop := context.WithCancel(ctx)
	_, _, err = readDuringRestart(cancelled, func(context.Context) (int, []byte, error) { stop(); return 0, nil, refused }, []time.Duration{time.Minute})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestV14RestartReloadsTheLocalAddress(t *testing.T) {
	dir := t.TempDir()
	old, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body hubproto.RoutinesCall
		if r.URL.Path != agent.RoutinesRoute || r.Header.Get("X-Agent-Local-Token") != "fixture-next" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Op != "chat_search" {
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write([]byte(`{"hits":[]}`))
	}))
	defer server.Close()
	publish := func(addr, label string) {
		t.Helper()
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(map[string]string{"port": port, "token": "fixture-" + label})
		if err := os.WriteFile(filepath.Join(dir, "agent.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	publish(old.Addr().String(), "before")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	tries := 0
	code, _, err := readDuringRestart(context.Background(), func(ctx context.Context) (int, []byte, error) {
		tries++
		s, b, er := agent.CallLocalContext(ctx, nil, dir, "", agent.RoutinesRoute, hubproto.RoutinesCall{Op: "chat_search"}, 2*time.Second)
		if tries == 1 {
			publish(server.Listener.Addr().String(), "next")
		}
		return s, b, er
	}, []time.Duration{0})
	if code != 200 || err != nil || tries != 2 || calls.Load() != 1 {
		t.Fatalf("status %d err %v attempts %d deliveries %d", code, err, tries, calls.Load())
	}
}
