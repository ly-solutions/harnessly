package sources_test

import (
	"context"
	"testing"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// testAckFeed is testFeed whose poll acknowledges (connectors.AckPoller), as an ack recipe (hse_changes) is.
type testAckFeed struct{ testFeed }

func init() { connectors.Register(testAckFeed{}) }

func (testAckFeed) Spec() connectors.Spec {
	sp := testFeed{}.Spec()
	sp.ID = "testackfeed"
	return sp
}

func (testAckFeed) Acks(connectors.Instance) bool { return true }

// the holder tells the class of a source by its connector, and the hub takes it for the connection, so the
// ack rule of rebinding holds for an acknowledging poll; a cursor source stays cursor.
func TestHolderTellsTheClassOfItsSources(t *testing.T) {
	r := newRig(t)
	name, _ := newFeed(t)
	ack, _ := r.connectionWith(map[string]string{"connector": "testackfeed"}, `{"config":{"feed":"`+name+`"}}`)
	cur, _ := r.connection(name)
	if ack.SourceClass != hubproto.ClassCursor {
		t.Fatalf("a new connection is %q", ack.SourceClass)
	}
	a := r.machine("")
	r.tick()
	r.eventually("both run", func() bool { a.beat(); return len(a.m.Running()) == 2 })
	class := func(id string) string {
		c, err := r.svc.Connection(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return c.SourceClass
	}
	r.eventually("the acknowledging connection is ack", func() bool {
		a.beat()
		return class(ack.ID) == hubproto.ClassAck
	})
	if got := class(cur.ID); got != hubproto.ClassCursor {
		t.Fatalf("a cursor connection became %q", got)
	}
}
