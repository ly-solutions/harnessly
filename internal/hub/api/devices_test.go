package api_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/hub/devices"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// shell is a desktop shell of the test: it links to the hub with its key and answers the hub's calls.
type shell struct {
	t           *testing.T
	s           *hubtest.Stack
	id          string
	priv        ed25519.PrivateKey
	pub         ed25519.PublicKey
	mcp         bool
	askBrowser  bool
	openBrowser bool
	pending     *hubproto.DevicePermissionRequest

	mu     sync.Mutex
	grants hubproto.DeviceGrants
	calls  []map[string]json.RawMessage
	conn   *websocket.Conn
	closed chan websocket.StatusCode
}

func newShell(t *testing.T, s *hubtest.Stack) *shell {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	return &shell{t: t, s: s, priv: priv, pub: pub, closed: make(chan websocket.StatusCode, 1)}
}

func (sh *shell) pair(p *hubtest.Person) hubtest.Resp {
	r := p.Do("POST", "/api/me/devices", devices.PairRequest{Name: "Mac of the test", OS: "macos", Arch: "arm64",
		PublicKey: base64.StdEncoding.EncodeToString(sh.pub)})
	if r.Code == http.StatusCreated {
		var v devices.View
		r.JSON(&v)
		sh.id = v.ID
	}
	return r
}

func (sh *shell) dial() int {
	sh.t.Helper()
	host, _ := hubproto.DialHost(sh.s.Cfg.PublicURL)
	auth, err := hubproto.SignDeviceDial(sh.priv, sh.id, sh.s.Clock.Now(), host)
	if err != nil {
		sh.t.Fatal(err)
	}
	hd := http.Header{}
	hd.Set("Authorization", auth)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(sh.s.URL, "http")+hubproto.DeviceDialPath,
		&websocket.DialOptions{HTTPHeader: hd, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		if res == nil {
			sh.t.Fatalf("dial: %v", err)
		}
		return res.StatusCode
	}
	sh.mu.Lock()
	sh.conn = conn
	g := sh.grants
	sh.mu.Unlock()
	sh.emit(map[string]any{"event": hubproto.EventDeviceHello, "shellVersion": "0.0.1-test", "os": "macos", "arch": "arm64", "grants": g, "mcp": sh.mcp})
	go sh.run(conn)
	return http.StatusSwitchingProtocols
}

func (sh *shell) emit(v any) {
	b, _ := json.Marshal(v)
	sh.mu.Lock()
	c := sh.conn
	sh.mu.Unlock()
	_ = c.Write(context.Background(), websocket.MessageText, b)
}

