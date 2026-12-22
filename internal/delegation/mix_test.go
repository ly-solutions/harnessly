package delegation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// theMix is «субагентов гоняй на gpt по подписке, тяжёлое на дипсике через прокси, мелочь на qwen» as an agent passes it on.
func theMix() []any {
	return []any{
		map[string]any{"agent_model": "гпт 5.5", "profile": "own", "effort": "high"},
		map[string]any{"agent_model": "дипсик", "profile": "acme", "for": "тяжёлое"},
		map[string]any{"agent_model": "квен кодер", "for": "мелочь"},
	}
}

// objects turns the maps of a test's arguments into what the MCP server parses.
func objects(t *testing.T, list []any) any {
	t.Helper()
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsvalue.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func mixRig(t *testing.T) *rig {
	r := newTestRig(t)
	machineModels(r)
	text, isErr := r.call("tab-root", "subagent_model", map[string]any{"mix": objects(t, theMix())})
	if isErr || !strings.Contains(text, "1. gpt-5.5 · high (codex, its own account); 2. corp--deepseek-v4 (claude, profile x-corp) for «тяжёлое»; 3. qwen3-coder (claude, profile qwen) for «мелочь»") {
		t.Fatal(text)
	}
	return r
}

func (r *rig) runsOn(args map[string]any) (string, string) {
	r.t.Helper()
	args["prompt"] = "x"
	text, isErr := r.call("tab-root", "delegate_task", args)
	if isErr {
		return "", text
	}
	m := mustRecord(r.t, r.convs, idOf(r.t, text)).Model
	name := m.ID
	if m.Profile != "" {
		name = m.Profile + "/" + name
	}
	return name, text
}

func TestAMixIsFollowedByItsWords(t *testing.T) {
	r := mixRig(t)
	r.svc.Book = &Book{Path: r.svc.Book.Path} // kept on disk
	for _, c := range []struct {
		args       map[string]any
		want, said string
	}{
		{map[string]any{}, "gpt-5.5", "entry 1 of the chat's standing mix"},
		{map[string]any{"mix_entry": "2"}, "x-corp/corp--deepseek-v4", "entry 2 of the chat's standing mix, corp--deepseek-v4 (claude, profile x-corp) for «тяжёлое»"},
		{map[string]any{"mix_entry": "тяжелое"}, "x-corp/corp--deepseek-v4", "entry 2"},
		{map[string]any{"mix_entry": "мелочь"}, "qwen/qwen3-coder", "entry 3"},
		{map[string]any{"mix_entry": "квен"}, "qwen/qwen3-coder", "entry 3"},
		// The mix has one Qwen of the two providers' ones: its name is that one.
		{map[string]any{"agent_model": "qwen"}, "qwen/qwen3-coder", "entry 3"},
		{map[string]any{"agent_model": "opus"}, "opus", ""}, // not in the mix: an exception
	} {
		got, text := r.runsOn(c.args)
		if got != c.want || !strings.Contains(text, c.said) || c.said == "" && strings.Contains(text, "standing mix") {
			t.Errorf("%v: %q %s", c.args, got, text)
		}
		for id := range r.convs.recs {
			if id != "tab-root" {
				delete(r.convs.recs, id)
			}
		}
	}
	for _, c := range []struct {
		args map[string]any
		has  string
	}{
		{map[string]any{"mix_entry": "7"}, "no entry 7"},
		{map[string]any{"mix_entry": "перевод"}, "name its number: 1. gpt-5.5"},
		{map[string]any{"mix_entry": "2", "agent_model": "opus"}, "not both"},
		{map[string]any{"provider": "claude"}, "gpt-5.5 is not a claude one"},
	} {
		if got, text := r.runsOn(c.args); got != "" || !strings.Contains(text, c.has) {
			t.Errorf("%v: %q %s", c.args, got, text)
		}
	}
}

func TestAMixIsCheckedEntryByEntry(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	for _, c := range []struct {
		mix []any
		has string
	}{
		{[]any{map[string]any{"agent_model": "opus"}, map[string]any{"agent_model": "glm", "for": "мелочь"}}, "entry 2 (glm for «мелочь»): glm/glm-5.3 is there, but profile glm cannot be used now: no key"},
		{[]any{map[string]any{"agent_model": "qwen3.8-max"}, map[string]any{"agent_model": "opus", "for": "a"}}, "entry 1 (qwen3.8-max)"},
		{[]any{map[string]any{"agent_model": "opus"}, map[string]any{"agent_model": "k3"}}, "entry 2 (kimi-k3 (claude, profile kimi-code)) does not say what it is for"},
		{[]any{map[string]any{"agent_model": "opus"}, map[string]any{"for": "мелочь"}}, "entry 2 ("},
		{[]any{map[string]any{"model": "opus"}}, "entry 1 of mix: name the model with agent_model"},
		{[]any{"opus"}, "must be an object"},
	} {
		text, isErr := r.call("tab-root", "subagent_model", map[string]any{"mix": objects(t, c.mix)})
		if !isErr || !strings.Contains(text, c.has) {
			t.Errorf("%v: %s", c.mix, text)
		}
	}
	if _, _, ok := r.svc.Standing("tab-root"); ok {
		t.Error("a refused mix was set")
	}
}

// What cannot be used is refused with the other entries, and the agent's next pick is taken.
func TestAnEntryIsNotReplacedInSilence(t *testing.T) {
	r := mixRig(t)
	limited := map[wire.Provider]bool{wire.ProviderCodex: true}
	r.svc.LimitReset = func(p wire.Provider) time.Time {
		if limited[p] {
			return time.UnixMilli(1_700_000_000_000).Add(3 * time.Hour)
		}
		return time.Time{}
	}
	down := ""
	r.svc.Reach = func(_ context.Context, profile string) string {
		if profile == down {
			return "proxy.example.com does not answer"
		}
		return ""
	}
	before := len(r.convs.order)
	got, text := r.runsOn(map[string]any{})
	if got != "" || !strings.Contains(text, "used up until 2023-11-15 01:13 UTC") || !strings.Contains(text, "2. corp--deepseek-v4 (claude, profile x-corp) for «тяжёлое»; 3. qwen3-coder") {
		t.Fatalf("a limited entry: %q %s", got, text)
	}
	down = "x-corp"
	if got, text = r.runsOn(map[string]any{"mix_entry": "2"}); got != "" || !strings.Contains(text, "does not answer") || !strings.Contains(text, "1. gpt-5.5 · high (codex, its own account) (its limit is used up") ||
		strings.Contains(text, "do not take another") {
		t.Fatalf("an entry whose provider is down: %q %s", got, text)
	}
	if len(r.convs.order) != before {
		t.Fatal("a refused task started a chat")
	}
	if got, text = r.runsOn(map[string]any{"mix_entry": "3"}); got != "qwen/qwen3-coder" {
		t.Fatal(text)
	}
	// With nothing else to take, the limited one starts and waits, as a single choice does.
	profiles := r.svc.Profiles
	r.svc.Profiles = func(p wire.Provider) []Profile {
		out := profiles(p)
		for i := range out {
			out[i].Blocked = "it is switched off"
		}
		return out
	}
	if got, text = r.runsOn(map[string]any{}); got != "gpt-5.5" || !strings.Contains(text, "used up until") {
		t.Fatalf("%q %s", got, text)
	}
}

func TestThePersonsDefaultHoldsWhereTheChatHasNone(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	r.svc.DefaultMix = func(top wire.Conversation) Mix {
		if top.ID != "tab-root" {
			t.Errorf("asked for %s", top.ID)
		}
		return Mix{{Choice: Choice{Provider: wire.ProviderClaude, Model: "sonnet"}}}
	}
	got, text := r.runsOn(map[string]any{})
	if got != "sonnet" {
		t.Fatal(text)
	}
	child := idOf(t, text)
	if _, at, ok := r.svc.Standing(child); !ok || at != "" {
		t.Fatal("a chat further down does not follow the default")
	}
	// The chat's own choice wins; reset once it is the default again, twice the chat goes without.
	r.call("tab-root", "subagent_model", map[string]any{"agent_model": "k3"})
	if got, _ = r.runsOn(map[string]any{}); got != "kimi-code/kimi-k3" {
		t.Fatal(got)
	}
	if text, _ = r.call("tab-root", "subagent_model", map[string]any{"reset": true}); !strings.Contains(text, "default for new chats holds here now: sonnet") {
		t.Fatal(text)
	}
	r.call("tab-root", "subagent_model", map[string]any{"reset": true})
	if _, _, ok := r.svc.Standing("tab-root"); ok {
		t.Fatal("the default holds after its reset")
	}
	if _, _, ok := r.svc.Standing(child); ok {
		t.Fatal("the default holds under a chat that took it back")
	}
}

func TestTheDefaultIsAskedForOnlyWhenTold(t *testing.T) {
	r := newTestRig(t)
	machineModels(r)
	var asked []Mix
	var fail error
	r.svc.SetDefaultMix = func(_ context.Context, conv string, m Mix) (string, error) {
		asked = append(asked, m)
		return "It waits for the person.", fail
	}
	r.call("tab-root", "subagent_model", map[string]any{"mix": objects(t, theMix())})
	if len(asked) != 0 {
		t.Fatal("a chat's choice became the default")
	}
	if text, isErr := r.call("tab-root", "subagent_model", map[string]any{"default": true}); isErr || text != "It waits for the person." || len(asked[0]) != 3 {
		t.Fatal(text)
	}
	if text, isErr := r.call("tab-root", "subagent_model", map[string]any{"agent_model": "opus", "default": true}); isErr || len(asked[1]) != 1 || !strings.Contains(text, "It waits") {
		t.Fatal(text)
	}
	if _, isErr := r.call("tab-root", "subagent_model", map[string]any{"reset": true, "default": true}); isErr || asked[2] != nil {
		t.Fatal("no reset of the default")
	}
	if _, _, ok := r.svc.Standing("tab-root"); !ok {
		t.Fatal("the chat's own choice went with the default")
	}
	fail = errors.New("too many changes wait")
	if text, isErr := r.call("tab-root", "subagent_model", map[string]any{"agent_model": "sonnet", "default": true}); isErr || !strings.Contains(text, "Set: every chat") || !strings.Contains(text, "Not made the default") {
		t.Fatal(text)
	}
}
