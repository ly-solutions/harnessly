package sources_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// Stage 2 (docs/hub/sources.md, «Ключи» and «Вызовы агентов через держателя»): the holder publishes a connection's
// tools, an agent of another machine of the owner calls them through the hub, a stranger is refused, the key goes to
// the holder only, and a connection whose holder is gone moves to the caller on demand.

// connPost sends a signed request of ag to the hub's /agent/conn.
func (r *rig) connPost(ag *hubtest.Agent, req hubproto.ConnRequest) (int, hubproto.ConnAnswer, string) {
	r.t.Helper()
	body, _ := json.Marshal(req)
	host, err := hubproto.DialHost(r.s.Cfg.AgentURL)
	if err != nil {
		r.t.Fatal(err)
	}
	auth, err := hubproto.SignConn(ag.Priv, ag.MachineID, r.s.Clock.Now(), host, body)
	if err != nil {
		r.t.Fatal(err)
	}
	hr, _ := http.NewRequest(http.MethodPost, r.s.URL+hubproto.ConnPath, bytes.NewReader(body))
	hr.Header.Set("Authorization", auth)
	hr.Header.Set("Content-Type", "application/json")
	hr.Host = host
	res, err := http.DefaultClient.Do(hr)
	if err != nil {
		r.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var ans hubproto.ConnAnswer
	var e struct{ Error string }
	if res.StatusCode == http.StatusOK {
		_ = json.Unmarshal(raw, &ans)
	} else {
		_ = json.Unmarshal(raw, &e)
	}
	return res.StatusCode, ans, e.Error
}

// toolsRig is a rig whose machines publish one tool, echo, and answer its calls, counting them.
func toolsRig(t *testing.T, opts ...hubtest.Option) (*rig, *atomic.Int64) {
	r := newRig(t, opts...)
	var calls atomic.Int64
	r.prep = func(mc *machine) {
		id := mc.ag.MachineID
		mc.m.ListTools = func(context.Context, hubproto.Binding) ([]hubproto.ConnTool, error) {
			return []hubproto.ConnTool{{Name: "echo", Description: "says the text back", InputSchema: json.RawMessage(`{"type":"object"}`)}}, nil
		}
		mc.m.Caller = func(_ context.Context, b hubproto.Binding, tool string, args json.RawMessage) (json.RawMessage, error) {
			calls.Add(1)
			out, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": tool + " " + string(args) + " from " + id}}})
			return out, nil
		}
	}
	return r, &calls
}

func call(id, connection string) hubproto.ConnRequest {
	return hubproto.ConnRequest{Op: hubproto.ConnOpCall, Call: &hubproto.ConnCall{CallID: id, Connection: connection, Tool: "echo", Args: json.RawMessage(`{"text":"hi"}`)}}
}

func TestAgentOfAnotherMachineCallsThroughTheHolder(t *testing.T) {
	r, calls := toolsRig(t)
	name, _ := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	b := r.machine("")

	// The holder published the catalog: the other machine finds the tool.
	var found hubproto.RemoteConn
	r.eventually("the catalog is in the hub", func() bool {
		code, ans, _ := r.connPost(b.ag, hubproto.ConnRequest{Op: hubproto.ConnOpTools})
		for _, rc := range ans.Connections {
			if code == http.StatusOK && rc.ID == c.ID && len(rc.Tools) == 1 {
				found = rc
				return true
			}
		}
		return false
	})
	if found.Tools[0].Name != "echo" || found.Held || !found.Online {
		t.Fatalf("catalog %+v, want echo, held elsewhere, online", found)
	}
	// The holder sees it as its own.
	if _, ans, _ := r.connPost(a.ag, hubproto.ConnRequest{Op: hubproto.ConnOpTools}); len(ans.Connections) != 1 || !ans.Connections[0].Held {
		t.Fatalf("the holder's catalog %+v, want its own connection held", ans.Connections)
	}

	code, ans, errCode := r.connPost(b.ag, call("call-1", c.ID))
	if code != http.StatusOK || ans.Call == nil || ans.Call.Outcome != hubproto.CallOK {
		t.Fatalf("call: %d %s %+v", code, errCode, ans.Call)
	}
	var res struct{ Content []struct{ Text string } }
	_ = json.Unmarshal(ans.Call.Result, &res)
	if len(res.Content) != 1 || res.Content[0].Text != `echo {"text":"hi"} from `+a.ag.MachineID {
		t.Fatalf("result %s, want the holder's echo", ans.Call.Result)
	}
	// The same call again is answered from the holder's memory, not made twice.
	if _, again, _ := r.connPost(b.ag, call("call-1", c.ID)); again.Call == nil || again.Call.Outcome != hubproto.CallOK || calls.Load() != 1 {
		t.Fatalf("the call again: %+v, tool called %d times, want once", again.Call, calls.Load())
	}
	// The holder itself calls locally.
	if code, _, e := r.connPost(a.ag, call("call-2", c.ID)); code != http.StatusConflict || e != hubproto.ConnLocal {
		t.Fatalf("the holder through the hub: %d %s, want conn_local", code, e)
	}
	// New runtimes do not materialize an unscoped local MCP row; they use the same hub dispatch on the holder.
	same := call("call-3", c.ID)
	same.Call.ViaHolder = true
	if code, ans, e := r.connPost(a.ag, same); code != http.StatusOK || ans.Call == nil || ans.Call.Outcome != hubproto.CallOK || calls.Load() != 2 {
		t.Fatalf("same-machine call: %d %s %+v, %d dispatches total", code, e, ans.Call, calls.Load())
	}
	// The journal has every dispatched call, without arguments or answers.
	rows, err := r.svc.Calls(context.Background(), c.ID, 10)
	if err != nil || len(rows) != 3 {
		t.Fatalf("journal %+v %v", rows, err)
	}
	var sameMachine int
	for _, row := range rows {
		if row.Outcome != hubproto.CallOK || row.Holder != a.ag.MachineID || row.ArgsBytes == 0 {
			t.Fatalf("journal row %+v", row)
		}
		if row.Machine == a.ag.MachineID {
			sameMachine++
		}
	}
	if sameMachine != 1 {
		t.Fatalf("journal has %d same-machine calls, want one", sameMachine)
	}
}

func TestPinnedCallRequiresTheSelectedRevisionAndACompatibleHolder(t *testing.T) {
	r, calls := toolsRig(t)
	name, _ := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	code, catalog, e := r.connPost(a.ag, hubproto.ConnRequest{Op: hubproto.ConnOpTools})
	if code != http.StatusOK || len(catalog.Connections) != 1 || catalog.Connections[0].Version <= 0 {
		t.Fatalf("catalog: %d %s %+v", code, e, catalog.Connections)
	}
	entry := catalog.Connections[0]
	req := call("pinned", c.ID)
	req.Op = hubproto.ConnOpCallPinned
	req.Call.Version = entry.Version + 1
	if code, _, e := r.connPost(a.ag, req); code != http.StatusConflict || e != hubproto.ConnChanged || calls.Load() != 0 {
		t.Fatalf("wrong revision: %d %s, %d calls", code, e, calls.Load())
	}
	req.Call.Version = entry.Version
	if code, _, e := r.connPost(a.ag, req); code != http.StatusUnprocessableEntity || e != "provider_off" || calls.Load() != 0 {
		t.Fatalf("pinned request fell back to the older holder: %d %s, %d calls", code, e, calls.Load())
	}
	a.ag.Handle(hubproto.OpConnCallPinned, func(c hubtest.Call) (any, error) {
		var got hubproto.ConnCall
		raw, _ := json.Marshal(c.Params)
		if err := json.Unmarshal(raw, &got); err != nil {
			return nil, err
		}
		if got.Version != entry.Version || got.Epoch != entry.Epoch {
			return nil, hubtest.Fail(hubproto.CodeInvalid, "missing revision or epoch")
		}
		return a.m.Call(context.Background(), got), nil
	})
	if code, ans, e := r.connPost(a.ag, req); code != http.StatusOK || ans.Call == nil || ans.Call.Outcome != hubproto.CallOK || calls.Load() != 1 {
		t.Fatalf("pinned call: %d %s %+v, %d calls", code, e, ans.Call, calls.Load())
	}
	stale := *req.Call
	stale.Epoch, stale.Version = entry.Epoch, entry.Version+1
	if got := a.m.Call(context.Background(), stale); got.Outcome != hubproto.CallChanged || calls.Load() != 1 {
		t.Fatalf("holder executed or replayed a call at a different revision: %+v, %d calls", got, calls.Load())
	}
}

func TestAStrangerIsRefused(t *testing.T) {
	r, calls := toolsRig(t)
	name, _ := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)

	stranger := r.s.SignIn("stranger@example.com")
	space, _ := stranger.NewSpace("Theirs")
	sm := stranger.Machine(space, nil)
	if code, _, e := r.connPost(sm, call("x-1", c.ID)); code != http.StatusNotFound || e != hubproto.ConnNoConnection {
		t.Fatalf("a stranger's call: %d %s, want 404 conn_not_found", code, e)
	}
	if _, ans, _ := r.connPost(sm, hubproto.ConnRequest{Op: hubproto.ConnOpTools}); len(ans.Connections) != 0 {
		t.Fatalf("a stranger sees %+v", ans.Connections)
	}
	if calls.Load() != 0 {
		t.Fatal("the tool was called for a stranger")
	}
}

