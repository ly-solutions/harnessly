package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The read-only start reaches the runtime as a start able only to read, whatever mode its request names.
func TestHubReadOnlyStartForcesTheMode(t *testing.T) {
	var mu sync.Mutex
	var modes []string
	r := startHubAgent(t, rigOptions{runtimeRoute: func(w http.ResponseWriter, req *http.Request) bool {
		if !strings.HasSuffix(req.URL.Path, "/api/agent/automations/start") {
			return false
		}
		raw, _ := io.ReadAll(req.Body)
		var b struct {
			SafetyMode string `json:"safetyMode"`
		}
		_ = json.Unmarshal(raw, &b)
		mu.Lock()
		modes = append(modes, b.SafetyMode)
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
		return true
	}})
	c := r.connect()
	c.mustCall(hubproto.OpConversationsStartReadOnly, map[string]any{"prompt": "p", "runId": "dr_1", "resultToken": "tok-1", "safetyMode": "full"})
	c.mustCall("conversations.start", map[string]any{"prompt": "p", "runId": "dr_2", "resultToken": "tok-2"})
	mu.Lock()
	defer mu.Unlock()
	if len(modes) != 2 || modes[0] != hubproto.SafetyReadOnlyDraft || modes[1] != "" {
		t.Fatalf("modes the runtime got: %q", modes)
	}
}

func TestWorkerPreflightRefusesLoggedOutClaude(t *testing.T) {
	r := startHubAgent(t, rigOptions{runtimeRoute: func(w http.ResponseWriter, req *http.Request) bool {
		if !strings.HasSuffix(req.URL.Path, "/api/agent/automations/start") {
			return false
		}
		t.Error("runtime start was called for a logged-out provider")
		w.WriteHeader(http.StatusBadRequest)
		return true
	}})
	r.rig.Script("claude", `if [ "$1" = "--version" ]; then echo 2.0.0; exit 0; fi
echo '{"loggedIn":false}'; exit 1`)
	_, err := r.connect().call(hubproto.OpConversationsStartReadOnly, map[string]any{
		"prompt": "p", "runId": "dr_logged_out", "resultToken": "token", "providerPreflight": true,
	})
	if !strings.HasPrefix(err, "no_login: ") {
		t.Fatalf("want no_login, got %q", err)
	}
}

func TestWorkerPreflightAllowsTierFailoverWhenClaudeLoggedOut(t *testing.T) {
	var called int
	r := startHubAgent(t, rigOptions{runtimeRoute: func(w http.ResponseWriter, req *http.Request) bool {
		if !strings.HasSuffix(req.URL.Path, "/api/agent/automations/start") {
			return false
		}
		called++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"conversationId":"c-fallback"}`))
		return true
	}})
	r.rig.Script("claude", `if [ "$1" = "--version" ]; then echo 2.0.0; exit 0; fi
echo '{"loggedIn":false}'; exit 1`)
	_, err := r.connect().call(hubproto.OpConversationsStartReadOnly, map[string]any{
		"prompt": "p", "runId": "dr_tier_fallback", "resultToken": "token", "providerPreflight": true, "tier": "fast",
	})
	if err != "" {
		t.Fatalf("expected tier failover to reach runtime, got error %q", err)
	}
	if called != 1 {
		t.Fatalf("expected runtime start once, got %d", called)
	}
}

func TestWorkerPreflightPreservesRuntimeTierLoginError(t *testing.T) {
	r := startHubAgent(t, rigOptions{runtimeRoute: func(w http.ResponseWriter, req *http.Request) bool {
		if !strings.HasSuffix(req.URL.Path, "/api/agent/automations/start") {
			return false
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"no_login: No healthy model available for tier fast"}`))
		return true
	}})
	_, err := r.connect().call(hubproto.OpConversationsStartReadOnly, map[string]any{
		"prompt": "p", "runId": "dr_logged_out", "resultToken": "token", "providerPreflight": true, "tier": "fast",
	})
	if !strings.HasPrefix(err, "no_login: ") {
		t.Fatalf("want no_login, got %q", err)
	}
}

func TestVersionedBackgroundNeverCallsLegacyStart(t *testing.T) {
	r := startHubAgent(t, rigOptions{runtimeRoute: func(w http.ResponseWriter, req *http.Request) bool {
		if strings.HasSuffix(req.URL.Path, "/automations/start") {
			t.Error("legacy runtime started")
			return true
		}
		if !strings.HasSuffix(req.URL.Path, "/automations/start-v1") {
			return false
		}
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body["backgroundRoute"] != "fallback" || body["safetyMode"] != hubproto.SafetyReadOnlyDraft {
			t.Errorf("versioned request lost route or restrictions")
		}
		w.WriteHeader(404)
		return true
	}})
	_, err := r.connect().call(hubproto.OpConversationsStartReadOnly, map[string]any{"prompt": "p", "runId": "dr_v1", "resultToken": "token", "backgroundRoute": "fallback", "tier": "fast"})
	if err == "" {
		t.Fatal("old runtime accepted")
	}
}
