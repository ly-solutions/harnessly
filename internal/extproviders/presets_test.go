package extproviders

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

func configure(t *testing.T, list ...hubproto.InstallationPreset) {
	t.Helper()
	t.Cleanup(func() { _ = SetConfigured(nil) })
	if err := SetConfigured(list); err != nil {
		t.Fatal(err)
	}
}

func at(n int) *int { return &n }

func regional() hubproto.InstallationPreset {
	return hubproto.InstallationPreset{ID: "regional-llm", Title: hubproto.Text{En: "Regional LLM", Ru: "Региональная LLM"},
		Description: hubproto.Text{En: "For data that stays in the region"}, API: "openai", BaseURL: "https://llm.region.example.com/v1/",
		KeyURL: "https://llm.region.example.com/keys", DefaultModel: "region-2", Models: []hubproto.ModelInfo{{ID: "region-1"}, {ID: "region-2", Window: 200000}}}
}

func idsOf(list []Preset) []string {
	out := []string{}
	for _, p := range list {
		out = append(out, p.ID)
	}
	return out
}

func TestWithoutADocumentTheTemplatesAreTheBuiltInOnes(t *testing.T) {
	want, _ := json.Marshal(BuiltinPresets())
	for name, list := range map[string][]hubproto.InstallationPreset{"nil": nil, "empty": {}} {
		configure(t, list...)
		if got, _ := json.Marshal(Presets()); string(got) != string(want) {
			t.Errorf("%s: %s", name, got)
		}
	}
	for _, key := range []string{`"description"`, `"texts"`, `"source"`} {
		if strings.Contains(string(want), key) {
			t.Errorf("a built-in template has %s", key)
		}
	}
}

func TestTheOrderOfTheTemplates(t *testing.T) {
	builtin := idsOf(BuiltinPresets())
	second := regional()
	second.ID, second.Order = "second-llm", nil
	first := regional()
	first.Order = at(5)
	configure(t, second, first,
		hubproto.InstallationPreset{ID: "mistral", Order: at(5)},
		hubproto.InstallationPreset{ID: "groq", Title: hubproto.Text{En: "Groq (approved)"}, Order: at(0)},
		hubproto.InstallationPreset{ID: "openrouter", Hidden: true},
		hubproto.InstallationPreset{ID: "xai", Title: hubproto.Text{Ru: "Для опытов"}})
	want := []string{"groq", "regional-llm", "mistral", "second-llm"}
	for _, id := range builtin {
		if id != "groq" && id != "mistral" && id != "openrouter" {
			want = append(want, id)
		}
	}
	list := Presets()
	if got := idsOf(list); !slices.Equal(got, want) {
		t.Fatalf("order = %v\nwant    %v", got, want)
	}
	if list[0].Name != "Groq (approved)" || list[0].BaseURL != "https://api.groq.com/openai/v1" || list[0].Source != SourceInstallation {
		t.Errorf("a renamed built-in template: %+v", list[0])
	}
	r := list[1]
	if r.Name != "Regional LLM" || r.Description != "For data that stays in the region" || r.BaseURL != "https://llm.region.example.com/v1" || r.Models[0].ID != "region-2" || r.Models[0].Window != 200000 {
		t.Errorf("a new template: %+v", r)
	}
	if m := list[2]; m.Name != "Mistral" || m.Texts != nil || m.Source != "" {
		t.Errorf("a template that was only moved: %+v", m)
	}
	t.Setenv("RUNTIME_LOCALE", "ru")
	if r := Presets()[1]; r.Name != "Региональная LLM" || r.Description != "For data that stays in the region" {
		t.Errorf("in Russian: %+v", r)
	}
	if !slices.Equal(idsOf(BuiltinPresets()), builtin) || BuiltinPresets()[1].Name != "Groq" {
		t.Error("the built-in templates themselves changed")
	}
}

