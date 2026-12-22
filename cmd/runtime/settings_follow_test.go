package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/bgmodel"
	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
	"github.com/ly-solutions/harnessly/internal/settingsync"
	"github.com/ly-solutions/harnessly/internal/telemetry"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// personsSettings is the settings one person has in the hub, as the machine agent gives them.
type personsSettings struct {
	mu   sync.Mutex
	kept map[string]hubproto.SettingValue
	err  error
}

const followOwner = "owner@example.org"

func (h *personsSettings) Sync(_ context.Context, in hubproto.SettingsSync) (hubproto.SettingsKept, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return hubproto.SettingsKept{}, h.err
	}
	if h.kept == nil {
		h.kept = map[string]hubproto.SettingValue{}
	}
	for _, v := range in.Set {
		if v.At > h.kept[v.Key].At {
			h.kept[v.Key] = v
		}
	}
	out := hubproto.SettingsKept{Person: "person", Account: hubproto.AccountTag(followOwner)}
	for _, v := range h.kept {
		out.Settings = append(out.Settings, v)
	}
	return out, nil
}

// put is a choice made on another machine a moment from now, so that it is later than what was set here.
func (h *personsSettings) put(key, value string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.kept == nil {
		h.kept = map[string]hubproto.SettingValue{}
	}
	h.kept[key] = hubproto.SettingValue{Key: key, Value: value, At: max(time.Now().UnixMilli(), h.kept[key].At) + 1, Machine: "laptop"}
}

func (h *personsSettings) value(key string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.kept[key].Value
}

// followMachine is a machine of the person with its settings on this hub, its page signed in as `who`.
func followMachine(t *testing.T, h settingsync.Link, who *string) (deps, *settingsctl.Service, *settingsFollow) {
	t.Helper()
	d := deps{DataDir: t.TempDir(), Home: t.TempDir(), SessionOK: func(*http.Request) bool { return true },
		Claims: func(*http.Request) map[string]any { return map[string]any{"sub": *who} }}
	svc, _ := settingsCtlFor(d)
	f := newSettingsFollow(d, svc, h)
	settingsFollowMu.Lock()
	settingsFollowAll[d.DataDir] = f
	settingsFollowMu.Unlock()
	return d, svc, f
}

