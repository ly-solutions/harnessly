package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

const mcpFixture = "fixture-mcp-token"

// mcpBefore leaves a service as a machine had it before the sync: the list without marks, the credentials in the
// machine's own file.
func mcpBefore(t *testing.T, d deps, srv mcpconn.Server, cred string) {
	t.Helper()
	srv.State, srv.Enabled, srv.CreatedAt = mcpconn.StateOK, true, time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	raw, _ := json.Marshal(map[string]any{"version": 1, "servers": []mcpconn.Server{srv}})
	if err := os.WriteFile(filepath.Join(d.DataDir, "mcp-connections.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if cred == "" {
		return
	}
	if _, _, err := safeFor(d).store.Local.Put("mcp-"+srv.ID, cred); err != nil {
		t.Fatal(err)
	}
}

func personSyncCall(t *testing.T, d deps, method, path, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "http://machine.example"+platformAPI+"/sync"+path, strings.NewReader(body))
	r.Header.Set("Origin", "http://machine.example")
	return serveJSON(t, personSyncRoutes(d), r)
}

func mcpDemo(id string) mcpconn.Server {
	return mcpconn.Server{ID: id, Name: "Calendar", Slug: "calendar", URL: "https://mcp.example.com/mcp", Transport: mcpconn.HTTP, Auth: mcpconn.AuthHeader, HeaderName: "Authorization"}
}

// A service of one machine is on the other with its sign-in, its credentials are nowhere but in the safe, and a removal
// goes the same way back.
func TestMCPServicesFollowThePerson(t *testing.T) {
	kv := secretstest.New()
	a, b := syncMachine(t, &syncHub{kv: kv}), syncMachine(t, &syncHub{kv: kv})
	const id = "m0123456789ab"
	mcpBefore(t, a, mcpDemo(id), `{"header":"Bearer `+mcpFixture+`"}`)
	for _, d := range []deps{a, b} {
		if code, out := personSyncCall(t, d, "POST", "/mcp", ""); code != 200 || syncState(out) != "ok" {
			t.Fatalf("%d %v", code, out)
		}
	}
	if safeFor(a).store.Local.Has("mcp-"+id) || !strings.Contains(kv.Data["p/mcp-"+id]["value"], mcpFixture) {
		t.Fatal("the credentials did not move into the safe")
	}
	if rec := kv.Data["p/"+secrets.SysMCP]["value"]; !strings.Contains(rec, id) || strings.Contains(rec, mcpFixture) {
		t.Fatalf("the record: %s", rec)
	}
	h, err := mcpFor(b).Authorize(context.Background(), id)
	if err != nil || h.Get("Authorization") != "Bearer "+mcpFixture {
		t.Fatalf("the other machine does not sign in: %v", err)
	}
	r := httptest.NewRequest("GET", "http://machine.example"+platformAPI+"/mcp?catalog=0", nil)
	_, out := serveJSON(t, mcpRoutesOf(b, mcpFor(b), nil, nil, nil), r)
	if raw, _ := json.Marshal(out); !strings.Contains(string(raw), `"shared":["`+id+`"]`) || strings.Contains(string(raw), mcpFixture) {
		t.Fatalf("the list of the page: %s", raw)
	}
	// The machine it was connected on offers it to the hub's tools, not the one that took it.
	key := [2]string{hubproto.LocalMCP, id}
	if localPublishable(a)[key] == "" || localPublishable(b)[key] != "" {
		t.Fatalf("offered: %v %v", localPublishable(a), localPublishable(b))
	}
	if err := mcpFor(b).Remove(id); err != nil {
		t.Fatal(err)
	}
	for _, d := range []deps{b, a} {
		if err := mcpFor(d).Sync(); err != nil {
			t.Fatal(err)
		}
	}
	if list, _ := mcpFor(a).List(); len(list) != 0 || kv.Data["p/mcp-"+id] != nil {
		t.Fatal("the removal did not come")
	}
}

