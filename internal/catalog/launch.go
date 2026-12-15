package catalog

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// Choice is a model and reasoning effort; nil means the CLI's own default.
type Choice struct {
	Model  *string `json:"model"`
	Effort *string `json:"effort"`
}

// Model is one model an agent CLI can be started with.
type Model struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
	// Description is what the CLI itself says the model is for (Codex's models_cache.json), "" when it says nothing;
	// it is not in the Legacy answer.
	Description string `json:"-"`
	// Efforts the model accepts; empty means the effort flag is not offered.
	Efforts       []string `json:"efforts"`
	DefaultEffort *string  `json:"defaultEffort"`
	// Fast: the model runs in its CLI's fast mode (Codex's models_cache.json lists a «Fast» service tier for it); it is
	// not in the Legacy answer.
	Fast bool `json:"-"`
}

// LaunchOptions: what this machine can start an agent CLI with, the CLI's default and the remembered choice.
type LaunchOptions struct {
	Provider string `json:"provider"`
	// Source: "static" for Claude and for Codex without a usable cache (the built-in list), "models-cache" for Codex.
	Source string `json:"source"`
	// FetchedAt is when Codex last refreshed its model list.
	FetchedAt  *string  `json:"fetchedAt"`
	Models     []Model  `json:"models"`
	CliDefault Choice   `json:"cliDefault"`
	Warnings   []string `json:"warnings"`
	Saved      *Choice  `json:"saved"`
}

// LaunchConfig is where launch options come from.
type LaunchConfig struct {
	ClaudeLive *ClaudeCatalog
	// AntigravityOptions supplies options from the cached native CLI probe.
	AntigravityOptions  func() LaunchOptions
	ClaudeDir, CodexDir string
	// RuntimeConfig is the runtime's config file, DefaultsKey its key holding the remembered choice per agent CLI.
	RuntimeConfig, DefaultsKey string
}

// effortOrder: every reasoning level the CLIs know, weakest first.
var effortOrder = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent", "ultracode"}

// claudeEfforts: the levels Claude Code's --effort accepts.
var claudeEfforts = []string{"low", "medium", "high", "xhigh", "max", "ultracode"}

