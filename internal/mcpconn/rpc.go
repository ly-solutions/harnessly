package mcpconn

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/journal"
)

// protocolVersion is the MCP revision the runtime asks for.
const protocolVersion = "2025-06-18"

// maxBody caps what is read of one answer or one stream.
const maxBody = 8 << 20

// userAgent of every request the package sends.
const userAgent = "harnessly-mcp/1"

// Limits of tools/list paging.
const (
	maxToolPages = 50
	maxTools     = 2000
)

// statusError records an HTTP rejection before any JSON-RPC response was received.
type statusError struct {
	Status int
	Header http.Header
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s: status %d", Reason(e.Unwrap()), e.Status)
}

func (e *statusError) Unwrap() error {
	switch e.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrDenied
	case http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusNotAcceptable, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return ErrBadRequest
	}
	return ErrUnreachable
}

// errNotMCP marks an answer that is not MCP, so a probe tries the other transport.
var errNotMCP = errors.New("not an MCP server")

// notMCP: the server answered, but not with MCP.
func notMCP(why string) error { return fmt.Errorf("%w: %w (%s)", ErrUnreachable, errNotMCP, why) }

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// failure is the error for the caller; message is the server's own words without its keys. A wrong name or arguments is a
// known rejection, after any other code the operation may have been done.
func (e *rpcError) failure(message string) error {
	switch e.Code {
	case -32601, -32602:
		return fmt.Errorf("%w: JSON-RPC %d: %s. Check tool_schema and correct the tool name or arguments", ErrBadRequest, e.Code, oneLine(journal.Redact(message)))
	}
	return fmt.Errorf("%w: JSON-RPC error %d", ErrUnreachable, e.Code)
}

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// reply finds the answer to request id in one JSON-RPC payload (an object or a batch); ok is false when the payload
// is something else (a notification, a request of the server's).
func reply(raw []byte, id int, header http.Header) (json.RawMessage, bool, error) {
	raw = bytes.TrimSpace(raw)
	var msgs []rpcMsg
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &msgs); err != nil {
			return nil, false, notMCP("bad JSON-RPC batch")
		}
	} else {
		var m rpcMsg
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, false, notMCP("bad JSON-RPC message")
		}
		msgs = []rpcMsg{m}
	}
	want := strconv.Itoa(id)
	for _, m := range msgs {
		if m.Method != "" || string(bytes.TrimSpace(m.ID)) != want {
			continue
		}
		if m.Error != nil {
			return nil, true, m.Error.failure(redactHeaders(m.Error.Message, header))
		}
		if m.Result == nil {
			return nil, true, notMCP("reply without result")
		}
		return m.Result, true, nil
	}
	return nil, false, nil
}

func redactHeaders(message string, header http.Header) string {
	for _, values := range header {
		for _, value := range values {
			if value == "" {
				continue
			}
			message = strings.ReplaceAll(message, value, "…")
			if _, credential, ok := strings.Cut(value, " "); ok && credential != "" {
				message = strings.ReplaceAll(message, credential, "…")
			}
		}
	}
	return message
}

// readEvents reads a text/event-stream and calls fn for each event until fn says stop or the stream ends.
func readEvents(r io.Reader, fn func(event, data string) (stop bool, err error)) error {
	sc := bufio.NewScanner(io.LimitReader(r, maxBody))
	sc.Buffer(make([]byte, 0, 64<<10), maxBody)
	var event string
	var data []string
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if len(data) > 0 {
				stop, err := fn(event, strings.Join(data, "\n"))
				if err != nil || stop {
					return err
				}
			}
			event, data = "", nil
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event = value
		case "data":
			data = append(data, value)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if len(data) > 0 {
		_, err := fn(event, strings.Join(data, "\n"))
		return err
	}
	return nil
}

func mediaType(h http.Header) string {
	mt, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	return strings.ToLower(mt)
}

// session is one MCP conversation with a server.
type session interface {
	call(ctx context.Context, method string, params any) (json.RawMessage, error)
	notify(ctx context.Context, method string, params any) error
	setProtocol(v string)
	close()
}

// open starts a session on a server through its transport.
func open(ctx context.Context, client *http.Client, t Transport, rawURL string, header http.Header) (session, error) {
	if t == SSE {
		return openSSE(ctx, client, rawURL, header)
	}
	return &httpSession{client: client, url: rawURL, header: header}, nil
}