// Through the real way to the hub: two runtimes, one-time refresh tokens, a hub that goes away after the service
// answered, and a runtime that starts again before the new sign-in is in the safe.
func TestMCPSignInIsRenewedOnOneMachineAtATime(t *testing.T) {
	kv := secretstest.New()
	var mu sync.Mutex
	n, revoked := 1, false
	var after func()
	as := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		if revoked || r.PostForm.Get("refresh_token") != fmt.Sprintf("rt-%d", n) {
			revoked = true
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		n++
		secretJSON(w, http.StatusOK, map[string]any{"access_token": fmt.Sprintf("at-%d", n), "refresh_token": fmt.Sprintf("rt-%d", n), "expires_in": 3600})
		if after != nil {
			after()
		}
	}))
	defer as.Close()
	ha, hb := &syncHub{kv: kv}, &syncHub{kv: kv}
	a, b := syncMachine(t, ha), syncMachine(t, hb)
	const id = "m0123456789ab"
	srv := mcpDemo(id)
	srv.Auth, srv.HeaderName = mcpconn.AuthOAuth, ""
	cred, _ := json.Marshal(map[string]any{"oauth": map[string]any{"clientId": "c", "accessToken": "at-1", "refreshToken": "rt-1",
		"expiresAt": time.Now().Add(-time.Minute), "tokenEndpoint": as.URL + "/token", "resource": "", "authServer": as.URL}})
	mcpBefore(t, a, srv, string(cred))
	for _, d := range []deps{a, b} {
		if err := mcpFor(d).Sync(); err != nil {
			t.Fatal(err)
		}
	}
	token := func(d deps) string {
		t.Helper()
		h, err := mcpFor(d).Authorize(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimPrefix(h.Get("Authorization"), "Bearer ")
	}
	var wg sync.WaitGroup
	got := make([]string, 2)
	for i, d := range []deps{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if h, err := mcpFor(d).Authorize(context.Background(), id); err == nil {
				got[i] = h.Get("Authorization")
			}
		}()
	}
	wg.Wait()
	if got[0] != "Bearer at-2" || got[1] != "Bearer at-2" {
		t.Fatalf("both at once: %q", got)
	}

	mu.Lock()
	after = func() { ha.refuseAll(secrets.ReasonUnavailable) }
	mu.Unlock()
	if h, err := mcpFor(a).Reauthorize(context.Background(), id); err != nil || h.Get("Authorization") != "Bearer at-3" {
		t.Fatalf("the hub away after the answer: %v %v", h, err)
	}
	if strings.Contains(kv.Data["p/mcp-"+id]["value"], "at-3") {
		t.Fatal("the safe has the new one already")
	}
	if raw, _ := os.ReadFile(filepath.Join(a.DataDir, "secrets", "secrets.json")); strings.Contains(string(raw), "rt-3") {
		t.Fatal("the new sign-in lies open on the disk")
	}
	mcpsMu.Lock()
	delete(mcpsFor, a.CLI) // the runtime starts again
	mcpsMu.Unlock()
	if token(a) != "at-3" {
		t.Fatal("the renewal did not outlive a restart")
	}
	ha.refuseAll("")
	if err := mcpFor(a).Sync(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(kv.Data["p/mcp-"+id]["value"], "rt-3") {
		t.Fatal("back, the new sign-in did not go to the safe")
	}
	if h, err := mcpFor(b).Reauthorize(context.Background(), id); err != nil || h.Get("Authorization") != "Bearer at-3" {
		t.Fatalf("the other machine: %v %v", h, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if n != 3 || revoked {
		t.Fatalf("renewed %d times, revoked %v", n-1, revoked)
	}
}

// A declined sign-in card takes back what it made and nothing else: a service the person's other machines work with
// stays on all of them, though this one is signed out.
func TestDeclinedSignInKeepsASharedService(t *testing.T) {
	t.Setenv("RUNTIME_GOOGLE_OAUTH_CLIENT_ID", "fixture-client")
	t.Setenv("RUNTIME_GOOGLE_OAUTH_CLIENT_SECRET", "fixture-client-secret")
	kv := secretstest.New()
	a, b := syncMachine(t, &syncHub{kv: kv}), syncMachine(t, &syncHub{kv: kv})
	const id = "m0123456789ab"
	srv := mcpconn.Server{ID: id, Name: "Google Calendar", Slug: "google-calendar", CatalogID: "google-calendar", Transport: mcpconn.HTTP,
		URL: "https://mcp.example.com/mcp", Auth: mcpconn.AuthOAuth}
	for _, e := range mcpFor(a).Catalog() {
		if e.ID == srv.CatalogID {
			srv.Transport, srv.URL = e.Transport, e.URL
		}
	}
	cred, _ := json.Marshal(map[string]any{"oauth": map[string]any{"clientId": "c", "accessToken": mcpFixture, "refreshToken": "rt-1",
		"expiresAt": time.Now().Add(time.Hour), "tokenEndpoint": "https://as.example.com/token", "resource": "", "authServer": "https://as.example.com"}})
	mcpBefore(t, a, srv, string(cred))
	for _, d := range []deps{a, b} {
		if err := mcpFor(d).Sync(); err != nil {
			t.Fatal(err)
		}
	}
	// The sign-in failed on this machine alone.
	file := filepath.Join(b.DataDir, "mcp-connections.json")
	raw, _ := os.ReadFile(file)
	out := strings.Replace(string(raw), `"state": "unreachable"`, `"state": "signin"`, 1)
	if out == string(raw) {
		t.Fatalf("the service did not come: %s", raw)
	}
	if err := os.WriteFile(file, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}

	cx, ms := connectorsFor(b), mcpFor(b)
	propose := proposeConfirmerWithCleanup(cx, ms, func(context.Context) connectors.By { return connectors.By{Conv: "chat-1"} })
	// card is a card the person pressed «sign in» on.
	card := func(o mcpconn.ConfirmOAuth) connectors.Proposal {
		t.Helper()
		ans, err := propose(context.Background(), mcpconn.ConfirmRequest{Name: "Google Calendar", OAuth: &o}, 0)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "http://machine.example"+platformAPI+"/mcp/proposal/"+ans.ID+"/start-signin", strings.NewReader(`{"origin":"http://machine.example"}`))
		r.Header.Set("Origin", "http://machine.example")
		if code, out := serveJSON(t, mcpRoutesOf(b, ms, nil, nil, nil), r); code != 200 {
			t.Fatalf("%d %v", code, out)
		}
		p, ok := cx.GetProposal(ans.ID)
		if !ok || p.OAuth.ServerID == "" {
			t.Fatalf("no server on the card: %+v", p)
		}
		return p
	}
	p := card(mcpconn.ConfirmOAuth{CatalogID: srv.CatalogID})
	if p.OAuth.ServerID != id {
		t.Fatalf("signs in to %s", p.OAuth.ServerID)
	}
	dropDeclined(ms, p.OAuth)
	for _, d := range []deps{b, a} {
		if err := mcpFor(d).Sync(); err != nil {
			t.Fatal(err)
		}
		if _, err := mcpFor(d).GetExact(id); err != nil {
			t.Fatalf("declined on one machine, and the service is gone: %v", err)
		}
	}
	if kv.Data["p/mcp-"+id] == nil {
		t.Fatal("its credentials are gone from the safe")
	}

	// A second account the card itself made goes with the card.
	p = card(mcpconn.ConfirmOAuth{AnotherAccountOf: id, AccountName: "Second"})
	if p.OAuth.ServerID == id || !p.OAuth.Made {
		t.Fatalf("%+v", p.OAuth)
	}
	changed := make(chan struct{}, 1)
	defer ms.OnChange(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})()
	if _, err := cx.Answer(context.Background(), p.ID, false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("the account of a declined card stays")
	}
	if list, _ := ms.List(); len(list) != 1 || list[0].ID != id {
		t.Fatalf("left: %+v", list)
	}
}

