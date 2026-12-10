package agent

import "testing"

func TestAgyFailureCode(t *testing.T) {
	cases := map[string][2]any{
		"timeout":    {"", true},
		"rate_limit": {"RESOURCE_EXHAUSTED: quota exceeded", false},
		"no_login":   {"unauthenticated: login required", false},
		"agy_failed": {"unexpected error", false},
	}
	for want, in := range cases {
		if got := agyFailureCode(in[0].(string), in[1].(bool)); got != want {
			t.Errorf("%v: got %q want %q", in, got, want)
		}
	}
}
