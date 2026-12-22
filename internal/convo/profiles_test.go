package convo

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/handoff"

	"github.com/ly-solutions/harnessly/internal/wire"
)

type fakeProfiles struct {
	via        wire.Provider
	configured bool
}

func (f fakeProfiles) Lookup(id string) (wire.Provider, bool, []string, bool) {
	switch id {
	case "glm":
		return f.via, f.configured, []string{"glm-5", "glm-4.5-air"}, true
	case "kimi":
		return wire.ProviderClaude, f.configured, []string{"kimi-k3"}, true
	case "xai":
		return wire.ProviderCodex, f.configured, []string{"grok-build"}, true
	case "x-lab":
		return wire.ProviderClaude, f.configured, []string{"lab--qwen3-coder", "lab--qwen4-max"}, true
	case "zai-router":
		return wire.ProviderClaude, f.configured, []string{"zai/glm-5.3", "zai/glm-4.6"}, true
	case "gpt":
		return wire.ProviderClaude, f.configured, []string{"gpt-6.1-sol", "gpt-6-astra"}, true
	}
	return "", false, nil, false
}

func (f fakeProfiles) Model(profile, model string) (wire.AgentModel, bool) {
	_, _, models, ok := f.Lookup(profile)
	if !ok || !slices.Contains(models, model) {
		return wire.AgentModel{}, false
	}
	m := wire.AgentModel{ID: model, Efforts: []wire.Effort{}}
	switch profile {
	case "glm", "kimi", "zai-router":
		m.Efforts = []wire.Effort{wire.EffortLow, wire.EffortHigh, wire.EffortMax}
	case "gpt":
		m.Efforts, m.Fast = []wire.Effort{wire.EffortLow, wire.EffortHigh}, model == "gpt-6.1-sol"
	case "xai":
		m.Efforts = []wire.Effort{wire.EffortLow, wire.EffortMedium, wire.EffortHigh, wire.EffortXHigh}
	}
	return m, true
}

func (fakeProfiles) Window(profile, model string) int {
	if profile == "glm" && model == "glm-5" {
		return 32_000
	}
	return 0
}

func (fakeProfiles) OwnsModel(m string) bool {
	return slices.Contains([]string{"glm-5", "glm-4.5-air", "kimi-k3", "grok-build", "zai/glm-5.3", "zai/glm-4.6"}, m)
}

func profileRig(t *testing.T, f fakeProfiles) *rig {
	r := newRig(t)
	r.rt.d.Profiles = f
	return r
}

func TestCreateOnAProfile(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	high := wire.EffortHigh
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude, Profile: "glm",
		Model: &wire.Model{ID: "glm-5", Effort: &high}})
	if res.R != wire.ResultAccepted || res.ID == nil {
		t.Fatalf("%+v", res)
	}
	if got := r.launcher.launched; len(got) != 1 || got[0].Model == nil || got[0].Model.ID != "glm-5" ||
		got[0].Model.Profile != "glm" || got[0].Model.Effort == nil || *got[0].Model.Effort != high {
		t.Fatalf("%+v", got)
	}
	r.id = r.made(res)
	if m := r.record().Model; m == nil || m.Profile != "glm" {
		t.Fatalf("the record keeps the profile: %+v", m)
	}
}

func TestCreateOnAProfileRefusals(t *testing.T) {
	medium := wire.EffortMedium
	for name, c := range map[string]struct {
		f    fakeProfiles
		cmd  wire.ConversationCreateCmd
		code wire.RefuseCode
	}{
		"unknown profile":                   {fakeProfiles{wire.ProviderClaude, true}, wire.ConversationCreateCmd{Profile: "nope"}, wire.RefuseNotFound},
		"no key":                            {fakeProfiles{wire.ProviderClaude, false}, wire.ConversationCreateCmd{Profile: "glm"}, wire.RefuseUnsupported},
		"other cli":                         {fakeProfiles{wire.ProviderCodex, true}, wire.ConversationCreateCmd{Profile: "glm"}, wire.RefuseUnsupported},
		"foreign model":                     {fakeProfiles{wire.ProviderClaude, true}, wire.ConversationCreateCmd{Profile: "glm", Model: &wire.Model{ID: "opus"}}, wire.RefuseOptionUnknown},
		"unsupported effort":                {fakeProfiles{wire.ProviderClaude, true}, wire.ConversationCreateCmd{Profile: "glm", Model: &wire.Model{ID: "glm-5", Effort: &medium}}, wire.RefuseOptionUnknown},
		"vendor model on the cli's account": {fakeProfiles{wire.ProviderClaude, true}, wire.ConversationCreateCmd{Model: &wire.Model{ID: "glm-5"}}, wire.RefuseOptionUnknown},
	} {
		r := profileRig(t, c.f)
		c.cmd.OpID, c.cmd.Cwd = "c1", "/w"
		if c.cmd.Provider == "" {
			c.cmd.Provider = wire.ProviderClaude
		}
		if res := r.do(c.cmd); res.R != wire.ResultRefused || res.Code != c.code || len(r.launcher.launched) != 0 {
			t.Errorf("%s: %+v", name, res)
		}
	}
	r := newRig(t)
	if res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude, Profile: "glm"}); res.R != wire.ResultRefused || res.Code != wire.RefuseUnsupported {
		t.Fatalf("a machine without profiles: %+v", res)
	}
}

