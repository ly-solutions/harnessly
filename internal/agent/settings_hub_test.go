package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// localSettings is what the runtime asks through, over a loopback agent.
func localSettings(t *testing.T, a *Agent) LocalSettings {
	t.Helper()
	a.cfg.LocalTokenHeader, a.localToken = "x-agent-local-token", "local"
	srv := httptest.NewServer(http.HandlerFunc(a.handler))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	data := t.TempDir()
	info, _ := json.Marshal(map[string]string{"port": u.Port(), "token": "local"})
	if err := os.WriteFile(filepath.Join(data, "agent.json"), info, 0o600); err != nil {
		t.Fatal(err)
	}
	return LocalSettings{DataDir: data}
}

// The runtime's settings go through the agent to the hub and come to the person's other machine; every way it cannot
// has a code the runtime can say something about.
func TestSettingsThroughTheAgent(t *testing.T) {
	t.Setenv("AGENT_HUB_SETTINGS", "")
	s := hubtest.New(t)
	ann, bob := s.SignIn("ann@example.com"), s.SignIn("bob@example.com")
	space, _ := ann.NewSpace("Acme")
	dir := t.TempDir()
	policy := newTrustedStore(filepath.Join(dir, "policy.toml"), dir)
	ann.Join(space, bob)
	through := func(m *MachineFile, observe bool) LocalSettings {
		return localSettings(t, &Agent{cfg: Config{Machine: m}, hub: &hub{policy: policy, observe: observe, machine: m}})
	}
	ctx := context.Background()
	one, two := through(hubMachine(s, ann.Machine(space, nil)), false), hubMachine(s, ann.Machine(space, nil))

	who, err := one.Sync(ctx, hubproto.SettingsSync{})
	if err != nil || who.Person != hubproto.PersonTag(ann.ID) || who.Account != hubproto.AccountTag("ann@example.com") {
		t.Fatalf("whose: %+v %v", who, err)
	}
	set := []hubproto.SettingValue{{Key: "runtime.idleStop", Value: "2h", At: time.Now().UnixMilli() - 1000}}
	if _, err := one.Sync(ctx, hubproto.SettingsSync{Person: who.Person, Set: set}); err != nil {
		t.Fatal(err)
	}
	got, err := through(two, false).Sync(ctx, hubproto.SettingsSync{Person: who.Person})
	if err != nil || len(got.Settings) != 1 || got.Settings[0].Value != "2h" {
		t.Fatalf("on the other machine: %+v %v", got, err)
	}
	if _, err := one.Sync(ctx, hubproto.SettingsSync{Person: hubproto.PersonTag(bob.ID), Set: set}); SafeCode(err) != hubproto.CodePersonChanged {
		t.Errorf("for another person: %v", err)
	}

	left := hubMachine(s, bob.Machine(space, nil))
	if err := s.DB.S().RemoveMember(ctx, space, bob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := through(left, false).Sync(ctx, hubproto.SettingsSync{}); SafeCode(err) != hubproto.CodeSettingsNoOwner {
		t.Errorf("the owner left the space: %v", err)
	}

	watched := through(two, true)
	if _, err := watched.Sync(ctx, hubproto.SettingsSync{}); SafeCode(err) != SettingsObserve {
		t.Errorf("a link that only watches: %v", err)
	}
	t.Setenv("AGENT_HUB_SETTINGS", "on")
	if _, err := watched.Sync(ctx, hubproto.SettingsSync{}); err != nil {
		t.Errorf("a link that only watches, let through: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "disabled"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	policy.Reload(true)
	if _, err := one.Sync(ctx, hubproto.SettingsSync{}); SafeCode(err) != SafeKillSwitch {
		t.Errorf("the kill switch: %v", err)
	}

	if _, err := localSettings(t, &Agent{}).Sync(ctx, hubproto.SettingsSync{}); SafeCode(err) != SettingsNoHub {
		t.Errorf("no hub: %v", err)
	}
	if _, err := (LocalSettings{DataDir: t.TempDir()}).Sync(ctx, hubproto.SettingsSync{}); SafeCode(err) != SettingsNoHub {
		t.Errorf("no agent: %v", err)
	}
}

// A hub of before answers 404 with words of its own or none; an agent of before does too. Both are told as older.
func TestSettingsOfAnOlderHubAndAgent(t *testing.T) {
	for _, body := range []string{`{"error":"not_found","message":"Not found"}`, "404 page not found"} {
		old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(old.Close)
		s := hubtest.New(t)
		u := s.SignIn("ann@example.com")
		space, _ := u.NewSpace("Acme")
		mf := hubMachine(s, u.Machine(space, nil))
		mf.DialURL = "ws" + old.URL[len("http"):] + "/agent/v1"
		dir := t.TempDir()
		a := &Agent{cfg: Config{Machine: mf}, hub: &hub{policy: newTrustedStore(filepath.Join(dir, "policy.toml"), dir), machine: mf}}
		if _, err := localSettings(t, a).Sync(context.Background(), hubproto.SettingsSync{}); SafeCode(err) != SettingsOlder {
			t.Errorf("an older hub: %v", err)
		}
	}
	older := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(older.Close)
	u, _ := url.Parse(older.URL)
	data := t.TempDir()
	info, _ := json.Marshal(map[string]string{"port": u.Port(), "token": "local"})
	if err := os.WriteFile(filepath.Join(data, "agent.json"), info, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (LocalSettings{DataDir: data}).Sync(context.Background(), hubproto.SettingsSync{}); SafeCode(err) != SettingsOlder {
		t.Errorf("an older agent: %v", err)
	}
}
