package layoutapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/launch"
)

type metisTestLines struct {
	launch.Lines
	calls        int
	lastProvider string
}

func (l *metisTestLines) Launch(provider, _ string, _ *agents.Launch, _ []string) (string, error) {
	l.calls++
	l.lastProvider = provider
	return provider + " --mcp-config normal-profile.json", nil
}

func TestMetisStartsIdleOrdinaryChatAndReusesIt(t *testing.T) {
	r := newRig(t)
	r.workspace("Work")
	lines := &metisTestLines{}
	starter := launch.New(launch.Config{Store: r.deps.Store, Lines: lines, Home: r.home, DataDir: r.data})
	main, _ := LaunchRoutes(r.deps, &Launch{Starter: starter, MachineAgent: func(*http.Request) bool { return true }})
	r.h = main.Handler
	const start = "/api/platform/automations/start"
	thread := r.do("s", "POST", start, `{"ordinaryThread":true,"threadKey":"dotthread_one","threadContext":"source-facts","prompt":"legacy-seed","from":{"app":"dot","title":"Meeting"}}`)
	r.want(thread, http.StatusCreated, "*")
	id := thread.json(t).String("conversationId")
	repeated := r.do("s", "POST", start, `{"ordinaryThread":true,"threadKey":"dotthread_one","threadLookup":true,"from":{"app":"dot"}}`)
	r.want(repeated, http.StatusOK, "*")
	if repeated.json(t).String("conversationId") != id || lines.calls != 1 {
		t.Fatal("lookup opened another conversation")
	}
	second := r.do("s", "POST", start, `{"ordinaryThread":true,"threadKey":"dotthread_two","threadContext":"other facts","from":{"app":"dot"}}`)
	r.want(second, http.StatusCreated, "*")
	if second.json(t).String("conversationId") == id || lines.calls != 2 {
		t.Fatal("distinct threads shared a runner")
	}
	found := false
	for _, call := range r.tm.took() {
		cmd := strings.Join(call, " ")
		if strings.Contains(cmd, "legacy-seed") || strings.Contains(cmd, "source-facts") {
			t.Fatal("opening the thread sent a prompt")
		}
		found = found || strings.Contains(cmd, "--mcp-config normal-profile.json")
	}
	if !found {
		t.Fatal("ordinary launch configuration was not used")
	}
	for _, entry := range r.deps.Store.WorkspaceTabs() {
		if entry.Tab.String("id") != id {
			continue
		}
		meta := entry.Tab.Object(r.deps.Store.MetaKey())
		if meta.String("mode") != "" || meta.String("metisThreadContext") != "source-facts" {
			t.Fatal("thread is not an ordinary chat with retained context")
		}
		return
	}
	t.Fatal("thread has no ordinary tab")
}

func TestBackgroundRouteV1Contract(t *testing.T) {
	r := newRig(t)
	main, _ := LaunchRoutes(r.deps, &Launch{MachineAgent: func(*http.Request) bool { return true }})
	r.h = main.Handler
	const base = "/api/platform/automations/"
	const body = `{"prompt":"p","backgroundRoute":"fallback","tier":"fast","from":{"app":"dot","hidden":true}}`
	r.want(r.do("s", "GET", base+"background-route-v1", ""), 200, `{"backgroundRouteV1":true,"backgroundClaude":true,"backgroundGPT":true,"backgroundQwen":true}`)
	r.want(r.do("s", "POST", base+"start", body), 400, "*")
	for _, bad := range []string{strings.Replace(body, "fallback", "paid", 1), strings.Replace(body, `"fast"`, `""`, 1), strings.Replace(body, "true", "false", 1), strings.Replace(body, `"prompt"`, `"ordinaryThread":true,"prompt"`, 1)} {
		r.want(r.do("s", "POST", base+"start-v1", bad), 400, "*")
	}
}

func TestMetisThreadUsesSelectTierFallbackProvider(t *testing.T) {
	r := newRig(t)
	r.workspace("Work")
	r.deps.Agents = &fakeAgents{selectTier: func(tier string, readOnly bool, route string) (string, *agents.Launch, string) {
		if tier != "balanced" || readOnly || route != "" {
			t.Fatalf("unexpected SelectTier args: tier=%q readOnly=%v route=%q", tier, readOnly, route)
		}
		m := "gemini-4-neon-medium"
		return agents.Antigravity, &agents.Launch{Model: &m}, ""
	}}
	lines := &metisTestLines{}
	starter := launch.New(launch.Config{Store: r.deps.Store, Lines: lines, Home: r.home, DataDir: r.data})
	main, _ := LaunchRoutes(r.deps, &Launch{Starter: starter, MachineAgent: func(*http.Request) bool { return true }})
	r.h = main.Handler
	res := r.do("s", "POST", "/api/platform/automations/start",
		`{"ordinaryThread":true,"threadKey":"dotthread_fallback","threadContext":"facts","from":{"app":"dot","title":"Topic"}}`)
	r.want(res, http.StatusCreated, "*")
	if lines.lastProvider != agents.Antigravity {
		t.Fatalf("Metis thread provider = %q, want %q", lines.lastProvider, agents.Antigravity)
	}
}
