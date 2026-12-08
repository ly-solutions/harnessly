package providers

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestResolveModelTierFastPrefersHaikuThenFallsBackAcrossProviders(t *testing.T) {
	ready := map[string]bool{"gpt": true, "glm": true, "kimi-code": true}
	avail := ModelTierAvailability{
		ClaudeInstalled: true,
		ClaudeLoggedIn:  true,
		Presets:         Presets(),
		ProfileReady:    func(id string) bool { return ready[id] },
	}

	// Healthy Claude -> haiku.
	got, ok := ResolveModelTier(ModelTierFast, ModelTierConfig{}, avail, true)
	if !ok || got.Provider != wire.ProviderClaude || got.Profile != "" || got.Model != "haiku" {
		t.Fatalf("healthy claude fast: got %+v ok=%v", got, ok)
	}

	// Claude logged out / rate-limited -> automatically falls back to GPT Luna.
	avail.ClaudeRateLimited = true
	got, ok = ResolveModelTier(ModelTierFast, ModelTierConfig{}, avail, true)
	if !ok || got.Provider != wire.ProviderClaude || got.Profile != "gpt" || got.Model != "gpt-6-luna" {
		t.Fatalf("rate-limited claude fast fallback: got %+v ok=%v", got, ok)
	}

	// GPT down too: arbitrary transports are forbidden in read-only mode.
	ready["gpt"] = false
	if got, ok := ResolveModelTier(ModelTierFast, ModelTierConfig{}, avail, true); ok {
		t.Fatalf("unsafe restricted fallback %+v", got)
	}
	// Ordinary chats may still select GLM and Kimi.
	ready["gpt"] = false
	got, ok = ResolveModelTier(ModelTierFast, ModelTierConfig{}, avail, false)
	if !ok || got.Profile != "glm" || got.Model != "glm-5.3-flash" {
		t.Fatalf("glm fast fallback: got %+v ok=%v", got, ok)
	}

	// GLM down too -> automatically falls back to Kimi fast.
	ready["glm"] = false
	got, ok = ResolveModelTier(ModelTierFast, ModelTierConfig{}, avail, false)
	if !ok || got.Profile != "kimi-code" || got.Model != "kimi-for-coding" {
		t.Fatalf("kimi fast fallback: got %+v ok=%v", got, ok)
	}
}

