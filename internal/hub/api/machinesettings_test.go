package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func settingsPost(t *testing.T, s *hubtest.Stack, m *hubtest.Agent, body hubproto.SettingsSync) hubtest.Resp {
	t.Helper()
	raw, _ := json.Marshal(body)
	host, _ := hubproto.DialHost(s.Cfg.PublicURL)
	auth, _ := hubproto.SignSettings(m.Priv, m.MachineID, s.Clock.Now(), host, raw)
	return s.Browser().Do("POST", hubproto.SettingsPath, json.RawMessage(raw), "Authorization", auth)
}

func settingsKept(t *testing.T, r hubtest.Resp) hubproto.SettingsKept {
	t.Helper()
	if r.Code != http.StatusOK {
		t.Fatalf("settings: %s", r)
	}
	var out hubproto.SettingsKept
	r.JSON(&out)
	return out
}

func settingOf(k hubproto.SettingsKept, key string) hubproto.SettingValue {
	i := slices.IndexFunc(k.Settings, func(v hubproto.SettingValue) bool { return v.Key == key })
	if i < 0 {
		return hubproto.SettingValue{}
	}
	return k.Settings[i]
}

// A setting set on one machine of a person is what their other machine reads; of two changes of one setting the later
// stays, whichever came first, and the other settings are not touched. Another person of the same space has none of it.
func TestSettingsFollowThePerson(t *testing.T) {
	s := hubtest.New(t)
	owner, other := s.SignIn("owner@example.com"), s.SignIn("other@example.com")
	space, _ := owner.NewSpace("Acme")
	owner.Join(space, other)
	if err := s.DB.S().SetRole(context.Background(), space, other.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	a, b, c := owner.Machine(space, nil), owner.Machine(space, nil), other.Machine(space, nil)
	me, now := hubproto.PersonTag(owner.ID), s.Clock.Now().UnixMilli()

	first := settingsKept(t, settingsPost(t, s, a, hubproto.SettingsSync{}))
	if first.Person != me || first.Handed || first.Account != hubproto.AccountTag(" Owner@example.com") || first.Settings == nil || len(first.Settings) != 0 {
		t.Fatalf("whose it is: %+v", first)
	}
	settingsKept(t, settingsPost(t, s, a, hubproto.SettingsSync{Person: me, Set: []hubproto.SettingValue{
		{Key: "runtime.idleStop", Value: "2h", At: now - 1000}, {Key: "runtime.autoTitles", Value: "off", At: now - 1000}}}))
	got := settingsKept(t, settingsPost(t, s, b, hubproto.SettingsSync{Person: me, Set: []hubproto.SettingValue{
		{Key: "runtime.idleStop", Value: "6h", At: now - 500}, {Key: "runtime.autoTitles", Value: "on", At: now - 2000}}}))
	if v := settingOf(got, "runtime.idleStop"); v.Value != "6h" || v.At != now-500 || v.Machine == "" {
		t.Errorf("the later change: %+v", v)
	}
	if v := settingOf(got, "runtime.autoTitles"); v.Value != "off" || v.At != now-1000 {
		t.Errorf("a change made earlier and sent later won: %+v", v)
	}
	// A clock ahead of the hub's does not win over what is set after it.
	settingsKept(t, settingsPost(t, s, a, hubproto.SettingsSync{Person: me, Set: []hubproto.SettingValue{{Key: "runtime.idleStop", Value: "1h", At: now + int64(time.Hour/time.Millisecond)}}}))
	s.Clock.Advance(time.Second)
	got = settingsKept(t, settingsPost(t, s, b, hubproto.SettingsSync{Person: me, Set: []hubproto.SettingValue{{Key: "runtime.idleStop", Value: "off", At: s.Clock.Now().UnixMilli()}}}))
	if v := settingOf(got, "runtime.idleStop"); v.Value != "off" {
		t.Errorf("after a clock that was ahead: %+v", v)
	}
	if got := settingsKept(t, settingsPost(t, s, c, hubproto.SettingsSync{})); len(got.Settings) != 0 || got.Person == me {
		t.Errorf("another person's machine reads %+v", got)
	}
}

// What the hub refuses: a request that writes without saying for whom, or for the machine's owner before; a signature
// over another body; what is no setting; and a machine that is revoked.
func TestSettingsRefused(t *testing.T) {
	s := hubtest.New(t)
	ann, bob := s.SignIn("ann@example.com"), s.SignIn("bob@example.com")
	space, _ := ann.NewSpace("Acme")
	ann.Join(space, bob)
	m := ann.Machine(space, nil)
	now := s.Clock.Now().UnixMilli()
	set := []hubproto.SettingValue{{Key: "runtime.idleStop", Value: "2h", At: now}}
	if r := settingsPost(t, s, m, hubproto.SettingsSync{Set: set}); r.Code != http.StatusBadRequest {
		t.Errorf("nobody named: %s", r)
	}
	if r := settingsPost(t, s, m, hubproto.SettingsSync{Person: hubproto.PersonTag(bob.ID), Set: set}); r.Code != http.StatusConflict || r.Err() != hubproto.CodePersonChanged {
		t.Errorf("for somebody else: %s", r)
	}
	me := hubproto.PersonTag(ann.ID)
	for what, v := range map[string]hubproto.SettingValue{
		"a path": {Key: "../x", Value: "v", At: now}, "no time": {Key: "a.b", Value: "v"},
		"a long value": {Key: "a.b", Value: strings.Repeat("x", hubproto.MaxSettingValue+1), At: now}} {
		if r := settingsPost(t, s, m, hubproto.SettingsSync{Person: me, Set: []hubproto.SettingValue{v}}); r.Code != http.StatusBadRequest {
			t.Errorf("%s: %s", what, r)
		}
	}
	host, _ := hubproto.DialHost(s.Cfg.PublicURL)
	auth, _ := hubproto.SignSettings(m.Priv, m.MachineID, s.Clock.Now(), host, []byte(`{}`))
	if r := s.Browser().Do("POST", hubproto.SettingsPath, hubproto.SettingsSync{Person: me, Set: set}, "Authorization", auth); r.Code != http.StatusUnauthorized {
		t.Errorf("a signature over another body: %s", r)
	}
	if got := settingsKept(t, settingsPost(t, s, m, hubproto.SettingsSync{Person: me})); len(got.Settings) != 0 {
		t.Errorf("a refused request wrote: %+v", got.Settings)
	}
	if _, err := s.DB.S().RevokeMachine(context.Background(), m.MachineID, s.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	if r := settingsPost(t, s, m, hubproto.SettingsSync{Person: me}); r.Code == http.StatusOK {
		t.Errorf("a revoked machine: %s", r)
	}
}

// A machine that was handed over gets nobody's settings until its new owner accepts it, and then the new owner's; what
// it still sends for the owner before is refused.
func TestSettingsOfAHandedOverMachine(t *testing.T) {
	s := hubtest.New(t)
	ann, bob := s.SignIn("ann@example.com"), s.SignIn("bob@example.com")
	space, _ := ann.NewSpace("Acme")
	ann.Join(space, bob)
	ctx := context.Background()
	if err := s.DB.S().SetRole(ctx, space, bob.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	m, bobs := ann.Machine(space, nil), bob.Machine(space, nil)
	now := s.Clock.Now().UnixMilli()
	set := func(v string) []hubproto.SettingValue {
		return []hubproto.SettingValue{{Key: "runtime.delegation.anyChat", Value: v, At: now}}
	}
	settingsKept(t, settingsPost(t, s, m, hubproto.SettingsSync{Person: hubproto.PersonTag(ann.ID), Set: set("on")}))
	settingsKept(t, settingsPost(t, s, bobs, hubproto.SettingsSync{Person: hubproto.PersonTag(bob.ID), Set: set("off")}))
	if err := s.DB.S().SetMachineOwner(ctx, m.MachineID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if r := settingsPost(t, s, m, hubproto.SettingsSync{}); r.Code != http.StatusForbidden || r.Err() != hubproto.CodeRelinkRequired {
		t.Fatalf("before the new owner accepted it: %s", r)
	}
	if ok, err := s.DB.S().AcceptMachineKeys(ctx, m.MachineID, bob.ID); err != nil || !ok {
		t.Fatalf("accept: %v %v", ok, err)
	}
	if r := settingsPost(t, s, m, hubproto.SettingsSync{Person: hubproto.PersonTag(ann.ID), Set: set("on")}); r.Code != http.StatusConflict {
		t.Errorf("for the owner before: %s", r)
	}
	got := settingsKept(t, settingsPost(t, s, m, hubproto.SettingsSync{}))
	if !got.Handed || got.Since == 0 || got.Person != hubproto.PersonTag(bob.ID) || settingOf(got, "runtime.delegation.anyChat").Value != "off" {
		t.Errorf("the new owner's: %+v", got)
	}
}
