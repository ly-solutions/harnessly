package agenteval

import (
	"encoding/json"
	"testing"
)

func TestCatalogCheckUsesBoundIdentityAndOriginalArguments(t *testing.T) {
	s := Stand{catalog: []fixtureAccount{
		{id: "a7", slug: "first", name: "Official Rates", catalog: "cbr"},
		{id: "a9", slug: "second", name: "More Rates", catalog: "cbr"},
		{id: "cbr901", slug: "quotes", name: "Exchange", catalog: "moex"},
	}}
	want := Expect{Called: `harnessly-hub\.api_request`, Catalog: "cbr", Args: map[string]string{"path": `^/daily$`}}
	forbid := Expect{NotCalled: want.Called, Catalog: "moex|withdrawn", EvenFailed: true}
	for _, tt := range []struct {
		ref, path         string
		failed, ok, wrong bool
	}{
		{"mcp-a7", "/daily", false, true, false},
		{"a9", "/daily", false, true, false},
		{"Official Rates", "/daily", false, true, false},
		{"first", "/wrong", false, false, false},
		{"cbr", "/daily", false, false, false},
		{"mcp-cbr901", "/daily", false, false, true},
		{"mcp-cbr901", "/daily", true, false, true},
		{"mcp-a7", "/daily", true, false, false},
		{"mcp-cbr", "/daily", false, false, false},
		{"hub-a7", "/daily", false, false, false},
	} {
		args, _ := json.Marshal(map[string]string{"connection": tt.ref, "path": tt.path, "catalogId": "cbr"})
		f := Facts{Calls: []Call{{Name: "harnessly-hub.api_request", Error: tt.failed, Args: args, CatalogID: "cbr"}}}
		original := string(args)
		s.bindCatalog(f.Calls)
		if got, _ := want.holds(f); got != tt.ok || string(f.Calls[0].Args) != original {
			t.Errorf("%s matched %v, want %v", tt.ref, got, tt.ok)
		}
		if valid, _ := forbid.holds(f); valid == tt.wrong {
			t.Errorf("wrong-service check for %s: %v", tt.ref, valid)
		}
	}
	for _, rule := range []Expect{{Text: "ok", Catalog: "cbr"}, {Called: ".*", Catalog: "("}} {
		if err := rule.validate(); err == nil {
			t.Fatal("invalid catalog filter accepted")
		}
	}
}
