package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// ModelTier is a capability/cost class used to pick a model dynamically across whichever providers are healthy on the
// machine (Claude, GPT/ChatGPT, GLM, Kimi, Grok, Gemini/Antigravity, or custom/local proxies).
type ModelTier string

const (
	// ModelTierFast is the cheapest, lowest-latency class: background triage, observability alerts, scout, classification.
	ModelTierFast ModelTier = "fast"
	// ModelTierBalanced is the everyday working class: interactive replies, routines, ordinary coding tasks.
	ModelTierBalanced ModelTier = "balanced"
	// ModelTierSmart is the highest-reasoning class: complex architecture and hard debugging.
	ModelTierSmart ModelTier = "smart"
)

// ParseModelTier normalizes a tier name; empty or unknown values return false.
func ParseModelTier(raw string) (ModelTier, bool) {
	switch ModelTier(strings.ToLower(strings.TrimSpace(raw))) {
	case ModelTierFast:
		return ModelTierFast, true
	case ModelTierBalanced:
		return ModelTierBalanced, true
	case ModelTierSmart:
		return ModelTierSmart, true
	default:
		return "", false
	}
}

// ModelTierEntry names one provider/profile candidate in a tier's fallback pool.
// When Model is empty, ResolveModelTier fills it dynamically from the provider's current catalog for that tier.
type ModelTierEntry struct {
	Provider wire.Provider `json:"provider,omitempty"`
	Profile  string        `json:"profile,omitempty"`
	Model    string        `json:"model,omitempty"`
}

// ModelTierConfig holds optional per-tier ordered overrides loaded from model-tiers.json (hot-reloaded per launch).
type ModelTierConfig struct {
	AllowBackgroundQwen bool             `json:"allowBackgroundQwen,omitempty"`
	Fast                []ModelTierEntry `json:"fast,omitempty"`
	Balanced            []ModelTierEntry `json:"balanced,omitempty"`
	Smart               []ModelTierEntry `json:"smart,omitempty"`
}

// For returns the configured override list for tier t.
func (c ModelTierConfig) For(t ModelTier) []ModelTierEntry {
	switch t {
	case ModelTierFast:
		return c.Fast
	case ModelTierBalanced:
		return c.Balanced
	case ModelTierSmart:
		return c.Smart
	default:
		return nil
	}
}

// ModelTierConfigFile is the filename inside the providers or v2 data directory for live tier overrides.
const ModelTierConfigFile = "model-tiers.json"

// LoadModelTierConfig reads live user overrides from the first existing model-tiers.json among dirs.
// Missing or unreadable files return an empty config so defaults always apply.
func LoadModelTierConfig(dirs ...string) ModelTierConfig {
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, ModelTierConfigFile))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return ModelTierConfig{}
		}
		var cfg ModelTierConfig
		if json.Unmarshal(raw, &cfg) == nil {
			return cfg
		}
		return ModelTierConfig{}
	}
	return ModelTierConfig{}
}

// ModelForTier selects the preset's model for capability tier t using live catalog metadata (Small/Test/Models).
func (p Preset) ModelForTier(t ModelTier) string {
	switch t {
	case ModelTierFast:
		if p.Small != "" {
			return p.Small
		}
		if p.Test != "" {
			return p.Test
		}
		for _, m := range p.Models {
			low := strings.ToLower(m.ID)
			if strings.Contains(low, "flash") || strings.Contains(low, "luna") || strings.Contains(low, "mini") || strings.Contains(low, "fast") || strings.Contains(low, "haiku") {
				return m.ID
			}
		}
		if len(p.Models) > 0 {
			return p.Models[len(p.Models)-1].ID
		}
	case ModelTierSmart:
		for _, m := range p.Models {
			low := strings.ToLower(m.ID)
			if strings.Contains(low, "astra") || strings.Contains(low, "opus") {
				return m.ID
			}
		}
		for _, m := range p.Models {
			low := strings.ToLower(m.ID)
			if strings.Contains(low, "pro") && !strings.Contains(low, "highspeed") {
				return m.ID
			}
		}
		if len(p.Models) > 0 {
			return p.Models[0].ID
		}
	default: // ModelTierBalanced
		if len(p.Models) > 0 {
			return p.Models[0].ID
		}
		if p.Small != "" {
			return p.Small
		}
	}
	return ""
}

// NativeModelForTier maps a canonical tier to a native CLI's default model alias.
func NativeModelForTier(provider wire.Provider, t ModelTier) string {
	switch provider {
	case wire.ProviderClaude:
		switch t {
		case ModelTierFast:
			return "haiku"
		case ModelTierSmart:
			return "opus"
		default:
			return "sonnet"
		}
	case wire.ProviderAntigravity:
		switch t {
		case ModelTierFast:
			return "gemini-4-carbon-low"
		case ModelTierSmart:
			return "gemini-4-neon-high"
		default:
			return "gemini-4-neon-medium"
		}
	case wire.ProviderCodex:
		switch t {
		case ModelTierFast:
			return "gpt-6.1-terra"
		case ModelTierSmart:
			return "gpt-6.2-astra"
		default:
			return "gpt-6.2-sol"
		}
	default:
		return ""
	}
}

