package design

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// cdpPipe is the DevTools protocol over --remote-debugging-pipe: the browser reads NUL-terminated JSON on fd 3 and
// writes on fd 4. No TCP port exists, so no other local user can attach to the browser. Events carry the flattened
// session id of the target they belong to.

const cdpCommandTimeout = 15 * time.Second

type cdpEvent struct {
	Method    string
	Params    map[string]any
	SessionID string
}

type cdpReply struct {
	result map[string]any
	err    error
}

var (
	// errCDPTimeout: the browser gave no answer in the call's time.
	errCDPTimeout = errors.New("CDP timeout")
	// errCDPTargetGone: the page the call was for has crashed, or its tab is gone. The browser never answers such a call.
	errCDPTargetGone = errors.New("the page crashed in the browser")
	// errCDPClosed: the browser itself is gone.
	errCDPClosed = errors.New("CDP closed")
)

type cdpPipe struct {
	in io.WriteCloser

	mu sync.Mutex
	// out is what is still to be written, in order. A browser that does not read its pipe holds up the writing alone:
	// were the lock held over it, no call would time out, no answer would be read and the pipe could not be closed.
	out     [][]byte
	writing bool
	// crashed are the sessions whose page has crashed.
	crashed   map[string]bool
	nextID    int
	pending   map[int]pendingCall
	listeners map[int]func(cdpEvent)
	nextL     int
	closed    bool
	done      chan struct{}
}

type pendingCall struct {
	method  string
	ch      chan cdpReply
	session string
}

func newCDPPipe(in io.WriteCloser, out io.Reader) *cdpPipe {
	p := &cdpPipe{in: in, nextID: 1, pending: map[int]pendingCall{}, listeners: map[int]func(cdpEvent){}, done: make(chan struct{})}
	go p.read(out)
	return p
}

func (p *cdpPipe) read(out io.Reader) {
	r := bufio.NewReaderSize(out, 1<<20)
	for {
		raw, err := r.ReadBytes(0)
		if len(raw) > 0 && raw[len(raw)-1] == 0 {
			raw = raw[:len(raw)-1]
		}
		if len(raw) > 0 && err == nil {
			p.onMessage(raw)
		}
		if err != nil {
			p.close(fmt.Errorf("%w: the browser went away", errCDPClosed))
			return
		}
	}
}

func (p *cdpPipe) onMessage(raw []byte) {
	var m struct {
		ID        *float64       `json:"id"`
		Method    string         `json:"method"`
		Params    map[string]any `json:"params"`
		Result    map[string]any `json:"result"`
		Error     *struct{ Message string }
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		// An answer that cannot be read is an error of its call, not a silence.
		var id struct {
			ID *float64 `json:"id"`
		}
		if json.Unmarshal(raw, &id) != nil || id.ID == nil {
			return
		}
		m.ID, m.Error = id.ID, &struct{ Message string }{"unreadable answer: " + err.Error()}
	}
	if m.ID != nil {
		p.mu.Lock()
		call, ok := p.pending[int(*m.ID)]
		delete(p.pending, int(*m.ID))
		p.mu.Unlock()
		if !ok {
			return
		}
		if m.Error != nil {
			call.ch <- cdpReply{err: errors.New(call.method + ": " + m.Error.Message)}
		} else {
			if m.Result == nil {
				m.Result = map[string]any{}
			}
			call.ch <- cdpReply{result: m.Result}
		}
		return
	}
	if m.Method == "" {
		return
	}
	if m.Params == nil {
		m.Params = map[string]any{}
	}
	ev := cdpEvent{Method: m.Method, Params: m.Params, SessionID: m.SessionID}
	switch m.Method {
	case "Page.javascriptDialogOpening":
		// alert(), confirm(), prompt() and beforeunload stop the page until they are answered, and nobody is there to do
		// it: every later call to the page would wait. A question is answered no, the rest is let go.
		kind, _ := m.Params["type"].(string)
		p.post("Page.handleJavaScriptDialog", map[string]any{"accept": kind != "confirm" && kind != "prompt"}, m.SessionID)
	case "Inspector.targetCrashed":
		p.lose(m.SessionID, true)
	case "Target.detachedFromTarget":
		session, _ := m.Params["sessionId"].(string)
		p.lose(session, false)
	}
	p.mu.Lock()
	fns := make([]func(cdpEvent), 0, len(p.listeners))
	for _, fn := range p.listeners {
		fns = append(fns, fn)
	}
	p.mu.Unlock()
	for _, fn := range fns {
		fn(ev)
	}
}