func TestAProfileChatSwitchesOnlyAmongItsModels(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude, Profile: "glm"})
	if res.ID == nil {
		t.Fatalf("%+v", res)
	}
	r.id = r.made(res)
	if got := r.do(wire.ModelCmd{OpID: "m1", ID: r.id, Model: "opus"}); got.R != wire.ResultRefused || got.Code != wire.RefuseOptionUnknown {
		t.Errorf("a profile chat to Claude's own model: %+v", got)
	}
	high := wire.EffortHigh
	if got := r.do(wire.ModelCmd{OpID: "m2", ID: r.id, Model: "glm-4.5-air", Effort: &high}); got.R != wire.ResultAccepted {
		t.Errorf("a supported effort on a profile chat: %+v", got)
	}
	medium := wire.EffortMedium
	if got := r.do(wire.ModelCmd{OpID: "m3", ID: r.id, Model: "glm-4.5-air", Effort: &medium}); got.R != wire.ResultRefused || got.Code != wire.RefuseOptionUnknown {
		t.Errorf("an unsupported effort on a profile chat: %+v", got)
	}
}

// GitHub #24: a profile of a routed backend names its models «vendor/model»; create, switch and fork keep them.
func TestAProfileOfNamespacedModels(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude, Profile: "zai-router",
		Model: &wire.Model{ID: "zai/glm-5.3"}})
	if res.R != wire.ResultAccepted || res.ID == nil {
		t.Fatalf("create: %+v", res)
	}
	r.id = r.made(res)
	if got := r.launcher.launched; len(got) != 1 || got[0].Model == nil || got[0].Model.ID != "zai/glm-5.3" ||
		got[0].Model.Profile != "zai-router" {
		t.Fatalf("launched %+v", got)
	}
	if got := r.do(wire.ModelCmd{OpID: "m1", ID: r.id, Model: "zai/glm-4.6"}); got.R != wire.ResultAccepted {
		t.Errorf("switch among the profile's own: %+v", got)
	}
	for i, bad := range []string{"zai/glm;id", "other/glm-5.3", "zai//glm"} {
		got := r.do(wire.ModelCmd{OpID: fmt.Sprintf("b%d", i), ID: r.id, Model: bad})
		if got.R != wire.ResultRefused {
			t.Errorf("%q accepted: %+v", bad, got)
		}
	}
}

func TestAPlainChatDoesNotSwitchToAVendorModel(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	r.open()
	r.settle(wire.StateReady)
	if got := r.do(wire.ModelCmd{OpID: "m1", ID: r.id, Model: "glm-5"}); got.R != wire.ResultRefused || got.Code != wire.RefuseOptionUnknown {
		t.Errorf("%+v", got)
	}
	// A namespaced id is a profile's only: a plain chat refuses it as a bad request.
	if got := r.do(wire.ModelCmd{OpID: "m2", ID: r.id, Model: "zai/glm-5.3"}); got.R != wire.ResultRefused {
		t.Errorf("%+v", got)
	}
}

