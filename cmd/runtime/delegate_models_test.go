package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/delegation"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A profile that is not set up is there with what is missing, so a request for it is not answered with «no such
// profile»; the company's proxy keeps its models' own names apart from the alias.
func TestDelegationProfilesSayWhatIsMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	corp, ok := extProfile(extproviders.Provider{ID: "corp", Name: "Acme Proxy", BaseURL: "https://proxy.example.com/v1", API: extproviders.APIOpenAI,
		Models: []extproviders.Model{{ID: "qwen3.8-max"}}})
	if !ok {
		t.Fatal("no profile")
	}
	hidden := corp
	hidden.ID, hidden.Unlisted = "x-main", true
	providers.SetCustom([]providers.Preset{corp, hidden})
	t.Cleanup(func() { providers.SetCustom(nil) })
	store := &providers.Store{Dir: t.TempDir()}
	list := delegationProfiles(store)(wire.ProviderClaude)
	find := func(id string) delegation.Profile {
		i := slices.IndexFunc(list, func(p delegation.Profile) bool { return p.ID == id })
		if i < 0 {
			t.Fatalf("no %s in %+v", id, list)
		}
		return list[i]
	}
	if p := find("x-corp"); !p.Custom || p.Prefix != "corp--" || p.Models[0].ID != "corp--qwen3.8-max" || !strings.Contains(p.Blocked, "proxy") {
		t.Errorf("the company's proxy: %+v", p)
	}
	if !find("x-main").Unlisted {
		t.Error("a hidden profile is offered twice")
	}
	if p := find("kimi-code"); !strings.Contains(p.Blocked, "no key") || len(p.Models) == 0 {
		t.Errorf("a vendor without a key: %+v", p)
	}
	for _, p := range delegationProfiles(store)(wire.ProviderCodex) {
		if p.ID == "kimi-code" {
			t.Error("a profile of Claude Code is offered to Codex")
		}
	}
}

func TestAnAgentsAccountIsBlockedByItsCLI(t *testing.T) {
	m := &liveMachine{}
	if why := m.accountBlocked(wire.ProviderClaude, false); why != "" {
		t.Errorf("before the first look: %q", why)
	}
	m.machine.Agents = []wire.MachineAgent{{Provider: wire.ProviderClaude, Status: wire.InstallLoginRequired}, {Provider: wire.ProviderCodex, Status: wire.InstallMissing}}
	if why := m.accountBlocked(wire.ProviderClaude, false); !strings.Contains(why, "signed out") {
		t.Errorf("signed out: %q", why)
	}
	if why := m.accountBlocked(wire.ProviderClaude, true); why != "" {
		t.Errorf("a profile needs no sign-in of the CLI: %q", why)
	}
	if why := m.accountBlocked(wire.ProviderCodex, true); !strings.Contains(why, "not installed") {
		t.Errorf("no CLI: %q", why)
	}
}

type noSecrets struct{}

func (noSecrets) Put(string, string) error      { return nil }
func (noSecrets) Reveal(string) (string, error) { return "", nil }
func (noSecrets) Remove(string) error           { return nil }
func (noSecrets) Has(string) bool               { return false }

// The look at a provider before a chat is started on it is a GET of its models: no message, nothing paid.
func TestProfileReachAsksForTheModelsOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/models") {
			t.Errorf("asked %s %s", r.Method, r.URL.Path)
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/locked"):
			w.WriteHeader(http.StatusUnauthorized)
		case strings.HasPrefix(r.URL.Path, "/scoped"):
			w.WriteHeader(http.StatusForbidden)
		case strings.HasPrefix(r.URL.Path, "/nolist"):
			http.NotFound(w, r)
		default:
			_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
		}
	}))
	defer srv.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	gone := dead.URL
	dead.Close()
	svc := &extproviders.Service{Store: &extproviders.Store{Dir: t.TempDir()}, Secrets: noSecrets{}}
	reach := profileReach(svc)
	for _, c := range []struct{ name, url, want string }{
		{"Good", srv.URL + "/v1", ""}, {"Locked", srv.URL + "/locked", "refuses its key"},
		{"Scoped", srv.URL + "/scoped", ""}, {"Nolist", srv.URL + "/nolist", ""}, {"Gone", gone + "/v1", "does not answer"},
	} {
		v, err := svc.Create(extproviders.Input{Name: c.name, BaseURL: c.url, API: extproviders.APIOpenAI, Models: []extproviders.Model{{ID: "m", Manual: true}}})
		if err != nil {
			t.Fatal(err)
		}
		got := reach(context.Background(), extProfileID(v.ID))
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// A provider whose key is a variable of its launch would be asked without it: it is not asked.
	own := extproviders.Provider{API: extproviders.APIAnthropic, Env: []extproviders.EnvVar{{Name: "GATEWAY_TOKEN", Secret: true, Ref: "gateway"}}}
	if !routedByEnv(own) {
		t.Error("a provider with its own credential is asked")
	}
	own.Env = []extproviders.EnvVar{{Name: "ANTHROPIC_MODEL", Value: "m"}}
	if routedByEnv(own) {
		t.Error("a pinned model changes nothing about the way to the provider")
	}
	if got := reach(context.Background(), "kimi-code"); got != "" {
		t.Errorf("a vendor's own profile was asked: %q", got)
	}
}

