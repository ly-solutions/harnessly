package sources_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/folder"
	"github.com/ly-solutions/harnessly/internal/connectors/telegram"
	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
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
