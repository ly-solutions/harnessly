package sources_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ly-solutions/harnessly/internal/connectors"
	_ "github.com/ly-solutions/harnessly/internal/connectors/folder"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// A and B have separate runtimes and signed hub links. Only B is bound to the folder.
func TestHubDefaultCallerReadsOnPinnedMachine(t *testing.T) {
	r := newRig(t)
	r.prep = func(mc *machine) {
		mc.m.Caller = mc.m.NativeRead
		mc.m.ListTools = func(_ context.Context, b hubproto.Binding) ([]hubproto.ConnTool, error) {
			return connectors.NativeReadTools(b), nil
		}
	}
	a := r.machine("")
	b := r.machine("")
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("only-on-holder"), 0600); err != nil {
		t.Fatal(err)
	}
	input := hubproto.ConnRequest{Op: hubproto.ConnOpCreateSource, Cutover: &hubproto.Cutover{Kind: "connector", Origin: "cx-test", Account: "folder-one", Class: hubproto.ClassExclusive, Config: map[string]string{"connector": "folder"}, Spec: json.RawMessage(`{"connector":"folder","config":{"path":"~"}}`)}}
	code, ans, e := r.connPost(b.ag, input)
	if code != 200 || ans.Cutover == nil {
		t.Fatalf("create: %d %s", code, e)
	}
	id := ans.Cutover.Connection
	r.eventually("capable origin selected by hub", func() bool {
		_ = r.svc.Tick(context.Background())
		return r.binding(id).Machine == b.ag.MachineID && b.m.Running()[id] > 0
	})
	b.ag.Handle(hubproto.OpConnCallPinned, func(c hubtest.Call) (any, error) {
		raw, _ := json.Marshal(c.Params)
		var got hubproto.ConnCall
		if err := json.Unmarshal(raw, &got); err != nil {
			return nil, err
		}
		return b.m.Call(context.Background(), got), nil
	})
	code, cat, e := r.connPost(a.ag, hubproto.ConnRequest{Op: hubproto.ConnOpTools})
	if code != 200 || len(cat.Connections) != 1 {
		t.Fatalf("catalog: %d %s", code, e)
	}
	rc := cat.Connections[0]
	req := call("from-a", id)
	req.Op = hubproto.ConnOpCallPinned
	req.Call.Version = rc.Version
	req.Call.Tool = "file"
	req.Call.Args = json.RawMessage(`{"path":"note.txt"}`)
	code, ans, e = r.connPost(a.ag, req)
	if code != http.StatusOK || ans.Call == nil || !strings.Contains(string(ans.Call.Result), "only-on-holder") || len(a.m.Running()) != 0 {
		t.Fatalf("routed read: %d %s %+v", code, e, ans.Call)
	}
	epoch := r.binding(id).Epoch
	_, again, _ := r.connPost(b.ag, input)
	if again.Cutover == nil || again.Cutover.Connection != id || r.binding(id).Epoch != epoch {
		t.Fatal("retry changed placement")
	}
	code, _, e = r.connPost(b.ag, hubproto.ConnRequest{Op: hubproto.ConnOpForgetSource, Connection: id, OriginID: "cx-test"})
	if code != 200 {
		t.Fatalf("forget: %d %s", code, e)
	}
	code, _, _ = r.connPost(a.ag, req)
	if code != 404 {
		t.Fatalf("disconnected source still callable: %d", code)
	}
}

// A test-only actor: its receipt identifies the bound instance without an external side effect.
type receiptFeed struct{ testFeed }

func init() { connectors.Register(receiptFeed{}) }
func (receiptFeed) Spec() connectors.Spec {
	sp := testFeed{}.Spec()
	sp.ID = "receipt-feed"
	sp.Actions = []connectors.Action{{Name: "send", Title: connectors.T("Send", "Отправить"), Args: []connectors.Arg{{Name: "text", Required: true}}}}
	return sp
}
func (receiptFeed) Act(_ context.Context, in connectors.Instance, _ string, args map[string]string) (connectors.Result, error) {
	return connectors.Result{Text: in.Config["feed"] + ":" + args["text"]}, nil
}

type signedActionLink struct {
	connectors.HubLink
	r *rig
	a *machine
}

