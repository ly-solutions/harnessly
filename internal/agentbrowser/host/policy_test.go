package host

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/cdp"
)

func TestAllowedNavigation(t *testing.T) {
	// Any port of the machine and any network: the deployment's network says what Chrome reaches.
	for _, ok := range []string{"https://example.org/", "http://localhost:5173/x", "about:blank",
		"http://localhost:8022", "http://127.0.0.1:5432", "http://[::1]:8080", "https://intranet.example",
		"http://10.0.0.1", "http://100.64.0.1", "http://169.254.169.254", "http://[fd00::1]"} {
		if !AllowedNavigation(ok) {
			t.Errorf("%s refused", ok)
		}
	}
	for _, bad := range []string{"file:///etc/passwd", "chrome://settings", "javascript:alert(1)",
		"data:text/html,<b>x</b>", "view-source:https://example.org", "about:config", "https://u:p@example.org",
		"chrome-extension://x/y", "blob:https://example.org/x", "ftp://example.org", "http://", ""} {
		if AllowedNavigation(bad) {
			t.Errorf("%s allowed", bad)
		}
	}
}

func TestRelayAnswersHelloAndRefusesDangerousPages(t *testing.T) {
	chromeSide, hostSide := net.Pipe()
	defer chromeSide.Close()
	stream := cdp.NewStream(hostSide)
	defer stream.Close()
	r := &relay{chrome: stream, build: "1.2.3"}
	go func() { _ = r.read(t.Context()) }()
	client, clientHost := net.Pipe()
	defer client.Close()
	r.replace(clientHost)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	peer := cdp.NewStream(client)
	ask := func(raw string) map[string]json.RawMessage {
		t.Helper()
		if err := peer.Write(ctx, []byte(raw)); err != nil {
			t.Fatal(err)
		}
		b, err := peer.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var msg map[string]json.RawMessage
		if err = json.Unmarshal(b, &msg); err != nil {
			t.Fatal(err)
		}
		return msg
	}
	if got := ask(`{"id":7,"method":"Host.hello"}`); string(got["id"]) != "7" || string(got["result"]) != `{"build":"1.2.3"}` {
		t.Fatalf("hello: %v", got)
	}
	for _, raw := range []string{
		`{"id":8,"method":"Page.navigate","sessionId":"s","params":{"url":"file:///etc/passwd"}}`,
		`{"id":9,"method":"Target.createTarget","params":{"url":"chrome://settings"}}`,
		`{"id":10,"method":"Page.navigate","sessionId":"s","params":{"url":"javascript:alert(1)"}}`,
		`{"id":11,"method":"Page.navigate","sessionId":"s","params":{"url":"data:text/html,x"}}`,
		// One parser reads URL, the other url.
		`{"id":13,"method":"Page.navigate","sessionId":"s","params":{"url":"file:///etc/passwd","URL":"https://example.org/"}}`,
		`{"id":14,"method":"Page.navigate","sessionId":"s","params":{"Url":"file:///etc/passwd"}}`,
		// Around the screening: a non-flat session, the page's own protocol, the download rule.
		`{"id":15,"method":"Target.sendMessageToTarget","params":{"message":"{\"id\":1,\"method\":\"Page.navigate\",\"params\":{\"url\":\"file:///\"}}"}}`,
		`{"id":16,"method":"Target.exposeDevToolsProtocol","params":{"targetId":"t"}}`,
		`{"id":17,"method":"Target.createBrowserContext","params":{"proxyServer":"direct://"}}`,
		`{"id":18,"method":"Browser.setDownloadBehavior","params":{"behavior":"allow","downloadPath":"/home"}}`,
	} {
		if got := ask(raw); got["error"] == nil || got["result"] != nil {
			t.Fatalf("%s passed: %v", raw, got)
		}
	}
	// Nothing of that reached Chrome: the first thing it reads is the next allowed command.
	if err := peer.Write(ctx, []byte(`{"id":12,"method":"Page.navigate","sessionId":"s","params":{"url":"file:///etc/passwd","url":"https://example.org/"}}`)); err != nil {
		t.Fatal(err)
	}
	b, err := cdp.NewStream(chromeSide).Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A key given twice reaches Chrome once, with the value that was checked: Go's map keeps the last one.
	if !strings.Contains(string(b), `"method":"Page.navigate"`) || strings.Count(string(b), `"url"`) != 1 ||
		strings.Contains(string(b), "file:") {
		t.Fatalf("chrome read %s", b)
	}
}
