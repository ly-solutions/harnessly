package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestRunReadsCostAndSessionFromTheRuntime(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/conversations/tab-run/context":
			fmt.Fprint(w, `{"usedTokens":1200,"limitTokens":10000,"costUsd":0.012}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/conversations/tab-run/legacy":
			fmt.Fprint(w, `{"tabId":"tab-run","sessionName":"s","jsonlPath":null,"agentSessionId":"5f0c-session","cwd":"/"}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	port, err := strconv.Atoi(server.URL[len("http://127.0.0.1:"):])
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{cfg: Config{RuntimePort: port}, client: server.Client()}
	a.rememberRunChat("dr_x", []byte(`{"conversationId":"tab-run"}`))
	cost, session := a.runChatSpend(context.Background(), a.runChats["dr_x"])
	if cost == nil || *cost != 0.012 || session != "5f0c-session" {
		t.Fatalf("cost = %v session = %q", cost, session)
	}
	if cost, session := a.runChatSpend(context.Background(), runChat{}); cost != nil || session != "" {
		t.Fatalf("an unknown chat costs nothing: %v %q", cost, session)
	}
}
