package keyshape

import (
	"strings"
	"testing"
)

func TestLooks(t *testing.T) {
	for _, key := range []string{"sk-" + "abc", "xai-" + "1", "AI" + "zaX", "gh" + "p_x", "github" + "_pat_x", "gl" + "pat-x", strings.Repeat("a1", 16)} {
		if !Looks(key) || !InText("Authorization: Bearer "+key) {
			t.Errorf("a key was not told: %d characters", len(key))
		}
	}
	for _, name := range []string{"", "company-llm-key", "vault:shared/llm/gateway#key", "secrets.vault", "Company gateway"} {
		if Looks(name) || InText(name) {
			t.Errorf("%q is a name", name)
		}
	}
}
