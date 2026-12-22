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

func TestInScript(t *testing.T) {
	long := strings.Repeat("Ab1_", 6)
	for _, text := range []string{"export TOKEN=" + "gh" + "p_" + long, `curl -H "Authorization: Bearer ` + "sk-" + long + `"`, "git clone https://bot:" + "gl" + "pat-" + long + "@git.example.com/a",
		"cat <<EOF\n-----BEGIN " + "RSA PRIVATE KEY-----\n"} {
		if sure, _ := InScript(text); !sure {
			t.Errorf("a key was not told: %d characters", len(text))
		}
	}
	for text, want := range map[string]bool{
		"echo ok; LANG=sk-SK ls task-runner-with-a-long-name disk-usage": false,
		"echo " + strings.Repeat("0a", 32) + "  file | sha256sum -c":     true,
	} {
		if sure, maybe := InScript(text); sure || maybe != want {
			t.Errorf("%q: %v %v", text, sure, maybe)
		}
	}
}
