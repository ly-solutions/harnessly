package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func document(t *testing.T, text string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "installation.yaml")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func hubRun(vars map[string]string, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, env(vars), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestConfigCheckNeedsOnlyTheFile(t *testing.T) {
	good := document(t, "schemaVersion: 1\nmachines: {messages: on}\n")
	code, out, errOut := hubRun(nil, "config", "check", "--file", good)
	if code != 0 || !strings.Contains(out, "installation.yaml is valid, hash ") || !strings.Contains(out, "was not checked") || errOut != "" {
		t.Errorf("a valid document: %d\n%s%s", code, out, errOut)
	}
	bad := document(t, "schemaVersion: 1\nmachines:\n  mesages: on\n  safe: x\n")
	code, _, errOut = hubRun(nil, "config", "check", "--file", bad)
	if code != 2 {
		t.Errorf("a bad document: %d", code)
	}
	for _, want := range []string{"HUB-C010  installation.yaml:3: machines.mesages: unknown field", `what to do: did you mean "messages"?`, "installation.yaml:4: machines.safe", "docs/hub/doctor.md#hub-c010"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("no %q in\n%s", want, errOut)
		}
	}
	code, out, _ = hubRun(nil, "config", "check", "--json", "--file="+"x")
	if code != 2 || out != "" {
		t.Errorf("an unknown form of an argument: %d %s", code, out)
	}
	code, out, _ = hubRun(nil, "config", "check", "--json", "--file", bad)
	var res struct {
		Valid    bool
		Problems []struct {
			Code, Path string
			Line       int
		}
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 2 || res.Valid || len(res.Problems) != 2 || res.Problems[0].Line != 3 || res.Problems[0].Path != "machines.mesages" {
		t.Errorf("--json: %d %v %s", code, err, out)
	}
	if code, _, errOut := hubRun(nil, "config", "check"); code != 2 || !strings.Contains(errOut, "HUB_INSTALLATION_FILE") {
		t.Errorf("nothing to check: %d %s", code, errOut)
	}
}

func TestConfigCheckWarnsOfTheHub(t *testing.T) {
	vars := map[string]string{"HUB_PUBLIC_URL": "http://127.0.0.1:1", "HUB_SWITCHES": `[{"enabled":true}]`,
		"HUB_INSTALLATION_FILE": document(t, "schemaVersion: 1\nmachines: {messages: on, memory: on}\n"), "HUB_MEMORY_SYNC": "on"}
	code, out, errOut := hubRun(vars, "config", "check")
	if code != 0 || !strings.Contains(out, "HUB-C012  warning: installation.yaml:2: machines.messages: on cannot be served: the hub carries no messages: set HUB_PEERS=on") ||
		!strings.Contains(out, "HUB_SWITCHES: not used: row 0") || strings.Contains(out, "machines.memory") {
		t.Errorf("%d\n%s%s", code, out, errOut)
	}
	code, out, _ = hubRun(vars, "check-config")
	if code != 0 || !strings.Contains(out, "installation   installation.yaml, hash ") || !strings.Contains(out, "set HUB_PEERS=on") {
		t.Errorf("check-config: %d\n%s", code, out)
	}
	delete(vars, "HUB_INSTALLATION_FILE")
	if code, out, _ = hubRun(vars, "check-config"); code != 0 || !strings.Contains(out, "installation   none") {
		t.Errorf("check-config without a document: %d\n%s", code, out)
	}
}

func TestTheHubDoesNotStartOnABadDocument(t *testing.T) {
	for _, cmd := range []string{"serve", "check-config", "doctor"} {
		code, _, errOut := hubRun(map[string]string{"HUB_INSTALLATION": "schemaVersion: 1\nmachines: {safe: x}\n"}, cmd)
		if code != 2 || !strings.Contains(errOut, "HUB_PUBLIC_URL is required") || !strings.Contains(errOut, "HUB-C010  HUB_INSTALLATION:2: machines.safe") {
			t.Errorf("%s: %d\n%s", cmd, code, errOut)
		}
	}
}

// A provider is explained with the names of its secrets. A key written into the document is refused, and no command
// repeats it.
func TestConfigExplainProviders(t *testing.T) {
	doc := `schemaVersion: 1
providers:
  - {id: company-gateway, title: Company gateway, api: openai, baseUrl: "https://llm.example.com/v1", key: company-llm-key, mode: locked, models: [{id: code-large, window: 200000}]}
providerPresets:
  - {id: openrouter, hidden: true}
`
	vars := map[string]string{"HUB_PUBLIC_URL": "http://127.0.0.1:1", "HUB_DATA_DIR": t.TempDir(), "HUB_INSTALLATION_FILE": document(t, doc)}
	code, out, errOut := hubRun(vars, "config", "explain", "providers.company-gateway")
	for _, want := range []string{"company-llm-key", "https://llm.example.com/v1", "locked", "installation.yaml:3"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("no %q: %d\n%s%s", want, code, out, errOut)
		}
	}
	if code, _, errOut := hubRun(vars, "config", "explain", "providers.no-such"); code != 2 || !strings.Contains(errOut, "no-such") {
		t.Errorf("an unknown provider: %d %s", code, errOut)
	}
	pasted := "gh" + "p_" + strings.Repeat("a1B2", 9)
	for _, bad := range []string{strings.Replace(doc, "key: company-llm-key", "key: "+pasted, 1), strings.Replace(doc, "mode: locked", "env: {MY_SETTING: "+pasted+"}", 1),
		strings.Replace(doc, "https://llm.example.com/v1", "https://user:"+pasted+"@llm.example.com/v1", 1),
		strings.Replace(doc, "https://llm.example.com/v1", "https://llm.example.com/"+pasted+"/v1", 1)} {
		vars["HUB_INSTALLATION_FILE"] = document(t, bad)
		for _, args := range [][]string{{"config", "check"}, {"config", "check", "--json"}, {"config", "explain"}, {"config", "explain", "providers.company-gateway", "--json"}, {"check-config"}, {"serve"}} {
			code, out, errOut := hubRun(vars, args...)
			if code == 0 || strings.Contains(out+errOut, pasted) {
				t.Errorf("%v: %d, or the key is in\n%s%s", args, code, out, errOut)
			}
		}
	}
}

