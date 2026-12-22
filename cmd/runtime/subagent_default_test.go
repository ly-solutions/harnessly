package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/delegation"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestTheSubagentDefaultHoldsForNewChats(t *testing.T) {
	s := subagentDefaultFor(t.TempDir())
	now := time.UnixMilli(1000)
	s.now = func() time.Time { return now }
	at := func(ms int64) delegation.Mix { return s.mixFor(wire.Conversation{CreatedAt: wire.Ms(ms)}) }
	if v, err := s.get(); err != nil || v != "off" || at(5000) != nil {
		t.Fatalf("nothing set: %q %v", v, err)
	}
	mix := delegation.Mix{
		{Choice: delegation.Choice{Provider: wire.ProviderCodex, Model: "gpt-5.5", Effort: "high"}},
		{Choice: delegation.Choice{Provider: wire.ProviderClaude, Profile: "x-corp", Model: "opus"}, For: "тяжёлое"},
	}
	if err := s.set(mixValue(mix)); err != nil {
		t.Fatal(err)
	}
	if got := at(1000); len(got) != 2 || got[1] != mix[1] {
		t.Fatalf("a new chat: %v", got)
	}
	if at(999) != nil {
		t.Fatal("a chat from before the default follows it")
	}
	// A change keeps the chats that follow the default.
	now = time.UnixMilli(9000)
	if err := s.set(mixValue(mix[:1])); err != nil || len(at(1000)) != 1 {
		t.Fatalf("after a change: %v %v", at(1000), err)
	}
	if err := s.set("off"); err != nil || at(9999) != nil {
		t.Fatalf("after off: %v", err)
	}
	if err := s.set(mixValue(mix)); err != nil || at(1000) != nil || at(9000) == nil {
		t.Fatalf("a default set anew: %v", err)
	}
	// A file somebody broke is no default, and the setting says so.
	if err := os.WriteFile(s.path, []byte(`{"mix":[{"provider":"nobody"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.get(); err == nil || at(9999) != nil {
		t.Fatal("a broken file is followed")
	}
}

func TestTheSubagentDefaultIsASettingThePersonAgreesTo(t *testing.T) {
	s := subagentDefaultFor(t.TempDir())
	var down error
	check := func(delegation.Mix) error { return down }
	s.check.Store(&check)
	svc := &settingsctl.Service{Items: []settingsctl.Item{subagentDefaultItem(s, "delegation")}}
	value := `[{"provider":"claude","profile":"x-corp","model":"opus","for":"тяжёлое"}]`
	for _, bad := range []string{"", "opus", "[]", `[{"provider":"claude","model":"opus"},{"provider":"claude","model":"haiku"}]`, " " + value} {
		if _, err := svc.Propose(subagentDefaultKey, bad, "", settingsctl.Actor{Conv: "tab-a"}); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	down = errors.New("entry 1: its key is refused")
	if _, err := svc.Propose(subagentDefaultKey, value, "", settingsctl.Actor{Conv: "tab-a"}); err == nil || !strings.Contains(settingsctl.RefusalOf(err).Message, "its key is refused") {
		t.Fatalf("an entry that cannot be used: %v", err)
	}
	down = nil
	out, err := svc.Propose(subagentDefaultKey, value, "", settingsctl.Actor{Conv: "tab-a"})
	if err != nil || out.State != settingsctl.StateWaiting || out.Proposal.NewLabel != "opus (x-corp) — тяжёлое" {
		t.Fatalf("%+v %v", out, err)
	}
	if v, _ := s.get(); v != "off" {
		t.Fatal("it changed before the person agreed")
	}
}

func TestADefaultWithoutSettingsIsRefused(t *testing.T) {
	ask := proposeSubagentDefault(deps{DataDir: t.TempDir()}, func(string) string { return "" })
	if _, err := ask(context.Background(), "tab-a", nil); err == nil {
		t.Fatal("no refusal")
	}
}
