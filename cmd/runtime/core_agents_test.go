package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/coreapi/layoutapi"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/providers"
)

// testdata/launch-golden.json holds the lines the previous runtime's own builders typed (testdata/launch/gen.mjs).
func TestLaunchLinesMatchThePreviousRuntime(t *testing.T) {
	raw, err := os.ReadFile("testdata/launch-golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string
		Skip  bool
		Input struct{ Provider, Resume, WorkspaceID, Model, Effort, Launcher string }
		Line  *string
		Error *string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		data := t.TempDir()
		_ = os.MkdirAll(filepath.Join(data, "bin"), 0o700)
		_ = os.WriteFile(filepath.Join(data, "bin", "my-editor"), []byte("#!/bin/sh\n"), 0o700)
		_ = os.WriteFile(filepath.Join(data, "codex-launcher.js"), []byte("// launcher\n"), 0o700)
		cfg := filepath.Join(data, "config.json")
		skip, _ := json.Marshal(map[string]bool{"dangerouslySkipPermissions": c.Skip})
		_ = os.WriteFile(cfg, skip, 0o600)
		a := newCoreAgents(coreAgentsConfig{DataDir: data, Home: t.TempDir(), ConfigFile: cfg, Launcher: c.Input.Launcher,
			EditorScript: filepath.Join(data, "bin", "my-editor"), HumanEditorVar: "MY_EDITOR_VAR"})
		var launch *agents.Launch
		if c.Input.Model != "" || c.Input.Effort != "" {
			launch = &agents.Launch{}
			if c.Input.Model != "" {
				launch.Model = &c.Input.Model
			}
			if c.Input.Effort != "" {
				launch.Effort = &c.Input.Effort
			}
		}
		var line string
		if c.Input.Resume != "" {
			line, err = a.ResumeLine(c.Input.Provider, c.Input.Resume, c.Input.WorkspaceID, launch)
		} else {
			line, err = a.LaunchLine(c.Input.Provider, c.Input.WorkspaceID, launch)
		}
		if c.Error != nil {
			if err == nil || err.Error() != *c.Error {
				t.Errorf("%s: %q %v, want error %q", c.Name, line, err, *c.Error)
			}
			continue
		}
		want := strings.NewReplacer("$DATA", data, "$EDITOR_VAR", "MY_EDITOR_VAR", "$EDITOR_NAME", "my-editor").Replace(*c.Line)
		// The golden lines are the sh lines; the line typed is that line for any shell.
		if err != nil || line != agents.ForAnyShell(want) {
			t.Errorf("%s:\n got %q %v\nwant %q", c.Name, line, err, agents.ForAnyShell(want))
		}
	}
}

func TestLaunchLinesWithoutTheOldRuntimesFiles(t *testing.T) {
	data := t.TempDir()
	a := newCoreAgents(coreAgentsConfig{DataDir: data, Home: t.TempDir(), ConfigFile: filepath.Join(data, "none.json"), EditorScript: filepath.Join(data, "bin", "my-editor"), HumanEditorVar: "V"})
	line, err := a.LaunchLine(agents.Claude, "ws", nil)
	if err != nil || strings.Contains(line, "VISUAL") {
		t.Fatalf("without the editor script Claude starts without it: %q %v", line, err)
	}
	if _, err := a.LaunchLine(agents.Codex, "ws", nil); err == nil {
		t.Fatal("a Codex line without its launcher")
	}
	if _, err := os.Stat(filepath.Join(data, "codex-launcher.js")); err == nil {
		t.Fatal("the launcher is the old runtime's to write")
	}
}

func TestAvailability(t *testing.T) {
	dir := "/home/u/.local/bin"
	cases := []struct {
		r     preflight.Result
		panel string
		want  string
	}{
		{preflight.Result{Claude: preflight.Claude{Installed: true}}, "claude-code", ""},
		{preflight.Result{Claude: preflight.Claude{BinaryPath: &dir}}, "claude-code", `{"Code":"agent-path-missing","ProviderID":"claude","ProviderDisplayName":"Claude Code","PanelType":"claude-code","SuggestedCommand":"claude-path"}`},
		{preflight.Result{}, "claude-code", `{"Code":"agent-not-installed","ProviderID":"claude","ProviderDisplayName":"Claude Code","PanelType":"claude-code","SuggestedCommand":"claude"}`},
		{preflight.Result{}, "codex-cli", `{"Code":"agent-not-installed","ProviderID":"codex","ProviderDisplayName":"Codex","PanelType":"codex-cli","SuggestedCommand":null}`},
		{preflight.Result{Codex: preflight.Codex{Installed: true}}, "codex-cli", ""},
		{preflight.Result{}, "terminal", ""},
	}
	for _, c := range cases {
		u := availability(c.r, c.panel)
		got := ""
		if u != nil {
			b, _ := json.Marshal(u)
			got = string(b)
		}
		if got != c.want {
			t.Errorf("%s: %s", c.panel, got)
		}
	}
	var _ layoutapi.Agents = (*coreAgents)(nil)
}

