package sources_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Stage 3 (docs/hub/sources.md «Переезд»): a machine's own connection moves to the hub without a loss or a double,
// goes back, a second machine with the same account is only offered a merge, and a machine switched off after the move
// hands the connection to another.

func init() { connectors.MovableConnectors = append(connectors.MovableConnectors, "testfeed") }

// rigHub is a machine's link to the hub for the cutover: its signed /agent/conn and the owner's safe.
type rigHub struct{ mc *machine }

func (h rigHub) do(req hubproto.ConnRequest) (hubproto.ConnAnswer, error) {
	code, ans, e := h.mc.r.connPost(h.mc.ag, req)
	if code != http.StatusOK {
		return ans, fmt.Errorf("the hub answered %d %s", code, e)
	}
	return ans, nil
}

func (h rigHub) Cutover(_ context.Context, c hubproto.Cutover) (hubproto.CutoverAnswer, error) {
	ans, err := h.do(hubproto.ConnRequest{Op: hubproto.ConnOpCutover, Cutover: &c})
	if err != nil || ans.Cutover == nil {
		return hubproto.CutoverAnswer{}, errors.Join(err, errors.New("no cutover answer"))
	}
	return *ans.Cutover, nil
}

func (h rigHub) Release(_ context.Context, id string) (hubproto.Release, error) {
	ans, err := h.do(hubproto.ConnRequest{Op: hubproto.ConnOpRelease, Connection: id})
	if err != nil || ans.Release == nil {
		return hubproto.Release{}, errors.Join(err, errors.New("no release answer"))
	}
	return *ans.Release, nil
}

func (h rigHub) PutSecret(_ context.Context, name, value string) error {
	if code, e := h.mc.r.safeCall(h.mc.ag, hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: name, Data: map[string]string{"value": value}}); code != http.StatusOK {
		return fmt.Errorf("safe %d %s", code, e)
	}
	return nil
}

func (h rigHub) Catalog(context.Context) ([]hubproto.RemoteConn, error) {
	ans, err := h.do(hubproto.ConnRequest{Op: hubproto.ConnOpTools})
	return ans.Connections, err
}

// local runs the machine's own runner too, its events journaled in the hub's bus with their fingerprints as the
// runtime sends them (agent.SendAutomationEvent), and gives its connectors service a link to the hub.
func (mc *machine) local() {
	r := mc.r
	mc.svc.Hub = rigHub{mc: mc}
	ctx, cancel := context.WithCancel(context.Background())
	mc.svc.Start(ctx, connectors.Hub(func(ctx context.Context, source, fp string, raw json.RawMessage) error {
		var ev struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		_ = json.Unmarshal(raw, &ev)
		_, _, err := r.s.Hub.Bus.Append(ctx, eventbus.Event{Owner: r.owner.ID, Source: source, Type: ev.Type, Ext: ev.ID, Fingerprint: fp,
			Via: []string{eventbus.ViaConnector}})
		return err
	}))
	r.t.Cleanup(func() { cancel(); mc.svc.WaitStopped() })
}

// items are the owner's journaled feed items, counted by their id.
func (r *rig) items() map[string]int {
	r.t.Helper()
	out := map[string]int{}
	after := int64(0)
	for {
		evs, err := r.s.Hub.Bus.List(context.Background(), eventbus.Query{Owner: r.owner.ID, After: after, Limit: 500})
		if err != nil {
			r.t.Fatal(err)
		}
		if len(evs) == 0 {
			return out
		}
		for _, e := range evs {
			after = e.Seq
			if e.Type == "feed.item" {
				out[e.Ext]++
			}
		}
	}
}

func (r *rig) wantItems(n int) {
	r.t.Helper()
	r.eventually(fmt.Sprintf("%d items journaled", n), func() bool { return len(r.items()) >= n })
	got := r.items()
	for i := 1; i <= n; i++ {
		if got["item-"+fmt.Sprint(i)] != 1 {
			r.t.Fatalf("item-%d journaled %d times: %v", i, got["item-"+fmt.Sprint(i)], got)
		}
	}
	if len(got) != n {
		r.t.Fatalf("journaled %v, want items 1..%d", got, n)
	}
}

