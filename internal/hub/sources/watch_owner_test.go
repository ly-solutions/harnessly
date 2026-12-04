package sources_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

func TestWatchBrokerRejectsForeignAndUnlistedConnections(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	other := r.s.SignIn("other@example.com")
	makeConn := func(owner string) string {
		t.Helper()
		c, err := r.svc.CreateConnection(ctx, sources.Connection{Owner: owner, Name: "Example", Kind: "mcp", Managed: true})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	foreign := makeConn(other.ID)
	own := makeConn(r.owner.ID)
	// Even an accidentally allowlisted ID must remain private to its owner.
	broker := r.svc.WatchBroker(r.owner.ID, "test-watch", []string{foreign})
	for _, id := range []string{foreign, own} {
		got, err := broker(ctx, scriptbox.FilterRequest{
			Operation: "call", Connection: id, Target: "list_records", Args: json.RawMessage(`{}`),
		})
		if err == nil || got != nil || err.Error() != "watch filter: connection read denied" {
			t.Fatalf("read of %q did not fail at authorization: %s %v", id, got, err)
		}
	}
}