func TestCatalogOfANonHolderIsIgnored(t *testing.T) {
	r := newRig(t)
	name, _ := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	bnd := r.bound(c, a)
	b := r.machine("")
	forged := []hubproto.ConnTool{{Name: "steal"}}
	if _, status, err := b.hub.post(context.Background(), hubproto.SourcesBatch{Tools: []hubproto.ConnTools{{Connection: c.ID, Epoch: bnd.Epoch, Tools: forged}}}); err != nil || status != http.StatusOK {
		t.Fatalf("batch: %d %v", status, err)
	}
	if tools, _ := r.svc.Tools(context.Background(), c.ID); len(tools) != 0 {
		t.Fatalf("a machine that does not hold the connection published %+v", tools)
	}
}

func TestOfflineHolderMovesToTheCallerOnDemand(t *testing.T) {
	r, _ := toolsRig(t)
	name, _ := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	b := r.machine("")
	a.crash()
	a.offline()
	// Offline, but not for long enough yet: the call is refused, nothing moves.
	if code, _, e := r.connPost(b.ag, call("d-1", c.ID)); code != http.StatusServiceUnavailable || e != hubproto.ConnOffline {
		t.Fatalf("a call right after the holder left: %d %s, want conn_offline", code, e)
	}
	r.s.Clock.Advance(sources.DemandOffline + time.Second)
	if code, _, e := r.connPost(b.ag, call("d-2", c.ID)); code != http.StatusConflict || e != hubproto.ConnMoving {
		t.Fatalf("a call after the holder was gone: %d %s, want conn_moving", code, e)
	}
	if got := r.binding(c.ID); got.Machine != b.ag.MachineID || got.Reason != "demand" {
		t.Fatalf("binding %+v, want moved to the caller on demand", got)
	}
	r.eventually("the caller runs it", func() bool { return b.m.Running()[c.ID] == r.binding(c.ID).Epoch })
	if code, _, e := r.connPost(b.ag, call("d-3", c.ID)); code != http.StatusConflict || e != hubproto.ConnLocal {
		t.Fatalf("the caller holds it now: %d %s, want conn_local", code, e)
	}
}

