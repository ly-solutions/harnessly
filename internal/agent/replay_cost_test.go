package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestReplayReadsCostFromTheRuntime(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v2/conversations/tab-replay/context" {
			t.Errorf("unexpected cost request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"usedTokens":1200,"limitTokens":10000,"costUsd":0.012}`)
	}))
	defer server.Close()
	port, err := strconv.Atoi(server.URL[len("http://127.0.0.1:"):])
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{cfg: Config{RuntimePort: port}, client: server.Client()}
	a.rememberReplayChat("replay", []byte(`{"conversationId":"tab-replay"}`))
	cost := a.replayChatCost(context.Background(), a.replayChats["replay"])
	if cost == nil || *cost != 0.012 {
		t.Fatalf("cost = %v", cost)
	}
}
