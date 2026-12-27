package machine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPeers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("200.json", `{"name":"b","pid":200,"tmux":"/tmp/x,1,0:pt-ws-a-pane-b-tab-c9_x:0.0","updatedAt":5}`)
	write("100.json", `{"name":"a","pid":100,"sessionId":"s1","status":"busy"}`)
	write("300.json", `{"pid":300}`)
	write("notes.txt", `{"name":"n","pid":1}`)
	write("400.json", `broken`)
	peers := Peers(home)
	if len(peers) != 2 || peers[0].Name != "a" || peers[1].Name != "b" {
		t.Fatalf("%+v", peers)
	}
	if peers[0].SessionID == nil || *peers[0].SessionID != "s1" || peers[0].TabID != nil || peers[0].UpdatedAt != nil {
		t.Fatalf("first %+v", peers[0])
	}
	if peers[1].TabID == nil || *peers[1].TabID != "tab-c9_x" || *peers[1].UpdatedAt != 5 {
		t.Fatalf("second %+v", peers[1])
	}
	if got := Peers(t.TempDir()); got == nil || len(got) != 0 {
		t.Fatal("no sessions folder should list []")
	}
}
