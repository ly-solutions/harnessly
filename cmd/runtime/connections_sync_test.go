package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connections"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

const connFixture = "fixture-connection-token"

// connBefore leaves a connection as a machine had it before the hub's safe: the list without marks, the credentials in
// the machine's own file.
func connBefore(t *testing.T, d deps, id, base, token string) {
	t.Helper()
	at := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	file := filepath.Join(d.DataDir, "connections.json")
	var f struct {
		Version     int                `json:"version"`
		Connections []connections.Conn `json:"connections"`
	}
	raw, _ := os.ReadFile(file)
	_ = json.Unmarshal(raw, &f)
	f.Version = 1
	f.Connections = append(f.Connections, connections.Conn{ID: id, Kind: connections.Jira, Name: "Tracker " + id, BaseURL: base, Login: "ann@example.com",
		State: "ok", Method: "pat", Capabilities: []connections.Capability{connections.Issues}, CreatedAt: at, UpdatedAt: at})
	raw, _ = json.Marshal(f)
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := safeFor(d).store.Local.Put("conn-"+id, `{"token":"`+token+`"}`); err != nil {
		t.Fatal(err)
	}
}

func connSyncCall(t *testing.T, d deps, method, path, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "http://machine.example"+platformAPI+"/connections"+path, strings.NewReader(body))
	r.Header.Set("Origin", "http://machine.example")
	return serveJSON(t, connectionRoutes(d), r)
}

func serveJSON(t *testing.T, routes []gate.Route, r *http.Request) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	for _, route := range routes {
		if route.Match(r) {
			route.Handler.ServeHTTP(w, r)
			break
		}
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// A new machine has the person's connections with working credentials though nobody opened its page: only the loop ran.
func TestConnectionsArriveOnANewMachine(t *testing.T) {
	kv := secretstest.New()
	a, b := syncMachine(t, &syncHub{kv: kv}), syncMachine(t, &syncHub{kv: kv})
	connBefore(t, a, "c1", "https://jira.example.com", connFixture)
	if err := connectionsFor(a).Sync(); err != nil {
		t.Fatal(err)
	}
	if safeFor(a).store.Local.Has("conn-c1") || !strings.Contains(kv.Data["p/conn-c1"]["value"], connFixture) {
		t.Fatalf("the credentials did not move: %v", kv.Data)
	}
	if rec := kv.Data["p/"+secrets.SysConnections]["value"]; !strings.Contains(rec, `"c1"`) || strings.Contains(rec, connFixture) {
		t.Fatalf("the record: %s", rec)
	}
	cs := connectionsFor(b)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { cs.Run(ctx); close(done) }()
	for end := time.Now().Add(10 * time.Second); cs.SyncState().At.IsZero(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the loop made no round")
		}
	}
	cancel()
	<-done
	if tok := cs.OwnToken(connections.Jira, "jira.example.com"); tok != connFixture {
		t.Fatalf("the new machine reads %q", tok)
	}
	_, out := connSyncCall(t, b, "GET", "", "")
	if raw, _ := json.Marshal(out); syncState(out) != "ok" || !strings.Contains(string(raw), `"shared":["c1"]`) || strings.Contains(string(raw), connFixture) {
		t.Fatalf("%s", raw)
	}
	// It does not offer a tracker it took: the machine it was made on does.
	if offered := localPublishable(b); len(offered) != 0 {
		t.Fatalf("offers %v", offered)
	}
	if offered := localPublishable(a); offered[[2]string{hubproto.LocalConn, "c1"}] == "" {
		t.Fatalf("the first machine offers %v", offered)
	}
	// Removed here, it leaves the other one and the safe.
	if code, _ := connSyncCall(t, b, "DELETE", "/c1", ""); code != http.StatusNoContent {
		t.Fatal(code)
	}
	for _, d := range []deps{b, a} {
		if err := connectionsFor(d).Sync(); err != nil {
			t.Fatal(err)
		}
	}
	if list, _ := connectionsFor(a).List(); len(list) != 0 || kv.Data["p/conn-c1"] != nil {
		t.Fatalf("left: %v %v", list, kv.Data["p/conn-c1"])
	}
}