// A template that is hidden, or gone from the document, is no longer offered; an account made from it goes on.
func TestAnAccountOutlivesItsTemplate(t *testing.T) {
	svc, _ := newService(t)
	configure(t, regional(), hubproto.InstallationPreset{ID: "openrouter", Hidden: true})
	if slices.Contains(idsOf(Presets()), "openrouter") || !KnownPreset("openrouter") {
		t.Fatal("a hidden template is offered or is not known")
	}
	made, err := svc.Create(Input{Name: "Region", BaseURL: "https://llm.region.example.com/v1", API: APIOpenAI, Preset: "regional-llm", Key: testKey})
	if err != nil || made.Preset != "regional-llm" || len(made.Models) != 2 || made.Models[0].ID != "region-2" {
		t.Fatalf("an account of the template: %+v %v", made, err)
	}
	if hidden, err := svc.Create(Input{Name: "OR", BaseURL: "https://openrouter.ai/api/v1", API: APIOpenAI, Preset: "openrouter"}); err != nil || hidden.Preset != "openrouter" {
		t.Fatalf("an account of a hidden template: %+v %v", hidden, err)
	}
	if err := SetConfigured(nil); err != nil {
		t.Fatal(err)
	}
	if KnownPreset("regional-llm") || slices.Contains(idsOf(Presets()), "regional-llm") {
		t.Fatal("the template stayed")
	}
	if list, _ := svc.List(); len(list) != 2 || list[0].Preset != "regional-llm" || len(list[0].Models) != 2 {
		t.Fatalf("the account changed with its template: %+v", list)
	}
	name := "Region, main"
	if _, err := svc.Update(made.ID, Patch{Name: &name}); err != nil {
		t.Fatalf("the account cannot be changed any more: %v", err)
	}
	accounts, _ := svc.Declared()
	if err := svc.Declare(accounts[:1], false, true); err != nil && ReasonOf(err) != ReasonSecretUnbound {
		t.Fatalf("the settings do not take the account back: %v", err)
	}
	if err := svc.Declare([]Declared{{Name: "New", ManagedSource: ManagedSource{API: APIOpenAI, BaseURL: "https://x.example.com", Preset: "regional-llm"}}}, false, true); ReasonOf(err) != ReasonBadAPI {
		t.Fatalf("a new account of an unknown template: %v", err)
	}
	if src := (ManagedSource{API: APIOpenAI, BaseURL: "https://x.example.com", Preset: "regional-llm"}); src.First().Preset != "" {
		t.Error("an older machine gets a template it would refuse")
	} else if _, err := src.Clean(); err != nil {
		t.Errorf("a machine refuses a provider for the name of its template: %v", err)
	}
}

// An account of a template of the installation follows the person with its template and models. A machine that does not
// know the template keeps the account, and does not take the template away from the others.
func TestAnAccountOfATemplateFollowsThePerson(t *testing.T) {
	configure(t, regional())
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	made, err := a.svc.Create(Input{Name: "Region", BaseURL: "https://llm.region.example.com/v1", API: APIOpenAI, Preset: "regional-llm", Key: testKey})
	if err != nil {
		t.Fatal(err)
	}
	a.sync()
	b.sync()
	if got := b.called("Region"); got.Preset != "regional-llm" || len(got.Models) != 2 {
		t.Fatalf("on the other machine: %+v", got)
	}
	if err := SetConfigured(nil); err != nil {
		t.Fatal(err)
	}
	c := machine(t, kv, "p1")
	c.sync()
	if got := c.called("Region"); got.Preset != "regional-llm" {
		t.Fatalf("on a machine without the template: %+v", got)
	}
	c.patch(c.called("Region").ID, Patch{Name: ptr("Region 2")})
	c.sync()
	a.sync()
	if got := a.called("Region 2"); got.ID != made.ID || got.Preset != "regional-llm" {
		t.Fatalf("back on the first: %+v", got)
	}
}

func TestABadTemplateLeavesTheListAsItWas(t *testing.T) {
	configure(t, regional())
	for name, spoil := range map[string]func(p *hubproto.InstallationPreset){
		"id":                 func(p *hubproto.InstallationPreset) { p.ID = "Bad Id" },
		"no title":           func(p *hubproto.InstallationPreset) { p.Title = hubproto.Text{} },
		"api":                func(p *hubproto.InstallationPreset) { p.API = "grpc" },
		"address":            func(p *hubproto.InstallationPreset) { p.BaseURL = "llm.example.com" },
		"key page":           func(p *hubproto.InstallationPreset) { p.KeyURL = "javascript:alert(1)" },
		"default model":      func(p *hubproto.InstallationPreset) { p.DefaultModel = "other" },
		"effort":             func(p *hubproto.InstallationPreset) { p.Models[0].Efforts = []string{"huge"} },
		"built-in address":   func(p *hubproto.InstallationPreset) { p.ID = "groq" },
		"hide custom":        func(p *hubproto.InstallationPreset) { *p = hubproto.InstallationPreset{ID: PresetCustom, Hidden: true} },
		"hide local":         func(p *hubproto.InstallationPreset) { *p = hubproto.InstallationPreset{ID: PresetLocal, Hidden: true} },
		"the same id, twice": func(p *hubproto.InstallationPreset) { *p = regional() },
	} {
		good, bad := regional(), regional()
		bad.ID = "other-llm"
		spoil(&bad)
		if err := SetConfigured([]hubproto.InstallationPreset{good, bad}); err == nil {
			t.Errorf("%s: taken", name)
		}
		if list := Presets(); list[0].ID != "regional-llm" || list[0].Name != "Regional LLM" {
			t.Fatalf("%s: the earlier templates are gone: %v", name, idsOf(list))
		}
	}
}

