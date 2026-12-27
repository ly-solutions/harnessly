package apps

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// CallTool runs one tool of an app's remote MCP server for a view (hl.tools.call): Streamable HTTP, one initialize and
// one tools/call per call, nothing kept between calls. The server is the package's own (.mcp.json, an https address);
// the call goes from the machine, so the address must be a public one, or the host one the deployment's admin listed
// as internal (DeployNetwork), which may also be plain http.
func CallTool(ctx context.Context, srv MCPServer, tool string, args map[string]any) (json.RawMessage, error) {
	if args == nil {
		args = map[string]any{}
	}
	return Request(ctx, srv, "tools/call", map[string]any{"name": tool, "arguments": args})
}

// RemoteTool is a tool of a remote MCP server as its tools/list gives it: the definition is kept as the server wrote it.
type RemoteTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
}

// maxRemoteTools caps what one server may offer through the host: a server that lists more is cut.
const maxRemoteTools = 200

// ListTools is the tools a remote MCP server offers (tools/list, its pages followed), under the same rules as CallTool.
func ListTools(ctx context.Context, srv MCPServer) ([]RemoteTool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := newMCPConn(srv)
	if err != nil {
		return nil, err
	}
	defer c.http.CloseIdleConnections()
	for attempt := 0; ; attempt++ {
		tools, err := c.list(ctx)
		if !c.expired || attempt != 0 || ctx.Err() != nil {
			return tools, err
		}
	}
}

// A cursor is scoped to the session that issued it. After expiry discard
// partial pages and start over from initialize, once for the whole list.
func (c *mcpConn) list(ctx context.Context) ([]RemoteTool, error) {
	if err := c.initialize(ctx); err != nil {
		return nil, err
	}
	var out []RemoteTool
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 10 && len(out) < maxRemoteTools; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.rpc(ctx, page+2, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var list struct {
			Tools      []RemoteTool `json:"tools"`
			NextCursor string       `json:"nextCursor"`
		}
		if json.Unmarshal(raw, &list) != nil || list.Tools == nil || seen[list.NextCursor] {
			return nil, &BridgeError{Code: CodeUpstreamError, Message: ToolError, Detail: "invalid tools/list page or repeated cursor"}
		}
		out = append(out, list.Tools...)
		if list.NextCursor == "" {
			break
		}
		seen[list.NextCursor] = true
		cursor = list.NextCursor
	}
	if len(out) > maxRemoteTools {
		out = out[:maxRemoteTools]
	}
	return out, nil
}

// Request sends one request to an app's remote MCP server after its initialize: a new session each time.
func Request(ctx context.Context, srv MCPServer, method string, params map[string]any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := newMCPConn(srv)
	if err != nil {
		return nil, err
	}
	defer c.http.CloseIdleConnections()
	if err := c.initialize(ctx); err != nil {
		return nil, err
	}
	return c.rpc(ctx, 2, method, params)
}

func newMCPConn(srv MCPServer) (*mcpConn, error) {
	u, err := url.Parse(srv.URL)
	if err != nil || u.Hostname() == "" {
		return nil, &BridgeError{Code: CodeHostNotAllowed, Message: ToolRefused, Detail: "the MCP server has no address"}
	}
	network := currentNetwork()
	if srv.ClientCert != nil {
		network = network.WithClientCert(srv.ClientCert)
	}
	internal := network.IsInternal(u.Hostname())
	if u.Scheme != "https" && (u.Scheme != "http" || !internal) {
		return nil, &BridgeError{Code: CodeHostNotAllowed, Message: ToolRefused,
			Detail: "only a remote https MCP server, or an internal host the deployment lists, can be called from a view"}
	}
	return &mcpConn{url: srv.URL, headers: srv.Headers, credentialed: srv.Credentialed, http: &http.Client{
		Transport:     network.Transport(u.Hostname(), dialControl(u.Hostname(), internal)),
		CheckRedirect: noRedirects,
	}}, nil
}

func (c *mcpConn) initialize(ctx context.Context) error {
	c.session, c.protocol, c.expired = "", "", false
	raw, err := c.rpc(ctx, 1, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "harnessly", "version": "1"},
	})
	if err != nil {
		return err
	}
	var init struct{ ProtocolVersion string }
	if json.Unmarshal(raw, &init) != nil {
		return &BridgeError{Code: CodeUpstreamError, Message: ToolError, Detail: "invalid initialize result"}
	}
	c.protocol = init.ProtocolVersion
	_, err = c.rpc(ctx, 0, "notifications/initialized", map[string]any{})
	return err
}

