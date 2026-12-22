package delegation

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// machineModels is a machine with the CLIs' own accounts, a vendor's subscription, a company's proxy, a vendor without
// a key and a local server that both CLIs run on.
func machineModels(r *rig) {
	effort := []wire.Effort{wire.EffortLow, wire.EffortHigh}
	r.svc.Models = func(p wire.Provider) []wire.AgentModel {
		switch p {
		case wire.ProviderClaude:
			return []wire.AgentModel{{ID: "opus", Label: "Opus", Efforts: effort}, {ID: "sonnet", Label: "Sonnet", Efforts: effort}, {ID: "haiku", Label: "Haiku"},
				{ID: "claude-opus-5-6", Label: "Opus 5.6", Efforts: effort}, {ID: "claude-opus-5-5", Label: "Opus 5.5", Efforts: effort}}
		case wire.ProviderCodex:
			return []wire.AgentModel{{ID: "gpt-5.5", Label: "GPT-5.5", Efforts: effort}, {ID: "gpt-5.5-mini", Label: "GPT-5.5 mini"}}
		}
		return nil
	}
	r.svc.Profiles = func(p wire.Provider) []Profile {
		switch p {
		case wire.ProviderClaude:
			return []Profile{
				{ID: "kimi-code", Label: "Kimi Code", Models: []wire.AgentModel{{ID: "kimi-k3", Label: "Kimi K3", Efforts: effort}, {ID: "kimi-k2.7", Label: "Kimi K2.7"}}},
				{ID: "qwen", Label: "Qwen Token Plan", Models: []wire.AgentModel{{ID: "qwen3.8-max", Label: "Qwen3.8 Max"}, {ID: "qwen3-coder", Label: "Qwen3 Coder"}}},
				{ID: "x-corp", Label: "Acme Proxy", Custom: true, Prefix: "corp--",
					Models: []wire.AgentModel{{ID: "corp--qwen3.8-max", Label: "qwen3.8-max"}, {ID: "corp--deepseek-v4", Label: "deepseek-v4"}, {ID: "corp--claude-sonnet-5-6", Label: "claude-sonnet-5-6"}}},
				{ID: "glm", Label: "GLM Coding Plan", Blocked: "no key is saved for it (Settings → Providers)", Models: models("glm-5.3")},
				{ID: "x-kimi", Label: "Kimi, default account", Unlisted: true, Models: models("kimi-k3")},
				{ID: "x-ollama", Label: "Ollama", Custom: true, Models: models("llama4:70b")},
			}
		case wire.ProviderCodex:
			return []Profile{{ID: "x-ollama-codex", Label: "Ollama", Custom: true, Models: models("llama4:70b")}}
		}
		return nil
	}
}

func TestALooseNameIsTheOneModelItFits(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	root := mustRecord(t, r.convs, "tab-root")
	for _, c := range []struct{ model, profile, want string }{
		{"opus", "", "opus"},
		{"Opus", "", "opus"},
		{"опус", "", "opus"},
		{"на опусе", "", ""}, // words that are no name are not guessed around
		{"опусе", "", "opus"},
		{"опус 5.6", "", "claude-opus-5-6"},
		{"Opus 5.5", "", "claude-opus-5-5"},
		{"claude opus 5 6", "", "claude-opus-5-6"},
		{"соннет", "", "sonnet"},
		{"хайку", "", "haiku"},
		{"GPT 5.5", "", "gpt-5.5"},
		{"гпт 5.5 мини", "", "gpt-5.5-mini"},
		{"k3", "", "kimi-code/kimi-k3"},
		{"кими к3", "", "kimi-code/kimi-k3"},
		{"кими", "", "kimi-code/kimi-k3"},
		{"дипсик", "", "x-corp/corp--deepseek-v4"},
		{"deepseek-v4", "", "x-corp/corp--deepseek-v4"},
		{"квен кодер", "", "qwen/qwen3-coder"},
		{"x-corp/qwen3.8-max", "", "x-corp/corp--qwen3.8-max"},
		{"qwen", "acme", "x-corp/corp--qwen3.8-max"},
		{"квен макс", "Acme Proxy", "x-corp/corp--qwen3.8-max"},
		{"", "Kimi Code", "kimi-code/kimi-k3"},
		{"llama4", "", "x-ollama/llama4:70b"}, // the caller's CLI of the two that run on the server
	} {
		got, _, err := r.svc.choose(Task{Model: c.model, Profile: c.profile}, root)
		if c.want == "" {
			if err == nil {
				t.Errorf("%q became %s", c.model, got)
			}
			continue
		}
		name := got.Model
		if got.Profile != "" {
			name = got.Profile + "/" + name
		}
		if err != nil || name != c.want {
			t.Errorf("%q on %q: got %q (%v), want %q", c.model, c.profile, name, err, c.want)
		}
	}
}

