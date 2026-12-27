package hlcli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/appmcp"
)

// validAntigravityMCPPath restricts the stdio bridge to the runtime's own MCP endpoints:
// the host preview server, the connections hub (read-write or read-only), and the per-connection proxy.
func validAntigravityMCPPath(p string) bool {
	switch p {
	case "/api/cli/preview/mcp", "/api/cli/mcp-hub", "/api/cli/mcp-hub-ro":
		return true
	}
	id, ok := strings.CutPrefix(p, "/api/cli/mcp-proxy/")
	if !ok || id == "" || id == "." || id == ".." {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.') {
			return false
		}
	}
	return true
}

// antigravityMCP is a launch-bound stdio transport for the runtime's stateless HTTP
// MCP endpoints. Configuration contains only this command, never an HTTP bearer token.
func (c *cli) antigravityMCP(args []string) error {
	endpoint := "/api/cli/preview/mcp"
	for i := 0; i < len(args); i++ {
		name, value, inline := strings.Cut(args[i], "=")
		switch name {
		case "--path":
			if !inline {
				if i+1 >= len(args) {
					return usageErr("antigravity-mcp: --path needs a value")
				}
				i++
				value = args[i]
			}
			if !validAntigravityMCPPath(value) {
				return usageErr("antigravity-mcp: unsupported --path %q", value)
			}
			endpoint = value
		default:
			return usageErr("antigravity-mcp: unknown option %s", args[i])
		}
	}
	if c.env.Getenv("HARNESSLY_ANTIGRAVITY_CONVERSATION") == "" || c.env.Getenv("HARNESSLY_ANTIGRAVITY_GENERATION") == "" || c.session() == "" {
		return fail("Antigravity MCP requires a Harnessly-owned native launch")
	}
	getenv := c.env.Getenv
	c.env.Getenv = func(key string) string {
		if key == "HARNESSLY_CLI_TOKEN" {
			return ""
		}
		return getenv(key)
	}
	if c.env.Client == nil {
		c.env.Client = &http.Client{Timeout: 6 * time.Minute}
	}
	in := c.env.Stdin
	if in == nil {
		in = &emptyReader{}
	}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	out := json.NewEncoder(c.env.Stdout)
	bridge := antigravityBridge{cli: c, path: endpoint}
	for scanner.Scan() {
		line := scanner.Bytes()
		var request bridgeMessage
		if json.Unmarshal(line, &request) != nil {
			return errors.New("Antigravity MCP received malformed JSON-RPC")
		}
		payloads, err := bridge.exchange(request, line)
		if len(request.ID) == 0 {
			continue
		}
		if err != nil {
			// Never echo the upstream body, transport URL or credentials.
			message := "Harnessly MCP request failed"
			if errors.Is(err, errBridgeSession) {
				message = "MCP session expired. Refresh the tool list from its first page."
			}
			if request.Method == "tools/call" {
				message += " Check the outcome before repeating this tool call."
			}
			if err := out.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32000, "message": message}}); err != nil {
				return err
			}
			// A refused call or stale cursor cannot be replayed. A client
			// supporting list changes can now fetch the first page itself.
			if errors.Is(err, errBridgeSession) && bridge.listChanged && !bridge.notified {
				if err := out.Encode(map[string]string{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"}); err != nil {
					return err
				}
				bridge.notified = true
			}
			continue
		}
		for _, raw := range payloads {
			// Streamable HTTP can return formatted, multiline JSON. Stdio
			// requires exactly one complete message per line.
			if err := out.Encode(json.RawMessage(raw)); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

type bridgeMessage struct {
	JSONRPC string
	ID      json.RawMessage
	Method  string
	Result  json.RawMessage
	Error   json.RawMessage
	Params  json.RawMessage
}

type antigravityBridge struct {
	cli                   *cli
	path                  string
	session, protocol     string
	initialize            []byte
	expired               bool
	listChanged, notified bool
	needFirstToolPage     bool
}

var errBridgeSession = errors.New("MCP session expired")
var errBridgeReply = errors.New("invalid MCP response")

func (b *antigravityBridge) exchange(req bridgeMessage, line []byte) ([][]byte, error) {
	if req.Method == "initialize" {
		b.session, b.protocol, b.initialize, b.expired = "", "", nil, false
		b.listChanged, b.notified, b.needFirstToolPage = false, false, false
		return b.post(req, line)
	}
	var params struct{ Cursor string }
	switch req.Method {
	case "tools/list", "prompts/list", "resources/list", "resources/templates/list":
		_ = json.Unmarshal(req.Params, &params)
		// A later request can still be carrying an earlier session's
		// cursor. Do not initialize a new session just to send it there.
		if params.Cursor != "" && (b.expired || (req.Method == "tools/list" && b.needFirstToolPage)) {
			return nil, errBridgeSession
		}
	}
	reconnected := false
	for {
		if b.expired {
			reconnected = true
			if len(b.initialize) == 0 {
				return nil, errBridgeSession
			}
			var init bridgeMessage
			_ = json.Unmarshal(b.initialize, &init)
			b.session, b.protocol = "", ""
			if _, err := b.post(init, b.initialize); err != nil {
				return nil, err
			}
			if b.protocol == "" {
				return nil, errBridgeReply
			}
			const ready = "notifications/initialized"
			if _, err := b.post(bridgeMessage{Method: ready}, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); err != nil {
				return nil, err
			}
			b.expired = false
			if req.Method == ready {
				return nil, nil
			}
		}
		payloads, err := b.post(req, line)
		if !errors.Is(err, errBridgeSession) {
			return payloads, err
		}
		b.expired, b.needFirstToolPage = true, true
		b.session, b.protocol = "", ""
		// Replay at most one handshake and only discovery or ping. Page
		// cursors belong to the previous session. Never replay tools/call.
		if reconnected || params.Cursor != "" {
			return nil, err
		}
		switch req.Method {
		case "tools/list", "prompts/list", "resources/list", "resources/templates/list", "ping", "notifications/initialized":
		default:
			return nil, err
		}
	}
}

func (b *antigravityBridge) post(msg bridgeMessage, body []byte) ([][]byte, error) {
	c := b.cli
	base, token, err := c.endpoint()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, base+b.path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set(c.header(), token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if b.session != "" {
		req.Header.Set("Mcp-Session-Id", b.session)
	}
	if b.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", b.protocol)
	}
	client := *c.env.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req.GetBody = nil
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && b.session != "" {
		return nil, errBridgeSession
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, errBridgeReply
	}
	if len(msg.ID) == 0 {
		_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		return nil, err
	}
	var out [][]byte
	accept := func(raw []byte) (bool, error) {
		var reply bridgeMessage
		if json.Unmarshal(raw, &reply) != nil || reply.JSONRPC != "2.0" {
			return false, errBridgeReply
		}
		if reply.Method != "" {
			out = append(out, raw)
			return false, nil
		}
		if !appmcp.SameRequestID(reply.ID, msg.ID) {
			return false, nil
		}
		hasResult := len(reply.Result) > 0 && string(reply.Result) != "null"
		hasError := len(reply.Error) > 0 && string(reply.Error) != "null"
		if hasError == hasResult {
			return false, errBridgeReply
		}
		if msg.Method == "initialize" && hasResult {
			var init struct {
				ProtocolVersion string
				Capabilities    struct{ Tools struct{ ListChanged bool } }
			}
			if json.Unmarshal(reply.Result, &init) != nil {
				return false, errBridgeReply
			}
			b.protocol = init.ProtocolVersion
			b.session = strings.TrimSpace(res.Header.Get("Mcp-Session-Id"))
			if !b.expired {
				b.initialize = bytes.Clone(body)
				b.listChanged = init.Capabilities.Tools.ListChanged
			}
		}
		if msg.Method == "tools/list" && hasResult {
			b.notified, b.needFirstToolPage = false, false
		}
		out = append(out, raw)
		return true, nil
	}
	const limit = 8 << 20
	rd := io.LimitReader(res.Body, limit+1)
	if strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/event-stream") {
		if err := readBridgeSSE(rd, accept); err != nil {
			return nil, err
		}
	} else {
		raw, err := io.ReadAll(rd)
		if err != nil || len(raw) > limit {
			return nil, errBridgeReply
		}
		if ok, err := accept(raw); err != nil || !ok {
			return nil, errBridgeReply
		}
	}
	return out, nil
}

// Return on the matching response. A server may keep the stream open
// after it has sent the result, or send progress notifications first.
func readBridgeSSE(rd io.Reader, accept func([]byte) (bool, error)) error {
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 4096), 8<<20)
	var data []string
	for sc.Scan() {
		line := sc.Text()
		if line == "" && len(data) > 0 {
			done, err := accept([]byte(strings.Join(data, "\n")))
			if done || err != nil {
				return err
			}
			data = nil
		} else if value, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
	}
	if sc.Err() == nil && len(data) > 0 {
		if done, err := accept([]byte(strings.Join(data, "\n"))); done || err != nil {
			return err
		}
	}
	return errBridgeReply
}

type emptyReader struct{}

func (*emptyReader) Read([]byte) (int, error) { return 0, io.EOF }
