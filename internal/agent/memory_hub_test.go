package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The relay asks the hub for the projects as it asks for the notes: under the same token, the kill switch and the opt-in
// of an observe link; and a hub that does not serve a call is told from one that failed.
func TestMemoryRelayServesTheProjects(t *testing.T) {
	t.Setenv("AGENT_HUB_MEMORY", "")
	s := hubtest.New(t, hubtest.Env("HUB_MEMORY_SYNC", "on"))
	owner := s.SignIn("owner@example.com")
	space, _ := owner.NewSpace("Acme")
	dir := t.TempDir()
	policy := newTrustedStore(filepath.Join(dir, "policy.toml"), dir)
	secret := []byte("0123456789abcdef0123456789abcdef")
	relay := func(m *MachineFile, observe bool) func(path, audience string, body any) (int, string) {
		a := &Agent{cfg: Config{Machine: m}, secret: secret, hub: &hub{policy: policy, observe: observe, machine: m}}
		return func(path, audience string, body any) (int, string) {
			t.Helper()
			raw, _ := json.Marshal(body)
			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw)))
			r.Header.Set("Authorization", "Bearer "+SignPayload(secret, audience, map[string]any{}, time.Minute))
			w := httptest.NewRecorder()
			a.handler(w, r)
			return w.Code, w.Body.String()
		}
	}
	mf := hubMachine(s, owner.Machine(space, nil))
	ask := relay(mf, false)
	if code, body := ask("/memory/put", MemoryRelayAudience, hubproto.MemoryPut{Project: "git:example.com/acme/app", Name: "n.md", Body: "x"}); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := ask("/memory/projects", MemoryRelayAudience, map[string]any{}); code != http.StatusOK || !strings.Contains(body, `"id":"git:example.com/acme/app","notes":1`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := ask("/memory/projects", PeerRelayAudience, map[string]any{}); code != http.StatusForbidden {
		t.Fatalf("another audience: %d", code)
	}

	watched := relay(mf, true)
	if code, _ := watched("/memory/projects", MemoryRelayAudience, map[string]any{}); code != http.StatusServiceUnavailable {
		t.Fatalf("an observe link without the opt-in: %d", code)
	}
	t.Setenv("AGENT_HUB_MEMORY", "on")
	if code, _ := watched("/memory/projects", MemoryRelayAudience, map[string]any{}); code != http.StatusOK {
		t.Fatalf("an observe link with the opt-in: %d", code)
	}
	if err := os.WriteFile(filepath.Join(dir, "disabled"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	policy.Reload(true)
	for path := range memoryPaths {
		for what, f := range map[string]func(string, string, any) (int, string){"the hub's own": ask, "observe": watched} {
			if code, body := f(path, MemoryRelayAudience, map[string]any{}); code != http.StatusServiceUnavailable || strings.Contains(body, "acme") {
				t.Errorf("the kill switch, %s, %s: %d %s", what, path, code, body)
			}
		}
	}
	_ = os.Remove(filepath.Join(dir, "disabled"))
	policy.Reload(true)

	// A hub without the calls says so, whatever words its own 404 has.
	without := hubtest.New(t)
	o := without.SignIn("owner@example.com")
	sp, _ := o.NewSpace("Acme")
	none := relay(hubMachine(without, o.Machine(sp, nil)), false)
	for path := range memoryPaths {
		if code, body := none(path, MemoryRelayAudience, map[string]any{}); code != http.StatusNotImplemented {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
}
