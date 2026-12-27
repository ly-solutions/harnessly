package connectors

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Stage 2 of the managed path (docs/hub/sources.md): the holder of a managed connection publishes its tools
// to the hub and answers the calls of agents of other machines that the hub passes on (conn.call). A call sent again
// with the same id is answered from memory, never made twice.

// Caller calls a tool of a managed connection this machine holds and gives the tool's own result (an MCP tools/call
// result).
type Caller func(ctx context.Context, b hubproto.Binding, tool string, args json.RawMessage) (json.RawMessage, error)

// ToolLister lists the tools of a managed connection this machine holds, for the hub's catalog.
type ToolLister func(ctx context.Context, b hubproto.Binding) ([]hubproto.ConnTool, error)

// ConnSecret reads the key of a managed connection this machine holds from the hub's safe: "value" and, for a header,
// "header".
type ConnSecret func(ctx context.Context, connection string) (map[string]string, error)

// defaultToolsEvery is how often the holder lists a connection's tools again.
const defaultToolsEvery = 10 * time.Minute

// callMemo is the outcome of one call, kept CallMemory by its id.
type callMemo struct {
	conn           string
	epoch, version int64
	tool           string
	args           [sha256.Size]byte
	at             time.Time
	done           chan struct{}
	res            hubproto.ConnCallResult
}

// toolsOf is the state of a connection's catalog: what was sent last, and what waits to be.
type toolsOf struct {
	sent    string
	pending *hubproto.ConnTools
}

// Call answers a call the hub passed on, only at the required holder epoch and configuration revision.
func (m *Managed) Call(ctx context.Context, call hubproto.ConnCall) hubproto.ConnCallResult {
	return m.callWith(ctx, call, m.Caller, "read:")
}

// CallApproved is used only by the separate authenticated approval dispatch operation.
func (m *Managed) CallApproved(ctx context.Context, call hubproto.ConnCall, run Caller) hubproto.ConnCallResult {
	if call.Version <= 0 || call.Epoch <= 0 {
		return hubproto.ConnCallResult{Outcome: hubproto.CallChanged}
	}
	return m.callWith(ctx, call, run, "action:")
}
func (m *Managed) callWith(ctx context.Context, call hubproto.ConnCall, caller Caller, namespace string) hubproto.ConnCallResult {
	now := m.now()
	m.mu.Lock()
	c := m.conns[call.Connection]
	if c == nil || call.Epoch != 0 && c.b.Epoch != call.Epoch {
		m.mu.Unlock()
		return hubproto.ConnCallResult{Outcome: hubproto.CallNotHolder, Error: "this machine does not hold the connection"}
	}
	if call.Version != 0 && c.b.Version != call.Version {
		m.mu.Unlock()
		return hubproto.ConnCallResult{Outcome: hubproto.CallChanged, Error: "the selected connection revision changed before dispatch"}
	}
	b := c.b
	if m.calls == nil {
		m.calls = map[string]*callMemo{}
	}
	for id, x := range m.calls {
		if now.Sub(x.at) > hubproto.CallMemory {
			select {
			case <-x.done:
				delete(m.calls, id)
			default:
			}
		}
	}
	cacheKey := namespace + call.Connection + ":" + call.CallID
	if x := m.calls[cacheKey]; x != nil && x.conn == call.Connection {
		m.mu.Unlock()
		// A repeated id after rebind must neither expose the former account's
		// result nor run the same operation again on a different account.
		if x.epoch != b.Epoch || x.version != b.Version || x.tool != call.Tool || x.args != sha256.Sum256(call.Args) {
			return hubproto.ConnCallResult{Outcome: hubproto.CallChanged, Error: "the connection or request changed since the first attempt"}
		}
		select {
		case <-x.done:
			return x.res
		case <-ctx.Done():
			return hubproto.ConnCallResult{Outcome: hubproto.CallFailed, Error: "the same call is still running"}
		}
	}
	x := &callMemo{conn: call.Connection, epoch: b.Epoch, version: b.Version, tool: call.Tool, args: sha256.Sum256(call.Args), at: now, done: make(chan struct{})}
	if call.CallID != "" {
		m.calls[cacheKey] = x
	}
	m.mu.Unlock()

	// An unbind or replacement stops in-flight work as well as new calls at this epoch.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if c.ctx != nil {
		stop := context.AfterFunc(c.ctx, cancel)
		defer stop()
		if c.ctx.Err() != nil {
			cancel()
		}
	}
	x.res = m.call(ctx, caller, b, call)
	close(x.done)
	return x.res
}