func TestSyncMCPSetting(t *testing.T) {
	h := &syncHub{kv: secretstest.New()}
	d := syncMachine(t, h)
	mcpBefore(t, d, mcpDemo("m0123456789ab"), `{"header":"Bearer `+mcpFixture+`"}`)
	item := mcpSyncItem(d)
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
	if code, out := personSyncCall(t, d, "PUT", "/mcp", `{"on":false}`); code != 200 || syncState(out) != "off" {
		t.Fatalf("%d %v", code, out)
	}
	is("off")
	n := len(h.calls)
	if err := mcpFor(d).Sync(); err != nil || len(h.calls) != n {
		t.Fatalf("off, and the hub was asked: %v %v", err, h.calls[n:])
	}
	t.Setenv(mcpSyncEnv, "on")
	is("on")
	if code, out := personSyncCall(t, d, "PUT", "/mcp", `{"on":false}`); code != http.StatusConflict || out["error"] != "pinned" {
		t.Fatalf("%d %v", code, out)
	}
	t.Setenv(mcpSyncEnv, "")
	if err := item.Set("on"); err != nil {
		t.Fatal(err)
	}
	if got := item.State(); len(got) != 2 || !strings.HasPrefix(got[1], "Last sync: ") {
		t.Fatalf("%q", got)
	}
	for _, c := range []struct{ reason, code, state, words string }{
		{secrets.ReasonDenied, agent.SafeRecordOff, "refused", "mcp-shared"},
		{secrets.ReasonDenied, agent.SafeRelink, "refused", "Accept it"},
		{secrets.ReasonUnavailable, "", "away", "does not answer"},
	} {
		h.reason, h.code = c.reason, c.code
		_, out := personSyncCall(t, d, "POST", "/mcp", "")
		if msg, _ := out["sync"].(map[string]any)["message"].(string); syncState(out) != c.state || !strings.Contains(msg, c.words) {
			t.Errorf("%s: %v", c.code, out["sync"])
		}
	}
	h.reason, h.code, h.noLeases = "", "", true
	if _, out := personSyncCall(t, d, "POST", "/mcp", ""); syncState(out) != "older-hub" || !strings.Contains(fmt.Sprint(out["sync"]), "not renewed meanwhile") {
		t.Errorf("a hub without leases, with a service that is shared: %v", out["sync"])
	}
	_, all := personSyncCall(t, d, "GET", "", "")
	if all["mcp"] == nil {
		t.Errorf("not in Settings → Machines: %v", all)
	}
}

// Every reason a service stays by has words of its own in both languages.
func TestMCPLeftWords(t *testing.T) {
	for _, lang := range []string{"en", "ru"} {
		t.Setenv("RUNTIME_LOCALE", lang)
		seen := map[string]bool{mcpLeftWhy(mcpconn.Left{}, true): true}
		for _, r := range []string{mcpconn.StayPrivate, mcpconn.StayAgent, mcpconn.StayProgram, mcpconn.StayAddress, mcpconn.StayFile, mcpconn.StayClaude,
			mcpconn.StaySignIn, mcpconn.StayClash, mcpconn.StayHeld, mcpconn.StayNoSecret, mcpconn.StayNoProgram, mcpconn.StayNewer,
			mcpconn.StayTwo, mcpconn.StayNamed} {
			w := mcpLeftMessage(mcpconn.Left{Reason: r, Program: "npx", Secret: "deploy"}, false)
			if seen[w] {
				t.Errorf("%s: %s has no words", lang, r)
			}
			seen[w] = true
			if there := mcpLeftMessage(mcpconn.Left{Reason: r, Machine: "box"}, false); !strings.Contains(there, "box") {
				t.Errorf("%s: %q does not name the machine", lang, there)
			}
		}
	}
}