// noRedirects: an answer that redirects is the answer (and an error): the call never goes where the server points it.
func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type mcpConn struct {
	url     string
	headers map[string]string
	// credentialed: the host filled a credential into the headers (MCPServer.Credentialed).
	credentialed bool
	session      string
	protocol     string
	expired      bool
	http         *http.Client
}

// What a view is told of a failed tool call: one of these words. The remote's own error text and the transport's are
// logged (BridgeError.Detail), never sent to the page.
const (
	ToolUnreachable = "unreachable"
	ToolTimeout     = "timeout"
	ToolRefused     = "refused"
	ToolError       = "tool-error"
)

// transportFailure maps a failed request to a short word.
func transportFailure(ctx context.Context, err error) *BridgeError {
	var be *BridgeError
	switch {
	case errors.As(err, &be):
		return &BridgeError{Code: be.Code, Message: ToolRefused, Detail: err.Error(), Hint: be.Hint}
	case untrustedTLS(err):
		return &BridgeError{Code: CodeTLSUntrusted, Message: ToolUnreachable, Detail: err.Error()}
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return &BridgeError{Code: CodeHostUnavailable, Message: ToolTimeout, Detail: err.Error()}
	}
	return &BridgeError{Code: CodeHostUnavailable, Message: ToolUnreachable, Detail: err.Error()}
}

// untrustedTLS says whether a request failed on the server's certificate: a chain the machine's roots do not end, a name
// it is not for, or one out of date.
func untrustedTLS(err error) bool {
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verify *tls.CertificateVerificationError
	return errors.As(err, &unknown) || errors.As(err, &host) || errors.As(err, &invalid) || errors.As(err, &verify)
}

// reserved are the ranges that are no public host though some are "global unicast" to the standard library: the
// local-network, shared, benchmarking, documentation and transition (NAT64, 6to4, Teredo) ranges. The allow rule is
// IsGlobalUnicast; these are cut out of it. An IPv4 address inside 6to4 (2002::/16), NAT64 (64:ff9b::/96) or Teredo
// (2001::/32) is blocked with its whole range, whatever it embeds.
var reserved = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2001:db8::/32", "2002::/16",
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// publicAddress says whether a host may be dialed: a global unicast address, not private, and in none of the reserved
// ranges. An IPv4-mapped IPv6 address is judged as the IPv4 address it holds.
func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

const maxMCPAnswer = 4 << 20

// rpc sends one message; id 0 is a notification, which has no answer to read.
func (c *mcpConn) rpc(ctx context.Context, id int, method string, params any) (json.RawMessage, error) {
	msg := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if id != 0 {
		msg["id"] = id
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return nil, &BridgeError{Code: CodeHostNotAllowed, Message: ToolRefused, Detail: "invalid MCP parameters"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range c.headers {
		// A header with a placeholder (a secret the install keeps) is not filled here: the host does not hand secrets
		// to a view's call yet.
		if !strings.Contains(v, "${") {
			req.Header.Set(k, v)
		}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Del("Mcp-Session-Id")
	req.Header.Del("MCP-Protocol-Version")
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	if c.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", c.protocol)
	}
	if method == "tools/call" {
		req.GetBody = nil
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, transportFailure(ctx, err)
	}
	defer resp.Body.Close()
	c.expired = c.session != "" && resp.StatusCode == http.StatusNotFound
	if method == "initialize" && resp.StatusCode < 300 {
		c.session = resp.Header.Get("Mcp-Session-Id")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, authRefusal(resp, c.signedIn())
	}
	if resp.StatusCode >= 300 {
		hint := "Verify the outcome before repeating a write."
		switch {
		case c.expired:
			hint = "MCP session expired. Refresh the tool list and verify the outcome before repeating a write."
		case resp.StatusCode == http.StatusTooManyRequests:
			hint = "Wait before retrying."
		case resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout:
			hint = "Check that the server supports this method and that the request arguments match its schema."
		}
		status := fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
		return nil, &BridgeError{Code: CodeUpstreamError, Message: ToolUnreachable, Detail: status, Hint: status + ". " + hint}
	}
	if id == 0 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxMCPAnswer))
		return nil, nil
	}
	raw, err := readAnswer(resp, id)
	if err != nil {
		return nil, err
	}
	var rpc struct {
		ID     int
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &rpc) != nil || rpc.ID != id || (rpc.Error == nil && (len(rpc.Result) == 0 || string(rpc.Result) == "null")) {
		return nil, &BridgeError{Code: CodeUpstreamError, Message: ToolUnreachable, Detail: "the MCP server answered with something else than JSON-RPC"}
	}
	if rpc.Error != nil {
		hint := "Verify the outcome before repeating a write."
		if rpc.Error.Code == -32601 || rpc.Error.Code == -32602 {
			hint = "Refresh the app's tool list and check the tool name and arguments."
		}
		return nil, &BridgeError{Code: CodeUpstreamError, Message: ToolError, Hint: fmt.Sprintf("JSON-RPC error %d. %s", rpc.Error.Code, hint), Detail: rpc.Error.Message}
	}
	return rpc.Result, nil
}