// A chat moves to any other: to a profile of the same CLI, to another profile, back to the CLI's own account, to the
// other CLI and to a profile of that. The new chat names its profile, or none; it never takes the source's.
func TestHandoffAmongProfiles(t *testing.T) {
	steps := []struct {
		name string
		cmd  wire.ConversationHandoffCmd
		want string // profile of the new chat
		code wire.RefuseCode
	}{
		{"claude to kimi", wire.ConversationHandoffCmd{Provider: wire.ProviderClaude, Profile: "kimi"}, "kimi", ""},
		{"claude to glm", wire.ConversationHandoffCmd{Provider: wire.ProviderClaude, Profile: "glm", Model: &wire.Model{ID: "glm-4.5-air"}}, "glm", ""},
		{"codex to grok", wire.ConversationHandoffCmd{Provider: wire.ProviderCodex, Profile: "xai"}, "xai", ""},
		{"claude to the CLI's own account", wire.ConversationHandoffCmd{Provider: wire.ProviderClaude, Model: &wire.Model{ID: "opus"}}, "", ""},
		{"to codex", wire.ConversationHandoffCmd{Provider: wire.ProviderCodex, Model: &wire.Model{ID: "gpt-5.4"}}, "", ""},
		{"a profile of the other CLI", wire.ConversationHandoffCmd{Provider: wire.ProviderClaude, Profile: "xai"}, "", wire.RefuseUnsupported},
		{"a vendor model without its profile", wire.ConversationHandoffCmd{Provider: wire.ProviderClaude, Model: &wire.Model{ID: "kimi-k3"}}, "", wire.RefuseOptionUnknown},
		{"an unknown profile", wire.ConversationHandoffCmd{Provider: wire.ProviderClaude, Profile: "gemini"}, "", wire.RefuseNotFound},
	}
	for _, from := range []struct {
		name  string
		model *wire.Model
	}{{"the CLI's own account", nil}, {"kimi", &wire.Model{ID: "kimi-k3", Profile: "kimi"}}} {
		for _, c := range steps {
			r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
			r.twoTurns()
			if from.model != nil {
				a := r.rt.actor(r.id)
				if err := r.rt.on(a, func(cv *conv, _ time.Time) { cv.rec.Model = from.model; cv.touch(); a.publish() }); err != nil {
					t.Fatal(err)
				}
			}
			c.cmd.OpID, c.cmd.ID, c.cmd.Mode, c.cmd.Text = "h1", r.id, wire.HandoffExcerpt, "context"
			res := r.do(c.cmd)
			name := from.name + " -> " + c.name
			if c.code != "" {
				if res.R != wire.ResultRefused || res.Code != c.code || len(r.launcher.launched) != 0 {
					t.Errorf("%s: %+v", name, res)
				}
				continue
			}
			if res.R != wire.ResultAccepted || res.ID == nil {
				t.Errorf("%s: %+v", name, res)
				continue
			}
			got := r.launcher.launched[len(r.launcher.launched)-1]
			if got.Provider != c.cmd.Provider || (got.Model != nil && got.Model.Profile != c.want) || (got.Model == nil && c.want != "") ||
				!strings.HasPrefix(got.First, `<handoff from="`+r.id+`"`) {
				t.Errorf("%s: launched %+v", name, got)
			}
			rec := r.recordOf(*res.ID)
			o := rec.Origin
			if o == nil || o.K != wire.OriginHandoff || o.FromProvider != wire.ProviderClaude || profileOf(o.FromModel) != profileOf(from.model) ||
				profileOf(rec.Model) != c.want {
				t.Errorf("%s: origin %+v model %+v", name, o, rec.Model)
			}
			r.id = r.made(res)
			for i, mode := range []wire.MessageMode{wire.ModeNow, wire.ModeSteer} {
				if sent := r.send(fmt.Sprintf("after-%d", i), "after handoff", mode); sent.R == wire.ResultRefused {
					t.Errorf("%s: %s after handoff: %+v", name, mode, sent)
				}
			}
			if len(r.launcher.launched) != 1 || r.launcher.launched[0].First != got.First {
				t.Errorf("%s: a later message displaced the first prompt: %+v", name, r.launcher.launched)
			}
		}
	}
}

// A handoff to a profile whose key was removed is refused, not launched to fail.
func TestHandoffToAProfileWithoutAKey(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: false})
	r.twoTurns()
	res := r.do(wire.ConversationHandoffCmd{OpID: "h1", ID: r.id, Provider: wire.ProviderClaude, Profile: "glm", Mode: wire.HandoffExcerpt, Text: "x"})
	if res.R != wire.ResultRefused || res.Code != wire.RefuseUnsupported || len(r.launcher.launched) != 0 {
		t.Fatalf("%+v", res)
	}
}

// The excerpt is cut to the window of the target model: a profile's own, not a guess by provider.
func TestExcerptBudgetUsesTheProfilesWindow(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	if got := r.rt.budgetFor(wire.ProviderClaude, "glm-5", "glm"); got != 8_000 {
		t.Errorf("glm-5: %d", got)
	}
	if got := r.rt.budgetFor(wire.ProviderClaude, "glm-4.5-air", "glm"); got != handoff.DefaultBudget {
		t.Errorf("a model the profile has no window for falls back to the provider's: %d", got)
	}
	if got := r.rt.budgetFor(wire.ProviderClaude, "opus", ""); got != handoff.DefaultBudget {
		t.Errorf("no profile: %d", got)
	}
	r.twoTurns()
	if _, err := r.rt.Excerpt(r.id, wire.ProviderClaude, "glm-5", "glm"); err != nil {
		t.Fatal(err)
	}
}

