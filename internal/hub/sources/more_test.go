package sources_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"

	_ "github.com/ly-solutions/harnessly/internal/connectors/rss"
)

// An RSS feed as a managed connection, end to end: the hub binds it, the machine's real rss connector polls it, the new
// item reaches the journal.
func TestRSSFeedAsAManagedConnection(t *testing.T) {
	var mu sync.Mutex
	items := []string{"first"}
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>t</title>`)
		for _, it := range items {
			fmt.Fprintf(&b, `<item><title>%s</title><guid>%s</guid><link>https://example.com/%s</link></item>`, it, it, it)
		}
		b.WriteString(`</channel></rss>`)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(b.String()))
	}))
	defer feed.Close()
	r := newRig(t)
	c, src := r.connectionWith(map[string]string{"connector": "rss"}, `{"config":{"url":"`+feed.URL+`"}}`)
	a := r.machine("")
	r.bound(c, a)
	r.eventually("the feed learned", func() bool { return a.m.Polls(src.ID) >= 2 })
	mu.Lock()
	items = append([]string{"second"}, items...)
	mu.Unlock()
	r.eventually("the new item journaled", func() bool { return len(r.events(c.ID)) == 1 })
	e := r.events(c.ID)[0]
	if e.Type != "feed.item" || e.Source != "rss" || e.URL != "https://example.com/second" {
		t.Fatalf("event %+v", e)
	}
}

// Scenario: two replicas on one database (Postgres in CI) — the machine's link is on B, its commits go to A, A leads
// and reaches the machine through B.
func TestTwoReplicasLinkOnBCommitToA(t *testing.T) {
	const secret, key = "secretsecretsecretsecret", "keykeykeykeykeykeykeykeykeykeykeykey"
	common := []hubtest.Option{hubtest.Env("HUB_REPLICAS", "on"), hubtest.Env("HUB_REPLICA_SECRET", secret), hubtest.Env("HUB_SECRET_KEY", key),
		hubtest.Env("HUB_EVENT_BUS", "on"), hubtest.WithOptions(func(o *api.Options) { o.SourcesManual = true })}
	a := hubtest.New(t, common...)
	// B answers the agents under the same public address as A: one deployment behind one name.
	b := hubtest.New(t, append([]hubtest.Option{hubtest.WithDB(a.DB), hubtest.Env("HUB_PUBLIC_URL", a.URL)}, common...)...)
	owner := a.SignIn("owner@example.com")
	space, _ := owner.NewSpace("Home")
	r := &rig{t: t, s: b, owner: owner, space: space, svc: a.Hub.Sources}
	r.svc.LeadSince(a.Clock.Now().Add(-time.Hour))
	name, f := newFeed(t)
	c, src := r.connection(name)
	mc := r.machineVia("", a.URL)
	r.eventually("A sees the link held by B", func() bool { l := a.Hub.Registry.Get(mc.ag.MachineID); return l != nil && l.Remote() })
	r.bound(c, mc)
	if len(mc.ag.Calls(hubproto.OpConnBind)) == 0 {
		t.Fatal("conn.bind did not reach the machine through B")
	}
	f.add(2)
	r.eventually("the events journaled through A", func() bool { return len(r.events(c.ID)) == 2 })
	if st := r.state(src.ID); st.Seq == 0 || st.Cursor != "2" {
		t.Fatalf("state %+v", st)
	}
}