// ModelTierAvailability describes which CLIs and backend profiles are currently usable on the target machine.
type ModelTierAvailability struct {
	BackgroundRoute        string
	QwenPlanKey            bool
	SubscriptionsOnly      bool
	CodexRateLimited       bool
	ClaudeInstalled        bool
	ClaudeLoggedIn         bool
	ClaudeRateLimited      bool
	CodexInstalled         bool
	CodexLoggedIn          bool
	AntigravityInstalled   bool
	AntigravityLoggedIn    bool
	AntigravityRateLimited bool
	Presets                []Preset
	ProfileReady           func(profileID string) bool
	ProfileModelOK         func(profileID, model string) bool
}

// DefaultModelTierPool returns the default ordered fallback list for tier t across all known providers.
func DefaultModelTierPool(t ModelTier, presets []Preset) []ModelTierEntry {
	byID := make(map[string]Preset, len(presets))
	for _, p := range presets {
		byID[p.ID] = p
	}
	preferredProfiles := []string{"gpt", "glm", "glm-cn", "kimi-code", "auto"}
	if t == ModelTierSmart {
		preferredProfiles = []string{"gpt", "kimi-code", "glm", "glm-cn", "auto"}
	}
	pool := []ModelTierEntry{
		{Provider: wire.ProviderClaude, Model: NativeModelForTier(wire.ProviderClaude, t)},
	}
	seen := map[string]bool{}
	// Prefer active native subscriptions (Claude -> GPT switch / Codex -> Antigravity/Gemini) before API-key profiles.
	if p, ok := byID["gpt"]; ok {
		seen["gpt"] = true
		pool = append(pool, ModelTierEntry{Provider: p.Via, Profile: p.ID, Model: p.ModelForTier(t)})
	}
	pool = append(pool,
		ModelTierEntry{Provider: wire.ProviderCodex, Model: NativeModelForTier(wire.ProviderCodex, t)},
		ModelTierEntry{Provider: wire.ProviderAntigravity, Model: NativeModelForTier(wire.ProviderAntigravity, t)},
	)
	for _, id := range preferredProfiles {
		if seen[id] {
			continue
		}
		if p, ok := byID[id]; ok {
			seen[id] = true
			pool = append(pool, ModelTierEntry{Provider: p.Via, Profile: p.ID, Model: p.ModelForTier(t)})
		}
	}
	// Include any other Claude-routed custom/local/vendor profiles (e.g. Gemini proxy, OpenRouter, Ollama).
	for _, p := range presets {
		if seen[p.ID] || p.Unlisted || p.Via != wire.ProviderClaude {
			continue
		}
		seen[p.ID] = true
		pool = append(pool, ModelTierEntry{Provider: p.Via, Profile: p.ID, Model: p.ModelForTier(t)})
	}
	for _, p := range presets {
		if seen[p.ID] || p.Unlisted || p.Via != wire.ProviderCodex {
			continue
		}
		seen[p.ID] = true
		pool = append(pool, ModelTierEntry{Provider: p.Via, Profile: p.ID, Model: p.ModelForTier(t)})
	}
	return pool
}

// ResolveModelTier picks the first healthy provider/profile/model candidate for tier t.
// When readOnly is true, only Claude-routed candidates are admitted so Claude Code's strict read-only permission
// boundary (--permission-mode dontAsk + ReadOnlyAllow/Deny) is always preserved.
func ResolveModelTier(t ModelTier, cfg ModelTierConfig, avail ModelTierAvailability, readOnly bool) (ModelTierEntry, bool) {
	presets := avail.Presets
	if len(presets) == 0 {
		presets = Presets()
	}
	byID := make(map[string]Preset, len(presets))
	for _, p := range presets {
		byID[p.ID] = p
	}
	var candidates []ModelTierEntry
	if avail.BackgroundRoute != "" || avail.SubscriptionsOnly {
		route := avail.BackgroundRoute
		if route == "" {
			route = "auto"
		}
		allows := func(provider string) bool {
			return route == provider || route == "auto" || (route == "fallback" && provider != "claude")
		}
		if allows("claude") {
			candidates = append(candidates, ModelTierEntry{Provider: wire.ProviderClaude})
		}
		if allows("gpt") && byID["gpt"].Switched && avail.CodexLoggedIn && !avail.CodexRateLimited {
			candidates = append(candidates, ModelTierEntry{Profile: "gpt", Model: NativeModelForTier(wire.ProviderCodex, t)})
		}
		if allows("qwen") && cfg.AllowBackgroundQwen && avail.QwenPlanKey && byID[QwenPlanProfile].qwenPlan() {
			candidates = append(candidates, ModelTierEntry{Profile: QwenPlanProfile, Model: "qwen4-max"})
		}
	} else {
		candidates = append(candidates, cfg.For(t)...)
		candidates = append(candidates, DefaultModelTierPool(t, presets)...)
	}
	tried := map[string]bool{}
	for _, raw := range candidates {
		entry := normalizeModelTierEntry(raw, t, byID)
		if entry.Provider == "" {
			continue
		}
		if readOnly && (entry.Provider != wire.ProviderClaude || (entry.Profile != "" && !(entry.Profile == "gpt" && byID["gpt"].Switched) && !(entry.Profile == QwenPlanProfile && entry.Model == "qwen4-max" && cfg.AllowBackgroundQwen && avail.QwenPlanKey && byID[entry.Profile].qwenPlan()))) {
			continue
		}
		dedupe := string(entry.Provider) + "|" + entry.Profile + "|" + entry.Model
		if tried[dedupe] {
			continue
		}
		tried[dedupe] = true
		if candidateReady(entry, avail, byID) {
			return entry, true
		}
	}
	return ModelTierEntry{}, false
}

