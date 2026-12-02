package sources_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/telegram"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Scenarios of stage 5 (docs/hub/sources.md «Долгоживущие источники»): a bot's long poll as an ack source, an exclusive
// connection pinned to its machine, and the liveness of a watcher in the beat.

// fakeTelegram is the Bot API of one token: getUpdates hands the updates at or after its offset and forgets the ones
// before it (the offset acknowledges them). As Telegram does, a new getUpdates terminates the one still waiting (409 to
// it); it is a conflict when that one's reader is still there — two readers of one token.
type fakeTelegram struct {
	mu        sync.Mutex
	updates   []map[string]any
	cur       *tgPoll
	conflicts int
	polls     int
	acked     int64 // the highest offset seen: updates before it are acknowledged
}

type tgPoll struct {
	ctx  context.Context
	kill chan struct{}
}

func (f *fakeTelegram) add(ids ...int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		f.updates = append(f.updates, map[string]any{"update_id": id, "message": map[string]any{
			"message_id": id, "date": 1_800_000_000, "text": "hello " + strconv.FormatInt(id, 10),
			"chat": map[string]any{"id": 100, "type": "private"}, "from": map[string]any{"id": 7, "first_name": "Me"}}})
	}
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/getMe") {
		_, _ = io.WriteString(w, `{"ok":true,"result":{"id":42,"is_bot":true,"first_name":"Test","username":"testbot"}}`)
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/getUpdates") {
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
		return
	}
	var in struct {
		Offset int64 `json:"offset"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	p := &tgPoll{ctx: r.Context(), kill: make(chan struct{})}
	f.mu.Lock()
	f.polls++
	if old := f.cur; old != nil {
		close(old.kill)
		go func() {
			// A reader that went away a moment ago is no conflict; one still waiting is.
			select {
			case <-old.ctx.Done():
			case <-time.After(300 * time.Millisecond):
				f.mu.Lock()
				f.conflicts++
				f.mu.Unlock()
			}
		}()
	}
	f.cur = p
	f.acked = max(f.acked, in.Offset)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		if f.cur == p {
			f.cur = nil
		}
		f.mu.Unlock()
	}()
	deadline := time.Now().Add(150 * time.Millisecond)
	for {
		select {
		case <-p.kill:
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":409,"description":"Conflict: terminated by other getUpdates request"}`)
			return
		default:
		}
		f.mu.Lock()
		var out []map[string]any
		for _, u := range f.updates {
			if u["update_id"].(int64) >= in.Offset {
				out = append(out, u)
			}
		}
		f.mu.Unlock()
		if len(out) > 0 || time.Now().After(deadline) || r.Context().Err() != nil {
			raw, _ := json.Marshal(map[string]any{"ok": true, "result": out})
			_, _ = w.Write(raw)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *fakeTelegram) stats() (conflicts int, acked int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conflicts, f.acked
}

// botRig is a rig whose machines run the Telegram bot against fakeTelegram, its token from the hub's safe.
func botRig(t *testing.T) (*rig, *fakeTelegram) {
	t.Helper()
	tg := botTelegram(t)
	r := newRig(t)
	r.prep = func(mc *machine) {
		mc.m.ConnField = func(context.Context, string, string) (string, error) { return "123:token", nil }
		mc.m.Restart = 50 * time.Millisecond
	}
	return r, tg
}

// botTelegram serves the bot's API from a fakeTelegram for the test.
func botTelegram(t *testing.T) *fakeTelegram {
	t.Helper()
	tg := &fakeTelegram{}
	srv := httptest.NewServer(tg)
	t.Cleanup(srv.Close)
	old := telegram.API
	telegram.API = srv.URL
	t.Cleanup(func() { telegram.API = old })
	return tg
}

// botConn makes the managed bot, already bound to the person's chat (as a cutover would bring its record).
func (r *rig) botConn() (sources.Connection, sources.Source) {
	r.t.Helper()
	c, src := r.connectionWith(map[string]string{"connector": telegram.ID, sources.SafePrefix + "token": "bot-token"}, `{}`)
	memo, _ := json.Marshal(map[string]any{"chat": 100, "user": 7, "who": "Me"})
	if err := r.svc.SetStateForTest(context.Background(), src.ID, hubproto.FrameState{Memo: memo}); err != nil {
		r.t.Fatal(err)
	}
	return c, src
}

