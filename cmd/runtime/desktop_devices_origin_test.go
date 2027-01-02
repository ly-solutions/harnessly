package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/desktoporigin"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestDesktopOriginBrowserTransport(t *testing.T) {
	const chat = "tab-test"
	const session = "hs-test"
	const device = "dv_linux001"
	const tab = "2bf04802-872e-447f-9ea1-a8841a70536b"
	const login = "Private sign-in in progress. Wait for the person, then take a fresh snapshot in this chat."
	t.Setenv("RUNTIME_AGENT_TOKEN_HEADER", "")
	dir := t.TempDir()
	var inventory atomic.Int32
	calls := make(chan hubproto.DevicesCall, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case agent.DevicesListRoute:
			inventory.Add(1)
			fmt.Fprint(w, `{"devices":[]}`)
		case agent.DevicesCallRoute:
			var call hubproto.DevicesCall
			if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
				t.Error(err)
				http.Error(w, "bad request", 400)
				return
			}
			calls <- call
			text := "Scrolled"
			if call.Tool == "chrome_request_login" {
				text = login
			}
			fmt.Fprintf(w, `{"result":{"content":[{"type":"text","text":%q}],"structuredContent":{"url":"https://example.test/"}}}`, text)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	port := server.Listener.Addr().(*net.TCPAddr).Port
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), []byte(fmt.Sprintf(`{"port":%d,"token":"fixture-agent-token"}`, port)), 0600); err != nil {
		t.Fatal(err)
	}
	markDir := filepath.Join(dir, desktoporigin.Dir)
	if err := desktoporigin.Mark(markDir, session, &desktoporigin.Origin{Device: device}); err != nil {
		t.Fatal(err)
	}
	record := func(id string) (wire.Conversation, bool) {
		return wire.Conversation{ID: chat, Session: session}, id == chat
	}
	owner := func(s string) string {
		if s == session {
			return chat
		}
		return ""
	}
	tools := desktopToolsFor(dir, chat, record, owner)
	for _, op := range []string{"scroll", "request_login"} {
		args := jsvalue.NewObject("device", device, "tab", tab)
		if op == "scroll" {
			args.Set("direction", "down")
		}
		out := tools.Call(t.Context(), "mac_browser_"+op, args)
		if failed, _ := out.Get("isError"); failed == true {
			t.Fatal(string(jsvalue.Stringify(out, "")))
		}
		if op == "request_login" {
			raw := string(jsvalue.Stringify(out, ""))
			if !strings.Contains(raw, login) || strings.Contains(raw, "example.test") {
				t.Fatal(raw)
			}
		}
		select {
		case got := <-calls:
			if got.Device != device || got.MacOnly || got.Tool != "chrome_"+op || got.Conversation != chat || got.IdempotencyKey == "" || got.DeadlineUnixMS == 0 {
				t.Fatal(got)
			}
			args.Delete("device")
			if string(got.Params) != string(jsvalue.Stringify(args, "")) {
				t.Fatalf("unexpected wire args %s", got.Params)
			}
		default:
			t.Fatal("no device request")
		}
	}
	args := jsvalue.NewObject("device", device)
	for _, target := range []string{"", "tab-other", chat} {
		stale := desktopToolsFor(dir, target, record, func(string) string { return "tab-other" })
		stale.Call(t.Context(), "mac_browser_snapshot", args)
	}
	tools.Call(t.Context(), "mac_browser_snapshot", jsvalue.NewObject("device", "dv_someone1"))
	if len(calls) != 0 || inventory.Load() != 0 {
		t.Fatal("unexpected fallback")
	}
	if err := desktoporigin.Mark(markDir, session, nil); err != nil {
		t.Fatal(err)
	}
	normal := desktopToolsFor(dir, chat, record, owner)
	normal.Call(t.Context(), "mac_browser_snapshot", args)
	select {
	case got := <-calls:
		if !got.MacOnly || inventory.Load() != 1 {
			t.Fatal("unmarked request bypassed MacOnly")
		}
	default:
		t.Fatal("no ordinary Mac request")
	}
}

func TestDesktopLoginOnlyAcknowledgesThePrivateCard(t *testing.T) {
	for _, text := range []string{"logged-in", "https://example.test/", ""} {
		out := desktopLoginStatus(jsvalue.NewObject("content", []any{jsvalue.NewObject("type", "text", "text", text)}))
		if out.Object("structuredContent").String("code") != hubproto.DeviceOutcomeUnknown || (text != "" && strings.Contains(string(jsvalue.Stringify(out, "")), text)) {
			t.Fatal("untrusted sign-in result returned", out)
		}
	}
}
