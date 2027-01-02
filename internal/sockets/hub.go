// Package sockets serves the runtime's JSON sockets: /api/status (tab states, background work, the prompt queue, pane
// intents, limits) and /api/sync (layout and workspace changes, toasts and commands to the page). One of the clients is
// usually the machine agent's relay into the cluster stream; the rest are pages.
package sockets

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/nodejson"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
	"github.com/ly-solutions/harnessly/internal/viewonly"
)

const (
	// backpressure: a client with this much unsent is skipped by broadcasts, like a WebSocket's bufferedAmount.
	backpressure   = 1 << 20
	keepaliveEvery = 25 * time.Second
	writeTimeout   = 30 * time.Second
	compressFrom   = 1024 // JSON compresses 5×; the first status sync alone is ~590 KB raw
)

// PingFrame and PongFrame are the page's own heartbeat: a browser cannot see protocol pings, so a socket the network
// dropped silently looks open to it for minutes.
const (
	PingFrame = `{"type":"ping"}`
	PongFrame = `{"type":"pong"}`
)

// A snapshot is queued as a request, never as a pile of encoded frames.
// The socket writer builds and writes it in order, outside the queue lock.
// A second request while one is being written schedules one fresh snapshot.
type snapshotKind uint8

const (
	initialSnapshot snapshotKind = 1 << iota
	statusSnapshot
	historySnapshot
)

type frame struct {
	raw      []byte
	kind     snapshotKind
	snapshot func(send func(any) bool)
}

// Client is one open socket.
type Client struct {
	ws    *websocket.Conn
	Relay bool // the machine agent's socket (?relay=1)
	// watching: the page of a person who may only watch; its messages that act are dropped (internal/viewonly).
	watching bool

	mu      sync.Mutex
	queue   []frame
	pending snapshotKind
	queued  int
	wake    chan struct{}
	dropped bool
	done    chan struct{}
	once    sync.Once
	// resync is called once a client that missed messages has drained: it gets a fresh snapshot instead of a gap.
	resync func(*Client)
}

func newClient(ws *websocket.Conn, relay bool) *Client {
	return &Client{ws: ws, Relay: relay, wake: make(chan struct{}, 1), done: make(chan struct{})}
}

// Send queues one message; false when the client is gone or too far behind (the message is dropped).
func (c *Client) Send(raw []byte) bool { return c.enqueue(frame{raw: raw}) }

func (c *Client) enqueue(f frame) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done:
		return false
	default:
	}
	if f.kind != 0 {
		if c.pending&f.kind != 0 {
			return true
		}
		c.pending |= f.kind
	} else if c.queued >= backpressure {
		c.dropped = true
		return false
	}
	c.queue = append(c.queue, f)
	c.queued += len(f.raw)
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return true
}

// SendJSON queues a value written as JSON.stringify writes it.
func (c *Client) SendJSON(v any) bool { return c.Send(nodejson.Marshal(v)) }

func (c *Client) closed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *Client) take() (frame, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.queue) == 0 {
		resync := c.dropped && c.resync != nil
		c.dropped = false
		if resync {
			return frame{snapshot: func(func(any) bool) { c.resync(c) }}, true
		}
		return frame{}, false
	}
	f := c.queue[0]
	c.queue[0] = frame{}
	c.queue = c.queue[1:]
	if len(c.queue) == 0 {
		c.queue = nil
	}
	c.pending &^= f.kind
	return f, true
}

func (c *Client) write(raw []byte) bool {
	if c.closed() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, raw); err != nil {
		c.Close(websocket.StatusGoingAway, "")
		return false
	}
	return !c.closed()
}

func (c *Client) writer() {
	for {
		select {
		case <-c.done:
			return
		case <-c.wake:
		}
		for !c.closed() {
			f, ok := c.take()
			if !ok {
				break
			}
			if f.snapshot != nil {
				f.snapshot(func(v any) bool { return !c.closed() && c.write(nodejson.Marshal(v)) })
				continue
			}
			if !c.write(f.raw) {
				return
			}
			c.mu.Lock()
			if !c.closed() {
				c.queued -= len(f.raw)
			}
			c.mu.Unlock()
		}
	}
}