func (r *rig) class(id string) string {
	c, err := r.svc.Connection(context.Background(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return c.SourceClass
}

// Scenario: the bot's holder dies in the middle of a batch (read from Telegram, not yet taken by the hub) — nothing is
// lost, the offset was never acknowledged past what the hub took, and the new holder reads without a 409.
func TestBotHolderDiesMidBatchNothingLostNo409(t *testing.T) {
	r, tg := botRig(t)
	c, _ := r.botConn()
	a := r.machine("")
	r.bound(c, a)
	b := r.machine("")
	tg.add(1, 2, 3)
	r.eventually("three messages", func() bool { return len(r.events(c.ID)) == 3 })
	r.eventually("the bot is an ack source", func() bool { a.beat(); return r.class(c.ID) == hubproto.ClassAck })
	// The hub stops answering a: the next batch is read, its commit never taken.
	a.hub.setDown(true)
	tg.add(4, 5)
	r.eventually("a holds the batch in a frame", func() bool { frames, _, _ := a.m.Chain(sourceOf(r, c.ID)); return frames > 0 })
	if _, acked := tg.stats(); acked > 4 {
		t.Fatalf("Telegram was told %d: past what the hub took", acked)
	}
	a.crash()
	a.offline()
	r.s.Clock.Advance(sources.AckClassGrace + time.Minute)
	r.tick()
	if got := r.binding(c.ID); got.Machine != b.ag.MachineID {
		t.Fatalf("bound to %s after the holder died, want b", got.Machine)
	}
	r.eventually("five messages, none twice", func() bool { return len(r.events(c.ID)) == 5 })
	for ext, n := range exts(r.events(c.ID)) {
		if n != 1 {
			t.Fatalf("message %s %d times", ext, n)
		}
	}
	if conflicts, _ := tg.stats(); conflicts != 0 {
		t.Fatalf("%d answers 409: two readers of one token", conflicts)
	}
}

// Scenario: a holder cut off from the hub but alive stops reading the token by itself, before the new holder starts.
func TestBotHolderCutOffStopsBeforeTheNewStarts(t *testing.T) {
	r, tg := botRig(t)
	c, _ := r.botConn()
	a := r.machine("")
	r.bound(c, a)
	b := r.machine("")
	tg.add(1)
	r.eventually("the message", func() bool { return len(r.events(c.ID)) == 1 })
	r.eventually("the bot is an ack source", func() bool { a.beat(); return r.class(c.ID) == hubproto.ClassAck })
	// a keeps polling Telegram (nothing new) and hears nothing from the hub.
	a.hub.setDown(true)
	a.offline()
	r.s.Clock.Advance(sources.AckClassGrace + time.Minute)
	time.Sleep(600 * time.Millisecond) // a notices the hub's silence (its guard ticks)
	r.tick()
	if got := r.binding(c.ID); got.Machine != b.ag.MachineID {
		t.Fatalf("bound to %s, want b", got.Machine)
	}
	tg.add(2)
	r.eventually("the new message by b", func() bool { return len(r.events(c.ID)) == 2 })
	if conflicts, _ := tg.stats(); conflicts != 0 {
		t.Fatalf("%d answers 409: the old holder still read the token", conflicts)
	}
}

func sourceOf(r *rig, connection string) string {
	srcs, err := r.svc.Sources(context.Background(), connection)
	if err != nil || len(srcs) == 0 {
		r.t.Fatalf("sources of %s: %v", connection, err)
	}
	return srcs[0].ID
}

// Scenario: an exclusive connection's machine is off — it waits for that machine, the hub moves nothing even with
// another machine online, and the person moves it by hand.
func TestExclusiveWaitsForItsMachine(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	a := r.machine("")
	b := r.machine("")
	ctx := context.Background()
	c, err := r.svc.CreateConnection(ctx, sources.Connection{Owner: r.owner.ID, Kind: "connector", Name: "a session",
		Config: map[string]string{"connector": "testfeed"}, SourceClass: hubproto.ClassExclusive, Origin: a.ag.MachineID})
	if err != nil {
		t.Fatal(err)
	}
	src, _ := r.svc.AddSource(ctx, c.ID, "")
	hash, _ := r.svc.ProposeVersion(ctx, src.ID, json.RawMessage(`{"config":{"feed":"`+name+`"}}`), nil)
	if err := r.svc.ApproveVersion(ctx, src.ID, hash, r.owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.SetManaged(ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	r.bound(c, a) // placed on the machine it was made on, not the least loaded
	f.add(1)
	r.eventually("the event on a", func() bool { return len(r.events(c.ID)) == 1 })
	a.crash()
	a.offline()
	r.s.Clock.Advance(sources.UnplacedAlert + time.Minute)
	r.tick()
	got := r.binding(c.ID)
	if got.Machine != a.ag.MachineID || !strings.HasPrefix(got.Waiting, sources.WaitingMachine) {
		t.Fatalf("binding %+v: want it kept on a, waiting for it", got)
	}
	unplaced := false
	for _, al := range r.svc.Alerts() {
		unplaced = unplaced || (al.Kind == sources.AlertUnplaced && al.Connection == c.ID)
	}
	if !unplaced {
		t.Fatalf("no alert of the waiting connection: %+v", r.svc.Alerts())
	}
	// By hand to b.
	if _, err := r.svc.Move(ctx, sources.Caller{User: "someone-else"}, c.ID, b.ag.MachineID); err == nil {
		t.Fatal("another person moved the connection")
	}
	if _, err := r.svc.Move(ctx, sources.Caller{User: r.owner.ID}, c.ID, b.ag.MachineID); err != nil {
		t.Fatal(err)
	}
	if got := r.binding(c.ID); got.Machine != b.ag.MachineID || got.Reason != sources.ReasonManual || got.Waiting != "" {
		t.Fatalf("after the move %+v", got)
	}
	f.add(1)
	r.eventually("the event on b", func() bool { return len(r.events(c.ID)) == 2 })
}

// testWatch is a watcher of a test: "quiet" says it lives every few milliseconds and reads nothing; "hang" blocks
// without a word.
type testWatch struct{}

func init() { connectors.Register(testWatch{}) }

func (testWatch) Spec() connectors.Spec {
	return connectors.Spec{ID: "testwatch", Kind: connectors.Feed, Title: connectors.T("Test watch", "Тестовый наблюдатель"),
		Summary: connectors.T("A watcher", "Наблюдатель"), Events: []string{"feed.item"},
		Fields: []connectors.Field{{ID: "mode", Type: connectors.FieldText, Label: connectors.T("Mode", "Режим")}}}
}

func (testWatch) Check(context.Context, connectors.Instance) (connectors.Account, error) {
	return connectors.Account{Label: "test"}, nil
}

var watchRuns atomic.Int64

func (testWatch) Watch(ctx context.Context, in connectors.Instance, _ connectors.Cursor, _ connectors.Emit) error {
	watchRuns.Add(1)
	if in.Config["mode"] == "hang" {
		<-ctx.Done()
		return nil
	}
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			in.Alive()
		}
	}
}

// Scenario: a watcher's beat follows the liveness of its connection — a quiet one that lives stays, one that hangs
// moves (the stall rule), whatever it read.
func TestWatcherLivenessTellsAHangFromQuiet(t *testing.T) {
	r := newRig(t)
	quiet, qsrc := r.connectionWith(map[string]string{"connector": "testwatch", "mode": "quiet"}, `{}`)
	hung, hsrc := r.connectionWith(map[string]string{"connector": "testwatch", "mode": "hang"}, `{}`)
	a := r.machine("")
	r.tick()
	r.eventually("both run", func() bool { a.beat(); return len(a.m.Running()) == 2 })
	r.eventually("both acknowledged", func() bool { return r.binding(quiet.ID).AckedAt != 0 && r.binding(hung.ID).AckedAt != 0 })
	r.s.Clock.Advance(sources.StallMax + time.Minute)
	time.Sleep(200 * time.Millisecond) // the quiet one says it lives after the jump
	r.freshBeat(a, qsrc.ID, r.s.Clock.Now())
	before := r.binding(hung.ID).Epoch
	r.tick()
	if got := r.binding(quiet.ID); got.Reason == sources.ReasonStalled {
		t.Fatalf("a quiet watcher was taken for a hung one: %+v", got)
	}
	if got := r.binding(hung.ID); got.Epoch == before || got.Reason != sources.ReasonStalled {
		t.Fatalf("a hung watcher was not rebound: %+v (source %s)", got, hsrc.ID)
	}
}
