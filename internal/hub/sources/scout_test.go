package sources_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"sync/atomic"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestScoutVerifiesReadsBeforeApprovalAndKeepsDisabledSource(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	var calls atomic.Int64
	r.prep = func(mc *machine) {
		mc.m.ListTools = func(context.Context, hubproto.Binding) ([]hubproto.ConnTool, error) {
			return []hubproto.ConnTool{
				{Name: "list_builds", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
				{Name: "upsert_many_builds", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
			}, nil
		}
		mc.m.Caller = func(_ context.Context, _ hubproto.Binding, tool string, _ json.RawMessage) (json.RawMessage, error) {
			if tool != "list_builds" {
				return nil, fmt.Errorf("unexpected call to %s", tool)
			}
			calls.Add(1)
			return json.RawMessage(`{"structuredContent":{"items":[{"id":"a1","title":"Release ready"}]}}`), nil
		}
	}
	c, err := r.svc.CreateConnection(ctx, sources.Connection{Owner: r.owner.ID, Kind: "mcp", Name: "Build monitor", Managed: true})
	if err != nil {
		t.Fatal(err)
	}
	holder := r.machine("")
	holder.ag.Handle(hubproto.OpConnCallPinned, func(call hubtest.Call) (any, error) {
		payload, err := json.Marshal(call.Params)
		if err != nil {
			return nil, err
		}
		var input hubproto.ConnCall
		if err := json.Unmarshal(payload, &input); err != nil {
			return nil, err
		}
		return holder.m.Call(ctx, input), nil
	})

	r.bound(c, holder)
	r.eventually("catalog published", func() bool {
		tools, err := r.svc.Tools(ctx, c.ID)
		return err == nil && len(tools) == 2
	})
	choices := []sources.ScoutChoice{{ID: "tool:upsert_many_builds"}, {ID: "tool:list_builds"}}
	got, err := r.svc.FinishScout(ctx, c.Owner, c.ID, c.Version, choices)
	if err != nil || len(got) != 1 || calls.Load() != 3 {
		t.Fatalf("scout: %+v, %v; %d provider calls", got, err, calls.Load())
	}
	if err := r.svc.ScoutAction(ctx, c.Owner, got[0].ID, "scout_off"); err != nil {
		t.Fatal(err)
	}
	if enabled, err := r.svc.FinishScout(ctx, c.Owner, c.ID, c.Version, choices); err != nil || len(enabled) != 0 {
		t.Fatalf("disabled trigger reenabled: %+v, %v", enabled, err)
	}
	first, err := r.svc.DraftScoutSelection(ctx, c.Owner, c.ID, c.Version, choices[1], "choice-a")
	if err != nil || len(first) != 1 {
		t.Fatalf("first explicit draft: %+v, %v", first, err)
	}
	second, err := r.svc.DraftScoutSelection(ctx, c.Owner, c.ID, c.Version, choices[1], "choice-b")
	if err != nil || len(second) != 1 || first[0].ID == second[0].ID || first[0].ID == got[0].ID {
		t.Fatalf("second explicit draft: %+v, %v", second, err)
	}
	if err := r.s.DB.Tx(ctx, func(tx store.Store) error {
		return r.svc.SetScoutSelectionEnabled(ctx, tx.Q(), c.Owner, c.ID, second[0].ID, true)
	}); err != nil {
		t.Fatal(err)
	}
	var firstEnabled, secondEnabled int
	if err := r.s.DB.QueryRow(ctx, "SELECT enabled FROM sources WHERE id=?", first[0].ID).Scan(&firstEnabled); err != nil {
		t.Fatal(err)
	}
	if err := r.s.DB.QueryRow(ctx, "SELECT enabled FROM sources WHERE id=?", second[0].ID).Scan(&secondEnabled); err != nil {
		t.Fatal(err)
	}
	if firstEnabled != 0 || secondEnabled != 1 {
		t.Fatalf("explicit draft states: first %d, second %d", firstEnabled, secondEnabled)
	}

}