func TestValidateLaunch(t *testing.T) {
	home := t.TempDir()
	a := newCoreAgents(coreAgentsConfig{DataDir: t.TempDir(), Home: home, ClaudeDir: filepath.Join(home, ".claude"), CodexDir: filepath.Join(home, ".codex")})
	for _, c := range []struct {
		provider      string
		model, effort any
		want          string
	}{
		{"claude", nil, nil, ""},
		{"claude", "Bad Model", nil, "Недопустимое имя модели"},
		{"claude", float64(1), nil, "Недопустимое имя модели"},
		{"claude", "opus", "ultra", "Недопустимая глубина рассуждения"},
		{"claude", "opus", "ultracode", ""},
		{"claude", nil, "high", ""},
		{"claude", "haiku", "high", "Модель haiku не поддерживает глубину «High»"},
		{"claude", "gpt-5", nil, "Модель «gpt-5» недоступна для Claude на этой машине"},
		{"codex", "gpt-4o", nil, "Модель «gpt-4o» недоступна для Codex на этой машине"},
		{"codex", nil, "xhigh", "Модель по умолчанию не поддерживает глубину «Extra high»"},
	} {
		_, got := a.ValidateLaunch(c.provider, c.model, c.effort)
		if got != c.want {
			t.Errorf("%s %v %v: %q, want %q", c.provider, c.model, c.effort, got, c.want)
		}
	}
	l, _ := a.ValidateLaunch("claude", "sonnet", nil)
	if l == nil || *l.Model != "sonnet" || l.Effort != nil {
		t.Fatal(l)
	}
}

// A fork goes on with the model its chat runs on, listed here or not.
func TestKeptLaunchTakesAnUnlistedModel(t *testing.T) {
	home := t.TempDir()
	a := newCoreAgents(coreAgentsConfig{DataDir: t.TempDir(), Home: home, ClaudeDir: filepath.Join(home, ".claude"), CodexDir: filepath.Join(home, ".codex")})
	for _, c := range []struct {
		provider, model string
		effort          any
		want            string // "" for the effort dropped, "-" for no launch
	}{
		{"claude", "claude-opus-5-5", "high", "high"},
		{"claude", "claude-opus-5-5", nil, ""},
		{"claude", "haiku", "high", ""},
		{"codex", "gpt-4o", "high", "high"},
		{"claude", "Bad Model", nil, "-"},
		{"claude", "claude-opus-5-5", "loud", ""},
	} {
		if _, why := a.ValidateLaunch(c.provider, c.model, c.effort); why == "" {
			t.Fatalf("%s %v is listed here", c.model, c.effort)
		}
		l := a.keptLaunch(c.provider, c.model, c.effort)
		if l == nil {
			if c.want != "-" {
				t.Errorf("%s %v: no launch", c.model, c.effort)
			}
			continue
		}
		if *l.Model != c.model || launchText(l.Effort) != c.want {
			t.Errorf("%s %v: %s %q", c.model, c.effort, *l.Model, launchText(l.Effort))
		}
		if err := agents.CheckLaunch(l); err != nil {
			t.Errorf("%s %v: %v", c.model, c.effort, err)
		}
	}
}

// The standalone route can use only models and capabilities of the selected, configured account.
func TestStandaloneProfileChecksAccountAndCatalog(t *testing.T) {
	st := &providers.Store{Dir: t.TempDir()}
	a := &coreAgents{profiles: st}
	const profile = "kimi"
	catalog := providers.Launcher{Store: st}
	_, _, models, ok := catalog.Lookup(profile)
	if !ok || len(models) == 0 {
		t.Fatal("missing test profile")
	}
	if _, why := a.ValidateProfileLaunch("claude", profile, nil, nil); why == "" {
		t.Fatal("unconfigured account accepted")
	}
	if _, err := st.Set(profile, "test-fixture-credential"); err != nil {
		t.Fatal(err)
	}
	for _, requested := range []any{nil, models[0]} {
		launch, why := a.ValidateProfileLaunch("claude", profile, requested, nil)
		if why != "" || launch == nil || launch.Profile != profile || launch.Model == nil || *launch.Model != models[0] {
			t.Fatalf("launch %+v: %q", launch, why)
		}
	}
	if _, why := a.ValidateProfileLaunch("codex", profile, nil, nil); why == "" {
		t.Fatal("wrong CLI accepted")
	}
	if _, why := a.ValidateProfileLaunch("claude", profile, "other/model", nil); why == "" {
		t.Fatal("unlisted model accepted")
	}
}