// moved makes a local connection of the feed on mc, lets it read, and hands it to the hub.
func (r *rig) moved(mc *machine, feedName string) (connectors.Conn, sources.Connection) {
	r.t.Helper()
	ctx := context.Background()
	c, err := mc.svc.Connect(ctx, "testfeed", "a feed", map[string]string{"feed": feedName})
	if err != nil {
		r.t.Fatal(err)
	}
	return r.moveConn(mc, c)
}

func (r *rig) moveConn(mc *machine, c connectors.Conn) (connectors.Conn, sources.Connection) {
	r.t.Helper()
	moved, err := mc.svc.ToHub(context.Background(), c.ID, false)
	if err != nil {
		r.t.Fatal(err)
	}
	if moved.HubID == "" {
		r.t.Fatalf("not moved: %+v", moved)
	}
	hc, err := r.svc.Connection(context.Background(), moved.HubID)
	if err != nil {
		r.t.Fatal(err)
	}
	return moved, hc
}

func TestCutoverWithoutLossOrDoubles(t *testing.T) {
	r := newRig(t)
	a := r.machine("")
	a.local()
	name, f := newFeed(t)
	f.add(3)
	ctx := context.Background()
	c, err := a.svc.Connect(ctx, "testfeed", "a feed", map[string]string{"feed": name})
	if err != nil {
		t.Fatal(err)
	}
	r.wantItems(3)
	// Two more arrive just as the connection moves: whoever reads them, each is journaled once.
	f.add(2)
	moved, hc := r.moveConn(a, c)
	b := r.binding(hc.ID)
	if b.Machine != a.ag.MachineID || b.Epoch != 1 || b.Reason != sources.CutoverReason {
		t.Fatalf("binding %+v, want this machine with epoch 1", b)
	}
	if !hc.Managed || hc.Config[hubproto.ConfigOriginID] != c.ID || hc.Origin != a.ag.MachineID {
		t.Fatalf("connection %+v", hc)
	}
	r.eventually("the managed path runs it", func() bool { return a.m.Running()[hc.ID] == 1 })
	r.wantItems(5)
	f.add(2)
	r.wantItems(7)
	// The machine's runner leaves it alone; the page sees where it runs.
	views, _ := a.svc.Views(ctx)
	if len(views) != 1 || views[0].Hub == nil || !views[0].Hub.Here || views[0].Hub.Epoch != 1 {
		t.Fatalf("view %+v", views)
	}
	// The same move again (an answer lost, a second click) makes nothing new.
	again, err := a.svc.ToHub(ctx, moved.ID, false)
	if err != nil || again.HubID != hc.ID {
		t.Fatalf("again: %+v %v", again, err)
	}
	list, _ := r.svc.OwnConnections(ctx, r.owner.ID)
	if len(list) != 1 {
		t.Fatalf("connections in the hub: %d", len(list))
	}
}

func TestCutoverBackToTheMachine(t *testing.T) {
	r := newRig(t)
	a := r.machine("")
	a.local()
	name, f := newFeed(t)
	f.add(2)
	c, hc := r.moved(a, name)
	r.eventually("the managed path runs it", func() bool { return a.m.Running()[hc.ID] == 1 })
	r.wantItems(2)
	f.add(2)
	r.wantItems(4)
	back, err := a.svc.FromHub(context.Background(), c.ID)
	if err != nil || back.HubID != "" {
		t.Fatalf("back: %+v %v", back, err)
	}
	got, _ := r.svc.Connection(context.Background(), hc.ID)
	if got.Managed {
		t.Fatal("still managed")
	}
	r.eventually("the managed path let it go", func() bool { _, ok := a.m.Running()[hc.ID]; return !ok })
	// A late commit of the old binding is refused.
	if b := r.binding(hc.ID); b.Machine != "" || b.Epoch != 2 {
		t.Fatalf("binding after release %+v", b)
	}
	// The machine runs it again from the hub's cursor: the next items once, none of the old again.
	f.add(2)
	r.wantItems(6)
	f.add(1)
	time.Sleep(50 * time.Millisecond)
	if got := r.items(); got["item-1"] != 1 || got["item-4"] != 1 {
		t.Fatalf("doubled after the way back: %v", got)
	}
}

