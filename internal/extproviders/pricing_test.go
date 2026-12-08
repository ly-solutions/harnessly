package extproviders

import "testing"

func TestParseModelsOpenRouterPricing(t *testing.T) {
	raw := `{"data":[
	 {"id":"anthropic/claude-x","name":"Anthropic: Claude X","context_length":200000,"pricing":{"prompt":"0.000003","completion":"0.000015"}},
	 {"id":"openrouter/auto","name":"Auto Router","pricing":{"prompt":"-1","completion":"-1"}},
	 {"id":"free/model","pricing":{"prompt":"0","completion":"0"}}]}`
	got, ok := parseModels([]byte(raw))
	if !ok || len(got) != 3 {
		t.Fatalf("parse: ok=%v %+v", ok, got)
	}
	if got[0].ID != "anthropic/claude-x" || got[0].InPrice != 3 || got[0].OutPrice != 15 {
		t.Fatalf("priced model: %+v", got[0])
	}
	for _, m := range got[1:] {
		if m.InPrice != 0 || m.OutPrice != 0 {
			t.Fatalf("varying or free price must read as unknown: %+v", m)
		}
	}
	kept := []Model{{ID: "anthropic/claude-x", Label: "Mine", Edited: true}}
	merged := MergeModels(kept, got)
	if merged[0].Label != "Mine" || merged[0].InPrice != 3 {
		t.Fatalf("merge keeps the person's name and takes the fresh price: %+v", merged[0])
	}
}
