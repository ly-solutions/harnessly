package agents

import "testing"

func TestASubscriptionsTokenIsToldFromAKeyOfTheAPI(t *testing.T) {
	for _, v := range []string{"sk-ant-" + "oat01-x", "  sk-ant-" + "oat01-x\n", "sk-ant-" + "ort01-x"} {
		if !ClaudeSubscriptionToken(v) {
			t.Errorf("%q is a subscription's token", v)
		}
	}
	for _, v := range []string{"", "sk-ant-" + "api03-x", "sk-" + "proj-x", "a key with sk-ant-" + "oat inside"} {
		if ClaudeSubscriptionToken(v) {
			t.Errorf("%q is no subscription's token", v)
		}
	}
}

func TestHoldsClaudeSubscriptionToken(t *testing.T) {
	token := "sk-ant-" + "oat01-abcdefgh"
	for _, v := range []string{token, "https://x.example.com/mcp?token=" + token, `{"t":"` + token + `"}`, "sk%2Dant%2D" + "ort01%2Dabcdefgh"} {
		if !HoldsClaudeSubscriptionToken(v) {
			t.Errorf("%q holds one", v)
		}
	}
	for _, v := range []string{"", "https://x.example.com/mcp?key=sk-ant-" + "api03-abcdefgh", "tokens begin with sk-ant-" + "oat01-…", "100%"} {
		if HoldsClaudeSubscriptionToken(v) {
			t.Errorf("%q holds none", v)
		}
	}
}