// Requests may carry connector-specific headers. Never forward them to
// a different origin, even when the underlying client follows redirects.
func sendSameOrigin(client *http.Client, req *http.Request) (*http.Response, error) {
	origin := req.URL
	if origin.User != nil || origin.Hostname() == "" || (origin.Scheme != "http" && origin.Scheme != "https") {
		return nil, ErrBadRequest
	}
	c := *client
	c.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || next.URL.User != nil || next.URL.Scheme != origin.Scheme || !strings.EqualFold(next.URL.Host, origin.Host) {
			return http.ErrUseLastResponse
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(next, via)
		}
		return nil
	}
	return c.Do(req)
}

// sendOperation does not redirect a dispatched operation or offer its body for transport replay.
func sendOperation(client *http.Client, req *http.Request) (*http.Response, error) {
	once := *client
	once.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req.GetBody = nil
	// Even a zero-length operation shouldn't enter the transport's bodyless automatic retry path.
	if req.Body == nil || req.Body == http.NoBody {
		req.Body = io.NopCloser(strings.NewReader(""))
	}
	return once.Do(req)
}

// httpSession speaks streamable HTTP: every message is a POST, answers are JSON or an event stream.
type httpSession struct {
	client    *http.Client
	url       string
	header    http.Header
	sessionID string
	protocol  string
	nextID    int
}

func (s *httpSession) setProtocol(v string) { s.protocol = v }

func (s *httpSession) request(ctx context.Context, msg rpcMsg) (*http.Response, error) {
	raw, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	for k, v := range s.header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", userAgent)
	if s.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", s.sessionID)
	}
	if s.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", s.protocol)
	}
	var res *http.Response
	if msg.Method == "tools/call" {
		res, err = sendOperation(s.client, req)
	} else {
		res, err = sendSameOrigin(s.client, req)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, redactErr(err))
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		return nil, &statusError{Status: res.StatusCode, Header: res.Header}
	}
	// Setup can discover the final URL. Dispatch never follows another redirect.
	if msg.Method == "initialize" && res.Request != nil {
		s.url = res.Request.URL.String()
	}
	if id := res.Header.Get("Mcp-Session-Id"); id != "" {
		s.sessionID = id
	}
	return res, nil
}

func (s *httpSession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.nextID++
	id := s.nextID
	res, err := s.request(ctx, rpcMsg{JSONRPC: "2.0", ID: json.RawMessage(strconv.Itoa(id)), Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch mediaType(res.Header) {
	case "text/event-stream":
		var out json.RawMessage
		err := readEvents(res.Body, func(event, data string) (bool, error) {
			if event != "" && event != "message" {
				return false, nil
			}
			result, ok, err := reply([]byte(data), id, s.header)
			if err != nil {
				return true, err
			}
			if ok {
				out = result
			}
			return ok, nil
		})
		if err != nil {
			return nil, err
		}
		if out == nil {
			return nil, notMCP("stream ended without a reply")
		}
		return out, nil
	case "application/json":
		raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
		}
		result, ok, err := reply(raw, id, s.header)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, notMCP("no reply to the request")
		}
		return result, nil
	default:
		return nil, notMCP("answer is neither JSON nor an event stream")
	}
}

func (s *httpSession) notify(ctx context.Context, method string, params any) error {
	res, err := s.request(ctx, rpcMsg{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	return res.Body.Close()
}

func (s *httpSession) close() {}

// sseSession speaks the legacy HTTP+SSE transport: a GET stream announces an endpoint, messages are POSTed there and
// answers come back on the stream.
type sseSession struct {
	client   *http.Client
	header   http.Header
	endpoint string
	protocol string
	events   chan sseEvent
	cancel   context.CancelFunc
	nextID   int
}

type sseEvent struct {
	event, data string
	err         error
}

func openSSE(ctx context.Context, client *http.Client, rawURL string, header http.Header) (*sseSession, error) {
	streamCtx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", userAgent)
	res, err := sendSameOrigin(client, req)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, redactErr(err))
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		res.Body.Close()
		cancel()
		return nil, &statusError{Status: res.StatusCode, Header: res.Header}
	}
	if mediaType(res.Header) != "text/event-stream" {
		res.Body.Close()
		cancel()
		return nil, notMCP("GET is not an event stream")
	}
	s := &sseSession{client: client, header: header, events: make(chan sseEvent, 16), cancel: func() {
		cancel()
	}}
	go func() {
		defer close(s.events)
		defer res.Body.Close()
		err := readEvents(res.Body, func(event, data string) (bool, error) {
			select {
			case s.events <- sseEvent{event: event, data: data}:
				return false, nil
			case <-streamCtx.Done():
				return true, nil
			}
		})
		if err != nil {
			select {
			case s.events <- sseEvent{err: err}:
			case <-streamCtx.Done():
			}
		}
	}()
	base := res.Request.URL
	for {
		ev, err := s.next(ctx)
		if err != nil {
			s.close()
			return nil, err
		}
		if ev.event != "endpoint" {
			continue
		}
		ep, err := base.Parse(strings.TrimSpace(ev.data))
		if err != nil || ep.User != nil || ep.Scheme != base.Scheme || ep.Host != base.Host {
			s.close()
			return nil, notMCP("endpoint on another origin")
		}
		s.endpoint = ep.String()
		return s, nil
	}
}