func (sh *shell) run(conn *websocket.Conn) {
	for {
		_, data, err := conn.Read(context.Background())
		if err != nil {
			sh.closed <- websocket.CloseStatus(err)
			return
		}
		var req map[string]json.RawMessage
		if json.Unmarshal(data, &req) != nil || req["op"] == nil {
			continue
		}
		var op string
		_ = json.Unmarshal(req["op"], &op)
		sh.mu.Lock()
		sh.calls = append(sh.calls, req)
		frame := map[string]any{"id": req["id"], "ok": true}
		switch op {
		case hubproto.OpDeviceRevoke:
			var rv hubproto.DeviceRevoke
			_ = json.Unmarshal(data, &rv)
			sh.grants = sh.grants.Without(rv.Grants)
			frame["result"] = hubproto.DeviceGrantsEvent{Grants: sh.grants}
		case hubproto.OpDeviceMCP:
			var request hubproto.DeviceMCP
			_ = json.Unmarshal(data, &request)
			var result any
			var refusal *hubproto.DeviceMCPError
			switch request.Message.Method {
			case "initialize":
				result = map[string]any{"protocolVersion": hubproto.DeviceMCPVersion, "capabilities": map[string]any{
					"tools": map[string]bool{"listChanged": true},
				}}
			case "tools/list":
				list := []map[string]string{{"name": "unknown_test_tool"}}
				if sh.grants.Browser {
					list = append(list, map[string]string{"name": "chrome_click"})
				}
				if sh.openBrowser {
					list = append(list, map[string]string{"name": "chrome_open"})
				}
				result = map[string]any{"tools": list}
				if sh.askBrowser {
					if !sh.grants.Browser {
						list = append(list, map[string]string{"name": "chrome_click"})
					}
					result = map[string]any{"tools": list, "_meta": map[string]any{"harnessly/permissionPrompts": []string{"browser"}}}
				}
			case "tools/call":
				if sh.askBrowser && !sh.grants.Browser {
					var params struct {
						Message struct{ Params hubproto.DeviceMCPCall }
					}
					_ = json.Unmarshal(data, &params)
					call := params.Message.Params
					sh.pending = &hubproto.DevicePermissionRequest{
						RequestID:   "12345678-0000-0000-0000-000000000001",
						WorkspaceID: "12345678-0000-0000-0000-000000000002",
						Kind:        "browser", Tool: call.Name, Target: "Browser pane", Reason: "Click a browser control",
						Agent: hubproto.DevicePermissionAgent{MachineID: call.Meta.MachineID, ConversationID: call.Meta.Conversation},
					}
					refusal = &hubproto.DeviceMCPError{Code: -32001, Message: "Approve on the Mac",
						Data: &hubproto.DeviceMCPErrorData{Code: hubproto.DeviceNeedsPermission, PermissionRequest: sh.pending}}
				} else {
					result = map[string]any{"content": []map[string]string{{"type": "text", "text": "clicked"}}}
				}
			case "harnessly/access/list":
				requests := []hubproto.DevicePermissionRequest{}
				if sh.pending != nil {
					requests = append(requests, *sh.pending)
				}
				result = map[string]any{"requests": requests}
			case "harnessly/access/decide":
				var params struct {
					Message struct {
						Params struct{ RequestID, Decision string }
					}
				}
				_ = json.Unmarshal(data, &params)
				if sh.pending == nil || params.Message.Params.RequestID != sh.pending.RequestID {
					refusal = &hubproto.DeviceMCPError{Code: -32001, Message: "No request",
						Data: &hubproto.DeviceMCPErrorData{Code: hubproto.DeviceTargetClosed}}
				} else {
					sh.pending = nil
					sh.grants.Browser = params.Message.Params.Decision == "allow"
					state := "denied"
					if sh.grants.Browser {
						state = "allowed"
					}
					result = map[string]any{"state": state}
				}
			}
			if request.Message.ID != "" {
				if refusal != nil {
					frame["result"] = map[string]any{"jsonrpc": "2.0", "id": request.Message.ID, "error": refusal}
				} else {
					frame["result"] = map[string]any{"jsonrpc": "2.0", "id": request.Message.ID, "result": result}
				}
			}
		case hubproto.OpDeviceCall:
			var c hubproto.DeviceCall
			_ = json.Unmarshal(data, &c)
			if !sh.grants.Has(hubproto.DeviceTools[c.Tool]) {
				frame["ok"], frame["error"] = false, "policy_denied: not allowed on this Mac"
			} else {
				frame["result"] = map[string]any{"tool": c.Tool, "by": c.By, "params": c.Params}
			}
		default:
			frame["ok"], frame["error"] = false, "unsupported: "+op
		}
		sh.mu.Unlock()
		b, _ := json.Marshal(frame)
		_ = conn.Write(context.Background(), websocket.MessageText, b)
	}
}

func devicesPost(s *hubtest.Stack, m *hubtest.Agent, path string, body any) hubtest.Resp {
	host, _ := hubproto.DialHost(s.Cfg.PublicURL)
	auth, _ := hubproto.SignDevices(m.Priv, m.MachineID, s.Clock.Now(), host)
	return s.Browser().Do("POST", path, body, "Authorization", auth)
}

func switchOn(t *testing.T, s *hubtest.Stack, email string) {
	t.Helper()
	if err := s.DB.S().SetSwitch(context.Background(), store.Switch{Feature: devices.Switch, Person: email,
		Machine: store.Wildcard, Enabled: true, UpdatedAt: s.Clock.Now()}); err != nil {
		t.Fatal(err)
	}
}