func (m *Managed) call(ctx context.Context, caller Caller, b hubproto.Binding, call hubproto.ConnCall) hubproto.ConnCallResult {
	if caller == nil {
		return hubproto.ConnCallResult{Outcome: hubproto.CallFailed, Error: "this machine calls no tools of managed connections"}
	}
	ctx, cancel := context.WithTimeout(ctx, hubproto.CallTimeout)
	defer cancel()
	res, err := caller(ctx, b, call.Tool, call.Args)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return hubproto.ConnCallResult{Outcome: hubproto.CallFailed, Error: "the tool did not answer in time"}
	case err != nil:
		// The server's own words may carry a token: only what the connector chose to say goes back.
		msg := "the connection's server did not take the call"
		var said *Said
		if errors.As(err, &said) {
			msg = said.Message
		}
		m.log.Info("call through the holder failed", "connection", b.Connection, "tool", call.Tool, "error", err)
		return hubproto.ConnCallResult{Outcome: hubproto.CallFailed, Error: msg}
	case len(res) > hubproto.CallStreamMax:
		return hubproto.ConnCallResult{Outcome: hubproto.CallTooLarge, Error: "the answer is larger than 128 MiB"}
	case len(res) > hubproto.CallResultMax:
		// Too large for a frame of the link: kept on disk for the hub to read through a tunnel, which never holds the
		// link's frames up.
		st, err := m.keepStream(call.CallID, res)
		if err != nil {
			m.log.Warn("a large answer not kept", "connection", b.Connection, "error", err)
			return hubproto.ConnCallResult{Outcome: hubproto.CallFailed, Error: "the answer is too large to keep on this machine"}
		}
		return hubproto.ConnCallResult{Outcome: hubproto.CallOK, Stream: st}
	}
	return hubproto.ConnCallResult{Outcome: hubproto.CallOK, Result: res}
}

// streamFile is where the answer of a call too large for a frame waits for the hub.
func (m *Managed) streamFile(callID string) string { return filepath.Join(m.dir, "results", callID) }

// keepStream writes a large answer for the hub, with a token only the hub learns (in the answer of conn.call).
func (m *Managed) keepStream(callID string, res []byte) (*hubproto.CallStream, error) {
	if !validCallID(callID) {
		return nil, errors.New("no call id")
	}
	tok := make([]byte, 24)
	if _, err := rand.Read(tok); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(m.dir, "results"), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(m.streamFile(callID), res, 0o600); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(res)
	st := &hubproto.CallStream{Token: hex.EncodeToString(tok), Size: int64(len(res)), SHA256: hex.EncodeToString(sum[:])}
	m.mu.Lock()
	if m.streams == nil {
		m.streams = map[string]streamMemo{}
	}
	m.streams[callID] = streamMemo{token: st.Token, at: m.now()}
	m.sweepStreams()
	m.mu.Unlock()
	return st, nil
}

// sweepStreams removes the answers older than CallMemory; m.mu is held.
func (m *Managed) sweepStreams() {
	now := m.now()
	for id, x := range m.streams {
		if now.Sub(x.at) > hubproto.CallMemory {
			delete(m.streams, id)
			_ = os.Remove(m.streamFile(id))
		}
	}
}

// streamMemo is a kept large answer: its token and when it was kept.
type streamMemo struct {
	token string
	at    time.Time
}