func (s *sseSession) next(ctx context.Context) (sseEvent, error) {
	select {
	case ev, ok := <-s.events:
		if !ok {
			return sseEvent{}, notMCP("stream ended")
		}
		if ev.err != nil {
			return sseEvent{}, ev.err
		}
		return ev, nil
	case <-ctx.Done():
		return sseEvent{}, fmt.Errorf("%w: %v", ErrUnreachable, ctx.Err())
	}
}

func (s *sseSession) setProtocol(v string) { s.protocol = v }

func (s *sseSession) post(ctx context.Context, msg rpcMsg) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	for k, v := range s.header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	var res *http.Response
	if msg.Method == "tools/call" {
		res, err = sendOperation(s.client, req)
	} else {
		res, err = sendSameOrigin(s.client, req)
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, redactErr(err))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return &statusError{Status: res.StatusCode, Header: res.Header}
	}
	return nil
}

func (s *sseSession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.nextID++
	id := s.nextID
	if err := s.post(ctx, rpcMsg{JSONRPC: "2.0", ID: json.RawMessage(strconv.Itoa(id)), Method: method, Params: params}); err != nil {
		return nil, err
	}
	for {
		ev, err := s.next(ctx)
		if err != nil {
			return nil, err
		}
		if ev.event != "" && ev.event != "message" {
			continue
		}
		result, ok, err := reply([]byte(ev.data), id, s.header)
		if err != nil {
			return nil, err
		}
		if ok {
			return result, nil
		}
	}
}

func (s *sseSession) notify(ctx context.Context, method string, params any) error {
	return s.post(ctx, rpcMsg{JSONRPC: "2.0", Method: method, Params: params})
}

func (s *sseSession) close() { s.cancel() }

// serverInfo is what initialize says about the server.
type serverInfo struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

// handshake runs initialize and notifications/initialized.
func handshake(ctx context.Context, s session) (serverInfo, error) {
	raw, err := s.call(ctx, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "harnessly", "version": "1"},
	})
	if err != nil {
		return serverInfo{}, err
	}
	var init struct {
		ProtocolVersion string     `json:"protocolVersion"`
		ServerInfo      serverInfo `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &init); err != nil || init.ProtocolVersion == "" {
		return serverInfo{}, notMCP("bad initialize result")
	}
	s.setProtocol(init.ProtocolVersion)
	if err := s.notify(ctx, "notifications/initialized", nil); err != nil {
		return serverInfo{}, err
	}
	return init.ServerInfo, nil
}

// listTools pages through tools/list.
func listTools(ctx context.Context, s session) ([]Tool, error) {
	tools := []Tool{}
	cursor := ""
	for range maxToolPages {
		var params any
		if cursor != "" {
			params = map[string]string{"cursor": cursor}
		}
		raw, err := s.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var page struct {
			Tools []struct {
				Name        string `json:"name"`
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, notMCP("bad tools/list result")
		}
		for _, t := range page.Tools {
			if t.Name == "" || len(tools) >= maxTools {
				continue
			}
			tools = append(tools, Tool{Name: t.Name, Description: oneLine(t.Description)})
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return tools, nil
}

// oneLine is the first line of s, at most 240 characters.
func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if utf8.RuneCountInString(s) > 240 {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:239])) + "…"
	}
	return s
}

// redactErr leaves only the scheme and the host of a URL in a transport error: a token could hide in its path (a
// Telegram bot's) or its query.
func redactErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		where := ""
		if u, perr := url.Parse(ue.URL); perr == nil {
			where = (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
		}
		return &url.Error{Op: ue.Op, URL: where, Err: ue.Err}
	}
	return err
}

// timeoutCtx bounds one network step.
func timeoutCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 30*time.Second)
}
