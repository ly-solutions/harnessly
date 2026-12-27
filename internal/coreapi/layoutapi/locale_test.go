package layoutapi

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// The goldens are the previous runtime's answers, which were in Russian.
	os.Setenv("RUNTIME_LOCALE", "ru")
	os.Exit(m.Run())
}

func TestRefusalsInEnglish(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "en")
	r := newRig(t)
	main, _ := LaunchRoutes(r.deps, &Launch{})
	r.h = main.Handler
	r.want(r.do("s", "POST", "/api/platform/conversations", `{"provider":"vim"}`), 400, `{"error":"Unknown agent"}`)
	r.want(r.do("s", "POST", "/api/platform/conversations", `{"provider":"claude","workspaceId":7}`), 400, `{"error":"Invalid project"}`)
}