// TestMeasureCommits measures the commits a hub applies per second on its database (HUB_SOURCES_MEASURE=1; SQLite, or
// the Postgres of HUB_TEST_POSTGRES_URL): sequential commits of one source, and parallel ones of 8 sources, each commit
// with 10 events, through Service.Commit (the transaction of the protocol, without HTTP).
func TestMeasureCommits(t *testing.T) {
	if os.Getenv("HUB_SOURCES_MEASURE") == "" {
		t.Skip("HUB_SOURCES_MEASURE=1 measures")
	}
	r := newRig(t)
	a := r.machine("")
	ctx := context.Background()
	type src struct {
		c     sources.Connection
		s     sources.Source
		epoch int64
		seq   int64
	}
	var all []*src
	for range 8 {
		c, s := r.connectionWith(map[string]string{"connector": "testfeed"}, `{"config":{"feed":"none"}}`)
		b, err := r.svc.Bind(ctx, c.ID, a.ag.MachineID, "measure")
		if err != nil {
			t.Fatal(err)
		}
		a.crash() // the machine's runner stays out of the way
		all = append(all, &src{c: c, s: s, epoch: b.Epoch})
	}
	commit := func(x *src, n int) {
		evs := make([]hubproto.SourceEvent, 10)
		for i := range evs {
			evs[i] = hubproto.SourceEvent{Type: "feed.item", Ext: fmt.Sprintf("%s-%d-%d", x.s.ID, n, i)}
		}
		cm := hubproto.Commit{Connection: x.c.ID, Epoch: x.epoch, Source: x.s.ID, BaseSeq: x.seq, Events: evs, State: hubproto.FrameState{Cursor: fmt.Sprint(n)}}
		cm.CommitID = hubproto.CommitID(cm.BaseSeq, cm.Events, cm.State)
		res, err := r.svc.Commit(ctx, a.ag.MachineID, cm)
		if err != nil || res.Result != hubproto.CommitOK {
			t.Errorf("commit: %+v %v", res, err)
			return
		}
		x.seq = res.Seq
	}
	const seqN = 300
	began := time.Now()
	for n := range seqN {
		commit(all[0], n)
	}
	seqRate := float64(seqN) / time.Since(began).Seconds()
	const parN = 100
	began = time.Now()
	var wg sync.WaitGroup
	for _, x := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range parN {
				commit(x, seqN+n)
			}
		}()
	}
	wg.Wait()
	parRate := float64(parN*len(all)) / time.Since(began).Seconds()
	db := "sqlite"
	if os.Getenv("HUB_TEST_POSTGRES_URL") != "" {
		db = "postgres"
	}
	t.Logf("MEASURE %s: sequential %.0f commits/s (%.0f events/s); 8 sources in parallel %.0f commits/s (%.0f events/s)", db, seqRate, seqRate*10, parRate, parRate*10)
}

// A connection goes only to a machine that meets the requirements of the connection and of its sources' versions.
func TestPlacementHonoursTheRequirementsOfTheVersions(t *testing.T) {
	r := newRig(t)
	c, _ := r.connectionWith(map[string]string{"connector": "testfeed"}, `{"config":{"feed":"none"},"requires":["uvx"]}`)
	a := r.machine("")
	r.tick()
	if b := r.binding(c.ID); b.Machine != "" || !strings.Contains(b.Waiting, "uvx") {
		t.Fatalf("binding %+v, want it waiting for a machine with uvx", b)
	}
	// Stop the background sender before posting the capability change: beat() may
	// otherwise observe an earlier, already in-flight beat without uvx.
	a.crash()
	if _, status, err := a.hub.post(context.Background(), hubproto.SourcesBatch{Beat: &hubproto.Beat{Caps: []string{"uvx"}}}); err != nil || status != http.StatusOK {
		t.Fatalf("uvx beat: HTTP %d, %v", status, err)
	}
	r.tick()
	if b := r.binding(c.ID); b.Machine != a.ag.MachineID {
		t.Fatalf("binding %+v, want a once it has uvx", b)
	}
}

// By default nothing changes: a machine that speaks the protocol but holds no managed connection is told nothing, and
// its runtime sends nothing.
func TestAMachineWithoutBindingsHearsAndSendsNothing(t *testing.T) {
	r := newRig(t)
	a := r.machine("")
	time.Sleep(200 * time.Millisecond)
	if n := len(a.ag.Calls(hubproto.OpConnSync)); n != 0 {
		t.Fatalf("%d conn.sync to a machine without bindings", n)
	}
	if n := len(a.hub.commits()); n != 0 || len(a.hub.sent) != 0 {
		t.Fatalf("the runtime sent %d batches", len(a.hub.sent))
	}
}

// The first managed connection of an owner wakes the owner's machines: they get their list and report what they can run.
func TestTheFirstManagedConnectionWakesTheOwnersMachines(t *testing.T) {
	r := newRig(t)
	a := r.machine("")
	_, _ = r.connectionWith(map[string]string{"connector": "testfeed"}, `{"config":{"feed":"none"}}`)
	r.eventually("a gets its list", func() bool { return len(a.ag.Calls(hubproto.OpConnSync)) > 0 })
	r.eventually("a beats", func() bool {
		a.hub.mu.Lock()
		defer a.hub.mu.Unlock()
		return len(a.hub.sent) > 0
	})
}
