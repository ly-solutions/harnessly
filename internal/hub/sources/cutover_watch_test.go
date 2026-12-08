package sources_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/folder"
	"github.com/ly-solutions/harnessly/internal/connectors/telegram"
	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// The switch «Хаб управляет» for a bot (ack) and a folder (exclusive), stage 5 (docs/hub/sources.md «Переезд»): the
// machine's own long poll is over before the hub's path reads the token, no batch is lost, and an exclusive connection
// stays pinned to this machine with its own folder.

const testBotToken = "123456789:ZZbbccddeeffgghhiijjkkllmmnnooppqq"

// machineSafe is a machine's own safe in memory.
type machineSafe struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *machineSafe) Put(name, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[name] = value
	return nil
}

func (s *machineSafe) Reveal(name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[name]
	if !ok {
		return "", errors.New("not found")
	}
	return v, nil
}

func (s *machineSafe) Remove(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, name)
	return nil
}

// cutoverRig is a rig whose machines have their own safe, run their own connectors, and reach a hub with a safe; the
// managed path reads the moved keys from the hub's safe through the holder's field.
func cutoverRig(t *testing.T) *rig {
	t.Helper()
	kv := secretstest.New()
	r := newRig(t, hubtest.Env("HUB_FEATURES_FORCE", "secrets.vault"), hubtest.WithOptions(func(o *api.Options) { o.SafeKV = kv }))
	r.secrets = func() connectors.Secrets { return &machineSafe{m: map[string]string{}} }
	r.prep = func(mc *machine) {
		// The holder's read of a moved key, straight from the hub's safe (the holder-only answer is tested elsewhere).
		mc.m.ConnField = func(ctx context.Context, connection, field string) (string, error) {
			c, err := mc.r.s.Hub.Sources.Connection(ctx, connection)
			if err != nil {
				return "", err
			}
			_, got, err := mc.r.s.Hub.Safe.Do(ctx, c.Owner, hubproto.SecretsRequest{Op: hubproto.SecretsRead, Name: c.Config["safe."+field]})
			if err != nil {
				return "", err
			}
			return got["value"], nil
		}
		mc.m.Restart = 50 * time.Millisecond
	}
	return r
}