func TestSameAccountOnTwoMachinesIsOnlyOfferedAMerge(t *testing.T) {
	r := newRig(t)
	a := r.machine("")
	a.local()
	b := r.machine("")
	b.local()
	name, _ := newFeed(t)
	_, hc := r.moved(a, name)
	ctx := context.Background()
	cb, err := b.svc.Connect(ctx, "testfeed", "the same feed", map[string]string{"feed": name})
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.svc.ToHub(ctx, cb.ID, false)
	var offer *connectors.MergeOffer
	if !errors.As(err, &offer) || offer.Proposal.Connection != hc.ID {
		t.Fatalf("the second machine's move: %v, want a merge offer of %s", err, hc.ID)
	}
	list, _ := r.svc.OwnConnections(ctx, r.owner.ID)
	if len(list) != 1 {
		t.Fatalf("the hub made %d connections, want the one", len(list))
	}
	if cur, _ := b.svc.Get(cb.ID); cur.HubID != "" {
		t.Fatal("the second machine's connection moved")
	}
	// Merging drops the second machine's copy; the hub's connection stays.
	if err := b.svc.MergeHub(ctx, cb.ID, hc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Get(cb.ID); !errors.Is(err, connectors.ErrUnknown) {
		t.Fatalf("the copy stays: %v", err)
	}
}

func TestMachineOffAfterCutoverMovesToAnother(t *testing.T) {
	r := newRig(t)
	a := r.machine("")
	a.local()
	name, f := newFeed(t)
	f.add(2)
	_, hc := r.moved(a, name)
	r.eventually("the managed path runs it", func() bool { return a.m.Running()[hc.ID] == 1 })
	r.wantItems(2)
	b := r.machine("")
	// a is switched off: its link and its runtime are gone.
	a.crash()
	a.offline()
	r.s.Clock.Advance(sources.Grace + time.Second)
	r.tick()
	if got := r.binding(hc.ID); got.Machine != b.ag.MachineID || got.Epoch != 2 {
		t.Fatalf("binding %+v, want the second machine", got)
	}
	r.eventually("b runs it", func() bool { return b.m.Running()[hc.ID] == 2 })
	f.add(3)
	r.wantItems(5)
	if !slices.Contains(connectors.MovableConnectors, "testfeed") {
		t.Fatal("unreachable")
	}
}

// The person's API of the connections the hub keeps: only the owner lists, makes and switches them.
func TestPersonsConnectionsAPI(t *testing.T) {
	r := newRig(t)
	res := r.owner.Do("POST", "/api/connections", map[string]any{"kind": "connector", "name": "news", "config": map[string]string{"connector": "rss", "url": "https://example.com/feed"}})
	if res.Code != http.StatusCreated {
		t.Fatalf("create: %s", res)
	}
	var made struct{ Connection struct{ ID string } }
	res.JSON(&made)
	if res := r.owner.Do("POST", "/api/connections", map[string]any{"kind": "connector", "config": map[string]string{"safe.password": "x"}}); res.Code != http.StatusBadRequest {
		t.Fatalf("a secret's name in the settings: %s", res)
	}
	var list struct {
		Connections []struct {
			ID      string
			Managed bool
		}
	}
	r.owner.Do("GET", "/api/connections", nil).JSON(&list)
	if len(list.Connections) != 1 || list.Connections[0].ID != made.Connection.ID || list.Connections[0].Managed {
		t.Fatalf("list %+v", list)
	}
	stranger := r.s.SignIn("stranger@example.com")
	if res := stranger.Do("POST", "/api/connections/"+made.Connection.ID+"/managed", map[string]bool{"managed": true}); res.Code != http.StatusNotFound {
		t.Fatalf("a stranger switched it: %s", res)
	}
	var none struct{ Connections []any }
	stranger.Do("GET", "/api/connections", nil).JSON(&none)
	if len(none.Connections) != 0 {
		t.Fatalf("a stranger sees %v", none)
	}
	if res := r.owner.Do("POST", "/api/connections/"+made.Connection.ID+"/managed", map[string]bool{"managed": true}); res.Code != http.StatusOK {
		t.Fatalf("on: %s", res)
	}
	if c, _ := r.svc.Connection(context.Background(), made.Connection.ID); !c.Managed {
		t.Fatal("not managed")
	}
	if res := r.owner.Do("POST", "/api/connections/"+made.Connection.ID+"/managed", map[string]bool{"managed": false}); res.Code != http.StatusOK {
		t.Fatalf("off: %s", res)
	}
	if c, _ := r.svc.Connection(context.Background(), made.Connection.ID); c.Managed {
		t.Fatal("still managed")
	}
}
