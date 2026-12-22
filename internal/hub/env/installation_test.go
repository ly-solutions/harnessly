package env_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/env"
	"github.com/ly-solutions/harnessly/internal/hub/installation"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

var installAgent = append([]string{hubproto.FeatureEnvInstallation}, appsAgent...)

// The installation's settings reach every machine that keeps them, and bring nothing else where there is nothing else.
func TestInstallationReachesEveryMachine(t *testing.T) {
	a := newAcme(t)
	apps := env.BuiltInApps(env.BuiltInAppSource{}, env.BuiltInAppSource{})
	loose, _ := a.mallory.NewSpace("Без организации")
	served := installation.Served{Memory: true}
	doc, ps := installation.Parse([]byte("schemaVersion: 1\nmachines: {messages: on}\n"), "installation.yaml")
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	var mu sync.Mutex // a pusher also makes a pass of its own after a hello
	asked := map[string]bool{}
	block := func(_ context.Context, key string) (*hubproto.InstallationBlock, error) {
		mu.Lock()
		defer mu.Unlock()
		asked[key] = true
		return doc.Block(served), nil
	}
	send := func(spaceID string, features, on []string, apps []env.BuiltInApp, inst env.InstallationFunc) (*fakeLink, *env.Pusher) {
		t.Helper()
		who := a.anna
		if spaceID == loose {
			who = a.mallory
		}
		m := who.Machine(spaceID, nil)
		link := &fakeLink{id: m.MachineID, status: "ok"}
		p := env.NewPusher(env.PushDeps{DB: a.s.DB, Reg: link, Features: env.StaticFeatures(on), Now: a.s.Clock.Now, Every: time.Hour,
			Recommended: true, Apps: apps, Install: env.InstallValues("https://boards.example", ""), Installation: inst})
		t.Cleanup(p.Close)
		p.Connected(m.MachineID, hubproto.Hello{Features: features})
		if err := p.Push(context.Background()); err != nil {
			t.Fatal(err)
		}
		return link, p
	}

	for _, c := range []struct {
		name, space, key string
		on               []string
		apps             []env.BuiltInApp
	}{
		{"a space without an organization", loose, "space:" + loose, []string{"env"}, apps},
		{"an organization without the environment", a.tenant, a.org, nil, nil},
	} {
		link, _ := send(c.space, installAgent, c.on, c.apps, block)
		mu.Lock()
		known := asked[c.key]
		mu.Unlock()
		if link.count() != 1 || !known {
			t.Errorf("%s: %d lists, asked for %s: %v", c.name, link.count(), c.key, known)
			continue
		}
		set := link.sent[0]
		if len(set.Items) != 0 || set.Installation == nil || set.Installation.Defaults["messages"].From != "installation" {
			t.Errorf("%s: %+v", c.name, set)
		}
		if raw, _ := json.Marshal(set.Items); string(raw) != "[]" {
			t.Errorf("%s: the items travel as %s", c.name, raw)
		}
		if set.Hash != hubproto.EnvSetHashWith(hubproto.EnvHash(nil), "", nil, set.Installation) {
			t.Errorf("%s: the hash is not the list's", c.name)
		}
	}

	// Without the feature the list and its hash are as they were; where there was none, there is none.
	if link, _ := send(loose, appsAgent, []string{"env"}, apps, block); link.count() != 0 {
		t.Errorf("an older agent of a space without an organization got %+v", link.sent[0])
	}
	old, _ := send(a.tenant, appsAgent, []string{"env"}, apps, block)
	before, _ := send(a.tenant, appsAgent, []string{"env"}, apps, nil)
	with, p := send(a.tenant, installAgent, []string{"env"}, apps, block)
	if old.sent[0].Installation != nil || old.sent[0].Hash != before.sent[0].Hash {
		t.Error("an older agent's list changed")
	}
	if len(with.sent[0].Items) != len(old.sent[0].Items) || with.sent[0].Hash == old.sent[0].Hash {
		t.Error("the block goes beside the same items, under another hash")
	}

	// The same block is not sent twice; another one is.
	ctx := context.Background()
	if err := p.Push(ctx); err != nil || with.count() != 1 {
		t.Fatalf("sent again: %d, %v", with.count(), err)
	}
	mu.Lock()
	served.Messages = true
	mu.Unlock()
	if err := p.Push(ctx); err != nil || with.count() != 2 || with.sent[1].Rev <= with.sent[0].Rev || with.sent[1].Installation.Defaults["messages"].Reason != "" {
		t.Fatalf("a changed block: %d lists, %v", with.count(), err)
	}
	// A block that cannot be told now is no block: the machine keeps what it holds.
	unread := func(context.Context, string) (*hubproto.InstallationBlock, error) { return nil, errors.New("no table") }
	broken, _ := send(a.tenant, installAgent, []string{"env"}, apps, unread)
	if broken.count() != 0 {
		t.Error("a list went out without the block that could not be read")
	}
}

// A machine that got items and whose organization turned the environment off keeps them, as before the installation's
// settings existed: a list without items would remove them.
func TestInstallationDoesNotTakeItemsAway(t *testing.T) {
	a := newAcme(t)
	skill := a.item(t, "skill", "Ревью", map[string]any{"body": "Пиши коротко."})
	if code, _ := a.entry(t, a.anna, "org", a.org, skill, map[string]any{"pinned": true}); code != 201 {
		t.Fatalf("entry: %d", code)
	}
	m := a.anna.Machine(a.tenant, nil)
	block := func(context.Context, string) (*hubproto.InstallationBlock, error) {
		var none *installation.Document
		return none.Block(installation.Served{}), nil
	}
	for i, on := range [][]string{{"env"}, nil} {
		link := &fakeLink{id: m.MachineID, status: "ok"}
		p := env.NewPusher(env.PushDeps{DB: a.s.DB, Reg: link, Features: env.StaticFeatures(on), Now: a.s.Clock.Now, Every: time.Hour, Installation: block})
		p.Connected(m.MachineID, hubproto.Hello{Features: installAgent})
		if err := p.Push(context.Background()); err != nil {
			t.Fatal(err)
		}
		p.Close()
		if want := 1 - i; link.count() != want {
			t.Fatalf("environment %v: %d lists, want %d", on, link.count(), want)
		}
	}
}

// «Применение» compares a machine with the list that has the installation's settings, and sees them change.
func TestDeliveryKnowsTheInstallation(t *testing.T) {
	a := newAcme(t)
	m := a.anna.Machine(a.tenant, nil)
	served := installation.Served{}
	var none *installation.Document
	block := func(context.Context, string) (*hubproto.InstallationBlock, error) { return none.Block(served), nil }
	current, reset := env.DeliveryFor(t, a.s.DB, a.org, a.tenant, m.MachineID, installAgent, block)
	if current(hubproto.EnvHash(nil)) {
		t.Error("a list without the settings is called current")
	}
	hash := func() string { return hubproto.EnvSetHashWith(hubproto.EnvHash(nil), "", nil, none.Block(served)) }
	if !current(hash()) {
		t.Error("the list with the settings is not called current")
	}
	held := hash()
	served.Memory = true
	if current(held) || !current(hash()) {
		t.Error("a change of the settings was not noticed")
	}
	// A machine this process has not heard from yet may be of either version.
	reset()
	if !current(hash()) || !current(hubproto.EnvHash(nil)) {
		t.Error("a machine that has not said hello yet: both lists count")
	}
}
