package installation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const gatewayDocument = `schemaVersion: 1
providers:
  - id: company-gateway
    title: {en: Company gateway, ru: Шлюз компании}
    description: {en: Models approved for work code}
    mode: locked
    preset: company-gateway
    api: openai
    baseUrl: https://llm.example.com/v1/
    key: company-llm-key
    defaultModel: code-large
    models:
      - code-small
      - {id: code-large, label: Code Large, window: 200000, efforts: [low, medium], defaultEffort: medium, price: {input: 2.5, output: 10}}
      - {id: code-plain, efforts: []}
    env: {API_TIMEOUT_MS: 600000}
    secretEnv: {EXTRA_TOKEN: "vault:shared/llm/gateway#extra"}
  - {id: old-gateway, title: Old, api: openai, baseUrl: "https://old.example.com", hidden: true}
  - {id: first-gateway, title: First, api: anthropic, baseUrl: "https://first.example.com", order: 0}
providerPresets:
  - {id: company-gateway, title: Company gateway, api: openai, baseUrl: "https://llm.example.com/v1"}
  - {id: openrouter, hidden: true}
  - {id: draft-llm, title: Draft, api: openai, baseUrl: "https://draft.example.com", hidden: true}
  - {id: mistral, order: 1, title: {ru: Для опытов}}
`

func TestTheProvidersOfADocument(t *testing.T) {
	d := parse(t, gatewayDocument)
	list := d.MachineProviders()
	if len(list) != 2 || list[0].ID != "first-gateway" || list[0].Place != 1 || list[1].ID != "company-gateway" || list[1].Place != 2 {
		t.Fatalf("providers: %+v", list)
	}
	if list[0].Locked || !list[1].Locked || list[1].Title != (Text{En: "Company gateway", Ru: "Шлюз компании"}) {
		t.Errorf("mode or title: %+v", list)
	}
	const want = `{"api":"openai","baseUrl":"https://llm.example.com/v1","preset":"company-gateway","models":["code-large","code-small","code-plain"],` +
		`"key":"company-llm-key","env":["API_TIMEOUT_MS=600000"],"secretEnv":["EXTRA_TOKEN=vault:shared/llm/gateway#extra"],` +
		`"modelInfo":[{"id":"code-large","label":"Code Large","window":200000,"efforts":["low","medium"],"effortKnown":true,"defaultEffort":"medium","inPrice":2.5,"outPrice":10},` +
		`{"id":"code-plain","effortKnown":true}],"defaultModel":"code-large",` +
		`"texts":{"title":{"en":"Company gateway","ru":"Шлюз компании"},"description":{"en":"Models approved for work code"}},"order":2}`
	if string(list[1].Source) != want {
		t.Errorf("source\n got %s\nwant %s", list[1].Source, want)
	}
	all, sent := d.Presets(), d.MachinePresets()
	if len(all) != 4 || len(sent) != 3 {
		t.Errorf("templates: the hub knows %d, a machine %d", len(all), len(sent))
	}
	b := &hubproto.InstallationBlock{ProviderPresets: sent}
	if err := b.Validate(); err != nil {
		t.Errorf("the machine refuses them: %v", err)
	}
	t.Cleanup(func() { _ = extproviders.SetConfigured(nil) })
	if err := extproviders.SetConfigured(all); err != nil {
		t.Errorf("the registry refuses them: %v", err)
	}
	var none *Document
	if none.MachineProviders() != nil || none.Presets() != nil || none.MachinePresets() != nil {
		t.Error("no document has providers or templates")
	}
	// The short form of a text and of a model is the long one written shorter.
	short := parse(t, "schemaVersion: 1\nproviders: [{id: a, title: A, api: openai, baseUrl: 'https://a.example.com', models: [m]}]\n")
	long := parse(t, "schemaVersion: 1\nproviders:\n  - id: a\n    title: {ru: A, en: A}\n    mode: default\n    api: openai\n    baseUrl: https://a.example.com\n    models: [{id: m}]\n")
	if short.Hash() != long.Hash() {
		t.Error("the short and the long form differ")
	}
}