type chats = delegation.Conversations

// oneChat is a machine with one chat, for the service's lookups.
type oneChat struct{ chats }

func (oneChat) Record(id string) (wire.Conversation, bool) {
	return wire.Conversation{ID: id, Provider: wire.ProviderClaude}, id == "tab-a"
}

func TestTheStandingModelIsShownAndResetFromThePage(t *testing.T) {
	s := &delegation.Service{Convs: oneChat{}, Book: &delegation.Book{Path: filepath.Join(t.TempDir(), "delegations.json")}}
	routes := subagentModelRoutes(deps{SessionOK: func(r *http.Request) bool { return r.Header.Get("X-Test-Session") == "yes" }}, func() *delegation.Service { return s })
	ask := func(method, session string) (int, string) {
		r := httptest.NewRequest(method, platformAPI+"/chat/subagent-model?chat=tab-a", nil)
		r.Header.Set("X-Test-Session", session)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		if !routes[0].Match(r) {
			t.Fatal("no route")
		}
		routes[0].Handler.ServeHTTP(w, r)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	if code, body := ask("GET", "yes"); code != 200 || body != `{"mix":null}` {
		t.Fatalf("nothing set: %d %s", code, body)
	}
	if _, _, err := s.SetStanding("tab-a", delegation.Task{Provider: wire.ProviderClaude, Model: "opus"}); err != nil {
		t.Fatal(err)
	}
	if code, _ := ask("DELETE", "no"); code != 401 {
		t.Fatalf("without a session: %d", code)
	}
	if code, body := ask("GET", "yes"); code != 200 || body != `{"from":"chat","mix":[{"provider":"claude","model":"opus"}]}` {
		t.Fatalf("set: %d %s", code, body)
	}
	if code, body := ask("DELETE", "yes"); code != 200 || body != `{"mix":null}` {
		t.Fatalf("reset: %d %s", code, body)
	}
	if code, _ := ask("POST", "yes"); code != 405 {
		t.Fatalf("POST: %d", code)
	}
}

// A provider's model named loosely is what Claude Code is started on: the model on its launch line, the provider's
// address in the settings file of that line.
func TestTheNamedModelReachesTheLaunchLine(t *testing.T) {
	data := t.TempDir()
	store := &providers.Store{Dir: filepath.Join(data, "providers")}
	pr, ok := extProfile(extproviders.Provider{ID: "corp", Name: "Acme Proxy", BaseURL: "http://127.0.0.1:11434", API: extproviders.APIAnthropic,
		Preset: extproviders.PresetLocal, Models: []extproviders.Model{{ID: "qwen3.8-max"}, {ID: "deepseek-v4"}}})
	if !ok {
		t.Fatal("no profile")
	}
	providers.SetCustom([]providers.Preset{pr})
	t.Cleanup(func() { providers.SetCustom(nil) })
	s := &delegation.Service{Convs: oneChat{}, Book: &delegation.Book{Path: filepath.Join(data, "delegations.json")}, Profiles: delegationProfiles(store)}
	mix, _, err := s.SetStanding("tab-a", delegation.Task{Model: "дипсик", Profile: "acme"})
	if err != nil || mix[0].Profile != "x-corp" || mix[0].Model != "deepseek-v4" {
		t.Fatalf("%+v %v", mix, err)
	}
	c := mix[0].Choice
	cfg := filepath.Join(data, "config.json")
	for file, body := range map[string]string{cfg: `{}`, filepath.Join(data, "hooks.json"): `{"hooks":{}}`} {
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := newCoreAgents(coreAgentsConfig{DataDir: data, Home: t.TempDir(), ConfigFile: cfg})
	line, err := a.LaunchLine(agents.Claude, "ws", &agents.Launch{Model: &c.Model, Profile: c.Profile})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line, "deepseek-v4") || !strings.Contains(line, "--model") {
		t.Fatalf("the model is not on the line: %s", line)
	}
	m := regexp.MustCompile(`--settings [\\']*([^ \\']+)`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("no settings: %s", line)
	}
	raw, err := os.ReadFile(m[1])
	if err != nil || !strings.Contains(string(raw), "http://127.0.0.1:11434") || !strings.Contains(string(raw), "deepseek-v4") {
		t.Fatalf("%s: %s %v", m[1], raw, err)
	}
}
