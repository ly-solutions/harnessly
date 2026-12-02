package connectors

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Webhooks the hub keeps (HRN-1822 stage 4, docs/hub/sources.md «Вебхуки»): the hub receives and checks a managed
// webhook and keeps its body in its spool; the holder lists the ids waiting for its sources, takes the bodies in
// /agent/sources, makes their events with the connector's Accept (no signature check here) and writes them as frames
// that carry the ids. The hub deletes a body in the transaction of the commit that consumes it: whatever stops in
// between, the body is taken again and makes its events once. An organization that keeps no bodies has a request passed
// here at once (conn.hook): the holder answers when the frame is on its disk.

// fieldSecret is the Instance.Secret of a connection whose fields are kept in the owner's safe in the hub (a webhook's
// signing secret, a token to register it): a field of the list is read from the hub by its field when asked, any other
// goes to else.
func (m *Managed) fieldSecret(connection string, fields []string, other func(string) (string, error)) func(string) (string, error) {
	var mu sync.Mutex
	return func(field string) (string, error) {
		if !slices.Contains(fields, field) {
			return other(field)
		}
		mu.Lock()
		defer mu.Unlock()
		if m.ConnField == nil {
			return "", errors.New("this machine reads no keys of managed connections")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		v, err := m.ConnField(ctx, connection, field)
		if err != nil {
			return "", err
		}
		if v == "" {
			return "", errors.New("the hub gave no " + field + " for the connection")
		}
		return v, nil
	}
}

// ConnField reads a field of a held connection kept in the owner's safe in the hub (SecretsConn with the field).
type ConnField func(ctx context.Context, connection, field string) (string, error)

// SpoolNudge says bodies wait in the hub's spool (conn.spool): the list is asked at the next send, now.
func (m *Managed) SpoolNudge() {
	m.mu.Lock()
	m.spoolWant = true
	m.kickLocked()
	m.mu.Unlock()
}

// hookSourceLocked is the running hook source of an id.
func (m *Managed) hookSourceLocked(id string) *msrc {
	for _, c := range m.conns {
		if src := c.srcs[id]; src != nil && src.hook != nil {
			return src
		}
	}
	return nil
}

func (m *Managed) hasHooksLocked() bool {
	for _, c := range m.conns {
		for _, src := range c.srcs {
			if src.hook != nil {
				return true
			}
		}
	}
	return false
}

// spoolAskLocked is the batch's ask of the spool: the list with the beat or after a nudge, and the bodies listed and
// not taken yet. nil when there is nothing to ask.
func (m *Managed) spoolAskLocked(beat bool) *hubproto.SpoolAsk {
	if !m.hasHooksLocked() {
		m.spoolWant = false
		return nil
	}
	ask := hubproto.SpoolAsk{List: beat || m.spoolWant}
	m.spoolWant = false
	for id := range m.pending {
		if len(ask.Take) >= hubproto.SpoolListMax {
			break
		}
		if !m.taking[id] {
			ask.Take = append(ask.Take, id)
		}
	}
	slices.Sort(ask.Take)
	for _, id := range ask.Take {
		m.taking[id] = true
	}
	if !ask.List && len(ask.Take) == 0 {
		return nil
	}
	return &ask
}

// spoolDue says bodies are listed and not asked for yet, or the list is wanted.
func (m *Managed) spoolDue() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.spoolWant {
		return true
	}
	for id := range m.pending {
		if !m.taking[id] {
			return true
		}
	}
	return false
}

