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

	// GPT down too -> automatically falls back to GLM 5.3 Flash.
	ready["gpt"] = false
	got, ok = ResolveModelTier(ModelTierFast, ModelTierConfig{}, avail, true)
	if !ok || got.Profile != "glm" || got.Model != "glm-5.3-flash" {
		t.Fatalf("glm fast fallback: got %+v ok=%v", got, ok)
	}

	// GLM down too -> automatically falls back to Kimi fast.
	ready["glm"] = false
	got, ok = ResolveModelTier(ModelTierFast, ModelTierConfig{}, avail, true)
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
	if !ok || got.Provider != wire.ProviderAntigravity || got.Model != "flash" {
		t.Fatalf("override non-readonly: got %+v ok=%v", got, ok)
	}

	// Read-only skips non-Claude providers and picks the next Claude-routed override (GPT Luna).
	got, ok = ResolveModelTier(ModelTierFast, cfg, avail, true)
	if !ok || got.Provider != wire.ProviderClaude || got.Profile != "gpt" || got.Model != "gpt-6-luna" {
		t.Fatalf("override readonly: got %+v ok=%v", got, ok)
	}
}