func TestANameThatIsNotOneModelIsRefusedWithTheCloseOnes(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	root := mustRecord(t, r.convs, "tab-root")
	for _, c := range []struct {
		task Task
		code string
		has  []string
	}{
		{Task{Model: "qwen3.8-max"}, "ambiguous", []string{"qwen/qwen3.8-max", "x-corp/corp--qwen3.8-max"}},
		{Task{Model: "qwen 3"}, "bad-request", nil}, // 3 is not 3.8, qwen3-coder is it: see below
		{Task{Model: "qwen 4"}, "bad-request", []string{"close to it", "qwen/qwen3.8-max"}},
		{Task{Model: "sonet 9"}, "bad-request", []string{"close to it", "sonnet"}},
		{Task{Model: "mistral"}, "bad-request", []string{"list_models", "opus, sonnet"}},
		{Task{Profile: "x-corp"}, "ambiguous", []string{"no default", "corp--deepseek-v4"}},
		{Task{Model: "glm"}, "not-ready", []string{"no key is saved", "do not take another"}},
		{Task{Model: "глм 5.3"}, "not-ready", []string{"glm/glm-5.3", "no key is saved"}},
		{Task{Profile: "glm"}, "not-ready", []string{"no key is saved"}},
		{Task{Model: "sonnet 5.6"}, "ambiguous", []string{"sonnet (provider claude, its own account)", "x-corp/corp--claude-sonnet-5-6"}},
		{Task{Model: "haiku", Effort: wire.EffortHigh}, "bad-request", []string{"takes no effort"}},
		{Task{Model: "k3", Effort: wire.EffortMax}, "bad-request", []string{"takes the efforts low, high"}},
	} {
		got, _, err := r.svc.choose(c.task, root)
		if c.has == nil {
			if err != nil || got.Model != "qwen3-coder" {
				t.Errorf("%+v: %s %v", c.task, got, err)
			}
			continue
		}
		ref, ok := asRefusal(err)
		if !ok {
			t.Errorf("%+v became %s", c.task, got)
			continue
		}
		for _, h := range c.has {
			if ref.Code != c.code || !strings.Contains(ref.Msg, h) {
				t.Errorf("%+v: %s %q, want %s with %q", c.task, ref.Code, ref.Msg, c.code, h)
			}
		}
	}
	// «own» says which of the two accounts it is; an effort the profile's model lists is taken.
	if got, note, err := r.svc.choose(Task{Model: "sonnet 5.6", Profile: OwnAccount}, root); err != nil || got.Model != "sonnet" || got.Profile != "" || !strings.Contains(note, "newest") {
		t.Errorf("own account: %s %q %v", got, note, err)
	}
	if got, _, err := r.svc.choose(Task{Model: "k3", Effort: wire.EffortHigh}, root); err != nil || got.Effort != wire.EffortHigh {
		t.Errorf("an effort of a profile's model: %s %v", got, err)
	}
}

// The chat is created on the very model, profile and effort named, and the answer names them.
func TestDelegateCreatesTheChatOnTheNamedModel(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	text, isErr := r.call("tab-root", "delegate_task", map[string]any{"prompt": "x", "agent_model": "кими к3", "effort": "high"})
	if isErr || !strings.Contains(text, "kimi-code/kimi-k3 · high") {
		t.Fatal(text)
	}
	rec := mustRecord(t, r.convs, idOf(t, text))
	if rec.Provider != wire.ProviderClaude || rec.Model == nil || rec.Model.ID != "kimi-k3" || rec.Model.Effort == nil || *rec.Model.Effort != wire.EffortHigh {
		t.Fatalf("%+v", rec.Model)
	}
	text, isErr = r.call("tab-root", "delegate_task", map[string]any{"prompt": "x", "agent_model": "gpt-5.5"})
	if isErr || mustRecord(t, r.convs, idOf(t, text)).Provider != wire.ProviderCodex {
		t.Fatalf("the model says the CLI: %s", text)
	}
}