// A fork keeps the profile of the chat it branches off.
func TestForkKeepsTheProfile(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	u1, _ := r.twoTurns()
	if err := r.rt.call(context.Background(), r.id, func(cv *conv, _ time.Time) { cv.rec.Model = &wire.Model{ID: "glm-5", Profile: "glm"}; cv.touch() }); err != nil {
		t.Fatal(err)
	}
	first := wire.ClaudeEntryID(u1, 0)
	res := r.do(wire.ConversationForkCmd{OpID: "f1", ID: r.id, AtTurn: &first})
	if res.R != wire.ResultAccepted || res.ID == nil {
		t.Fatalf("%+v", res)
	}
	got := r.launcher.launched[len(r.launcher.launched)-1]
	if got.Model == nil || got.Model.Profile != "glm" || profileOf(r.recordOf(*res.ID).Model) != "glm" {
		t.Fatalf("launched %+v", got)
	}
}

// The session of a conversation on a profile is told to whoever counts spend by account, once it is known; a
// conversation on the CLI's own sign-in tells nobody.
func TestTheSessionOfAProfileIsToldItsAccount(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	var told []string
	r.rt.d.SessionAccount = func(p wire.Provider, session, profile string) {
		told = append(told, string(p)+"|"+session+"|"+profile)
	}
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude, Profile: "glm", Model: &wire.Model{ID: "glm-5"}})
	if res.R != wire.ResultAccepted || res.ID == nil {
		t.Fatalf("%+v", res)
	}
	if err := r.rt.Attach(*res.ID, "s1", "", ""); err != nil || len(told) != 0 {
		t.Fatalf("told before the session is known: %v %v", err, told)
	}
	if err := r.rt.Attach(*res.ID, "s1", r.path, "sess-1"); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0] != "claude|sess-1|glm" {
		t.Fatalf("told %v", told)
	}

	own := r.do(wire.ConversationCreateCmd{OpID: "c2", Cwd: "/w", Provider: wire.ProviderClaude})
	if own.R != wire.ResultAccepted || own.ID == nil {
		t.Fatalf("%+v", own)
	}
	if err := r.rt.Attach(*own.ID, "s1", "", "sess-2"); err != nil || len(told) != 1 {
		t.Fatalf("the CLI's own sign-in was told as an account: %v %v", err, told)
	}
}

// A second choice can arrive while the provider validates the first one. Returning to the
// original model is still a new request until the in-flight selection has finished.
func TestLatestProfileModelChoiceSurvivesEarlierValidation(t *testing.T) {
	const original, first = "lab--qwen3-coder", "lab--qwen4-max"
	for _, pending := range []bool{false, true} {
		for _, rejected := range []bool{false, true} {
			t.Run(fmt.Sprintf("queued=%t/rejected=%t", pending, rejected), func(t *testing.T) {
				r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
				r.open()
				r.settle(wire.StateReady)
				c := r.rt.actor(r.id).c
				c.rec.Model = &wire.Model{ID: original, Profile: "x-lab"}
				answer := "Set model to " + first
				if rejected {
					answer = "Model '" + first + "' not found"
				}
				r.agentSays(map[string]string{"/model " + first: answer, "/model " + original: "Set model to " + original})
				now := c.d.Clock.Now()
				cmd := wire.ModelCmd{ID: r.id, Model: first}
				var initial wire.CmdResult
				if pending {
					c.queueModel(cmd, now, false)
					c.applyPending(now)
				} else {
					c.model(cmd, func(res wire.CmdResult) { initial = res }, now)
				}
				if p := c.rec.PendingModel; p == nil || p.ID != first || !p.Applying || c.rec.Model.ID != original {
					t.Fatalf("validating: %+v, %+v", p, c.rec.Model)
				}
				c.model(wire.ModelCmd{ID: r.id, Model: original}, func(res wire.CmdResult) {
					if res.R != wire.ResultAccepted {
						t.Errorf("replacement: %+v", res)
					}
				}, now)
				if p := c.rec.PendingModel; p == nil || p.ID != original || p.Applying {
					t.Fatalf("replacement: %+v", p)
				}
				r.rt.drain()
				if c.rec.PendingModel != nil || c.rec.Model.ID != original || c.rec.Model.Profile != "x-lab" {
					t.Fatalf("final: %+v, %+v", c.rec.PendingModel, c.rec.Model)
				}
				want := []string{"line:/model " + first}
				if !rejected {
					want = append(want, "line:/model "+original)
				}
				if !slices.Equal(r.pane.calls, want) {
					t.Fatalf("commands: %v, want %v", r.pane.calls, want)
				}
				if !pending && initial.R != wire.ResultAccepted {
					t.Fatalf("accept before validation: %+v", initial)
				}
			})
		}
	}
}

