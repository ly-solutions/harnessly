package machines

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/push"
)

// Metis's news goes to the phone while a computer shows the app, and only the machine's agent may send it.
func TestDotNotifyGoesToTheDevicesNotLookedAt(t *testing.T) {
	var hits []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	sender := push.New(push.Config{Dir: t.TempDir(), Subject: "mailto:ops@example.org", TagPrefix: "acme:", Client: srv.Client()})
	// The public key of RFC 8291's example and its secret.
	keys := jsvalue.NewObject("p256dh", "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4", "auth", "BTBZMqHH6r4Tts7J_aSIgg")
	for _, d := range []string{"phone", "computer"} {
		if err := sender.Store.Add(srv.URL+"/"+d, keys, d, nil); err != nil {
			t.Fatal(err)
		}
	}
	sender.Store.MarkVisible("computer")
	agent := true
	s := &service{cfg: Config{Push: sender, TagPrefix: "acme:", DotPath: "/dot", MachineAgent: func(*http.Request) bool { return agent }}}
	r := httptest.NewRequest(http.MethodPost, "/api/platform/dot/notify", nil)
	body := jsvalue.NewObject("title", "Напоминание", "body", "Теннис в 20:00", "tag", "dot-wake:1")
	if status, _, _ := s.dotNotify(r, body); status != 200 {
		t.Fatalf("status %d", status)
	}
	if len(hits) != 1 || hits[0] != "/phone" {
		t.Fatalf("pushed to %v", hits)
	}
	agent = false
	if status, _, _ := s.dotNotify(r, body); status != http.StatusForbidden || len(hits) != 1 {
		t.Fatalf("a stranger: status %d, %v", status, hits)
	}
}