func TestSyncConnectionsSetting(t *testing.T) {
	h := &syncHub{kv: secretstest.New()}
	d := syncMachine(t, h)
	connBefore(t, d, "c1", "https://jira.example.com", connFixture)
	item := connectionsSyncItem(d)
	is := func(want string) {
		t.Helper()
		if v, err := item.Get(); err != nil || v != want {
			t.Fatalf("got %q %v, want %q", v, err, want)
		}
	}
	is("on")
	if !item.Shown() {
		t.Fatal("not shown on a machine of a hub")
	}
	if code, out := connSyncCall(t, d, "PUT", "/sync", `{"on":false}`); code != 200 || syncState(out) != "off" {
		t.Fatalf("%d %v", code, out)
	}
	is("off")
	n := len(h.calls)
	_, _ = connSyncCall(t, d, "GET", "", "")
	if err := connectionsFor(d).Sync(); err != nil || len(h.calls) != n {
		t.Fatalf("off, and the hub was asked: %v %v", err, h.calls[n:])
	}
	if got := item.State(); !strings.HasPrefix(got[0], "Off:") {
		t.Fatalf("state: %v", got)
	}
	t.Setenv("RUNTIME_CONNECTIONS_SYNC", "on")
	is("on")
	if code, out := connSyncCall(t, d, "PUT", "/sync", `{"on":false}`); code != http.StatusConflict || out["error"] != "pinned" {
		t.Fatalf("%d %v", code, out)
	}
	t.Setenv("RUNTIME_CONNECTIONS_SYNC", "off")
	is("off")
	t.Setenv("RUNTIME_CONNECTIONS_SYNC", "")
	is("off")
	if err := item.Set("on"); err != nil {
		t.Fatal(err)
	}
	if got := item.State(); len(got) != 2 || !strings.HasPrefix(got[1], "Last sync: ") {
		t.Fatalf("switched on, the first round is made at once: %q", got)
	}
	if code, _ := connSyncCall(t, d, "PUT", "/sync", `{}`); code != http.StatusBadRequest {
		t.Fatal(code)
	}

	// What the hub or the machine says about itself is passed on, and the list stays.
	for _, c := range []struct{ reason, code, state, words string }{
		{secrets.ReasonDenied, agent.SafeRecordOff, "refused", "connections-shared"},
		{secrets.ReasonDenied, agent.SafeRelink, "refused", "Accept it"},
		{secrets.ReasonDenied, agent.SafePolicy, "refused", "policy.toml"},
		{secrets.ReasonDenied, agent.SafeKillSwitch, "refused", "kill switch"},
		{secrets.ReasonUnavailable, "", "away", "does not answer"},
	} {
		h.reason, h.code = c.reason, c.code
		_, out := connSyncCall(t, d, "POST", "/sync", "")
		if msg, _ := out["sync"].(map[string]any)["message"].(string); syncState(out) != c.state || !strings.Contains(msg, c.words) {
			t.Errorf("%s: %v", c.code, out["sync"])
		}
		if list, err := connectionsFor(d).List(); err != nil || len(list) != 1 {
			t.Fatalf("%s: %v %v", c.code, list, err)
		}
	}

	// Another kind of safe has no list to follow.
	t.Setenv("RUNTIME_SECRETS_MODE", "")
	data := t.TempDir()
	local := deps{DataDir: data, Home: t.TempDir(), CLI: &gate.CLIToken{DataDir: data}, SessionOK: func(*http.Request) bool { return true }}
	if connectionsSyncItem(local).Shown() {
		t.Fatal("a machine with a safe of its own follows a list")
	}
	if code, out := connSyncCall(t, local, "GET", "", ""); code != 200 || out["sync"] != nil {
		t.Fatalf("its page shows a sync: %v", out)
	}
	if code, out := connSyncCall(t, local, "POST", "/sync", ""); code != http.StatusConflict || out["error"] != "no-hub" {
		t.Fatalf("%d %v", code, out)
	}
}

// A token that is really a sign-in of a Claude subscription stays where it is, and the connection with it.
func TestAConnectionWithAClaudeSignInStays(t *testing.T) {
	for _, before := range []string{"", "Bearer "} {
		kv := secretstest.New()
		d := syncMachine(t, &syncHub{kv: kv})
		connBefore(t, d, "c1", "https://jira.example.com", before+"sk-ant-"+"oat01-"+strings.Repeat("y", 40))
		_, out := connSyncCall(t, d, "POST", "/sync", "")
		here, _ := out["sync"].(map[string]any)["here"].([]any)
		if len(here) != 1 || here[0].(map[string]any)["reason"] != connections.StaySignIn || !safeFor(d).store.Local.Has("conn-c1") {
			t.Fatalf("%v", out)
		}
		if raw, _ := json.Marshal(kv.Data); strings.Contains(string(raw), "sk-ant-") || strings.Contains(string(raw), "c1") {
			t.Fatalf("the hub has %s", raw)
		}
	}
}