// signedIn says whether the call carries a credential: an Authorization header, or a header the host filled (an API key
// header has no fixed name).
func (c *mcpConn) signedIn() bool {
	if c.credentialed {
		return true
	}
	for k := range c.headers {
		if strings.EqualFold(k, "Authorization") {
			return true
		}
	}
	return false
}

// What a view is told of a refused sign-in. The server's own words stay in the log.
const (
	AuthRequiredMessage   = "the server wants a sign-in: sign in, then repeat the call"
	AuthExpiredMessage    = "the server no longer takes the sign-in: sign in again, then repeat the call"
	AuthDeniedMessage     = "the server refuses this to the signed-in person: ask its admin for access"
	IdPUnreachableMessage = "the sign-in service did not answer: try again later"
)

// authRefusal maps a 401 or a 403 of an MCP server to the code of a refused sign-in. A 401 to a call that carried a
// credential is an expired one; to a call without, a missing one. A 403, or a 401 that says insufficient_scope
// (RFC 6750), is a refusal no new sign-in mends.
func authRefusal(resp *http.Response, signedIn bool) *BridgeError {
	detail := fmt.Sprintf("the MCP server answered %d", resp.StatusCode)
	if wa := resp.Header.Get("WWW-Authenticate"); wa != "" {
		detail += " (WWW-Authenticate: " + clipHookText(wa, 300) + ")"
	}
	wa := strings.ToLower(resp.Header.Get("WWW-Authenticate"))
	switch {
	case resp.StatusCode == http.StatusForbidden || strings.Contains(wa, "insufficient_scope"):
		return &BridgeError{Code: CodeAuthDenied, Message: AuthDeniedMessage, Detail: detail}
	case signedIn:
		return &BridgeError{Code: CodeAuthExpired, Message: AuthExpiredMessage, Detail: detail}
	}
	return &BridgeError{Code: CodeAuthRequired, Message: AuthRequiredMessage, Detail: detail}
}

// readAnswer is the JSON-RPC message with the id: the body itself, or the matching event of an event stream.
func readAnswer(resp *http.Response, id int) ([]byte, error) {
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return io.ReadAll(io.LimitReader(resp.Body, maxMCPAnswer))
	}
	sc := bufio.NewScanner(io.LimitReader(resp.Body, maxMCPAnswer))
	sc.Buffer(make([]byte, 0, 64<<10), maxMCPAnswer)
	var data []string
	match := func() []byte {
		if len(data) == 0 {
			return nil
		}
		raw := []byte(strings.Join(data, "\n"))
		data = nil
		var probe struct{ ID int }
		if json.Unmarshal(raw, &probe) == nil && probe.ID == id {
			return raw
		}
		return nil
	}
	for sc.Scan() {
		if sc.Text() == "" {
			if raw := match(); raw != nil {
				return raw, nil
			}
		} else if line, ok := strings.CutPrefix(sc.Text(), "data:"); ok {
			data = append(data, strings.TrimPrefix(line, " "))
		}
	}
	if sc.Err() == nil {
		if raw := match(); raw != nil {
			return raw, nil
		}
	}
	return nil, &BridgeError{Code: CodeHostUnavailable, Message: ToolUnreachable, Detail: "the MCP server sent no answer"}
}

// mcpHost is the host name of an address; "" when it has none.
func mcpHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