func (c *Client) keepalive() {
	t := time.NewTicker(keepaliveEvery)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			// No pong within a round means the peer is gone.
			ctx, cancel := context.WithTimeout(context.Background(), keepaliveEvery)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				c.Close(websocket.StatusGoingAway, "")
				return
			}
		}
	}
}

// Close ends the socket once.
func (c *Client) Close(code websocket.StatusCode, reason string) {
	c.once.Do(func() {
		c.mu.Lock()
		close(c.done)
		c.queue, c.queued, c.pending, c.dropped = nil, 0, 0, false
		c.mu.Unlock()
		if ws := c.ws; ws != nil {
			go func() { _ = ws.Close(code, reason) }()
		}
	})
}

// Done is closed when the socket ends.
func (c *Client) Done() <-chan struct{} { return c.done }

// Hub is the set of open sockets of one kind.
type Hub struct {
	mu         sync.Mutex
	clients    map[*Client]struct{}
	generation uint64
}

func NewHub() *Hub { return &Hub{clients: map[*Client]struct{}{}} }

func (h *Hub) epoch() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.generation
}

func (h *Hub) add(c *Client, generation uint64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if generation != h.generation {
		return false
	}
	h.clients[c] = struct{}{}
	return true
}

func (h *Hub) remove(c *Client) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
}

func (h *Hub) snapshot() []*Client {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*Client, 0, len(h.clients))
	for c := range h.clients {
		out = append(out, c)
	}
	return out
}

// Broadcast sends v to every client but exclude; a client too far behind misses it.
func (h *Hub) Broadcast(v any, exclude *Client) {
	clients := h.snapshot()
	if len(clients) == 0 || len(clients) == 1 && clients[0] == exclude {
		return
	}
	raw := nodejson.Marshal(v)
	for _, c := range clients {
		if c != exclude {
			c.Send(raw)
		}
	}
}

// Count is the number of open sockets, the relay included.
func (h *Hub) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// Shutdown closes every socket.
func (h *Hub) Shutdown() {
	// The core may start again with this same hub. Invalidate only upgrades
	// that started before this shutdown.
	h.mu.Lock()
	h.generation++
	old := h.clients
	h.clients = map[*Client]struct{}{}
	h.mu.Unlock()
	for c := range old {
		c.Close(websocket.StatusGoingAway, "Server shutting down")
	}
}

// accept upgrades a request and runs the socket until it ends; onMessage gets every text message but the heartbeat.
func (h *Hub) accept(w http.ResponseWriter, r *http.Request, onOpen func(*Client), onMessage func(*Client, []byte), resync func(*Client)) {
	if sameorigin.Refuse(w, r) {
		return
	}
	generation := h.epoch()
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify:   true,
		CompressionMode:      websocket.CompressionContextTakeover,
		CompressionThreshold: compressFrom,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20)
	c := newClient(ws, r.URL.Query().Get("relay") == "1")
	c.resync = resync
	c.watching = viewonly.Watching(r.Context())
	if !h.add(c, generation) {
		c.Close(websocket.StatusGoingAway, "Server shutting down")
		return
	}
	defer h.remove(c)
	defer c.Close(websocket.StatusNormalClosure, "")
	go c.writer()
	go c.keepalive()
	if onOpen != nil {
		onOpen(c)
	}
	for {
		typ, data, err := ws.Read(context.Background())
		if err != nil || c.closed() {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		if string(data) == PingFrame {
			c.Send([]byte(PongFrame))
			continue
		}
		if onMessage != nil {
			onMessage(c, data)
		}
	}
}

// decode reads a client message; ok false for anything but a JSON object.
func decode(data []byte) (map[string]any, bool) {
	var m map[string]any
	if json.Unmarshal(data, &m) != nil || m == nil {
		return nil, false
	}
	return m, true
}