func TestConfigExplain(t *testing.T) {
	dir := t.TempDir()
	vars := map[string]string{"HUB_PUBLIC_URL": "http://127.0.0.1:1", "HUB_DATA_DIR": dir,
		"HUB_INSTALLATION_FILE": document(t, "schemaVersion: 1\nfeatures: {catalog: on}\nswitches: {hub-search: on}\n")}
	code, out, errOut := hubRun(vars, "config", "explain", "features.catalog")
	if code != 0 || !strings.Contains(out, "features.catalog = on\n  from:      installation document (installation.yaml:2)\n  beneath:   built-in: off\n") {
		t.Errorf("%d\n%s%s", code, out, errOut)
	}
	if code, _, errOut := hubRun(vars, "config", "explain", "features.catalgo"); code != 2 || !strings.Contains(errOut, "features.catalog") {
		t.Errorf("a misspelt key: %d %s", code, errOut)
	}
	if code, _, _ := hubRun(vars, "config", "explain", "--org", "acme"); code != 1 {
		t.Errorf("no database yet: %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "hub.db")); err == nil {
		t.Error("explain made a database")
	}

	ctx := context.Background()
	db, err := store.Open(ctx, "sqlite://"+filepath.Join(dir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.S().CreateOrg(ctx, &store.Org{ID: "o1", Slug: "acme", Name: "Acme", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := db.S().SetOrgFeature(ctx, "o1", "catalog", false, "", now); err != nil {
		t.Fatal(err)
	}
	if err := db.S().SetSwitch(ctx, store.Switch{Feature: "hub-search", Enabled: false, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	code, out, errOut = hubRun(vars, "config", "explain", "--org", "acme", "--json")
	var res struct {
		Values []struct {
			Key, Value string
			Layers     []struct{ From, Value string }
		}
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 0 {
		t.Fatalf("%d %v %s", code, err, errOut)
	}
	got := map[string]string{}
	for _, v := range res.Values {
		got[v.Key] = v.Value + " " + v.Layers[0].From
	}
	if got["features.catalog"] != "off organization acme" || got["switches.hub-search"] != "off a row of the hub for everyone" || got["machines.profile"] != "off built-in" {
		t.Errorf("%v", got)
	}
	if code, _, _ := hubRun(vars, "config", "explain", "--org", "nobody"); code != 1 {
		t.Errorf("an unknown organization: %d", code)
	}
	if code, out, _ := hubRun(nil, "config", "schema"); code != 0 || !json.Valid([]byte(out)) || !strings.Contains(out, "json-schema.org") {
		t.Errorf("schema: %d", code)
	}
}

// compose.hub.yaml passes these on whether they are set or not: empty has to mean what unset means.
func TestTheEmptyVariablesOfComposeAreUnset(t *testing.T) {
	raw, err := os.ReadFile("../../compose.hub.yaml")
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"HUB_PUBLIC_URL": "http://127.0.0.1:1"}
	_, unset, _ := hubRun(vars, "check-config")
	for _, name := range []string{"HUB_INSTALLATION_FILE", "HUB_PEERS", "HUB_MEMORY_SYNC", "HUB_SWITCHES", "HUB_UI_EXTENSIONS"} {
		if !strings.Contains(string(raw), "\n      "+name+": ${"+name+":-}\n") {
			t.Errorf("compose.hub.yaml does not pass %s", name)
		}
		vars[name] = ""
	}
	if code, empty, errOut := hubRun(vars, "check-config"); code != 0 || empty != unset {
		t.Errorf("%d %s\n%s\n---\n%s", code, errOut, empty, unset)
	}
}