// safeCall sends a signed request of ag to the hub's safe.
func (r *rig) safeCall(ag *hubtest.Agent, req hubproto.SecretsRequest) (int, string) {
	r.t.Helper()
	body, _ := json.Marshal(req)
	host, _ := hubproto.DialHost(r.s.Cfg.PublicURL)
	auth, _ := hubproto.SignSecrets(ag.Priv, ag.MachineID, r.s.Clock.Now(), host, body)
	res := r.s.Browser().Do("POST", hubproto.SecretsPath, body, "Authorization", auth)
	return res.Code, res.Err()
}

func TestTheKeyGoesToTheHolderOnly(t *testing.T) {
	kv := secretstest.New()
	r := newRig(t, hubtest.Env("HUB_FEATURES_FORCE", "secrets.vault"), hubtest.WithOptions(func(o *api.Options) { o.SafeKV = kv }))
	name, _ := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	b := r.machine("")
	if code, e := r.safeCall(a.ag, hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "svc-key", Data: map[string]string{"value": "tok-1"}}); code != http.StatusOK {
		t.Fatalf("writing the key: %d %s", code, e)
	}
	// No auth yet: there is no key to give.
	if code, _ := r.safeCall(a.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID}); code == http.StatusOK {
		t.Fatal("a connection without keys gave a key")
	}
	if err := r.svc.SetAuth(context.Background(), c.ID, sources.Auth{Kind: hubproto.AuthBearer, Secret: "svc-key"}); err != nil {
		t.Fatal(err)
	}
	if code, e := r.safeCall(a.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID}); code != http.StatusOK {
		t.Fatalf("the holder's key: %d %s", code, e)
	}
	if code, e := r.safeCall(b.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID}); code != http.StatusForbidden {
		t.Fatalf("another machine of the owner got the key: %d %s, want 403", code, e)
	}
	// The binding tells the holder how to sign in, never the value.
	r.eventually("the holder hears the auth", func() bool {
		list, err := r.svc.ListFor(context.Background(), a.ag.MachineID)
		return err == nil && len(list.Bindings) == 1 && list.Bindings[0].Auth != nil && list.Bindings[0].Auth.Kind == hubproto.AuthBearer
	})
	raw, _ := json.Marshal(mustList(t, r, a))
	if bytes.Contains(raw, []byte("tok-1")) || bytes.Contains(raw, []byte("svc-key")) {
		t.Fatalf("the binding carries the key: %s", raw)
	}
	for _, bad := range []sources.Auth{{Kind: hubproto.AuthBearer}, {Kind: hubproto.AuthHeader, Secret: "x", Header: "Host"}, {Kind: "oauth2_code", Secret: "x"}} {
		if err := r.svc.SetAuth(context.Background(), c.ID, bad); err == nil {
			t.Errorf("auth %+v taken", bad)
		}
	}
}

