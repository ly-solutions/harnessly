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
	calls int
}

func (l *metisTestLines) Launch(provider, _ string, _ *agents.Launch, _ []string) (string, error) {
	l.calls++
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