func TestEveryProblemOfTheProviders(t *testing.T) {
	_, ps := Parse([]byte(`schemaVersion: 1
providers:
  - id: Company
    title: Gateway
    api: grpc
    baseUrl: llm.example.com
  - id: gateway
    title: {en: "", de: X}
    api: openai
    baseUrl: https://user:pw@llm.example.com
    key: my secret key
    preset: company-gatewy
    defaultModel: code-lrge
    models:
      - code-large
      - {id: "two words"}
      - {id: code-small, efforts: [low, huge], defaultEffort: high, window: 0, price: {input: -1}}
  - id: gateway
    title: Again
    api: openai
    baseUrl: https://llm.example.com
    baseURL: https://llm.example.com
    defaultModel: code-lrge
    models: [code-large, code-large]
    env:
      HTTPS_PROXY: http://proxy.example.com
      ANTHROPIC_AUTH_TOKEN: pasted-token
      bad name: x
      EXTRA: a
    secretEnv: {EXTRA: extra-token}
  - {id: bare, title: Bare}
providerPresets:
  - {id: company-gateway, title: Company, api: openai, baseUrl: "https://llm.example.com"}
  - {id: openrouter, hiden: true}
  - {id: groq, title: Approved, baseUrl: "https://groq.example.com"}
  - {id: custom, hidden: true}
  - {id: local, hidden: true}
  - {id: own}
  - {id: own, title: Own, api: openai, baseUrl: "https://own.example.com", keyUrl: "javascript:alert(1)", order: -1}
`), "installation.yaml")
	got := texts(ps)
	for _, want := range []string{
		`:3: providers[0].id: "Company" is not an id | write small latin letters`,
		`:5: providers[0].api: "grpc" is not a value of this field`,
		`:6: providers[0].baseUrl: "llm.example.com" is not an address | write http(s)://host[:port][/path], for example https://llm.example.com/v1`,
		`:8: providers[1].title.de: unknown field | the fields here are en, ru`,
		`:8: providers[1].title.en: is empty`,
		`:10: providers[1].baseUrl: an address holds no user, query or fragment (value not shown)`,
		`:11: providers[1].key: this is not the name of a secret (value not shown) | write the name of a secret in the person's safe`,
		`:12: providers[1].preset: "company-gatewy" is not a template | did you mean "company-gateway"?`,
		`:16: providers[1].models[1].id: "two words" is not a model's id`,
		`:17: providers[1].models[2].efforts[1]: "huge" is not a value of this field`,
		`:17: providers[1].models[2].defaultEffort: "high" is not among efforts`,
		`:17: providers[1].models[2].window: "0" is not a whole number from 1 to`,
		`:17: providers[1].models[2].price.input: "-1" is not a number from 0 to`,
		`:17: providers[1].models[2].price.output: is required`,
		`:18: providers[2]: "gateway" is there already: providers[1]`,
		`:22: providers[2].baseURL: unknown field | did you mean "baseUrl"?`,
		`:23: providers[2].defaultModel: "code-lrge" is not among models | did you mean "code-large"?`,
		`:24: providers[2].models[1]: "code-large" is there already: providers[2].models[0]`,
		`:26: providers[2].env.HTTPS_PROXY: this variable is set by the launch itself or sends its requests to another server`,
		`:27: providers[2].env.ANTHROPIC_AUTH_TOKEN: a token or a key is not written here (value not shown) | move it to secretEnv`,
		`:28: providers[2].env.bad name: is not a variable`,
		`:30: providers[2].secretEnv.EXTRA: is in env too`,
		`:31: providers[3].api: is required`,
		`:31: providers[3].baseUrl: is required`,
		`:34: providerPresets[1].hiden: unknown field | did you mean "hidden"?`,
		`:35: providerPresets[2].baseUrl: "groq" is a built-in template: only its title, description, order and hidden can be written`,
		`:36: providerPresets[3].hidden: "custom" cannot be hidden`,
		`:37: providerPresets[4].hidden: "local" cannot be hidden`,
		`:38: providerPresets[5].title: is required`,
		`:38: providerPresets[5].api: is required`,
		`:39: providerPresets[6]: "own" is there already`,
		`:39: providerPresets[6].keyUrl: "javascript:alert(1)" is not a page to open`,
		`:39: providerPresets[6].order: "-1" is not a whole number from 0 to 100000`,
	} {
		if !strings.Contains(got, "HUB-C010  installation.yaml"+want) {
			t.Errorf("no %s", want)
		}
	}
	for _, value := range []string{"user:pw", "my secret key", "pasted-token"} {
		if strings.Contains(got, value) {
			t.Errorf("a value that may be a secret is shown: %s", value)
		}
	}
	if t.Failed() {
		t.Log("\n" + got)
	}
}

