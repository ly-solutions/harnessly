package dotsignal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseP(t *testing.T) {
	for text, want := range map[string]float64{`{"p": 0.42}`: 0.42, "```json\n{\"p\":1}\n```": 1, `{"p": .3}`: 0.3} {
		if p, ok := ParseP(text); !ok || p != want {
			t.Errorf("%q: %v %v", text, p, ok)
		}
	}
	for _, text := range []string{"", `{"p": 1.5}`, "maybe"} {
		if _, ok := ParseP(text); ok {
			t.Errorf("%q gave p", text)
		}
	}
}

func TestArmsSplitEventsStablyAndOnlyCheapModels(t *testing.T) {
	a := 0
	for i := 0; i < 1000; i++ {
		id := "ev" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + string(rune('0'+i%10)) + strings.Repeat("y", i/26)
		if ArmOf(id) != ArmOf(id) {
			t.Fatal("arm is not stable")
		}
		if ArmOf(id) == ArmA {
			a++
		}
	}
	if a < 400 || a > 600 {
		t.Fatalf("A got %d of 1000", a)
	}
	if m, think := ArmModel(ArmA); m != ModelHaiku || !think {
		t.Fatal("arm A is Haiku with reasoning")
	}
	if m, _ := ArmModel(ArmB); m != ModelLuna {
		t.Fatal("arm B is Luna")
	}
	if _, err := Judge(context.Background(), nil, "anthropic/claude-opus-5.5", false, "", "x"); err == nil {
		t.Fatal("a smart model ran the filter")
	}
}

// OpenRouter fails: Haiku answers through the subscription (a fake claude here).
func TestAskFallsBackToTheSubscription(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat >/dev/null\necho '{\"result\":\"{\\\"p\\\": 0.7}\",\"is_error\":false,\"total_cost_usd\":0.0004}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	m := Machine{ClaudeBinary: bin, ClaudeEnv: []string{"PATH=" + os.Getenv("PATH")},
		Key: func(context.Context) (string, error) { return "", errors.New("no key") }}
	a, err := Judge(context.Background(), m.Ask, ModelHaiku, false, "", "дедлайн дз4 завтра")
	if err != nil || a.P != 0.7 || a.Via != ViaSubscription || a.CostUSD != 0.0004 {
		t.Fatalf("%+v %v", a, err)
	}
	if _, _, _, err := m.Ask(context.Background(), ModelDeepSeek, false, "", "x"); err == nil {
		t.Fatal("DeepSeek has no subscription to fall back to")
	}
}

// a Codex call through the subscription is priced at Luna's list price from the tokens it printed.
func TestCodexSpendPricesTheSubscription(t *testing.T) {
	sp := codexSpend(subscriptionLuna, "OpenAI Codex v1\n--------\ntokens used\n12,000\n")
	if sp.In != 10800 || sp.Out != 1200 || sp.CostUSD <= 0 {
		t.Fatalf("%+v", sp)
	}
	if sp := codexSpend(subscriptionLuna, "tokens used: 1000"); sp.In != 900 || sp.Out != 100 {
		t.Fatalf("%+v", sp)
	}
	for _, s := range []string{"", "no tokens here", "tokens used\n0"} {
		if sp := codexSpend(subscriptionLuna, s); sp != (Spend{}) {
			t.Fatalf("%q: %+v", s, sp)
		}
	}
}
