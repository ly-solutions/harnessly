package workspaceui

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkspaceManifest(t *testing.T) {
	if m, err := Parse(""); m != nil || err != nil {
		t.Fatal("absent extension should be inert")
	}
	m, err := Parse(`{"schemaVersion":1,"private":"never-ship","messages":{"future.state":{"title":"Next","actions":[{"label":"Docs","href":"https://docs.example.org/start"}]}},"rules":[{"locale":"ru","messages":{"machines.empty":{"title":"Подключение"}}}]}`)
	if err != nil || m.Rules[0].Messages["machines.empty"].Title != "Подключение" {
		t.Fatalf("unexpected document: %v", err)
	}
	out, err := json.Marshal(m)
	if err != nil || strings.Contains(string(out), "never-ship") || !strings.Contains(string(out), "future.state") {
		t.Fatal("wrong public fields")
	}
	for _, raw := range []string{"null", "{", `{"schemaVersion":2,"messages":{}}`, `{"schemaVersion":1,"messages":{},"rules":[{}]}`, strings.Repeat("x", maxSize+1)} {
		if _, err := Parse(raw); err == nil {
			t.Error("accepted invalid manifest")
		}
	}
	for _, href := range []string{"//example.org", "https:docs", "http://example.org", "https://user@example.org", "javascript:void(0)", "https://example.org/a b"} {
		if _, err := Parse(`{"schemaVersion":1,"messages":{"machines.empty":{"actions":[{"label":"Docs","href":"` + href + `"}]}}}`); err == nil {
			t.Errorf("accepted %q", href)
		}
	}
}