func TestLimitsOfTheProviders(t *testing.T) {
	many := func(n int, entry string) string { return strings.Repeat(entry, n) }
	for name, c := range map[string]struct{ text, want string }{
		"providers": {"providers:\n" + many(17, "  - {id: a, title: A, api: openai, baseUrl: 'https://a.example.com'}\n"), "providers: has 17 entries, 16 at most"},
		"presets":   {"providerPresets:\n" + many(33, "  - {id: groq}\n"), "providerPresets: has 33 entries, 32 at most"},
		"models":    {"providers: [{id: a, title: A, api: openai, baseUrl: 'https://a.example.com', models: [" + many(65, "m,") + "]}]\n", "providers[0].models: has 65 entries, 64 at most"},
		"title":     {"providers: [{id: a, title: " + strings.Repeat("ы", 61) + ", api: openai, baseUrl: 'https://a.example.com'}]\n", "title: is longer than 60 characters"},
		"lines":     {"providers: [{id: a, title: \"a\\nb\", api: openai, baseUrl: 'https://a.example.com'}]\n", "title: is not one line"},
		"id":        {"providerPresets: [{id: " + strings.Repeat("a", 31) + "bc}]\n", "providerPresets[0].id"},
		"list":      {"providers: {id: a}\n", "providers: expected a list, got a mapping"},
	} {
		_, ps := Parse([]byte("schemaVersion: 1\n"+c.text), "f")
		if !strings.Contains(texts(ps), c.want) {
			t.Errorf("%s: %s", name, texts(ps))
		}
	}
	if d := parse(t, "schemaVersion: 1\nproviders: [{id: a, title: "+strings.Repeat("ы", 60)+", api: openai, baseUrl: 'https://a.example.com'}]\n"); len(d.Providers) != 1 {
		t.Error("a title of 60 characters is refused")
	}
}

func TestAKeyInAProviderIsRefusedAndNeverShown(t *testing.T) {
	key := "gh" + "p_" + "REDACTED0123456789abcdef"
	entry := "schemaVersion: 1\nproviders:\n  - id: a\n    title: A\n    api: openai\n    baseUrl: https://a.example.com\n"
	for name, text := range map[string]string{
		"key":       entry + "    key: " + key + "\n",
		"secretEnv": entry + "    secretEnv: {EXTRA_TOKEN: " + key + "}\n",
		"env":       entry + "    env: {EXTRA: " + key + "}\n",
		"title":     "schemaVersion: 1\nproviderPresets:\n  - {id: groq, title: 'token " + key + "'}\n",
		"model":     entry + "    models: [" + key + "]\n",
	} {
		_, ps := Parse([]byte(text), "installation.yaml")
		raw, _ := json.Marshal(ps)
		if !strings.Contains(string(raw), CodeSecret) || strings.Contains(string(raw), "REDACTED") {
			t.Errorf("%s: %s", name, texts(ps))
		}
		if len(ps) != 1 {
			t.Errorf("%s: one mistake is said more than once: %s", name, texts(ps))
		}
	}
}

func TestExplainOfAProviderNamesItsSecrets(t *testing.T) {
	d := parse(t, gatewayDocument)
	es, err := d.Explain(Hub{}, "providers.company-gateway")
	if err != nil || len(es) != 1 {
		t.Fatal(es, err)
	}
	text := es[0].Text()
	for _, want := range []string{"providers.company-gateway = https://llm.example.com/v1/ (openai), locked", "installation.yaml:3", "title: Company gateway / Шлюз компании",
		"secrets by name: company-llm-key, vault:shared/llm/gateway#extra", "default model: code-large", "nobody can switch it off", "policy.toml allows setup"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	for key, want := range map[string]string{"providers.old-gateway": "sent to no machine", "providerPresets.openrouter": "= hidden", "providerPresets.draft-llm": "https://draft.example.com"} {
		if es, err := d.Explain(Hub{}, key); err != nil || !strings.Contains(es[0].Text(), want) {
			t.Errorf("%s: %+v %v", key, es, err)
		}
	}
	if es, err := d.Explain(Hub{}, "providers"); err != nil || len(es) != 3 {
		t.Errorf("the section: %d %v", len(es), err)
	}
	if _, err := (*Document)(nil).Explain(Hub{}, "providers"); err == nil || !strings.Contains(err.Error(), "says nothing under providers") {
		t.Errorf("without a document: %v", err)
	}
	if got := texts(d.Check(Hub{})); !strings.Contains(got, "providers[0]: its secret on the safe's server cannot be read: the hub has no safe") {
		t.Errorf("a reference without a safe:\n%s", got)
	}
	_, ps := Parse([]byte("schemaVersion: 1\nproviders: [{id: a, title: A, api: openai, baseUrl: 'http://llm.internal', key: k}]\n"), "f")
	if len(ps) != 1 || !ps[0].Warning || ps[0].Path != "providers[0].baseUrl" {
		t.Errorf("a key over plain http: %+v", ps)
	}
	if _, ps := Parse([]byte("schemaVersion: 1\nproviders: [{id: a, title: A, api: openai, baseUrl: 'http://llm.internal'}]\n"), "f"); len(ps) != 0 {
		t.Errorf("plain http without a key: %+v", ps)
	}
}
