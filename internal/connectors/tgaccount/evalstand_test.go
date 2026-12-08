package tgaccount

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// The eval stand's reads answer from its file, and only with the stand's variable set.
func TestEvalStandReadsTheScenarioChats(t *testing.T) {
	dir := t.TempDir()
	in := connectors.Instance{ID: "cx", Dir: dir}
	if _, ok, _ := evalStand(in, "chats", nil); ok {
		t.Fatal("answered without the stand")
	}
	t.Setenv(evalStandEnv, "1")
	if _, ok, _ := evalStand(in, "chats", nil); ok {
		t.Fatal("answered without the file")
	}
	raw := `{"chats":[{"id":"555","title":"Ира"}],"messages":{"555":[{"id":1,"from":"я","date":"d","text":"глянешь договор?"},{"id":2,"from":"Ира","date":"d","text":"да","replyTo":1}]},
		"contacts":[{"ID":"555","Name":"Ира","Username":"ira"}]}`
	if err := os.WriteFile(filepath.Join(dir, "eval-chats.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		tool string
		args map[string]string
		want string
	}{
		{"chats", nil, "tg:555\tИра"},
		{"messages", map[string]string{"chat": "tg:555"}, "[2] d Ира: да (reply to 1)"},
		{"messages", map[string]string{"chat": "Ира", "limit": "1"}, "[2]"},
		{"message", map[string]string{"chat": "555", "id": "1"}, "глянешь договор"},
		{"search", map[string]string{"q": "договор"}, "tg:555 [1]"},
		{"contacts", map[string]string{"q": "ира"}, "@ira"},
	} {
		out, ok, err := evalStand(in, c.tool, c.args)
		if !ok || err != nil || !strings.Contains(out.Data, c.want) {
			t.Fatalf("%s %v: %v %v %q", c.tool, c.args, ok, err, out.Data)
		}
	}
	if _, _, err := evalStand(in, "messages", map[string]string{"chat": "nope"}); err == nil {
		t.Fatal("unknown chat")
	}
}