func (l signedActionLink) Catalog(context.Context) ([]hubproto.RemoteConn, error) {
	status, ans, e := l.r.connPost(l.a.ag, hubproto.ConnRequest{Op: hubproto.ConnOpTools})
	if status != 200 {
		return nil, fmt.Errorf("catalog: %d %s", status, e)
	}
	return ans.Connections, nil
}
func (l signedActionLink) ApprovedAction(_ context.Context, rc hubproto.RemoteConn, id, chat, action string, args map[string]string) (string, error) {
	req := call(id, rc.ID)
	req.Op = hubproto.ConnOpApprovedAction
	req.Call.Version = rc.Version
	req.Call.Tool = action
	req.Call.Chat = chat
	req.Call.Args, _ = json.Marshal(args)
	status, ans, e := l.r.connPost(l.a.ag, req)
	if status != 200 || ans.Call == nil || ans.Call.Outcome != hubproto.CallOK {
		return "", fmt.Errorf("call: %d %s %+v", status, e, ans.Call)
	}
	var text string
	err := json.Unmarshal(ans.Call.Result, &text)
	return text, err
}
func TestHubDefaultApprovedActionOnPinnedMachine(t *testing.T) {
	r := newRig(t)
	r.prep = func(mc *machine) { mc.m.Caller = mc.m.NativeRead }
	a, b := r.machine(""), r.machine("")
	link := signedActionLink{r: r, a: a}
	a.svc.Hub = link
	feed, _ := newFeed(t)
	raw, _ := json.Marshal(connectors.SourceSpec{Connector: "receipt-feed", Config: map[string]string{"feed": feed}})
	create := hubproto.ConnRequest{Op: hubproto.ConnOpCreateSource, Cutover: &hubproto.Cutover{Kind: "connector", Origin: "cx-receipt", Account: "test-receipt", Class: hubproto.ClassExclusive, Config: map[string]string{"connector": "receipt-feed"}, Spec: raw}}
	status, ans, e := r.connPost(b.ag, create)
	if status != 200 || ans.Cutover == nil {
		t.Fatalf("create: %d %s", status, e)
	}
	id := ans.Cutover.Connection
	r.eventually("action holder B", func() bool {
		_ = r.svc.Tick(context.Background())
		return r.binding(id).Machine == b.ag.MachineID && b.m.Running()[id] > 0
	})
	var calls atomic.Int32
	b.ag.Handle(hubproto.OpConnApprovedAction, func(c hubtest.Call) (any, error) {
		raw, _ := json.Marshal(c.Params)
		var got hubproto.ConnCall
		if err := json.Unmarshal(raw, &got); err != nil {
			return nil, err
		}
		return b.m.CallApproved(context.Background(), got, func(ctx context.Context, binding hubproto.Binding, action string, args json.RawMessage) (json.RawMessage, error) {
			calls.Add(1)
			if got.Chat != "" {
				return nil, fmt.Errorf("foreign chat delivered as local")
			}
			return b.m.NativeAct(ctx, binding, got.Chat, action, args)
		}), nil
	})
	a.svc.ConfirmActions = func() bool { return true }
	ctx := context.Background()
	args := map[string]string{"text": "approved"}
	offer := func() connectors.Proposal {
		p, err := a.svc.ProposeRouted(ctx, id, "send", args, "reason", connectors.By{Conv: "on-A"})
		if err != nil || p.State != connectors.Waiting || p.Conv != "on-A" {
			t.Fatalf("proposal %+v %v", p, err)
		}
		return p
	}
	p := offer()
	args["text"] = "changed"
	if calls.Load() != 0 {
		t.Fatal("ran without approval")
	}
	done, err := a.svc.Answer(ctx, p.ID, true)
	if err != nil || done.State != connectors.Done || done.Result != feed+":approved" || calls.Load() != 1 || len(a.m.Running()) != 0 {
		t.Fatalf("result %+v, calls=%d, err=%v", done, calls.Load(), err)
	}
	p = offer()
	status, _, e = r.connPost(b.ag, hubproto.ConnRequest{Op: hubproto.ConnOpEditSource, Connection: id, OriginID: "cx-receipt", Edit: &hubproto.OriginEdit{Name: "changed"}})
	if status != 200 {
		t.Fatalf("rename %d %s", status, e)
	}
	done, _ = a.svc.Answer(ctx, p.ID, true)
	if done.State == connectors.Done || calls.Load() != 1 {
		t.Fatal("stale approval ran", done)
	}
}

func TestHubDefaultRecipeEditKeepsBinding(t *testing.T) {
	r := cutoverRig(t)
	owner, other := r.machine(""), r.machine("")
	old := connectors.LocalRecipeSpec(map[string]string{"recipe": "{}", "server": "account:mcp:one"})
	next := connectors.LocalRecipeSpec(map[string]string{"recipe": "{\"v\":2}", "server": "account:mcp:one"})
	in := hubproto.Cutover{Kind: hubproto.CutoverLocalRecipe, Origin: "cx-recipe", Class: hubproto.ClassExclusive, Account: "machine-recipe", Name: "test", Config: map[string]string{"connector": "mcp-recipe", hubproto.ConfigLocalAccount: "account:mcp:one"}, Spec: old}
	status, ans, e := r.connPost(owner.ag, hubproto.ConnRequest{Op: hubproto.ConnOpCreateSource, Cutover: &in})
	if status != 200 || ans.Cutover == nil {
		t.Fatalf("create: %d %s", status, e)
	}
	id := ans.Cutover.Connection
	edit := hubproto.ConnRequest{Op: hubproto.ConnOpEditSource, Connection: id, OriginID: in.Origin, Edit: &hubproto.OriginEdit{Previous: old, Next: next}}
	if status, _, _ := r.connPost(other.ag, edit); status != 404 {
		t.Fatalf("foreign edit %d", status)
	}
	for i := 0; i < 2; i++ {
		if status, _, e := r.connPost(owner.ag, edit); status != 200 {
			t.Fatalf("edit #%d: %d %s", i, status, e)
		}
	}
	edit.Edit.Next = connectors.LocalRecipeSpec(map[string]string{"recipe": "third"})
	if status, _, _ := r.connPost(owner.ag, edit); status != 409 {
		t.Fatalf("stale comparison %d", status)
	}
	c, err := r.svc.Connection(context.Background(), id)
	if err != nil || c.Version != 2 || c.Config[hubproto.ConfigLocalAccount] != "account:mcp:one" {
		t.Fatalf("edit changed bound account or revision: %+v %v", c, err)
	}
	if status, _, _ := r.connPost(other.ag, hubproto.ConnRequest{Op: hubproto.ConnOpForgetSource, Connection: id, OriginID: in.Origin}); status != 404 {
		t.Fatalf("foreign disconnect %d", status)
	}
}