// Scenario: a bot moves to the hub by the switch — the consent card first, then its own long poll is over before the
// managed one starts: no 409, no batch lost or doubled across the move.
func TestBotCutoverNo409NoLoss(t *testing.T) {
	tg := botTelegram(t)
	r := cutoverRig(t)
	a := r.machine("")
	a.local()
	ctx := context.Background()
	c, err := a.svc.Connect(ctx, telegram.ID, "my bot", map[string]string{"token": testBotToken})
	if err != nil {
		t.Fatal(err)
	}
	// The bot is bound to the person's chat (its record on this machine).
	if err := os.WriteFile(filepath.Join(a.dir, "state", c.ID+".memo.json"), []byte(`{"username":"testbot","chat":100,"user":7,"who":"Me"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tg.add(1, 2)
	r.eventually("two messages on the machine's own path", func() bool { return len(r.messages()) == 2 })
	// The keys move only with the owner's yes.
	if _, err := a.svc.ToHub(ctx, c.ID, false); err == nil || !strings.Contains(err.Error(), "agrees") {
		t.Fatalf("moved without consent: %v", err)
	}
	tg.add(3)
	moved, err := a.svc.ToHub(ctx, c.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	hc, err := r.svc.Connection(ctx, moved.HubID)
	if err != nil {
		t.Fatal(err)
	}
	if hc.SourceClass != hubproto.ClassAck || hc.Origin != a.ag.MachineID {
		t.Fatalf("moved connection %+v, want ack from this machine", hc)
	}
	r.eventually("the managed path runs it", func() bool { return a.m.Running()[hc.ID] == 1 })
	tg.add(4)
	r.eventually("four messages, each once", func() bool { return len(r.messages()) == 4 })
	time.Sleep(300 * time.Millisecond)
	for id, n := range r.messages() {
		if n != 1 {
			t.Fatalf("message %s journaled %d times", id, n)
		}
	}
	if conflicts, _ := tg.stats(); conflicts != 0 {
		t.Fatalf("%d answers 409 across the move", conflicts)
	}
	// Back to the machine: the hub's path stops first.
	if _, err := a.svc.FromHub(ctx, moved.ID); err != nil {
		t.Fatal(err)
	}
	tg.add(5)
	r.eventually("the fifth on the machine's own path", func() bool { return len(r.messages()) == 5 })
	if conflicts, _ := tg.stats(); conflicts != 0 {
		t.Fatalf("%d answers 409 on the way back", conflicts)
	}
}

// messages are the bot's journaled messages by their id, whichever path told them.
func (r *rig) messages() map[string]int {
	r.t.Helper()
	out := map[string]int{}
	for _, e := range r.ownerEvents() {
		if e.Type == telegram.EventMessage {
			out[e.Ext]++
		}
	}
	return out
}

// Scenario: a folder (exclusive) moves to the hub pinned to this machine, keeps reading its own disk there, and its
// machine away makes it wait instead of moving.
func TestFolderCutoverIsPinnedToItsMachine(t *testing.T) {
	r := cutoverRig(t)
	a := r.machine("")
	a.local()
	b := r.machine("")
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "Notes")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := a.svc.Connect(ctx, folder.ID, "notes", map[string]string{"path": dir})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // the watcher learned the folder
	moved, err := a.svc.ToHub(ctx, c.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	hc, _ := r.svc.Connection(ctx, moved.HubID)
	if hc.SourceClass != hubproto.ClassExclusive || r.binding(hc.ID).Machine != a.ag.MachineID {
		t.Fatalf("moved %+v bound %+v: want exclusive on this machine", hc, r.binding(hc.ID))
	}
	r.eventually("the managed path runs it", func() bool { return a.m.Running()[hc.ID] == 1 })
	if err := os.WriteFile(filepath.Join(dir, "plan.md"), []byte("# plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.eventually("the file's event through the hub", func() bool {
		for _, e := range r.events(hc.ID) {
			if e.Type == folder.EventChanged || e.Type == folder.EventNoteCreated {
				return true
			}
		}
		return false
	})
	a.crash()
	a.offline()
	r.s.Clock.Advance(15*time.Minute + time.Minute)
	r.tick()
	if got := r.binding(hc.ID); got.Machine != a.ag.MachineID || got.Waiting == "" {
		t.Fatalf("binding %+v: the folder must wait for its machine, not go to %s", got, b.ag.MachineID)
	}
}

func TestCutoverPinnedRecipeRejectsEvenManualRebinding(t *testing.T) {
	r := cutoverRig(t)
	a, b := r.machine(""), r.machine("")
	ctx := context.Background()
	in := hubproto.Cutover{Kind: hubproto.CutoverLocalRecipe, Origin: "cx123456789012", Class: hubproto.ClassExclusive, Account: "same-local-digest", Name: "issues", Config: map[string]string{"connector": "mcp-recipe", hubproto.ConfigLocalAccount: "account:mcp:one"}, Spec: []byte(`{"connector":"mcp-recipe","config":{"recipe":"{}"}}`)}
	from := func(m *machine) sources.Caller { return sources.Caller{User: r.owner.ID, Machine: m.ag.MachineID} }
	a1, err := r.svc.Cutover(ctx, from(a), in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Bind(ctx, a1.Connection, b.ag.MachineID, sources.ReasonManual); err == nil {
		t.Fatal("wrong-machine bind accepted")
	}
	if got := r.binding(a1.Connection); got.Machine != a.ag.MachineID || got.Epoch != a1.Epoch {
		t.Fatal("failed bind was not rolled back", got)
	}
	if _, err := r.svc.Release(ctx, from(b), a1.Connection); err == nil {
		t.Fatal("wrong-machine release accepted")
	}
	b1, err := r.svc.Cutover(ctx, from(b), in)
	if err != nil || b1.Connection == "" || b1.Connection == a1.Connection || b1.Merge != nil {
		t.Fatalf("machine-local accounts incorrectly merged: %+v, %v", b1, err)
	}
	if rel, err := r.svc.Release(ctx, from(a), a1.Connection); err != nil || rel.LocalAccount != in.Config[hubproto.ConfigLocalAccount] {
		t.Fatal("release lost the exact account", err)
	}
}

func TestNewInteractiveBotPairsAndAnswersOnOrigin(t *testing.T) {
	tg := botTelegram(t)
	replied := make(chan string, 1)
	telegram.SetHooks(telegram.Hooks{ToChat: func(_ context.Context, conv, text string) error { replied <- conv; return nil }})
	t.Cleanup(func() { telegram.SetHooks(telegram.Hooks{}) })
	r := cutoverRig(t)
	a := r.machine("")
	a.local()
	b := r.machine("")
	ctx := context.Background()
	by := sources.Caller{User: r.owner.ID, Machine: a.ag.MachineID}
	c, err := a.svc.ConnectNew(ctx, telegram.ID, "my bot", map[string]string{"token": testBotToken}, true)
	if err != nil || c.HubID == "" {
		t.Fatal("new bot not in hub", err, c.HubError)
	}
	hc, err := r.svc.Connection(ctx, c.HubID)
	if err != nil || hc.SourceClass != hubproto.ClassAck || !slices.Contains(hc.Requires, "machine:"+a.ag.MachineID) {
		t.Fatal("new interactive bot is not an origin-pinned ack source", err)
	}
	if _, err := r.svc.Bind(ctx, hc.ID, b.ag.MachineID, sources.ReasonManual); err == nil {
		t.Fatal("foreign holder could take interactive bot")
	}
	src := sourceOf(r, hc.ID)
	type memo struct {
		Code    string
		Chat    int64
		Offers  map[string]struct{ Proposal string }
		Replies map[string]string
	}
	read := func() memo {
		var m memo
		if err := json.Unmarshal(r.state(src).Memo, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	code := read().Code
	if code == "" {
		t.Fatal("pairing code not in initial state")
	}
	a.beat()
	r.bound(hc, a)
	cat, err := r.svc.Catalog(ctx, by)
	if err != nil || !slices.ContainsFunc(cat, func(c hubproto.RemoteConn) bool { return c.ID == hc.ID && c.OriginOnly && c.Class == hubproto.ClassAck }) {
		t.Fatal("wrong routing or ack class", err)
	}
	push := func(id int64, kind string, obj map[string]any) {
		tg.mu.Lock()
		defer tg.mu.Unlock()
		tg.updates = append(tg.updates, map[string]any{"update_id": id, kind: obj})
	}
	chat := map[string]any{"id": 100, "type": "private"}
	push(1, "message", map[string]any{"message_id": 1, "text": "/start " + code, "chat": chat, "from": map[string]any{"id": 7, "first_name": "Me"}})
	r.eventuallyFor(10*time.Second, "paired chat committed", func() bool { return read().Chat == 100 })
	bl, err := r.svc.ListFor(ctx, a.ag.MachineID)
	if err != nil || len(bl.Bindings) != 1 {
		t.Fatal("holder has no bot", err)
	}
	if _, err := a.m.NativeAct(ctx, bl.Bindings[0], "chat-1", "notify", json.RawMessage(`{"text":"hello"}`)); err != nil {
		t.Fatal(err)
	}
	r.eventuallyFor(10*time.Second, "reply mapping committed without another incoming update", func() bool { return read().Replies["1"] == "chat-1" })
	push(2, "message", map[string]any{"message_id": 2, "reply_to_message": map[string]any{"message_id": 1}, "text": "reply", "chat": chat, "from": map[string]any{"id": 7}})
	select {
	case conv := <-replied:
		if conv != "chat-1" {
			t.Fatal("reply went to another chat")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("reply not delivered")
	}
	a.svc.ConfirmActions = func() bool { return true }
	p, err := a.svc.Propose(c.ID, "send", map[string]string{"chat": "group", "text": "test"}, "test", connectors.By{})
	if err != nil {
		t.Fatal(err)
	}
	var nonce string
	r.eventuallyFor(10*time.Second, "approval card delivered", func() bool {
		for n, o := range read().Offers {
			if o.Proposal == p.ID {
				nonce = n
				return true
			}
		}
		return false
	})
	press := func(update, user int64) {
		push(update, "callback_query", map[string]any{"id": "cb", "from": map[string]any{"id": user}, "message": map[string]any{"message_id": 1, "chat": chat}, "data": "a:" + nonce + ":n"})
	}
	press(3, 8)
	r.eventuallyFor(10*time.Second, "foreign press processed", func() bool { _, off := tg.stats(); return off > 3 })
	if got, _ := a.svc.Wait(ctx, p.ID, 0); got.State != connectors.Waiting {
		t.Fatal("another user settled the card")
	}
	press(4, 7)
	r.eventuallyFor(10*time.Second, "verified owner declined", func() bool { got, _ := a.svc.Wait(ctx, p.ID, 0); return got.State == connectors.Declined })
}