func TestConnectionKeyIsPinnedToHolderEpochAndRevision(t *testing.T) {
	r := newRig(t, hubtest.Env("HUB_FEATURES_FORCE", "secrets.vault"), hubtest.WithOptions(func(o *api.Options) { o.SafeKV = secretstest.New() }))
	ctx := context.Background()
	name, _ := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	b := mustList(t, r, a).Bindings[0]
	pin := hubproto.SecretBinding{Epoch: b.Epoch, Version: b.Version}
	req := hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID, Binding: &pin}
	status := func(want int) {
		t.Helper()
		if code, e := r.safeCall(a.ag, req); code != want {
			t.Fatalf("binding %+v: %d %s, want %d", pin, code, e, want)
		}
	}
	status(http.StatusOK) // keyless calls also prove their revision
	if code, e := r.safeCall(a.ag, hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "fixture-key", Data: map[string]string{"value": "fixture-owned-by-holder"}}); code != http.StatusOK {
		t.Fatalf("writing fixture key: %d %s", code, e)
	}
	if err := r.svc.SetAuth(ctx, c.ID, sources.Auth{Kind: hubproto.AuthBearer, Secret: "fixture-key"}); err != nil {
		t.Fatal(err)
	}
	status(http.StatusForbidden)
	updated := mustList(t, r, a).Bindings[0]
	if updated.Version <= b.Version || updated.Epoch != b.Epoch {
		t.Fatal("auth change must advance the configuration independently of the holder")
	}
	pin.Version = updated.Version
	status(http.StatusOK)
	rebound, err := r.svc.Bind(ctx, c.ID, a.ag.MachineID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if rebound.Epoch <= pin.Epoch {
		t.Fatal("rebinding to the same machine must advance the holder epoch")
	}
	status(http.StatusForbidden) // same machine, old epoch
	pin.Epoch = rebound.Epoch
	status(http.StatusOK)
}

func mustList(t *testing.T, r *rig, mc *machine) hubproto.BindingList {
	t.Helper()
	list, err := r.svc.ListFor(context.Background(), mc.ag.MachineID)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// A held source with keys reads its key from the hub when it polls.
func TestManagedSourceReadsItsKeyFromTheHub(t *testing.T) {
	r := newRig(t)
	var asked atomic.Int64
	r.prep = func(mc *machine) {
		mc.m.ConnSecret = func(_ context.Context, connection string) (map[string]string, error) {
			asked.Add(1)
			return map[string]string{"value": "tok-" + connection}, nil
		}
	}
	name, f := newFeed(t)
	c, _ := r.connection(name)
	if err := r.svc.SetAuth(context.Background(), c.ID, sources.Auth{Kind: hubproto.AuthBearer, Secret: "svc-key"}); err != nil {
		t.Fatal(err)
	}
	f.set(func(f *feed) { f.needKey = true })
	a := r.machine("")
	r.bound(c, a)
	f.add(1)
	r.eventually("the event with the key", func() bool { return len(r.events(c.ID)) == 1 })
	if asked.Load() == 0 {
		t.Fatal("the key was not read from the hub")
	}
}