func TestListModels(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	reset := time.UnixMilli(1_700_000_000_000).Add(3 * time.Hour)
	r.svc.LimitReset = func(p wire.Provider) time.Time {
		if p == wire.ProviderCodex {
			return reset
		}
		return time.Time{}
	}
	text, isErr := r.call("tab-root", "list_models", nil)
	if isErr {
		t.Fatal(text)
	}
	for _, want := range []string{"claude, its own account\n- opus «Opus» · efforts low, high", "profile kimi-code «Kimi Code»", "x-corp/corp--deepseek-v4",
		"profile glm «GLM Coding Plan» — not usable now: no key is saved", "codex, its own account — usage limit used up until 2023-11-15 01:13 UTC"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "x-kimi") {
		t.Errorf("an unlisted profile is listed:\n%s", text)
	}
	if text, _ = r.call("tab-root", "list_models", map[string]any{"query": "квен"}); !strings.Contains(text, "qwen/qwen3-coder") || !strings.Contains(text, "corp--qwen3.8-max") || strings.Contains(text, "opus") {
		t.Errorf("query:\n%s", text)
	}
}

func TestTheStandingModelIsFollowedKeptAndReset(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	text, isErr := r.call("tab-root", "subagent_model", map[string]any{"agent_model": "к3", "effort": "high"})
	if isErr || !strings.Contains(text, "kimi-k3 · high (claude, profile kimi-code)") {
		t.Fatal(text)
	}
	// Kept on disk: a new book of the same file has it.
	r.svc.Book = &Book{Path: r.svc.Book.Path}
	text, isErr = r.call("tab-root", "delegate_task", map[string]any{"prompt": "x"})
	if isErr || !strings.Contains(text, "kimi-code/kimi-k3") && !strings.Contains(text, "kimi-k3") || !strings.Contains(text, "standing choice") {
		t.Fatal(text)
	}
	child := idOf(t, text)
	if m := mustRecord(t, r.convs, child).Model; m == nil || m.ID != "kimi-k3" {
		t.Fatalf("%+v", m)
	}
	// The chats further down follow it too, and cannot reset what the chat above holds.
	if text, isErr = r.call(child, "delegate_task", map[string]any{"prompt": "x"}); isErr || !strings.Contains(text, "kimi-k3") {
		t.Fatal(text)
	}
	if text, _ = r.call(child, "subagent_model", map[string]any{"reset": true}); !strings.Contains(text, "tab-root") {
		t.Fatal(text)
	}
	// A model named in the call is this one task's.
	if text, isErr = r.call("tab-root", "delegate_task", map[string]any{"prompt": "x", "agent_model": "opus"}); isErr || !strings.Contains(text, "opus") {
		t.Fatal(text)
	}
	// Another CLI without a model contradicts it: said, not guessed.
	if text, isErr = r.call("tab-root", "delegate_task", map[string]any{"prompt": "x", "provider": "codex"}); !isErr || !strings.Contains(text, "kimi-k3") {
		t.Fatal(text)
	}
	// It stops working: the task is refused, no chat is started on anything else.
	profiles := r.svc.Profiles
	r.svc.Profiles = func(p wire.Provider) []Profile {
		out := profiles(p)
		for i := range out {
			if out[i].ID == "kimi-code" {
				out[i].Blocked = "it is switched on, but its account is signed out"
			}
		}
		return out
	}
	before := len(r.convs.order)
	if text, isErr = r.call("tab-root", "delegate_task", map[string]any{"prompt": "x"}); !isErr || !strings.Contains(text, "signed out") || !strings.Contains(text, "subagent_model") || len(r.convs.order) != before {
		t.Fatal(text)
	}
	r.svc.Profiles = profiles
	if text, isErr = r.call("tab-root", "subagent_model", map[string]any{"reset": true}); isErr || !strings.Contains(text, "Reset") {
		t.Fatal(text)
	}
	if text, isErr = r.call("tab-root", "delegate_task", map[string]any{"prompt": "x"}); isErr || strings.Contains(text, "kimi") {
		t.Fatal(text)
	}
}

func TestAnAccountThatCannotStartIsARefusal(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	r.svc.Account = func(p wire.Provider, profile bool) string {
		if p == wire.ProviderClaude && !profile {
			return "its CLI is signed out on this machine"
		}
		return ""
	}
	r.svc.Reach = func(_ context.Context, profile string) string {
		if profile == "x-corp" {
			return "proxy.example.com does not answer"
		}
		return ""
	}
	before := len(r.convs.order)
	for _, c := range []struct{ model, has string }{{"opus", "signed out"}, {"", "signed out"}, {"deepseek", "proxy.example.com does not answer"}} {
		args := map[string]any{"prompt": "x"}
		if c.model != "" {
			args["agent_model"] = c.model
		}
		if text, isErr := r.call("tab-root", "delegate_task", args); !isErr || !strings.Contains(text, c.has) {
			t.Errorf("%q: %s", c.model, text)
		}
	}
	if len(r.convs.order) != before {
		t.Error("a refused task started a chat")
	}
	if text, isErr := r.call("tab-root", "delegate_task", map[string]any{"prompt": "x", "agent_model": "k3"}); isErr {
		t.Errorf("a profile needs the CLI, not its sign-in: %s", text)
	}
}