var (
	modelID       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}(\[1m\])?$`)
	openAIVersion = regexp.MustCompile(`^gpt-([0-9]+)(?:\.([0-9]+))?(?:-|$)`)
)

func isKnownEffort(v string) bool { return slices.Contains(effortOrder, v) }

// olderOpenAIModels says whether every GPT generation in models predates the newest built-in one. Codex's cache belongs
// to the installed CLI, so an old CLI can refresh that cache today and still hide every current model. The runtime ships
// a fallback from a current Codex release; it must win over such a cache. A future cache wins automatically.
func olderOpenAIModels(models, builtins []Model) bool {
	newest := func(in []Model) (major, minor int, ok bool) {
		for _, model := range in {
			parts := openAIVersion.FindStringSubmatch(model.ID)
			if len(parts) == 0 {
				continue
			}
			ma, _ := strconv.Atoi(parts[1])
			mi := 0
			if parts[2] != "" {
				mi, _ = strconv.Atoi(parts[2])
			}
			if !ok || ma > major || ma == major && mi > minor {
				major, minor, ok = ma, mi, true
			}
		}
		return
	}
	cacheMajor, cacheMinor, cacheOK := newest(models)
	builtinMajor, builtinMinor, builtinOK := newest(builtins)
	return cacheOK && builtinOK && (cacheMajor < builtinMajor || cacheMajor == builtinMajor && cacheMinor < builtinMinor)
}

// claudeModels: the aliases Claude Code takes; Haiku takes --effort silently and ignores it.
func claudeModels() []Model {
	all := func() []string { return append([]string{}, claudeEfforts...) }
	return []Model{
		{ID: "fable", Label: "Fable", Hint: locale.Pick("alias: the latest Fable model", "псевдоним: последняя модель Fable"), Efforts: all()},
		{ID: "opus", Label: "Opus", Hint: locale.Pick("alias: the latest Opus model", "псевдоним: последняя модель Opus"), Efforts: all()},
		{ID: "sonnet", Label: "Sonnet", Hint: locale.Pick("alias: the latest Sonnet model", "псевдоним: последняя модель Sonnet"), Efforts: all()},
		{ID: "haiku", Label: "Haiku", Hint: locale.Pick("no reasoning depth to choose", "без выбора глубины"), Efforts: []string{}},
	}
}

// claudeStateFile is Claude Code's own state file for a config folder: <dir>/.claude.json when the folder is
// CLAUDE_CONFIG_DIR, else ~/.claude.json beside ~/.claude.
func claudeStateFile(claudeDir string) string {
	if p := filepath.Join(claudeDir, ".claude.json"); fileExists(p) {
		return p
	}
	return filepath.Join(filepath.Dir(claudeDir), ".claude.json")
}

func fileExists(p string) bool { st, err := os.Stat(p); return err == nil && st.Mode().IsRegular() }

// parseClaudeOffered reads the models Claude Code's /model offers beyond its aliases, as its account told it
// (additionalModelOptionsCache of .claude.json: a full id like «claude-fable-5-2[1m]», a label, a description). They
// follow the account and the CLI's version by themselves.
func parseClaudeOffered(raw string) ([]Model, error) {
	var doc struct {
		Options []struct {
			Value       string `json:"value"`
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"additionalModelOptionsCache"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, err
	}
	var out []Model
	for _, o := range doc.Options {
		id := trim(o.Value)
		if !modelID.MatchString(id) || slices.ContainsFunc(out, func(m Model) bool { return m.ID == id }) {
			continue
		}
		label, hint := trim(o.Label), ""
		if name, rest, ok := strings.Cut(trim(o.Description), " · "); ok && name != "" {
			label, hint = name, trim(rest)
		} else if d := trim(o.Description); d != "" {
			hint = d
		}
		if label == "" {
			label = id
		}
		if strings.HasSuffix(id, "[1m]") {
			label += " · 1M"
		}
		out = append(out, Model{ID: id, Label: label, Hint: hint, Efforts: append([]string{}, claudeEfforts...)})
	}
	return out, nil
}

// withClaudeOffered is the aliases with the models the account offers after them.
func withClaudeOffered(models []Model, claudeDir string) []Model {
	if claudeDir == "" {
		return models
	}
	extra, state := readParsed(claudeStateFile(claudeDir), parseClaudeOffered)
	if state != fileOK {
		return models
	}
	for _, m := range extra {
		if !slices.ContainsFunc(models, func(x Model) bool { return x.ID == m.ID }) {
			models = append(models, m)
		}
	}
	return models
}

// stringOrEmpty: a string, trimmed, "" otherwise.
func stringOrEmpty(v any) string {
	if p := stringOrNil(v); p != nil {
		return *p
	}
	return ""
}

// stringOrNil: a non-blank string, trimmed.
func stringOrNil(v any) *string {
	if s, ok := v.(string); ok {
		if t := trim(s); t != "" {
			return &t
		}
	}
	return nil
}

func knownEffortOrNil(v any) *string {
	if e := stringOrNil(v); e != nil && isKnownEffort(*e) {
		return e
	}
	return nil
}

type fileState int

const (
	fileOK fileState = iota
	fileMissing
	fileBroken
)

// readParsed: missing when the path is not a file, broken when it cannot be read or parsed.
func readParsed[T any](p string, parse func(string) (T, error)) (T, fileState) {
	var zero T
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return zero, fileMissing
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return zero, fileBroken
	}
	v, err := parse(decodeUTF8(raw))
	if err != nil {
		return zero, fileBroken
	}
	return v, fileOK
}

func parseJSONText(raw string) (any, error) {
	var v any
	err := json.Unmarshal([]byte(raw), &v)
	return v, err
}

type codexModels struct {
	fetchedAt *string
	models    []Model
}

// parseCodexModels reads Codex's models_cache.json: listed models only, levels per model.
func parseCodexModels(raw string) (codexModels, error) {
	v, err := parseJSONText(raw)
	if err != nil {
		return codexModels{}, err
	}
	data, _ := v.(map[string]any)
	items, isArr := data["models"].([]any)
	if data == nil || !isArr {
		return codexModels{}, errors.New("models_cache.json has no models")
	}
	out := codexModels{models: []Model{}}
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m == nil || m["visibility"] != "list" {
			continue
		}
		slug, _ := m["slug"].(string)
		if _, isStr := m["slug"].(string); !isStr || !modelID.MatchString(slug) ||
			slices.ContainsFunc(out.models, func(x Model) bool { return x.ID == slug }) {
			continue
		}
		efforts := []string{}
		levels, _ := m["supported_reasoning_levels"].([]any)
		for _, l := range levels {
			lm, _ := l.(map[string]any)
			if e, ok := lm["effort"].(string); ok && isKnownEffort(e) {
				efforts = append(efforts, e)
			}
		}
		var def *string
		if d, ok := m["default_reasoning_level"].(string); ok && slices.Contains(efforts, d) {
			def = &d
		}
		label := slug
		if name, ok := m["display_name"].(string); ok && trim(name) != "" {
			label = trim(name)
		}
		hint := slug
		if def != nil {
			hint = slug + locale.Pick(" · default ", " · по умолчанию ") + *def
		}
		out.models = append(out.models, Model{ID: slug, Label: label, Hint: hint, Description: stringOrEmpty(m["description"]),
			Efforts: efforts, DefaultEffort: def, Fast: hasFastTier(m["service_tiers"])})
	}
	if f, ok := data["fetched_at"].(string); ok {
		out.fetchedAt = &f
	}
	return out, nil
}

// parseCodexDefault: top-level model and model_reasoning_effort of Codex's config.toml.
func parseCodexDefault(raw string) (Choice, error) {
	var doc map[string]any
	if _, err := toml.Decode(raw, &doc); err != nil {
		return Choice{}, err
	}
	return Choice{Model: stringOrNil(doc["model"]), Effort: knownEffortOrNil(doc["model_reasoning_effort"])}, nil
}

func (c LaunchConfig) saved(provider string) *Choice {
	v, _ := readJSON(c.RuntimeConfig)
	cfg, _ := v.(map[string]any)
	defaults, _ := cfg[c.DefaultsKey].(map[string]any)
	s, ok := defaults[provider].(map[string]any)
	if !ok {
		return nil
	}
	return &Choice{Model: stringOrNil(s["model"]), Effort: stringOrNil(s["effort"])}
}

// Launch is what this machine can start an agent CLI with, and what it remembers.
func (c LaunchConfig) Launch(provider string) LaunchOptions {
	warnings := []string{}
	var out LaunchOptions
	if provider == "claude" {
		settings, state := readParsed(filepath.Join(c.ClaudeDir, "settings.json"), parseJSONText)
		if state == fileBroken {
			warnings = append(warnings, locale.Pick("~/.claude/settings.json cannot be read: the value of \"Auto\" is unknown", "~/.claude/settings.json не читается — значение «Авто» неизвестно"))
		}
		var def Choice
		if s, ok := settings.(map[string]any); ok && state == fileOK {
			def = Choice{Model: stringOrNil(s["model"]), Effort: knownEffortOrNil(s["effortLevel"])}
		}
		models := claudeModels()
		source := "static"
		if c.ClaudeLive != nil {
			if live := c.ClaudeLive.models.Load(); live != nil {
				models = append(models, (*live)...)
				source = "official-cli"
			}
		}
		out = LaunchOptions{Provider: "claude", Source: source, Models: withClaudeOffered(models, c.ClaudeDir), CliDefault: def}
	} else if provider == "codex" {
		models, state := readParsed(filepath.Join(c.CodexDir, "models_cache.json"), parseCodexModels)
		switch {
		case state == fileMissing:
			warnings = append(warnings, locale.Pick("~/.codex/models_cache.json not found (Codex creates it on its first run): the built-in model list is shown", "~/.codex/models_cache.json не найден (Codex создаёт его при первом запуске): показан встроенный список моделей"))
		case state == fileBroken:
			warnings = append(warnings, locale.Pick("~/.codex/models_cache.json cannot be read: the built-in model list is shown", "~/.codex/models_cache.json не читается — показан встроенный список моделей"))
		case len(models.models) == 0:
			warnings = append(warnings, locale.Pick("~/.codex/models_cache.json has no available models: the built-in model list is shown", "В ~/.codex/models_cache.json нет доступных моделей — показан встроенный список"))
		}
		def, cfgState := readParsed(filepath.Join(c.CodexDir, "config.toml"), parseCodexDefault)
		if cfgState == fileBroken {
			warnings = append(warnings, locale.Pick("~/.codex/config.toml cannot be read: the value of \"Auto\" is unknown", "~/.codex/config.toml не читается — значение «Авто» неизвестно"))
		}
		builtins := codexBuiltinModels()
		out = LaunchOptions{Provider: "codex", Source: "models-cache", FetchedAt: models.fetchedAt, Models: models.models, CliDefault: def}
		if len(out.Models) == 0 {
			// No usable cache: the built-in list, so the machine's Codex is not left without a model to pick.
			out.Source, out.FetchedAt, out.Models = "static", nil, builtins
		} else if olderOpenAIModels(out.Models, builtins) {
			// A freshly written cache may still be obsolete when the installed Codex itself is old. Do not let it hide the
			// current release's models; unlike a date cutoff this also accepts a newer, future cache automatically.
			warnings = append(warnings, locale.Pick("The installed Codex offers older models than this Harnessly release: the current built-in list is shown", "Установленный Codex предлагает модели старее этого выпуска Harnessly — показан актуальный встроенный список"))
			out.Source, out.FetchedAt, out.Models = "static", nil, builtins
		}
	}
	if provider == "antigravity" {
		out = LaunchOptions{Provider: provider, Source: "cli", Models: []Model{}}
		if c.AntigravityOptions != nil {
			options := c.AntigravityOptions()
			warnings = append(warnings, options.Warnings...)
			seen := map[string]bool{}
			for _, m := range options.Models {
				if m.ID == "" || seen[m.ID] {
					continue
				}
				seen[m.ID] = true
				if m.Efforts == nil {
					m.Efforts = []string{}
				}
				out.Models = append(out.Models, m)
			}
		}
		if len(out.Models) == 0 {
			warnings = append(warnings, "Antigravity models are unavailable: run agy models after signing in")
		}
	} else if !IsProvider(provider) {
		out = LaunchOptions{Provider: provider, Source: "unavailable", Models: []Model{}}
		warnings = append(warnings, "Unknown agent provider")
	}
	out.Warnings = warnings
	if IsProvider(provider) {
		out.Saved = c.saved(provider)
	}
	if provider == "antigravity" && out.Saved != nil && !savedEffortFits(out.Models, out.Saved) {
		out.Saved.Effort = nil
	}
	return out
}

// hasFastTier: a model of Codex's cache lists the «Fast» service tier (id "priority", what `service_tier = "fast"`
// asks for).
func hasFastTier(v any) bool {
	tiers, _ := v.([]any)
	for _, t := range tiers {
		if o, ok := t.(map[string]any); ok && (o["id"] == "priority" || o["id"] == "fast") {
			return true
		}
	}
	return false
}

// savedEffortFits: the saved effort is one the saved model offers.
func savedEffortFits(models []Model, saved *Choice) bool {
	if saved == nil || saved.Effort == nil {
		return true
	}
	for _, m := range models {
		if saved.Model != nil && m.ID == *saved.Model {
			for _, e := range m.Efforts {
				if e == *saved.Effort {
					return true
				}
			}
		}
	}
	return false
}