// takeSpool takes the spool's answer: new ids wait to be taken, gone ones are forgotten, bodies go to their source's
// hook loop. An id a frame of the chain carries already, or that its source is making, is not taken again.
func (m *Managed) takeSpool(ask *hubproto.SpoolAsk, ans *hubproto.SpoolAnswer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ask != nil {
		for _, id := range ask.Take {
			delete(m.taking, id)
		}
	}
	if ans == nil {
		if ask != nil && len(ask.Take) > 0 {
			m.kickLocked()
		}
		return
	}
	for _, id := range ans.Gone {
		delete(m.pending, id)
	}
	busy := func(src *msrc, id string) bool {
		src.mu.Lock()
		defer src.mu.Unlock()
		if src.ch.hasSpool(id) {
			return true
		}
		return slices.ContainsFunc(src.bodies, func(b hubproto.SpoolBody) bool { return b.ID == id })
	}
	for _, r := range ans.Pending {
		src := m.hookSourceLocked(r.Source)
		if src == nil || busy(src, r.ID) {
			continue
		}
		m.pending[r.ID] = r.Source
	}
	for _, b := range ans.Bodies {
		delete(m.pending, b.ID)
		src := m.hookSourceLocked(b.Source)
		if src == nil || src.conn != b.Connection || busy(src, b.ID) {
			continue
		}
		src.mu.Lock()
		src.bodies = append(src.bodies, b)
		src.mu.Unlock()
		select {
		case src.wake <- struct{}{}:
		default:
		}
	}
	if len(m.pending) > 0 {
		m.kickLocked()
	}
}

// hookLoop makes frames of the bodies a hook source took, one body a frame, in their order.
func (m *Managed) hookLoop(ctx context.Context, src *msrc) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-src.wake:
		}
		for ctx.Err() == nil {
			src.mu.Lock()
			if len(src.bodies) == 0 {
				src.mu.Unlock()
				break
			}
			b := src.bodies[0]
			gen := src.gen
			src.mu.Unlock()
			ok := m.hookFrame(ctx, src, gen, b.Key, b.Header, b.Body, []string{b.ID})
			src.mu.Lock()
			if len(src.bodies) > 0 && src.bodies[0].ID == b.ID {
				src.bodies = src.bodies[1:]
			}
			src.mu.Unlock()
			if !ok {
				return
			}
		}
	}
}

// hookFrame makes the events of one checked request and keeps them as a frame (with the spool's ids, when it came from
// there); a body that makes no events because it does not parse is unparsed. false when ctx ended.
func (m *Managed) hookFrame(ctx context.Context, src *msrc, gen int, key string, header map[string]string, body []byte, spool []string) bool {
	h := http.Header{}
	for k, v := range header {
		h.Set(k, v)
	}
	events, err := src.hook.Accept(ctx, src.in, Incoming{Header: h, Body: body}, key)
	var unparsed []string
	if err != nil {
		Trace.Add(src.conn, "webhook", TraceWarn, "webhook body not taken: "+sayOf(err), map[string]any{"source": src.id})
		events, unparsed = nil, spool
	}
	src.mu.Lock()
	cur, memo := src.ch.tip()
	src.mu.Unlock()
	return m.appendSpool(ctx, src, gen, events, cur, memo, spool, unparsed)
}

// Hook takes a checked request the hub passes at once (conn.hook, an organization that keeps no bodies): it answers OK
// when the frame with its events is on this disk, so the hub tells the sender 202 only then.
func (m *Managed) Hook(ctx context.Context, d hubproto.HookDelivery) hubproto.HookTaken {
	m.mu.Lock()
	var src *msrc
	if c := m.conns[d.Connection]; c != nil && c.b.Epoch == d.Epoch {
		if s := c.srcs[d.Source]; s != nil && s.hook != nil {
			src = s
		}
	}
	m.mu.Unlock()
	if src == nil {
		return hubproto.HookTaken{Error: "not_holder"}
	}
	src.mu.Lock()
	gen := src.gen
	src.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !m.hookFrame(cctx, src, gen, d.Key, d.Header, d.Body, nil) {
		return hubproto.HookTaken{Error: "not kept"}
	}
	src.mu.Lock()
	kept := src.gen == gen
	src.mu.Unlock()
	if !kept {
		return hubproto.HookTaken{Error: "not kept"}
	}
	return hubproto.HookTaken{OK: true}
}