func TestRejectedExternalModelKeepsTheConfirmedSelection(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	r.open()
	r.settle(wire.StateReady)
	c := r.rt.actor(r.id).c
	const original, missing = "lab--qwen3-coder", "lab--qwen4-max"
	c.rec.Model = &wire.Model{ID: original, Profile: "x-lab"}
	r.agentSays(map[string]string{"/model " + missing: "Model '" + missing + "' not found"})
	res := r.do(wire.ModelCmd{OpID: "rejected", ID: r.id, Model: missing})
	if res.R != wire.ResultAccepted {
		t.Fatalf("queued: %+v", res)
	}
	if c.rec.PendingModel != nil || c.rec.Model.ID != original || len(c.rec.ModelLog) != 1 {
		t.Fatalf("pending=%+v, model=%+v, log=%+v", c.rec.PendingModel, c.rec.Model, c.rec.ModelLog)
	}
	sw := c.rec.ModelLog[0]
	if sw.Refused == nil || *sw.Refused != wire.RefuseOptionUnknown || sw.To.ID != missing || sw.To.Profile != "x-lab" {
		t.Fatalf("refusal: %+v", sw)
	}
}

// The vendor retired the model of a stopped chat: nothing starts on it, and the model the person picks instead is the
// one the agent comes back on.
func TestAStoppedChatOfARetiredModelResumesOnThePickedOne(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	r.open()
	r.settle(wire.StateReady)
	c := r.rt.actor(r.id).c
	c.rec.Model = &wire.Model{ID: "glm-4", Profile: "glm", Permission: wire.PermissionPlan}
	r.machine.probes["s1"] = Probe{Session: true, Shell: true, Resumable: true}
	r.tick(time.Second)
	r.launcher.refuseModel = "glm-4"
	r.send("m1", "hello", wire.ModeQueue)
	if p := r.record().Queue.Paused; p == nil || p.Reason != wire.PausedLaunchFailed {
		t.Fatalf("paused %+v", p)
	}
	high := wire.EffortHigh
	if res := r.do(wire.ModelCmd{OpID: "mo1", ID: r.id, Model: "glm-5", Effort: &high}); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if res := r.do(wire.QueueResumeCmd{OpID: "r1", ConversationID: r.id}); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	rec := r.record()
	if rec.State.K != wire.StateStarting || rec.Queue.Paused != nil {
		t.Fatalf("not resumed: %+v %+v", rec.State, rec.Queue.Paused)
	}
	if m := rec.Model; m.ID != "glm-5" || m.Profile != "glm" || m.Effort == nil || *m.Effort != high || m.Permission != wire.PermissionPlan || rec.PendingModel != nil {
		t.Fatalf("runs on %+v, waiting %+v", m, rec.PendingModel)
	}
	if n := len(rec.ModelLog); n != 1 || rec.ModelLog[0].To.ID != "glm-5" || rec.ModelLog[0].Refused != nil {
		t.Fatalf("log %+v", rec.ModelLog)
	}
}

// A model still on the list is resumed as before: the pick waits for the agent's prompt.
func TestAStoppedChatKeepsAListedModelUntilItsPrompt(t *testing.T) {
	r := profileRig(t, fakeProfiles{via: wire.ProviderClaude, configured: true})
	r.open()
	r.settle(wire.StateReady)
	r.rt.actor(r.id).c.rec.Model = &wire.Model{ID: "glm-4.5-air", Profile: "glm"}
	r.machine.probes["s1"] = Probe{Session: true, Shell: true, Resumable: true}
	r.tick(time.Second)
	r.do(wire.ModelCmd{OpID: "mo1", ID: r.id, Model: "glm-5"})
	r.send("m1", "hello", wire.ModeQueue)
	if rec := r.record(); rec.State.K != wire.StateStarting || rec.Model.ID != "glm-4.5-air" || rec.PendingModel == nil {
		t.Fatalf("%+v %+v %+v", rec.State, rec.Model, rec.PendingModel)
	}
}