func TestAUsedUpLimitIsSaidNotDodged(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	r.svc.LimitReset = func(wire.Provider) time.Time { return time.UnixMilli(1_700_000_000_000).Add(time.Hour) }
	text, isErr := r.call("tab-root", "delegate_task", map[string]any{"prompt": "x", "agent_model": "opus"})
	if isErr || !strings.Contains(text, "used up until 2023-11-14 23:13 UTC") {
		t.Fatal(text)
	}
	if m := mustRecord(t, r.convs, idOf(t, text)).Model; m == nil || m.ID != "opus" {
		t.Fatalf("%+v", m)
	}
}

// wait_conversation on a chat that stands on its limit says that, not that the person is asked something.
func TestAWaitNamesTheLimitAndTheFailure(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(nil)
	r.convs.finish(child, "You've hit your limit")
	rec := mustRecord(t, r.convs, child)
	reset := wire.Ms(1_800_000_000_000)
	rec.Limited = &wire.LimitHold{Provider: wire.ProviderClaude, ResetsAt: &reset}
	if o := outcome(rec, 0); o != Limited {
		t.Fatalf("outcome %q", o)
	}
	if text := ResultText(Result{Conv: rec, Outcome: Limited}); !strings.Contains(text, "outcome: limited") || !strings.Contains(text, "2027-01-15") {
		t.Fatal(text)
	}
	if text := ResultText(Result{Conv: rec, Outcome: Limited}); !strings.Contains(text, "does not go on by itself") {
		t.Fatal(text)
	}
	rec.Limited.ContinueAt = &reset
	if text := ResultText(Result{Conv: rec, Outcome: Limited}); !strings.Contains(text, "goes on by itself then") {
		t.Fatal(text)
	}
	detail := "402 insufficient balance"
	snap := wire.ConvSnapshot{Turns: []wire.Turn{{Status: wire.TurnFailed, Failure: &wire.TurnFailure{Code: "api-error", Detail: &detail}}}}
	if f := failureOf(snap); f != "api-error — 402 insufficient balance" {
		t.Fatalf("failure %q", f)
	}
}

// The parent hears when another model answered than the chat was started on, but not of the old model's answer right
// after the person changed the model.
func TestAnAnswerOfAnotherModelIsSaid(t *testing.T) {
	r := newTestRig(t)
	r.svc.AnsweredBy = func(context.Context, string) string { return "claude-haiku-5-5" }
	child := r.delegated(map[string]any{"agent_model": "opus"})
	r.convs.finish(child, "Done.\n\n"+MarkDone)
	rec := mustRecord(t, r.convs, child)
	if text := ResultText(r.svc.result(context.Background(), rec, Done)); !strings.Contains(text, "claude-haiku-5-5, not from opus") {
		t.Fatal(text)
	}
	rec.ModelLog = []wire.ModelSwitch{{At: rec.LastTurn.StartedAt + 1, To: *rec.Model}}
	if text := ResultText(r.svc.result(context.Background(), rec, Done)); strings.Contains(text, "haiku") {
		t.Fatal(text)
	}
}

func TestSameModel(t *testing.T) {
	for _, c := range []struct {
		asked, said string
		same        bool
	}{
		{"opus", "claude-opus-5-6", true},
		{"claude-opus-5-5", "claude-opus-5-5-20261001", true},
		{"corp--qwen3.8-max", "qwen3.8-max", true},
		{"kimi-k3", "kimi-k3", true},
		{"opus[1m]", "claude-opus-5-6", true},
		{"claude-opus-5-5", "claude-opus-5-6", false},
		{"opus", "claude-haiku-5-5", false},
		{"opus", "<synthetic>", true},
	} {
		if got := sameModel(c.asked, c.said); got != c.same {
			t.Errorf("%s answered by %s: %v", c.asked, c.said, got)
		}
	}
}

// A provider that is slow to answer the check is not a dead one: the chat starts, and the caller hears of it.
func TestASlowProviderIsNoRefusal(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	r.svc.Reach = func(ctx context.Context, _ string) string { return "proxy.example.com does not answer" }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	note, err := r.svc.reach(ctx, Choice{Provider: wire.ProviderClaude, Profile: "x-corp", Model: "corp--deepseek-v4"})
	if err != nil || !strings.Contains(note, "did not answer") {
		t.Fatalf("%q %v", note, err)
	}
}