func TestSelectPromptProvider(t *testing.T) {
	now := time.Now()
	reset := now.Add(2 * time.Hour).Unix()
	exhausted := func() map[string]any {
		return map[string]any{
			"ts":        now.Unix(),
			"five_hour": map[string]any{"used_percentage": 100, "resets_at": reset},
		}
	}
	for _, tc := range []struct {
		name        string
		rt          preflight.Result
		limits      map[string]any
		wantProv    string
		wantRefusal bool
	}{
		{
			name: "claude wins when available",
			rt: preflight.Result{
				Claude:      preflight.Claude{Installed: true, LoggedIn: true},
				Antigravity: preflight.Antigravity{Installed: true, LoggedIn: true},
				Codex:       preflight.Codex{Installed: true, LoggedIn: true},
			},
			wantProv: agents.Claude,
		},
		{
			name: "neon when claude not logged in",
			rt: preflight.Result{
				Claude:      preflight.Claude{Installed: true, LoggedIn: false},
				Antigravity: preflight.Antigravity{Installed: true, LoggedIn: true},
				Codex:       preflight.Codex{Installed: true, LoggedIn: true},
			},
			wantProv: agents.Antigravity,
		},
		{
			name: "neon when claude rate limited",
			rt: preflight.Result{
				Claude:      preflight.Claude{Installed: true, LoggedIn: true},
				Antigravity: preflight.Antigravity{Installed: true, LoggedIn: true},
				Codex:       preflight.Codex{Installed: true, LoggedIn: true},
			},
			limits:   map[string]any{"claude": exhausted()},
			wantProv: agents.Antigravity,
		},
		{
			name: "codex when claude and neon rate limited",
			rt: preflight.Result{
				Claude:      preflight.Claude{Installed: true, LoggedIn: true},
				Antigravity: preflight.Antigravity{Installed: true, LoggedIn: true},
				Codex:       preflight.Codex{Installed: true, LoggedIn: true},
			},
			limits:   map[string]any{"claude": exhausted(), "antigravity": exhausted()},
			wantProv: agents.Codex,
		},
		{
			name: "codex when claude missing and neon not logged in",
			rt: preflight.Result{
				Antigravity: preflight.Antigravity{Installed: true, LoggedIn: false},
				Codex:       preflight.Codex{Installed: true, LoggedIn: true},
			},
			wantProv: agents.Codex,
		},
		{
			name: "refusal when all three exhausted",
			rt: preflight.Result{
				Claude:      preflight.Claude{Installed: true, LoggedIn: true},
				Antigravity: preflight.Antigravity{Installed: true, LoggedIn: true},
				Codex:       preflight.Codex{Installed: true, LoggedIn: true},
			},
			limits:      map[string]any{"claude": exhausted(), "antigravity": exhausted(), "codex": exhausted()},
			wantRefusal: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			if tc.limits != nil {
				raw, _ := json.Marshal(tc.limits)
				if err := os.WriteFile(filepath.Join(dataDir, "rate-limits.json"), raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			home := t.TempDir()
			a := newCoreAgents(coreAgentsConfig{
				DataDir:   dataDir,
				Home:      home,
				ClaudeDir: filepath.Join(home, ".claude"),
				CodexDir:  filepath.Join(home, ".codex"),
			})
			a.nativeDataDir = dataDir
			a.preflight = func() preflight.Result { return tc.rt }
			prov, _, refusal := a.SelectPromptProvider()
			if tc.wantRefusal {
				if refusal == "" || prov != "" {
					t.Fatalf("got prov=%q refusal=%q, want refusal", prov, refusal)
				}
				return
			}
			if refusal != "" || prov != tc.wantProv {
				t.Fatalf("got prov=%q refusal=%q, want %q", prov, refusal, tc.wantProv)
			}
		})
	}
}
