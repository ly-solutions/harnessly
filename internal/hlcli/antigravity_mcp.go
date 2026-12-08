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
	mcpSessionID := ""
	for scanner.Scan() {
		line := scanner.Bytes()
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(line, &request) != nil {
			return errors.New("Antigravity MCP received malformed JSON-RPC")
		}
		payloads, nextSession, err := c.postAntigravityMCP(endpoint, mcpSessionID, line)
		if nextSession != "" {
			mcpSessionID = nextSession
		}
		if len(request.ID) == 0 {
			continue
		}
		if err != nil {
			if err := out.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32000, "message": "Harnessly MCP request failed"}}); err != nil {
				return err
			}
			continue
		}
		if len(payloads) == 0 {
			if err := out.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32000, "message": "Harnessly MCP returned empty response"}}); err != nil {
				return err
			}
			continue
		}
		for _, raw := range payloads {
			if !json.Valid(raw) {
				return errors.New("Harnessly MCP returned invalid JSON")
			}
			if _, err := c.env.Stdout.Write(append(bytes.TrimSpace(raw), '\n')); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

// postAntigravityMCP forwards one JSON-RPC message to a runtime MCP endpoint, handling both plain JSON
// (preview/mcp, mcp-hub, local stdio proxies) and Streamable HTTP SSE responses with Mcp-Session-Id (remote proxies).
func (c *cli) postAntigravityMCP(endpoint, mcpSessionID string, body []byte) ([][]byte, string, error) {
	base, token, err := c.endpoint()
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequest(http.MethodPost, base+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set(c.header(), token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if mcpSessionID != "" {
		req.Header.Set("Mcp-Session-Id", mcpSessionID)
	}
	res, err := c.env.Client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	nextSession := strings.TrimSpace(res.Header.Get("Mcp-Session-Id"))
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, nextSession, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, nextSession, apiError(res.StatusCode, raw)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nextSession, nil
	}
	ct := strings.ToLower(res.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "text/event-stream") {
		return parseMCPSSE(raw), nextSession, nil
	}
	return [][]byte{raw}, nextSession, nil
}

// parseMCPSSE extracts JSON payloads from text/event-stream data frames.
func parseMCPSSE(raw []byte) [][]byte {
	var out [][]byte
	var data []string
	flush := func() {
		if len(data) == 0 {
			return
		}
		joined := strings.TrimSpace(strings.Join(data, "\n"))
		data = data[:0]
		if joined != "" {
			out = append(out, []byte(joined))
		}
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 4096), 8<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "data:") {
			v := strings.TrimPrefix(line, "data:")
			v = strings.TrimPrefix(v, " ")
			data = append(data, v)
		}
	}
	flush()
	return out
}

type emptyReader struct{}

func (*emptyReader) Read([]byte) (int, error) { return 0, io.EOF }