// on hears every event until the returned func is called.
func (p *cdpPipe) on(fn func(cdpEvent)) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextL++
	id := p.nextL
	p.listeners[id] = fn
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.listeners, id)
	}
}

// lose ends the calls of a session whose page is no more: the browser drops them without an answer. It drops the later
// calls to a crashed page too (those to a closed tab it refuses in words).
func (p *cdpPipe) lose(session string, crashed bool) {
	if session == "" {
		return
	}
	p.mu.Lock()
	if crashed {
		if p.crashed == nil {
			p.crashed = map[string]bool{}
		}
		p.crashed[session] = true
	} else {
		delete(p.crashed, session)
	}
	var lost []pendingCall
	for id, c := range p.pending {
		if c.session == session {
			lost = append(lost, c)
			delete(p.pending, id)
		}
	}
	p.mu.Unlock()
	for _, c := range lost {
		c.ch <- cdpReply{err: fmt.Errorf("%w: %s", errCDPTargetGone, c.method)}
	}
}

// abandon closes a tab without waiting for it: the calls that wait for its page end now.
func (p *cdpPipe) abandon(target, session string) {
	p.post("Target.closeTarget", map[string]any{"targetId": target}, "")
	p.lose(session, true)
}

// post sends a call and gives the channel of its answer; it never waits for the browser.
func (p *cdpPipe) post(method string, params map[string]any, session string) <-chan cdpReply {
	_, ch := p.start(method, params, session)
	return ch
}

func (p *cdpPipe) start(method string, params map[string]any, session string) (int, <-chan cdpReply) {
	ch := make(chan cdpReply, 1)
	if params == nil {
		params = map[string]any{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		ch <- cdpReply{err: fmt.Errorf("%w: %s", errCDPClosed, method)}
		return 0, ch
	}
	if p.crashed[session] {
		if method != "Page.navigate" {
			ch <- cdpReply{err: fmt.Errorf("%w: %s", errCDPTargetGone, method)}
			return 0, ch
		}
		// A crashed tab lives again with the next page it opens.
		delete(p.crashed, session)
	}
	id := p.nextID
	p.nextID++
	p.pending[id] = pendingCall{method: method, ch: ch, session: session}
	msg := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		msg["sessionId"] = session
	}
	b, _ := json.Marshal(msg)
	p.out = append(p.out, append(b, 0))
	if !p.writing {
		p.writing = true
		go p.write()
	}
	return id, ch
}

// write hands the browser what is to be written, in order, and ends when there is no more.
func (p *cdpPipe) write() {
	for {
		p.mu.Lock()
		if p.closed || len(p.out) == 0 {
			p.out, p.writing = nil, false
			p.mu.Unlock()
			return
		}
		next := p.out[0]
		p.out = p.out[1:]
		p.mu.Unlock()
		if _, err := p.in.Write(next); err != nil {
			p.close(fmt.Errorf("%w: %w", errCDPClosed, err))
		}
	}
}

func (p *cdpPipe) send(method string, params map[string]any, session string) (map[string]any, error) {
	return p.sendLong(method, params, session, cdpCommandTimeout)
}

// sendLong is send with a wait of its own: printing a deck takes longer than the 15 s of an ordinary call.
func (p *cdpPipe) sendLong(method string, params map[string]any, session string, wait time.Duration) (map[string]any, error) {
	id, ch := p.start(method, params, session)
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.result, r.err
	case <-t.C:
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", errCDPTimeout, method)
	}
}

func (p *cdpPipe) close(err error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	pending := p.pending
	p.pending = map[int]pendingCall{}
	p.mu.Unlock()
	for _, c := range pending {
		c.ch <- cdpReply{err: err}
	}
	_ = p.in.Close()
	close(p.done)
}