// The hub's list may change while a page asks for the form (go test -race).
func TestTheTemplatesChangeWhileTheyAreRead(t *testing.T) {
	configure(t, regional())
	hidden := hubproto.InstallationPreset{ID: "openrouter", Hidden: true}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 200 {
				ids := idsOf(Presets())
				// The one list has both, the other neither: a mix is a list that was read half changed.
				if slices.Contains(ids, "regional-llm") != slices.Contains(ids, "openrouter") {
					t.Errorf("a list between the two: %v", ids)
					return
				}
			}
		})
	}
	for i := range 200 {
		list := []hubproto.InstallationPreset{regional()}
		if i%2 == 0 {
			list = []hubproto.InstallationPreset{hidden}
		}
		if err := SetConfigured(list); err != nil {
			t.Error(err)
		}
		KnownPreset("regional-llm")
	}
	wg.Wait()
}

// The canonical form of a source written before the descriptions is what it was: its hash in the hub's lists stays.
func TestAnOldSourceKeepsItsCanonicalForm(t *testing.T) {
	for raw, want := range map[string]string{
		`{"baseUrl":"https://llm.example.com/v1/","api":"openai"}`: `{"api":"openai","baseUrl":"https://llm.example.com/v1"}`,
		`{"preset":"openrouter","secretEnv":["B= vault:a/b#c"],"env":["A= 1 "],"key":" k ","models":["b","a","b"],"baseUrl":"https://llm.example.com","api":"anthropic"}`: `{"api":"anthropic","baseUrl":"https://llm.example.com","preset":"openrouter","models":["b","a"],"key":"k","env":["A=1"],"secretEnv":["B=vault:a/b#c"]}`,
	} {
		src, err := ParseManagedSource(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(src); string(got) != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

func described() ManagedSource {
	return ManagedSource{API: APIOpenAI, BaseURL: "https://llm.example.com/v1", Models: []string{"small", "large"}, DefaultModel: "large",
		ModelInfo: []hubproto.ModelInfo{{ID: "large", Label: "Code Large", Window: 200000, Efforts: []string{"high", "low"}, DefaultEffort: "low", InPrice: 2.5, OutPrice: 10}, {ID: "small"}},
		Texts:     Texts{Title: hubproto.Text{En: "Company gateway", Ru: "Шлюз компании"}, Description: hubproto.Text{En: "Approved models"}}}
}

func TestASourceThatDescribesItsModels(t *testing.T) {
	src, err := described().Clean()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(src)
	if want := `{"api":"openai","baseUrl":"https://llm.example.com/v1","models":["large","small"],"modelInfo":[{"id":"large","label":"Code Large","window":200000,"efforts":["low","high"],"effortKnown":true,"defaultEffort":"low","inPrice":2.5,"outPrice":10}],"defaultModel":"large","texts":{"title":{"en":"Company gateway","ru":"Шлюз компании"},"description":{"en":"Approved models"}}}`; string(raw) != want {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
	if first, _ := json.Marshal(src.First()); string(first) != `{"api":"openai","baseUrl":"https://llm.example.com/v1","models":["large","small"]}` {
		t.Errorf("for an older machine: %s", first)
	}
	for name, c := range map[string]struct {
		edit   func(*ManagedSource)
		reason string
	}{
		"a model that is not offered": {func(m *ManagedSource) { m.ModelInfo[1].ID = "other" }, ReasonBadModel},
		"another default model":       {func(m *ManagedSource) { m.DefaultModel = "other" }, ReasonBadModel},
		"an unknown effort":           {func(m *ManagedSource) { m.ModelInfo[0].Efforts = []string{"huge"} }, ReasonBadModel},
		"another default effort":      {func(m *ManagedSource) { m.ModelInfo[0].DefaultEffort = "max" }, ReasonBadModel},
		"a price below zero":          {func(m *ManagedSource) { m.ModelInfo[0].InPrice = -1 }, ReasonBadModel},
		"a window below zero":         {func(m *ManagedSource) { m.ModelInfo[0].Window = -1 }, ReasonBadModel},
		"a model described twice":     {func(m *ManagedSource) { m.ModelInfo[1].ID = "large" }, ReasonBadModel},
		"a title of two lines":        {func(m *ManagedSource) { m.Texts.Title.En = "a\nb" }, ReasonBadText},
		"a template that is no id":    {func(m *ManagedSource) { m.Preset = "../x" }, ReasonBadPreset},
	} {
		m := described()
		c.edit(&m)
		if _, err := m.Clean(); ReasonOf(err) != c.reason {
			t.Errorf("%s: %v, want %s", name, err, c.reason)
		}
	}
}

func TestWhatTheItemSaysOfAModelStandsOverTheProvider(t *testing.T) {
	list := `{"data":[{"id":"small","context_length":8000,"name":"Small of the vendor"},{"id":"large","context_length":1000,"name":"Large of the vendor"},{"id":"extra"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(list)) }))
	t.Cleanup(srv.Close)
	svc, _ := newService(t)
	src := described()
	src.BaseURL = srv.URL
	const item = hubproto.InstallationItemPrefix + "company-gateway"
	id := managedID(item)
	kept := func() Provider {
		t.Helper()
		p, err := svc.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if changed, _, err := svc.ApplyManaged(item, "x", src); err != nil || !changed {
		t.Fatalf("apply: %v %v", changed, err)
	}
	large := Model{ID: "large", Label: "Code Large", Window: 200000, Efforts: []string{"low", "high"}, EffortKnown: true, DefaultEffort: "low", InPrice: 2.5, OutPrice: 10}
	if p := kept(); p.Name != "Company gateway" || len(p.Models) != 2 || !p.Models[0].Equal(large) {
		t.Fatalf("kept: %+v", p)
	}
	if v := svc.ViewOf(kept()); v.Description != "Approved models" || v.Texts == nil || v.Texts.Title.Ru != "Шлюз компании" {
		t.Fatalf("view: %+v", v)
	}
	if _, err := svc.Check(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if p := kept(); len(p.Models) != 2 || !p.Models[0].Equal(large) || p.Models[1].Window != 8000 {
		t.Fatalf("after a refresh: %+v", p.Models)
	}
	if again, _, err := svc.ApplyManaged(item, "x", src); err != nil || again {
		t.Fatalf("the same source is no change: %v %v", again, err)
	}

	// Another title is the same account under another name.
	src.Texts.Title = hubproto.Text{En: "Gateway"}
	if changed, _, err := svc.ApplyManaged(item, "x", src); err != nil || !changed || kept().Name != "Gateway" || kept().ModelsAt == 0 {
		t.Fatalf("another title: %v %v %+v", changed, err, kept())
	}
	// What the item no longer says is the provider's to say again.
	src.ModelInfo, src.DefaultModel = nil, ""
	if changed, _, err := svc.ApplyManaged(item, "x", src); err != nil || !changed {
		t.Fatalf("without the descriptions: %v %v", changed, err)
	}
	if p := kept(); p.Models[0].ID != "small" || p.Models[0].Window != 8000 || !p.Models[1].Equal(Model{ID: "large"}) || p.ModelsAt != 0 {
		t.Fatalf("without the descriptions: %+v", p.Models)
	}
	// No list: the provider's own, with the default model first even when the provider does not name it.
	src.Models, src.DefaultModel = nil, "preview"
	if _, _, err := svc.ApplyManaged(item, "x", src); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Check(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if p := kept(); len(p.Models) != 4 || p.Models[0].ID != "preview" {
		t.Fatalf("the provider's own list: %+v", p.Models)
	}
}

func TestAnInstallationProviderDoesNotTakeTheDefaultPlace(t *testing.T) {
	svc, _ := newService(t)
	const item = hubproto.InstallationItemPrefix + "company-gateway"
	src := ManagedSource{API: APIOpenAI, BaseURL: "https://llm.example.com/v1"}
	// First alone under its own address, then moved to the provider the person has an account of.
	if _, _, err := svc.ApplyManaged(item, "Gateway", src); err != nil {
		t.Fatal(err)
	}
	own, err := svc.Create(Input{Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", API: APIOpenAI, Preset: "openrouter", Key: testKey})
	if err != nil || !own.Default {
		t.Fatalf("own: %+v %v", own, err)
	}
	src.BaseURL, src.Preset = "https://openrouter.ai/api/v1", "openrouter"
	if _, _, err := svc.ApplyManaged(item, "Gateway", src); err != nil {
		t.Fatal(err)
	}
	if p, _ := svc.Get(own.ID); !p.Default {
		t.Fatal("the person's account is not the default one any more")
	}
	if p, _ := svc.Get(managedID(item)); p.Default {
		t.Fatal("two default accounts")
	}
}