func followRound(t *testing.T, f *settingsFollow) {
	t.Helper()
	if err := f.sync.Round(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Every setting of the catalog either goes with the person or says why it is a machine's own, and every key of the
// runtime's settings is among them; a default of a setting that follows is what a machine nobody touched has.
func TestEverySettingFollowsOrSaysWhyNot(t *testing.T) {
	t.Setenv("RUNTIME_HUB_URL", "https://hub.example.org")
	who := followOwner
	_, svc, f := followMachine(t, &personsSettings{}, &who)
	for _, it := range svc.Items {
		if (it.Follow != nil) == (it.Stays != "") {
			t.Errorf("%s: follows %v, stays %q: a setting is in one of the two", it.Key, it.Follow != nil, it.Stays)
		}
		if it.Follow != nil && !f.sync.Follows(it.Key) {
			t.Errorf("%s does not follow", it.Key)
		}
		if it.Follow != nil && it.Key != "telemetry" && f.sync.Value(it.Key) != it.Follow.Default {
			t.Errorf("%s: a new machine has %q, the default is said to be %q", it.Key, f.sync.Value(it.Key), it.Follow.Default)
		}
	}
	for key := range runtimeSettingValues(wire.DefaultRuntimeSettings()) {
		if !f.sync.Follows(key) {
			t.Errorf("%s of the runtime's settings does not follow", key)
		}
	}
}

func followCall(t *testing.T, d deps, routes string, method, path, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "http://machine.example"+platformAPI+path, strings.NewReader(body))
	r.Header.Set("Origin", "http://machine.example")
	switch routes {
	case "sync":
		return serveJSON(t, personSyncRoutes(d), r)
	case "background":
		return serveJSON(t, backgroundRoutes(d), r)
	}
	return serveJSON(t, settingsCtlRoutes(d, &core{}), r)
}

// Every way the page changes a setting takes it to the hub by the setting, and a choice of another machine is in force
// here, in the journal and said in words.
func TestAPageChangeGoesToAllMachines(t *testing.T) {
	h, who := &personsSettings{}, followOwner
	d, svc, f := followMachine(t, h, &who)
	followRound(t, f)
	if len(h.kept) != 0 {
		t.Fatalf("a machine nobody touched sent %v", h.kept)
	}
	if code, out := followCall(t, d, "", "PUT", "/settings-catalog/runtime.idleStop", `{"value":"6h"}`); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	rs := journaledRuntimeSettings{inner: runtimeSettingsFor(d.DataDir), dataDir: d.DataDir}
	next := rs.RuntimeSettings()
	next.AutoTitles = wire.Off
	next.ConfirmConnectorActions = wire.On
	next.NoticeSummary = &wire.NoticeSummaryModel{Provider: wire.NoticeSummaryOff}
	ctx := design.WithPerson(context.Background(), followOwner)
	if _, err := rs.SetRuntimeSettingsBy(ctx, next); err != nil {
		t.Fatal(err)
	}
	followRound(t, f)
	want := map[string]string{"runtime.idleStop": "6h", "runtime.autoTitles": "off", keyConfirmConnectors: "on", "background.notify-summary": "off"}
	for key, value := range want {
		if h.value(key) != value {
			t.Errorf("%s went as %q, want %q", key, h.value(key), value)
		}
	}
	if len(h.kept) != len(want) {
		t.Errorf("more was sent than changed: %v", h.kept)
	}

	h.put("runtime.idleStop", "1h")
	h.put("runtime.delegation.maxChildren", "3")
	h.put("background.notify-summary", "default")
	h.put(keyConfirmConnectors, "")
	h.put("of.a.later.version", "x")
	followRound(t, f)
	now := rs.RuntimeSettings()
	if now.IdleStop != wire.IdleStop1h || now.DelegationOf().MaxChildren != 3 || now.AutoTitles != wire.Off || !now.NoticeSummary.Auto() || now.ConfirmConnectorActions != "" {
		t.Errorf("not in force: %+v", now)
	}
	if c := svc.Journal.List(1, "runtime.idleStop"); len(c) != 1 || c[0].Via != settingsctl.ViaSync || c[0].Machine != "laptop" || c[0].Old != "6h" || c[0].New != "1h" {
		t.Errorf("the journal: %+v", c)
	}
	got, err := svc.Get("runtime.idleStop")
	if err != nil || got.Where == nil || got.Where.From != settingsync.FromAll || !strings.Contains(got.Where.Text, "laptop") || !slices.Equal(got.Where.Can, []string{"machine"}) {
		t.Errorf("where it comes from: %+v %v", got.Where, err)
	}
	if h.value("of.a.later.version") != "x" {
		t.Error("a setting this version does not know was lost")
	}
}

// Only on this machine and back, by the page; a guest and an agent have no way to all the machines.
func TestWhereAValueHolds(t *testing.T) {
	h, who := &personsSettings{}, followOwner
	d, svc, f := followMachine(t, h, &who)
	followRound(t, f)
	const loose = "runtime.delegation.anyChat"
	where := func(key, to string) (int, string) {
		code, out := followCall(t, d, "", "PUT", "/settings-catalog/"+key+"/where", `{"to":"`+to+`"}`)
		s, _ := out["setting"].(map[string]any)
		at, _ := s["where"].(map[string]any)
		from, _ := at["from"].(string)
		return code, from
	}
	if code, from := where("runtime.idleStop", "machine"); code != 200 || from != "machine" {
		t.Fatalf("%d %s", code, from)
	}
	followCall(t, d, "", "PUT", "/settings-catalog/runtime.idleStop", `{"value":"6h"}`)
	h.put("runtime.idleStop", "1h")
	followRound(t, f)
	if got, _ := svc.Get("runtime.idleStop"); got.Value != "6h" || got.Where.Others == "" || !slices.Contains(got.Where.Can, "follow") {
		t.Errorf("%+v %+v", got, got.Where)
	}
	if code, from := where("runtime.idleStop", "follow"); code != 200 || from != "all" || runtimeSettingsFor(d.DataDir).RuntimeSettings().IdleStop != wire.IdleStop1h {
		t.Errorf("%d %s", code, from)
	}
	if code, _ := where("runtime.idleStop", "elsewhere"); code != 400 {
		t.Errorf("no such place: %d", code)
	}
	if code, _ := where("sync.memory", "all"); code != 400 {
		t.Errorf("a setting of the machine: %d", code)
	}

	// The card of an agent says that a yes is for all machines, and the owner's yes is.
	out, err := svc.Propose(loose, "on", "asked", settingsctl.Actor{Conv: "tab-a"})
	if err != nil || !out.Proposal.Everywhere {
		t.Fatalf("%+v %v", out.Proposal, err)
	}
	if code, body := followCall(t, d, "", "POST", "/settings-proposals/"+out.Proposal.ID+"/approve", ""); code != 200 {
		t.Fatalf("%d %v", code, body)
	}
	followRound(t, f)
	if h.value(loose) != "on" {
		t.Error("the owner's yes stayed here")
	}
	h.put(loose, "off")
	followRound(t, f)

	who = "guest@example.org"
	followCall(t, d, "", "PUT", "/settings-catalog/"+loose, `{"value":"on"}`)
	followRound(t, f)
	if h.value(loose) != "off" {
		t.Error("a guest loosened all the machines")
	}
	if code, _ := where(loose, "all"); code != 403 {
		t.Errorf("a guest puts it to all machines: %d", code)
	}
	if got, _ := svc.Get(loose); got.Where.From != settingsync.FromOther || got.Value != "on" {
		t.Errorf("%+v", got.Where)
	}
}

// A model whose account is not here leaves the default in force and is taken when the account comes; an account removed
// here clears nothing for the other machines. The effort travels with the model.
func TestABackgroundModelOfAnAccountThatIsNotHere(t *testing.T) {
	old := agentHere
	agentHere = func(name string) bool { return name == bgmodel.AgentClaude }
	defer func() { agentHere = old }()
	h, who := &personsSettings{}, followOwner
	d, svc, f := followMachine(t, h, &who)
	key := ""
	for _, x := range bgmodel.Features() {
		if x.ID != bgmodel.FeatureNotifySummary && x.ID != bgmodel.FeatureInboxTriage {
			key = backgroundPrefix + x.ID
			break
		}
	}
	feature := strings.TrimPrefix(key, backgroundPrefix)
	// The account of the person's other machine, which its own sync brings here later.
	other := deps{DataDir: t.TempDir(), Home: t.TempDir()}
	acme, err := extProvidersFor(other).Create(extproviders.Input{Name: "Acme", BaseURL: "https://api.example.org/v1", API: extproviders.APIOpenAI, Models: []extproviders.Model{{ID: "quick"}}})
	if err != nil {
		t.Fatal(err)
	}
	h.put(key, acme.ID+"/quick high")
	followRound(t, f)
	got, err := svc.Get(key)
	if err != nil || got.Value != backgroundAsNow || got.Where.From != settingsync.FromLacks || got.Where.Others != acme.ID+"/quick" {
		t.Fatalf("%+v %+v %v", got, got.Where, err)
	}
	if v := f.view(); v.State != syncOK || len(v.Waiting) != 1 || v.Waiting[0].ID != key {
		t.Errorf("%+v", v)
	}
	registry := func(d deps) string { return filepath.Join(d.DataDir, "v2", "ext-providers") }
	if err := os.CopyFS(registry(d), os.DirFS(registry(other))); err != nil {
		t.Fatal(err)
	}
	followRound(t, f)
	if c, ok := bgRunnerFor(d).Store.Get(feature); !ok || c.Provider != acme.ID || c.Model != "quick" || c.Effort != "high" {
		t.Fatalf("the account came: %+v", c)
	}
	// Only the effort changes: the catalog's value is the same, the choice is not.
	if code, out := followCall(t, d, "background", "PUT", "/background-tasks/"+feature, `{"provider":"`+acme.ID+`","model":"quick","effort":"low"}`); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	followRound(t, f)
	if h.value(key) != acme.ID+"/quick low" {
		t.Errorf("went as %q", h.value(key))
	}
	h.put(key, "codex/gpt-5")
	followRound(t, f)
	if got, _ := svc.Get(key); got.Value != backgroundAsNow || got.Where.From != settingsync.FromLacks {
		t.Errorf("an agent that is not here: %+v %+v", got, got.Where)
	}
	if h.value(key) != "codex/gpt-5" {
		t.Error("erased for the others")
	}
}

// An account removed on this machine: its task goes over to the default account of the same provider here, and the choice
// stays what it was for the machines that still have the account.
func TestAnAccountRemovedHereChangesNoOtherMachine(t *testing.T) {
	h, who := &personsSettings{}, followOwner
	d, svc, f := followMachine(t, h, &who)
	account := func(name string) string {
		a, err := extProvidersFor(d).Create(extproviders.Input{Name: name, BaseURL: "https://api.example.org/v1", API: extproviders.APIOpenAI, Models: []extproviders.Model{{ID: "quick"}}})
		if err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	home, work := account("Home"), account("Work")
	const key = backgroundPrefix + bgmodel.FeatureSearchAnswer
	if code, out := followCall(t, d, "background", "PUT", "/background-tasks/"+bgmodel.FeatureSearchAnswer, `{"provider":"`+work+`","model":"quick"}`); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	followRound(t, f)
	if h.value(key) != work+"/quick" {
		t.Fatalf("chosen: %v", h.kept)
	}
	if err := extProvidersFor(d).Remove(work); err != nil {
		t.Fatal(err)
	}
	followRound(t, f)
	followRound(t, f)
	if h.value(key) != work+"/quick" {
		t.Errorf("the other machines were moved to %q", h.value(key))
	}
	got, err := svc.Get(key)
	if err != nil || got.Value != home+"/quick" || got.Where.From != settingsync.FromLacks || !slices.Contains(got.Where.Can, settingsync.PutEverywhere) {
		t.Errorf("%+v %+v %v", got, got.Where, err)
	}
}

// The agent of the Settings window's chat may have been asked by a guest: what it changes stays on this machine until
// the owner's next choice.
func TestTheSettingsChatChangesThisMachineOnly(t *testing.T) {
	was := productConsent
	defer func() { productConsent = was }()
	h, who := &personsSettings{}, "guest@example.org"
	d, svc, f := followMachine(t, h, &who)
	productConsent = &telemetry.Consent{Path: filepath.Join(d.DataDir, "telemetry.json"), Getenv: func(string) string { return "" }}
	h.put("telemetry", "off")
	followRound(t, f)
	if code, out := followCall(t, d, "", "PUT", "/settings-agent", `{"conv":"tab-guest"}`); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	for key, value := range map[string]string{"telemetry": "on", "runtime.idleStop": "6h", "runtime.delegation.anyChat": "on"} {
		if out, err := svc.Propose(key, value, "asked", settingsctl.Actor{Conv: "tab-guest"}); err != nil || out.State != settingsctl.StateApplied {
			t.Fatalf("%s: %+v %v", key, out, err)
		}
	}
	followRound(t, f)
	if len(h.kept) != 1 || h.value("telemetry") != "off" {
		t.Errorf("all the owner's machines were changed: %v", h.kept)
	}
	if got, _ := svc.Get("telemetry"); got.Value != "on" || got.Where.From != settingsync.FromWord || !slices.Equal(got.Where.Can, []string{settingsync.PutEverywhere, settingsync.PutBack}) {
		t.Errorf("%+v %+v", got, got.Where)
	}
	if v := f.view(); len(v.Here) != 3 {
		t.Errorf("what is only here: %+v", v.Here)
	}
	h.put("telemetry", "off")
	h.put("runtime.delegation.anyChat", "off")
	followRound(t, f)
	if productConsent.Allowed() || runtimeSettingsFor(d.DataDir).RuntimeSettings().DelegationOf().AnyChat {
		t.Error("the owner's next choice did not reach this machine")
	}
	// A page that names nobody does not switch the reports on again on every machine.
	who = ""
	if code, out := followCall(t, d, "", "PUT", "/settings-catalog/telemetry", `{"value":"on"}`); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	followRound(t, f)
	if got, _ := svc.Get("telemetry"); h.value("telemetry") != "off" || got.Where.From != settingsync.FromWord {
		t.Errorf("%q everywhere, here %+v", h.value("telemetry"), got.Where)
	}
}

func TestTheSettingsSwitchAndThePin(t *testing.T) {
	was := productConsent
	defer func() { productConsent = was }()
	h, who := &personsSettings{}, followOwner
	d, svc, f := followMachine(t, h, &who)
	productConsent = &telemetry.Consent{Path: filepath.Join(d.DataDir, "telemetry.json"), Getenv: func(string) string { return "" }}
	h.put("telemetry", "off")
	followRound(t, f)
	if productConsent.Allowed() {
		t.Error("the person switched the reports off on another machine")
	}
	h.put("telemetry", "on")
	t.Setenv("DO_NOT_TRACK", "1")
	followRound(t, f)
	if got, _ := svc.Get("telemetry"); got.Where.From != settingsync.FromPinned || !strings.Contains(got.Where.Text, "DO_NOT_TRACK") || len(got.Where.Can) != 0 {
		t.Errorf("%+v", got.Where)
	}

	if code, out := followCall(t, d, "sync", "PUT", "/sync/settings", `{"on":false}`); code != 200 || syncState(out) != syncOff {
		t.Fatalf("%d %v", code, out)
	}
	h.put("runtime.idleStop", "1h")
	followRound(t, f)
	if runtimeSettingsFor(d.DataDir).RuntimeSettings().IdleStop == wire.IdleStop1h {
		t.Error("taken with the switch off")
	}
	if code, out := followCall(t, d, "sync", "GET", "/sync", ""); code != 200 || out["settings"] == nil {
		t.Errorf("%d %v", code, out)
	}
	t.Setenv("RUNTIME_SETTINGS_SYNC", "off")
	if code, _ := followCall(t, d, "sync", "PUT", "/sync/settings", `{"on":true}`); code != http.StatusConflict {
		t.Errorf("the operator's word: %d", code)
	}
}

// What the page says when the settings do not travel; a machine in no hub says nothing of it at all.
func TestWhyTheSettingsDoNotTravel(t *testing.T) {
	h, who := &personsSettings{}, followOwner
	d, svc, f := followMachine(t, h, &who)
	for code, state := range map[string]string{agent.SettingsOlder: syncOlder, agent.SettingsObserve: syncRefusal, agent.SafeKillSwitch: syncRefusal,
		agent.SafeRelink: syncRefusal, hubproto.CodeSettingsNoOwner: syncRefusal, agent.SettingsAway: syncAway, "": syncFailure} {
		h.err = &agent.SafeSays{Code: code, Text: "no"}
		if err := f.sync.Round(context.Background()); err == nil {
			t.Fatal("no failure")
		}
		if v := f.view(); v == nil || v.State != state || v.Message == "" {
			t.Errorf("%q: %+v", code, v)
		} else if state == syncRefusal && strings.Contains(v.Message, "tried again") {
			t.Errorf("%q promises that trying again helps: %s", code, v.Message)
		}
	}
	if settingsRest(&agent.SafeSays{Code: hubproto.CodeSettingsNoOwner}) < 5*time.Minute {
		t.Error("a machine without an owner asks as often as one the hub may answer at any moment")
	}
	h.err = &agent.SafeSays{Code: agent.SettingsNoHub, Text: "no"}
	_ = f.sync.Round(context.Background())
	if f.view() != nil {
		t.Errorf("no hub: %+v", f.view())
	}
	if got, _ := svc.Get("runtime.idleStop"); got.Where.From != settingsync.FromHere || len(got.Where.Can) != 0 {
		t.Errorf("%+v", got.Where)
	}
	if code, _ := followCall(t, d, "sync", "PUT", "/sync/settings", `{"on":false}`); code != http.StatusConflict {
		t.Errorf("%d", code)
	}
	if slices.ContainsFunc(svc.List(), func(s settingsctl.Setting) bool { return s.Key == "sync.settings" }) {
		t.Error("the switch is offered where there is no hub")
	}
	h.err = errors.New("one more")
}