// Off by default: without the rollout switch the settings, the agent's calls and the shell's dial all answer 404.
func TestDevicesAreDarkWithoutTheSwitch(t *testing.T) {
	s := hubtest.New(t)
	p := s.SignIn("owner@example.com")
	space, _ := p.NewSpace("Acme")
	m := p.Machine(space, nil)
	if r := p.Do("GET", "/api/me/devices", nil); r.Code != http.StatusNotFound {
		t.Fatalf("list without the switch: %s", r)
	}
	if r := newShell(t, s).pair(p); r.Code != http.StatusNotFound {
		t.Fatalf("pair without the switch: %s", r)
	}
	if r := devicesPost(s, m, hubproto.DevicesListPath, hubproto.DevicesList{}); r.Code != http.StatusNotFound {
		t.Fatalf("agent list without the switch: %s", r)
	}
}

// The whole path: the person pairs the shell, the shell links and says what it allows, the agent of the person's
// machine lists the device and takes a screenshot; a tool without the right is refused by the hub; the person takes
// a right away in the settings and the shell hears it; revoking the device ends its link and its dial.
func TestDeviceToolsWithTheWindowClosed(t *testing.T) {
	s := hubtest.New(t)
	p := s.SignIn("owner@example.com")
	other := s.SignIn("other@example.com")
	switchOn(t, s, "owner@example.com")
	switchOn(t, s, "other@example.com")
	space, _ := p.NewSpace("Acme")
	m := p.Machine(space, nil)
	otherSpace, _ := other.NewSpace("Other")
	om := other.Machine(otherSpace, nil)

	sh := newShell(t, s)
	sh.grants = hubproto.DeviceGrants{Screen: true, Browser: true, Files: []string{"/Users/test/Documents", "relative/ignored"}}
	if r := sh.pair(p); r.Code != http.StatusCreated || !strings.HasPrefix(sh.id, hubproto.DeviceIDPrefix) {
		t.Fatalf("pair: %s", r)
	}
	if r := sh.pair(p); r.Code != http.StatusConflict {
		t.Fatalf("the same key paired twice: %s", r)
	}
	if code := sh.dial(); code != http.StatusSwitchingProtocols {
		t.Fatalf("dial: %d", code)
	}
	var list hubproto.DevicesAnswer
	s.Eventually("the device online with its rights", func() bool {
		r := devicesPost(s, m, hubproto.DevicesListPath, hubproto.DevicesList{})
		list = hubproto.DevicesAnswer{}
		r.JSON(&list)
		return r.Code == http.StatusOK && len(list.Devices) == 1 && list.Devices[0].Online && list.Devices[0].Grants.Screen
	})
	if got := list.Devices[0].Grants.Files; len(got) != 1 || got[0] != "/Users/test/Documents" {
		t.Fatalf("folders: %v", got)
	}
	// Another person's machine sees none of the owner's devices.
	if r := devicesPost(s, om, hubproto.DevicesListPath, hubproto.DevicesList{}); !strings.Contains(string(r.Body), `"devices":[]`) {
		t.Fatalf("another person's machine: %s", r)
	}
	if r := devicesPost(s, om, hubproto.DevicesCallPath, hubproto.DevicesCall{Device: sh.id, Tool: "screenshot"}); r.Code != http.StatusNotFound {
		t.Fatalf("another person's machine called the device: %s", r)
	}

	r := devicesPost(s, m, hubproto.DevicesCallPath, hubproto.DevicesCall{Device: "mac of the test", Tool: "screenshot"})
	if r.Code != http.StatusOK || !strings.Contains(string(r.Body), `"tool":"screenshot"`) {
		t.Fatalf("screenshot: %s", r)
	}
	if r := devicesPost(s, m, hubproto.DevicesCallPath, hubproto.DevicesCall{Device: sh.id, Tool: "clipboard.read"}); r.Code != http.StatusForbidden || !strings.Contains(string(r.Body), "grant_missing") {
		t.Fatalf("a tool without the right: %s", r)
	}
	if r := devicesPost(s, m, hubproto.DevicesCallPath, hubproto.DevicesCall{Device: sh.id, Tool: "shell.exec"}); r.Code != http.StatusBadRequest {
		t.Fatalf("an unknown tool: %s", r)
	}

	// The person takes the screen away in the settings: the shell is told at once and the hub refuses the screenshot.
	if r := p.Do("PATCH", "/api/me/devices/"+sh.id, devices.ChangeRequest{Revoke: []string{"screen"}}); r.Code != http.StatusOK || strings.Contains(string(r.Body), `"screen"`) {
		t.Fatalf("revoke the screen: %s", r)
	}
	sh.mu.Lock()
	screen := sh.grants.Screen
	sh.mu.Unlock()
	if screen {
		t.Fatal("the shell kept the screen")
	}
	if r := devicesPost(s, m, hubproto.DevicesCallPath, hubproto.DevicesCall{Device: sh.id, Tool: "screenshot"}); r.Code != http.StatusForbidden {
		t.Fatalf("screenshot after the revoke: %s", r)
	}
	// Another person cannot touch the device.
	if r := other.Do("DELETE", "/api/me/devices/"+sh.id, nil); r.Code != http.StatusNotFound {
		t.Fatalf("another person revoked the device: %s", r)
	}

	if r := p.Do("DELETE", "/api/me/devices/"+sh.id, nil); r.Code != http.StatusNoContent {
		t.Fatalf("revoke the device: %s", r)
	}
	select {
	case code := <-sh.closed:
		if code != websocket.StatusCode(hubproto.CloseRevoked) {
			t.Fatalf("close code %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the link of a revoked device stayed open")
	}
	if code := sh.dial(); code == http.StatusSwitchingProtocols {
		t.Fatal("a revoked device linked again")
	}
	if r := p.Do("GET", "/api/me/devices", nil); !strings.Contains(string(r.Body), `"devices":[]`) {
		t.Fatalf("the revoked device is still listed: %s", r)
	}
}

// A right taken away while the shell is off is pending until it links: then the hub tells it, and the right is gone.
func TestDeviceRevokeDeliveredOnTheNextLink(t *testing.T) {
	s := hubtest.New(t)
	p := s.SignIn("owner@example.com")
	switchOn(t, s, "owner@example.com")
	space, _ := p.NewSpace("Acme")
	m := p.Machine(space, nil)
	sh := newShell(t, s)
	sh.grants = hubproto.DeviceGrants{Screen: true, Clipboard: true}
	if r := sh.pair(p); r.Code != http.StatusCreated {
		t.Fatalf("pair: %s", r)
	}
	if r := p.Do("PATCH", "/api/me/devices/"+sh.id, devices.ChangeRequest{Revoke: []string{"clipboard"}}); r.Code != http.StatusOK || !strings.Contains(string(r.Body), `"pending":["clipboard"]`) {
		t.Fatalf("revoke while offline: %s", r)
	}
	if code := sh.dial(); code != http.StatusSwitchingProtocols {
		t.Fatalf("dial: %d", code)
	}
	s.Eventually("the shell told of the revoke", func() bool {
		sh.mu.Lock()
		defer sh.mu.Unlock()
		return !sh.grants.Clipboard
	})
	s.Eventually("nothing pending and the screen kept", func() bool {
		r := p.Do("GET", "/api/me/devices", nil)
		return !strings.Contains(string(r.Body), `"pending"`) && strings.Contains(string(r.Body), `"rights":["screen"]`)
	})
	if r := devicesPost(s, m, hubproto.DevicesCallPath, hubproto.DevicesCall{Tool: "clipboard.read"}); r.Code != http.StatusForbidden {
		t.Fatalf("clipboard after the revoke: %s", r)
	}
}

func TestDeviceMCPNegotiatesToolsAndRevocation(t *testing.T) {
	s := hubtest.New(t)
	p := s.SignIn("owner@example.com")
	switchOn(t, s, "owner@example.com")
	space, _ := p.NewSpace("Acme")
	m := p.Machine(space, nil)
	sh := newShell(t, s)
	sh.mcp = true
	sh.grants.Browser = true
	if r := sh.pair(p); r.Code != http.StatusCreated {
		t.Fatalf("pair: %s", r)
	}
	if code := sh.dial(); code != http.StatusSwitchingProtocols {
		t.Fatalf("dial: %d", code)
	}
	t.Cleanup(func() { _ = sh.conn.CloseNow() })
	s.Eventually("browser capability after initialize and list", func() bool {
		r := devicesPost(s, m, hubproto.DevicesListPath, hubproto.DevicesList{})
		return r.Code == http.StatusOK && strings.Contains(string(r.Body), `"tools":["chrome_click"]`)
	})
	deadline := s.Clock.Now().Add(20 * time.Second).UnixMilli()
	call := hubproto.DevicesCall{
		Device: sh.id, Tool: "chrome_click", Params: json.RawMessage(`{"element":"e1"}`),
		Conversation: "browser-chat", DeadlineUnixMS: deadline, IdempotencyKey: fmt.Sprintf("%d:click-1", deadline),
	}
	if r := devicesPost(s, m, hubproto.DevicesCallPath, call); r.Code != http.StatusOK || !strings.Contains(string(r.Body), "clicked") {
		t.Fatalf("browser tool: %s", r)
	}
	sh.mu.Lock()
	last := sh.calls[len(sh.calls)-1]["message"]
	sh.mu.Unlock()
	var request struct {
		Params hubproto.DeviceMCPCall `json:"params"`
	}
	if err := json.Unmarshal(last, &request); err != nil || request.Params.Name != call.Tool ||
		request.Params.Meta.IdempotencyKey != call.IdempotencyKey || request.Params.Meta.Conversation != call.Conversation ||
		request.Params.Meta.DeadlineUnixMS != call.DeadlineUnixMS {
		t.Fatalf("call envelope: %s, %v", last, err)
	}
	if r := p.Do("PATCH", "/api/me/devices/"+sh.id, devices.ChangeRequest{Revoke: []string{"browser"}}); r.Code != http.StatusOK {
		t.Fatalf("revoke: %s", r)
	}
	sh.emit(map[string]any{"event": hubproto.EventDeviceMCP, "message": hubproto.DeviceMCPMessage{
		JSONRPC: "2.0", Method: hubproto.DeviceMCPToolsChanged,
	}})
	s.Eventually("revocation refreshes the catalog", func() bool {
		d, err := s.DB.S().DeviceByID(context.Background(), sh.id)
		return err == nil && d.MCPTools == "[]"
	})
	if r := devicesPost(s, m, hubproto.DevicesCallPath, call); r.Code != http.StatusForbidden ||
		!strings.Contains(string(r.Body), hubproto.DeviceNeedsPermission) {
		t.Fatalf("browser tool after revoke: %s", r)
	}
}

func TestDevicePairingRetryCannotClaimAnotherPersonsDevice(t *testing.T) {
	s := hubtest.New(t)
	owner := s.SignIn("owner@example.com")
	other := s.SignIn("other@example.com")
	switchOn(t, s, "owner@example.com")
	switchOn(t, s, "other@example.com")
	sh := newShell(t, s)
	if r := sh.pair(owner); r.Code != http.StatusCreated {
		t.Fatalf("pair: %s", r)
	}
	request := devices.PairRequest{Name: "Mac of the test", OS: "macos", Arch: "arm64", PublicKey: base64.StdEncoding.EncodeToString(sh.pub)}
	r := owner.Do("POST", "/api/me/devices", request, "Idempotency-Key", "workspace-pair-test")
	if r.Code != http.StatusOK || !strings.Contains(string(r.Body), sh.id) {
		t.Fatalf("retry: %s", r)
	}
	if r := other.Do("POST", "/api/me/devices", request, "Idempotency-Key", "workspace-pair-test"); r.Code != http.StatusConflict ||
		strings.Contains(string(r.Body), sh.id) {
		t.Fatalf("another principal saw the device: %s", r)
	}
}

func TestDevicePermissionRequestFromMCPUsesOwnerDecision(t *testing.T) {
	s := hubtest.New(t)
	owner := s.SignIn("owner@example.com")
	other := s.SignIn("other@example.com")
	switchOn(t, s, "owner@example.com")
	switchOn(t, s, "other@example.com")
	space, _ := owner.NewSpace("Acme")
	m := owner.Machine(space, nil)
	sh := newShell(t, s)
	sh.mcp, sh.askBrowser = true, true
	if r := sh.pair(owner); r.Code != http.StatusCreated {
		t.Fatalf("pair: %s", r)
	}
	if code := sh.dial(); code != http.StatusSwitchingProtocols {
		t.Fatalf("dial: %d", code)
	}
	t.Cleanup(func() { _ = sh.conn.CloseNow() })
	s.Eventually("browser advertised in ask mode", func() bool {
		r := devicesPost(s, m, hubproto.DevicesListPath, hubproto.DevicesList{})
		return r.Code == http.StatusOK && strings.Contains(string(r.Body), `"tools":["chrome_click"]`)
	})
	deadline := s.Clock.Now().Add(20 * time.Second).UnixMilli()
	call := hubproto.DevicesCall{
		Device: sh.id, Tool: "chrome_click", Params: json.RawMessage(`{"element":"e1"}`),
		Conversation: "browser-chat", DeadlineUnixMS: deadline, IdempotencyKey: fmt.Sprintf("%d:initial", deadline),
	}
	blocked := devicesPost(s, m, hubproto.DevicesCallPath, call)
	var details struct {
		Details struct {
			PermissionRequest hubproto.DevicePermissionRequest
		}
	}
	if blocked.Code != http.StatusForbidden || json.Unmarshal(blocked.Body, &details) != nil ||
		details.Details.PermissionRequest.DeviceID != sh.id || details.Details.PermissionRequest.Agent.MachineID != m.MachineID {
		t.Fatalf("missing scoped permission request: %s", blocked)
	}
	id := details.Details.PermissionRequest.RequestID
	queue := "/api/me/devices/" + sh.id + "/permission-requests"
	if r := owner.Do("GET", queue, nil); r.Code != http.StatusOK || !strings.Contains(string(r.Body), id) {
		t.Fatalf("owner queue: %s", r)
	}
	if r := other.Do("POST", queue+"/"+id, map[string]string{"decision": "allow"}); r.Code != http.StatusNotFound {
		t.Fatalf("other person's decision: %s", r)
	}
	if r := owner.Do("POST", queue+"/"+id, map[string]string{"decision": "allow", "target": "/"}); r.Code != http.StatusBadRequest {
		t.Fatalf("a decision cannot set the target: %s", r)
	}
	if r := owner.Do("POST", queue+"/"+id, map[string]string{"decision": "allow"}); r.Code != http.StatusOK {
		t.Fatalf("owner decision: %s", r)
	}
	if r := owner.Do("POST", queue+"/"+id, map[string]string{"decision": "deny"}); r.Code != http.StatusNotFound {
		t.Fatalf("second decision: %s", r)
	}
	call.IdempotencyKey = fmt.Sprintf("%d:retry", deadline)
	if r := devicesPost(s, m, hubproto.DevicesCallPath, call); r.Code != http.StatusOK {
		t.Fatalf("new tool call after approval: %s", r)
	}
}

func TestDesktopOptInResumesMacBrowserWithANewCallKey(t *testing.T) {
	s := hubtest.New(t)
	owner := s.SignIn("owner@example.com")
	other := s.SignIn("other@example.com")
	switchOn(t, s, "owner@example.com")
	space, _ := owner.NewSpace("Acme")
	m := owner.Machine(space, nil)
	sh := newShell(t, s)
	sh.mcp, sh.grants.Browser, sh.openBrowser = true, true, true
	if r := sh.pair(owner); r.Code != http.StatusCreated {
		t.Fatalf("pair: %s", r)
	}
	if sh.dial() != http.StatusSwitchingProtocols {
		t.Fatal("paired Mac did not dial")
	}
	t.Cleanup(func() { _ = sh.conn.CloseNow() })
	s.Eventually("browser advertised by paired Mac", func() bool {
		r := devicesPost(s, m, hubproto.DevicesListPath, hubproto.DevicesList{})
		return r.Code == http.StatusOK && strings.Contains(string(r.Body), `"chrome_open"`)
	})
	if r := owner.Do("PUT", "/api/admin/switches", map[string]any{
		"feature": "hub-devices", "person": "owner@example.com", "enabled": false,
	}); r.Code != http.StatusNoContent {
		t.Fatalf("switch off: %s", r)
	}
	if err := sh.conn.CloseNow(); err != nil {
		t.Fatal(err)
	}
	s.Eventually("old tool link disconnected", func() bool {
		return s.Hub.DeviceRegistry.Get(sh.id) == nil
	})
	if code := sh.dial(); code != http.StatusNotFound {
		t.Fatalf("disabled Mac's tool link: %d", code)
	}
	deadline := s.Clock.Now().Add(20 * time.Second).UnixMilli()
	call := hubproto.DevicesCall{
		MacOnly: true, Tool: "chrome_open", Conversation: "chat-laptop",
		Params: json.RawMessage(`{"url":"https://example.com/"}`), DeadlineUnixMS: deadline,
		IdempotencyKey: fmt.Sprintf("%d:open-laptop", deadline),
	}
	listPath := "/api/me/desktop-requests?machineId=" + m.MachineID + "&conversationId=" + call.Conversation
	done := make(chan hubtest.Resp, 1)
	go func() { done <- devicesPost(s, m, hubproto.DevicesCallPath, call) }()
	var list struct{ Requests []hubproto.DesktopRequest }
	s.Eventually("enable request belongs to the chat", func() bool {
		r := owner.Do("GET", listPath, nil)
		if r.Code != http.StatusOK {
			return false
		}
		r.JSON(&list)
		return len(list.Requests) == 1
	})
	request := list.Requests[0]
	feedCtx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	host, _ := hubproto.DialHost(s.Cfg.PublicURL)
	signed, err := hubproto.SignDeviceDial(sh.priv, sh.id, s.Clock.Now(), host)
	if err != nil {
		t.Fatal(err)
	}
	feed, _, err := websocket.Dial(feedCtx, "ws"+strings.TrimPrefix(s.URL, "http")+hubproto.DeviceRequestsDialPath,
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{signed}}})
	if err != nil {
		t.Fatalf("signed requests link while device tools are off: %v", err)
	}
	defer func() { _ = feed.CloseNow() }()
	readFeed := func() hubproto.DeviceChatFeed {
		t.Helper()
		_, frame, err := feed.Read(feedCtx)
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			ID json.RawMessage `json:"id"`
			Op string          `json:"op"`
			hubproto.DeviceChatFeed
		}
		if err := json.Unmarshal(frame, &payload); err != nil || payload.Op != hubproto.OpDeviceChatFeed {
			t.Fatalf("unexpected requests frame: %s %v", frame, err)
		}
		reply, _ := json.Marshal(map[string]any{"id": payload.ID, "ok": true, "result": map[string]any{}})
		if err := feed.Write(feedCtx, websocket.MessageText, reply); err != nil {
			t.Fatal(err)
		}
		return payload.DeviceChatFeed
	}
	initial := readFeed()
	if len(initial.Chats) != 0 || initial.EnableToolLink || len(initial.DesktopRequests) != 1 ||
		initial.DesktopRequests[0].RequestID != request.RequestID || s.Hub.DeviceRegistry.Get(sh.id) != nil {
		t.Fatalf("requests link advertised more than the pending action: %+v", initial)
	}
	if request.Kind != hubproto.DesktopEnableDevices || request.Agent.MachineID != m.MachineID ||
		request.Agent.ConversationID != call.Conversation {
		t.Fatalf("request: %+v", request)
	}
	if r := other.Do("GET", listPath, nil); r.Code != http.StatusOK || string(r.Body) != "{\"requests\":[]}\n" {
		t.Fatalf("another user's requests: %s", r)
	}
	decisionPath := "/api/me/desktop-requests/" + request.RequestID
	if r := other.Do("POST", decisionPath, map[string]string{"decision": "allow"}); r.Code != http.StatusNotFound {
		t.Fatalf("another user approved the request: %s", r)
	}
	select {
	case r := <-done:
		t.Fatalf("call completed before approval: %s", r)
	default:
	}
	if r := owner.Do("POST", decisionPath, map[string]string{"decision": "allow"}); r.Code != http.StatusOK {
		t.Fatalf("approve: %s", r)
	}
	if next := readFeed(); !next.EnableToolLink || len(next.DesktopRequests) != 0 {
		t.Fatalf("requests link did not notify the client to resume its tool link: %+v", next)
	}
	if code := sh.dial(); code != http.StatusSwitchingProtocols {
		t.Fatalf("Mac did not reconnect after approval: %d", code)
	}
	select {
	case r := <-done:
		if r.Code != http.StatusOK {
			t.Fatalf("tool did not resume: %s", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tool call did not resume")
	}
	if r := devicesPost(s, m, hubproto.DevicesCallPath, call); r.Code != http.StatusOK {
		t.Fatalf("transport retry: %s", r)
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	var sent []hubproto.DeviceMCPCall
	for _, frame := range sh.calls {
		var mcp struct {
			Method string                 `json:"method"`
			Params hubproto.DeviceMCPCall `json:"params"`
		}
		if json.Unmarshal(frame["message"], &mcp) == nil && mcp.Method == "tools/call" {
			sent = append(sent, mcp.Params)
		}
	}
	if len(sent) != 2 || sent[0].Name != "chrome_open" || string(sent[0].Arguments) != string(call.Params) ||
		sent[0].Meta.IdempotencyKey == call.IdempotencyKey || sent[0].Meta.IdempotencyKey != sent[1].Meta.IdempotencyKey {
		t.Fatalf("unexpected downstream tool calls: %+v", sent)
	}
}

func TestDesktopMacMissingRequestsOpeningTheApp(t *testing.T) {
	s := hubtest.New(t)
	owner := s.SignIn("owner@example.com")
	switchOn(t, s, "owner@example.com")
	space, _ := owner.NewSpace("Acme")
	m := owner.Machine(space, nil)
	deadline := s.Clock.Now().Add(20 * time.Second).UnixMilli()
	response := devicesPost(s, m, hubproto.DevicesCallPath, hubproto.DevicesCall{
		MacOnly: true, Tool: "chrome_open", Conversation: "chat-no-mac", DeadlineUnixMS: deadline,
		IdempotencyKey: fmt.Sprintf("%d:no-mac", deadline),
	})
	if response.Code != http.StatusNotFound || response.Err() != "device_not_found" {
		t.Fatalf("missing Mac: %s", response)
	}
	var err struct {
		Details struct {
			Request hubproto.DesktopRequest `json:"desktopRequest"`
		}
	}
	response.JSON(&err)
	if err.Details.Request.Kind != hubproto.DesktopOpenMacApp {
		t.Fatalf("expected the app card: %s", response)
	}
	// The words tell the app from a computer connected with Harnessly Connect, with the card and without a chat for it.
	plain := devicesPost(s, m, hubproto.DevicesCallPath, hubproto.DevicesCall{Tool: "screenshot"})
	for _, r := range []hubtest.Resp{response, plain} {
		if r.Code != http.StatusNotFound || r.Err() != "device_not_found" || !strings.Contains(r.String(), "harnessly connect") ||
			!strings.Contains(r.String(), "Harnessly для Mac") {
			t.Fatalf("no next step in the refusal: %s", r)
		}
	}
}