func validCallID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// OpenStream gives the kept answer of a call to the one who shows its token: the hub, through a tunnel. Answers older
// than CallMemory are gone.
func (m *Managed) OpenStream(callID, token string) (*os.File, int64, error) {
	if !validCallID(callID) {
		return nil, 0, os.ErrNotExist
	}
	m.mu.Lock()
	m.sweepStreams()
	x, ok := m.streams[callID]
	m.mu.Unlock()
	if !ok || subtle.ConstantTimeCompare([]byte(x.token), []byte(token)) != 1 {
		return nil, 0, os.ErrNotExist
	}
	f, err := os.Open(m.streamFile(callID))
	if err != nil {
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, fi.Size(), nil
}

// ServeStream is GET hubproto.CallStreamPath/<call id> of the runtime, for the hub through a tunnel: the answer
// itself, with the token of the call in hubproto.CallStreamHeader. No session: the token is the right to read.
func (m *Managed) ServeStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	f, size, err := m.OpenStream(id, r.Header.Get(hubproto.CallStreamHeader))
	if err != nil {
		http.Error(w, "no such answer", http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, f)
}

// refreshTools lists a connection's tools now and every ToolsEvery while it is held, and queues the catalog for the hub
// when it changed.
func (m *Managed) refreshTools(ctx context.Context, holder *mconn) {
	b := holder.b
	list := m.ListTools
	if list == nil {
		return
	}
	for {
		tools, err := list(ctx, b)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			m.log.Info("tools of a managed connection not listed", "connection", b.Connection, "error", err)
		} else {
			if tools == nil {
				tools = []hubproto.ConnTool{}
			}
			hash := hubproto.ToolsHash(tools)
			m.mu.Lock()
			// A new sign-in can replace the binding without changing the epoch.
			if m.conns[b.Connection] != holder || ctx.Err() != nil {
				m.mu.Unlock()
				return
			}
			// If A was sent, B queued and the server now reports A again, B
			// might already be in flight. Queue A to supersede it.
			if holder.tools.sent != hash || holder.tools.pending != nil {
				holder.tools.pending = &hubproto.ConnTools{Connection: b.Connection, Epoch: b.Epoch, Hash: hash, Tools: tools}
				m.kickLocked()
			}
			m.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(dur(m.ToolsEvery, defaultToolsEvery)):
		}
	}
}

// pendingToolsLocked are the catalogs that wait to go.
func (m *Managed) pendingToolsLocked() []hubproto.ConnTools {
	var out []hubproto.ConnTools
	for _, c := range m.conns {
		if c.tools.pending != nil {
			out = append(out, *c.tools.pending)
		}
	}
	slices.SortFunc(out, func(a, b hubproto.ConnTools) int { return cmpStr(a.Connection, b.Connection) })
	return out
}

// toolsSentLocked marks the catalogs of a batch the hub took.
func (m *Managed) toolsSentLocked(sent []hubproto.ConnTools) {
	for _, t := range sent {
		c := m.conns[t.Connection]
		if c == nil || c.b.Epoch != t.Epoch {
			continue
		}
		if c.tools.pending != nil && c.tools.pending.Hash == t.Hash {
			c.tools.sent = t.Hash
			c.tools.pending = nil
		}
	}
}

// secretOf is the Instance.Secret of a managed source: the connection's key from the hub's safe, read when asked (the
// hub gives it only to the holder now, so a key is never kept on a machine that lost the binding).
func (m *Managed) secretOf(connection string) func(string) (string, error) {
	var mu sync.Mutex
	return func(string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		read := m.ConnSecret
		if read == nil {
			return "", errors.New("this machine reads no keys of managed connections")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		data, err := read(ctx, connection)
		if err != nil {
			return "", err
		}
		if data["value"] == "" {
			return "", errors.New("the hub gave no key for the connection")
		}
		return data["value"], nil
	}
}
