package hlcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func runCLI(t *testing.T, _ map[string]string, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(args, Env{Getenv: func(string) string { return "" }, Environ: func() []string { return nil }, Stdout: &out, Stderr: &errOut})
	if code != 0 {
		return out.String() + errOut.String(), errors.New("non-zero exit")
	}
	return out.String(), nil
}

func TestWidgetCheck(t *testing.T) {
	out, err := runCLI(t, nil, "widget", "check", `{"type":"card","props":{"title":"x"},"children":[{"type":"text","props":{"text":"y"}}]}`)
	if err != nil || strings.TrimSpace(out) != "ok" {
		t.Fatalf("a right tree: %q %v", out, err)
	}
	out, err = runCLI(t, nil, "widget", "check", `{"type":"card","children":[{"type":"text","props":{"text":"y","color":"#f00"}}]}`)
	if err == nil || !strings.Contains(out, "W103 children[0].props.color") {
		t.Fatalf("a colour must be refused: %q %v", out, err)
	}
	out, err = runCLI(t, nil, "widget", "check", "--html", `<div class="w" style="color:red">x</div>`, "--css", `.w { color: #333; }`)
	if err == nil || !strings.Contains(out, "W201 css:1") || !strings.Contains(out, "W202 html:1") {
		t.Fatalf("an own widget's style is checked: %q %v", out, err)
	}
	out, err = runCLI(t, nil, "widget", "check", "--html", `<div class="w">x</div>`, "--css", `.w { color: var(--t-text); }`)
	if err != nil || strings.TrimSpace(out) != "ok" {
		t.Fatalf("a widget on tokens: %q %v", out, err)
	}
}

func TestWidgetCatalog(t *testing.T) {
	out, err := runCLI(t, nil, "widget", "catalog")
	if err != nil || !strings.Contains(out, "- stages:") || !strings.Contains(out, "- deal:") {
		t.Fatalf("catalog: %v\n%s", err, out)
	}
	out, err = runCLI(t, nil, "widget", "catalog", "deal")
	if err != nil || !strings.Contains(out, `"expandsInto"`) {
		t.Fatalf("catalog deal: %v\n%s", err, out)
	}
}

func TestWidgetJSONUsesGlobalFlag(t *testing.T) {
	out, err := runCLI(t, nil, "widget", "check", "--json", "--html", "<p>text</p>")
	var result struct{ OK bool }
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || !result.OK {
		t.Fatalf("check JSON: %q, %v", out, err)
	}
	out, err = runCLI(t, nil, "widget", "catalog", "--json")
	if err != nil || !strings.Contains(out, `"primitives"`) || !strings.Contains(out, `"blocks"`) {
		t.Fatalf("catalog JSON: %q, %v", out, err)
	}
}