func normalizeModelTierEntry(e ModelTierEntry, t ModelTier, byID map[string]Preset) ModelTierEntry {
	e.Profile = strings.TrimSpace(e.Profile)
	e.Model = strings.TrimSpace(e.Model)
	if strings.EqualFold(e.Profile, string(wire.ProviderClaude)) {
		e.Provider = wire.ProviderClaude
		e.Profile = ""
	} else if strings.EqualFold(e.Profile, string(wire.ProviderCodex)) {
		e.Provider = wire.ProviderCodex
		e.Profile = ""
	} else if strings.EqualFold(e.Profile, string(wire.ProviderAntigravity)) || strings.EqualFold(e.Profile, "gemini") {
		e.Provider = wire.ProviderAntigravity
		e.Profile = ""
	}
	if e.Profile != "" {
		if p, ok := byID[e.Profile]; ok {
			if e.Provider == "" {
				e.Provider = p.Via
			}
			if e.Model == "" {
				e.Model = p.ModelForTier(t)
			}
		}
	} else {
		if e.Provider == "" {
			e.Provider = wire.ProviderClaude
		}
		if e.Model == "" {
			e.Model = NativeModelForTier(e.Provider, t)
		}
	}
	return e
}

func candidateReady(e ModelTierEntry, avail ModelTierAvailability, byID map[string]Preset) bool {
	if e.Profile != "" {
		p, ok := byID[e.Profile]
		if !ok || p.Via != e.Provider {
			return false
		}
		switch p.Via {
		case wire.ProviderClaude:
			if !avail.ClaudeInstalled {
				return false
			}
		case wire.ProviderCodex:
			if !avail.CodexInstalled {
				return false
			}
		default:
			return false
		}
		if e.Profile == "gpt" && avail.CodexRateLimited {
			return false
		}
		if avail.ProfileReady == nil || !avail.ProfileReady(e.Profile) {
			return false
		}
		if e.Model != "" && avail.ProfileModelOK != nil && !avail.ProfileModelOK(e.Profile, e.Model) {
			return false
		}
		return true
	}
	switch e.Provider {
	case wire.ProviderClaude:
		return avail.ClaudeInstalled && avail.ClaudeLoggedIn && !avail.ClaudeRateLimited
	case wire.ProviderCodex:
		return avail.CodexInstalled && avail.CodexLoggedIn && !avail.CodexRateLimited
	case wire.ProviderAntigravity:
		return avail.AntigravityInstalled && avail.AntigravityLoggedIn && !avail.AntigravityRateLimited
	default:
		return false
	}
}

// QwenPlanProfile is an explicit direct Messages profile, never a generic proxy or PAYG endpoint.
const QwenPlanProfile = "qwen-token-plan"

func (p Preset) qwenPlan() bool {
	m, ok := p.ModelOf("qwen4-max")
	return ok && p.ID == QwenPlanProfile && p.Via == wire.ProviderClaude && strings.TrimSuffix(p.BaseURL, "/") == "https://token-plan.maas.qwencloudapi.com/apps/anthropic" && len(p.Env) == 0 && len(p.SecretEnv) == 0 && !p.Local && !p.Switched && p.Proxied == "" && slices.Contains(m.Efforts, wire.EffortXHigh)
}
func (s *Store) QwenPlanReady() bool {
	p, ok := Find(QwenPlanProfile)
	if s == nil || !ok || !p.qwenPlan() {
		return false
	}
	key, err := s.Key(p.ID)
	return err == nil && strings.HasPrefix(key, "sk-sp-")
}