func TestResolveModelTierRespectsLiveConfigOverridesAndReadOnlyBoundary(t *testing.T) {
	dir := t.TempDir()
	raw := `{"fast":[{"profile":"gemini"},{"profile":"gpt"},{"profile":"claude"}]}`
	if err := os.WriteFile(filepath.Join(dir, ModelTierConfigFile), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := LoadModelTierConfig(dir)
	avail := ModelTierAvailability{
		ClaudeInstalled:      true,
		ClaudeLoggedIn:       true,
		AntigravityInstalled: true,
		AntigravityLoggedIn:  true,
		Presets:              Presets(),
		ProfileReady:         func(id string) bool { return id == "gpt" },
	}

	// Non-read-only allows Gemini/Antigravity override first.
	got, ok := ResolveModelTier(ModelTierFast, cfg, avail, false)
	if !ok || got.Provider != wire.ProviderAntigravity || got.Model != "gemini-4-carbon-low" {
		t.Fatalf("override non-readonly: got %+v ok=%v", got, ok)
	}

	// Read-only skips non-Claude providers and picks the next Claude-routed override (GPT Luna).
	got, ok = ResolveModelTier(ModelTierFast, cfg, avail, true)
	if !ok || got.Provider != wire.ProviderClaude || got.Profile != "gpt" || got.Model != "gpt-6-luna" {
		t.Fatalf("override readonly: got %+v ok=%v", got, ok)
	}
}

func TestSubscriptionRecoveryNeverSelectsKeyBackedProfile(t *testing.T) {
	a := ModelTierAvailability{SubscriptionsOnly: true, ClaudeInstalled: true, ClaudeRateLimited: true, CodexLoggedIn: true, ProfileReady: func(string) bool { return true }}
	cfg := ModelTierConfig{Fast: []ModelTierEntry{{Profile: "kimi-code"}}}
	e, ok := ResolveModelTier(ModelTierFast, cfg, a, true)
	if !ok || e.Profile != "gpt" {
		t.Fatalf("unexpected reserve %+v", e)
	}
	a.CodexRateLimited = true
	if e, ok = ResolveModelTier(ModelTierFast, cfg, a, true); ok {
		t.Fatalf("unexpected billed reserve %+v", e)
	}
}

func TestBackgroundRouteV1(t *testing.T) {
	q := Preset{ID: QwenPlanProfile, Via: wire.ProviderClaude, BaseURL: "https://token-plan.maas.qwencloudapi.com/apps/anthropic", Models: []Model{{ID: "qwen4-max", Efforts: []wire.Effort{wire.EffortXHigh}}}}
	a := ModelTierAvailability{Presets: append(Presets(), q), ClaudeInstalled: true, ClaudeLoggedIn: true, CodexLoggedIn: true, QwenPlanKey: true, ProfileReady: func(string) bool { return true }}
	cfg := ModelTierConfig{AllowBackgroundQwen: true, Fast: []ModelTierEntry{{Profile: "auto"}}}
	for _, tc := range []struct {
		route          string
		tier           ModelTier
		profile, model string
	}{{"auto", ModelTierFast, "", "haiku"}, {"fallback", ModelTierFast, "gpt", "gpt-6.1-terra"}, {"gpt", ModelTierBalanced, "gpt", "gpt-6.2-sol"}, {"gpt", ModelTierSmart, "gpt", "gpt-6.2-astra"}, {"qwen", ModelTierFast, QwenPlanProfile, "qwen4-max"}} {
		a.BackgroundRoute = tc.route
		e, ok := ResolveModelTier(tc.tier, cfg, a, true)
		if !ok || e.Profile != tc.profile || e.Model != tc.model {
			t.Fatalf("%+v: got %+v", tc, e)
		}
	}
	a.BackgroundRoute = "fallback"
	a.CodexRateLimited = true
	e, ok := ResolveModelTier(ModelTierFast, cfg, a, true)
	if !ok || e.Profile != QwenPlanProfile {
		t.Fatal(e)
	}
	for _, f := range []func(*ModelTierAvailability, *ModelTierConfig){func(a *ModelTierAvailability, _ *ModelTierConfig) { a.QwenPlanKey = false }, func(_ *ModelTierAvailability, c *ModelTierConfig) { c.AllowBackgroundQwen = false }, func(a *ModelTierAvailability, _ *ModelTierConfig) { a.BackgroundRoute = "gpt" }, func(a *ModelTierAvailability, _ *ModelTierConfig) { a.BackgroundRoute = "unknown" }, func(a *ModelTierAvailability, _ *ModelTierConfig) {
		bad := q
		bad.Env = map[string]string{"ANTHROPIC_BASE_URL": "https://example.com"}
		a.Presets = []Preset{bad}
	}, func(a *ModelTierAvailability, _ *ModelTierConfig) {
		bad := q
		bad.BaseURL = "https://maas.qwencloudapi.com/apps/anthropic"
		a.Presets = []Preset{bad}
	}, func(a *ModelTierAvailability, _ *ModelTierConfig) {
		a.CodexRateLimited = false
		a.Presets = []Preset{{ID: "gpt", Via: wire.ProviderClaude}}
	}} {
		a, c := a, cfg
		f(&a, &c)
		if e, ok := ResolveModelTier(ModelTierFast, c, a, true); ok {
			t.Fatalf("unexpected reserve %+v", e)
		}
	}
}

func TestSubscriptionSettingsVerifyCredentialAndDestination(t *testing.T) {
	resetExtra(t)
	const profile = `{"profiles":[{"id":"qwen-token-plan","label":"Plan","vendor":"gpt","api":"anthropic","base_url":"https://token-plan.maas.qwencloudapi.com/apps/anthropic","models":[{"id":"qwen4-max"}]}]}`
	if err := AddProfiles([]byte(profile)); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: t.TempDir()}
	l := Launcher{Store: s}
	hooks := filepath.Join(s.Dir, "hooks.json")
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(hooks, "{}")
	write(s.KeyFile(QwenPlanProfile), "sk-sp-unit-test")
	get := func() error { _, err := l.SubscriptionSettings(QwenPlanProfile, "qwen4-max", hooks); return err }
	if get() == nil {
		t.Fatal("missing consent")
	}
	write(filepath.Join(s.Dir, ModelTierConfigFile), `{"allowBackgroundQwen":true}`)
	if err := get(); err != nil {
		t.Fatal(err)
	}
	write(s.KeyFile(QwenPlanProfile), "ordinary-metered-key")
	if get() == nil || s.QwenPlanReady() {
		t.Fatal("paid credential admitted")
	}
	if _, err := l.SubscriptionSettings("glm", "glm-5.3", hooks); err == nil {
		t.Fatal("generic transport admitted")
	}
}

func TestResolveModelTierInteractivePrefersNativeSubscriptionsAndRespectsLimits(t *testing.T) {
	avail := ModelTierAvailability{
		ClaudeInstalled:      true,
		ClaudeLoggedIn:       false, // e.g. login expired
		CodexInstalled:       true,
		CodexLoggedIn:        true,
		AntigravityInstalled: true,
		AntigravityLoggedIn:  true,
		Presets:              Presets(),
		ProfileReady:         func(id string) bool { return id == "glm" },
	}
	// Claude expired -> picks native Codex over API-key GLM profile.
	got, ok := ResolveModelTier(ModelTierBalanced, ModelTierConfig{}, avail, false)
	if !ok || got.Provider != wire.ProviderCodex || got.Model != "gpt-6.2-sol" {
		t.Fatalf("claude expired: got %+v ok=%v", got, ok)
	}
	// Codex rate-limited -> automatically falls back to native Antigravity/Gemini.
	avail.CodexRateLimited = true
	got, ok = ResolveModelTier(ModelTierBalanced, ModelTierConfig{}, avail, false)
	if !ok || got.Provider != wire.ProviderAntigravity || got.Model != "gemini-4-neon-medium" {
		t.Fatalf("codex limited: got %+v ok=%v", got, ok)
	}
	// Antigravity rate-limited too -> falls back to GLM profile.
	avail.AntigravityRateLimited = true
	got, ok = ResolveModelTier(ModelTierBalanced, ModelTierConfig{}, avail, false)
	if !ok || got.Profile != "glm" {
		t.Fatalf("all subscriptions limited: got %+v ok=%v", got, ok)
	}
}
