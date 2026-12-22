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

// A key is told inside a longer word too: in an address, after the name of a header, percent-encoded.
func TestInTextInsideAWord(t *testing.T) {
	vendor, plain := "sk-"+"ant-api03-"+strings.Repeat("Ab1_", 20), strings.Repeat("a1", 16)
	for _, text := range []string{"http://127.0.0.1:18952/" + vendor + "/v1", "docs: https://wiki.example.com/?t=" + vendor,
		"https://wiki.example.com/?next=%2Fa%3Ft%3D" + vendor, "x-api-key:" + vendor, "x-api-key:" + plain, "https://wiki.example.com/?t=" + plain + "&a=1",
		"https://user:" + "password@proxy", "https://user:" + "p%40ss@proxy:3128/a", "https://" + plain + "@errors.example.com/1", `{"token":"` + plain + `"}`} {
		if !InText(text) {
			t.Errorf("a key was not told in %q", strings.NewReplacer(vendor, "<vendor>", plain, "<plain>").Replace(text))
		}
	}
	for _, text := range []string{"https://gateway.ai.example.com/v1/" + strings.Repeat("0a", 16) + "/main/anthropic", "http://127.0.0.1:18952/v1",
		"https://llm.example.com/v1?api-version=2026-10-01", "https://wiki.example.com/a:b@c", "https://registry.example.com/@scope/task-runner-with-a-long-name",
		"x-team:platform", "mail help@example.com: we answer", "100% of the models"} {
		if InText(text) {
			t.Errorf("%q holds no key", text)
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
