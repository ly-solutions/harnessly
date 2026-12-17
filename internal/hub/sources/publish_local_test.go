package sources_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/switches"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func publish(origin, name string) hubproto.ConnRequest {
	return hubproto.ConnRequest{Op: hubproto.ConnOpPublishLocal, Publish: &hubproto.PublishLocal{Origin: origin, Kind: hubproto.LocalMCP, Name: name}}
}

// machine B publishes its own MCP server; an agent on A calls it through the hub and B answers with its keys.
func TestALocalConnectionOfBIsCalledFromA(t *testing.T) {
	r, calls := toolsRig(t)
	prep := r.prep
	r.prep = func(mc *machine) { prep(mc); mc.m.LocalTools = true }
	a := r.machine("")
	b := r.machine("")

	// The switch is off: nothing is published, nothing changes.
	if code, _, e := r.connPost(b.ag, publish("srv-1", "Своё MCP")); code != http.StatusForbidden || e != "local_tools_off" {
		t.Fatalf("publish with the switch off: %d %s, want 403 local_tools_off", code, e)
	}
	if err := r.s.Hub.Switches.Set(context.Background(), switches.ConnectionsLocalTools, "owner@example.com", "*", true, "", "test"); err != nil {
		t.Fatal(err)
	}
	code, ans, e := r.connPost(b.ag, publish("srv-1", "Своё MCP"))
	if code != http.StatusOK || ans.Published == "" {
		t.Fatalf("publish: %d %s %+v", code, e, ans)
	}
	id := ans.Published
	if _, again, _ := r.connPost(b.ag, publish("srv-1", "Своё MCP")); again.Published != id {
		t.Fatalf("publishing again made %q, want the same %q", again.Published, id)
	}
	// A same-named server of A is its own connection, never a stand-in for B's.
	_, own, _ := r.connPost(a.ag, publish("srv-1", "Своё MCP"))
	if own.Published == "" || own.Published == id {
		t.Fatalf("A's own server got %q, B's is %q", own.Published, id)
	}
	if got := r.binding(id); got.Machine != b.ag.MachineID {
		t.Fatalf("binding %+v, want pinned to B", got)
	}
	// Each machine sees its own server under the same local catalog
	// alias. A scheduled read must retain the corresponding managed ID.
	for _, pair := range []struct{ machine, local, remote string }{
		{a.ag.MachineID, own.Published, id}, {b.ag.MachineID, id, own.Published},
	} {
		caller := sources.Caller{User: r.owner.ID, Machine: pair.machine}
		refs, err := r.svc.ManagedIDs(context.Background(), caller)
		if err != nil || refs["mcp-srv-1"] != pair.local || refs["hub-"+pair.remote] != pair.remote || refs["hub-"+pair.local] != "" {
			t.Fatalf("wrong machine binding: %v %v", refs, err)
		}
	}
	for _, by := range []sources.Caller{{User: r.owner.ID}, {User: "unrelated", Machine: b.ag.MachineID}} {
		ids, err := r.svc.ManagedIDs(context.Background(), by)
		if err != nil || ids["mcp-srv-1"] != "" {
			t.Fatalf("out-of-scope alias %v %v", ids, err)
		}
	}

	var found hubproto.RemoteConn
	r.eventually("B's tools are in A's catalog", func() bool {
		_, cat, _ := r.connPost(a.ag, hubproto.ConnRequest{Op: hubproto.ConnOpTools})
		for _, rc := range cat.Connections {
			if rc.ID == id && len(rc.Tools) == 1 && rc.Online {
				found = rc
				return true
			}
		}
		return false
	})
	if found.Held || found.Local != hubproto.LocalMCP || found.OriginID != "srv-1" {
		t.Fatalf("A sees %+v, want B's local mcp srv-1 held elsewhere", found)
	}
	code, ans, e = r.connPost(a.ag, call("l-1", id))
	if code != http.StatusOK || ans.Call == nil || ans.Call.Outcome != hubproto.CallOK {
		t.Fatalf("A's call: %d %s %+v", code, e, ans.Call)
	}
	var res struct{ Content []struct{ Text string } }
	_ = json.Unmarshal(ans.Call.Result, &res)
	if len(res.Content) != 1 || res.Content[0].Text != `echo {"text":"hi"} from `+b.ag.MachineID {
		t.Fatalf("result %s, want B's answer", ans.Call.Result)
	}

	// The keys stay on B: the hub's safe gives A nothing of this connection.
	if code, _ := r.safeCall(a.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: id}); code == http.StatusOK {
		t.Fatal("A got a key of B's connection")
	}

	// B leaves: the call waits for B and says so; it never moves to A, however long B is gone.
	b.crash()
	b.offline()
	before := calls.Load()
	if code, _, e := r.connPost(a.ag, call("l-2", id)); code != http.StatusServiceUnavailable || e != hubproto.ConnOffline {
		t.Fatalf("B offline: %d %s, want conn_offline", code, e)
	}
	r.s.Clock.Advance(sources.DemandOffline + time.Minute)
	if code, _, e := r.connPost(a.ag, call("l-3", id)); code != http.StatusServiceUnavailable || e != hubproto.ConnOffline {
		t.Fatalf("B gone long: %d %s, want conn_offline", code, e)
	}
	if got := r.binding(id); got.Machine != b.ag.MachineID {
		t.Fatalf("binding %+v, want still B's", got)
	}
	if calls.Load() != before {
		t.Fatal("a call was answered while B was offline")
	}

	// A cannot take it back for itself either.
	if code, _, _ := r.connPost(a.ag, hubproto.ConnRequest{Op: hubproto.ConnOpRelease, Connection: id}); code == http.StatusOK {
		t.Fatal("A released B's published connection")
	}
}
