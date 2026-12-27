package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// HubSend hands one event to the hub's rules as POST /automations/hook takes it: {source, fingerprint, event}. The
// runtime sends it through the machine's agent on its hub link (agent.SendAutomationEvent); nil means a hub took it.
type HubSend func(ctx context.Context, source, fingerprint string, event json.RawMessage) error

// Hub is the destination of the hub's rules: every envelope, without its title (HubEvent).
func Hub(send HubSend) Destination { return hubDest{send} }

type hubDest struct{ send HubSend }

func (hubDest) Name() string        { return "hub" }
func (hubDest) Wants(Envelope) bool { return true }

// ErrRefused marks a HubSend error that refuses this one event for good (it will never be taken): the event leaves the
// outbox and the connection says so, while the rest of the batch goes on. Any other error keeps the event for later.
var ErrRefused = errors.New("refused")

// RefusedError is what Deliver answers for the events a destination refused for good, beside the ones it took: the
// runner drops them at once and tells the person, instead of retrying them until giveUp.
type RefusedError struct {
	Fingerprints []string
	Reason       string
	// Err is a transient error that stopped the batch after the refusals, if any.
	Err error
}

func (e *RefusedError) Error() string {
	msg := fmt.Sprintf("%d events refused: %s", len(e.Fingerprints), e.Reason)
	if e.Err != nil {
		msg += "; " + e.Err.Error()
	}
	return msg
}

func (e *RefusedError) Unwrap() error { return e.Err }

func (h hubDest) Deliver(ctx context.Context, batch []Envelope) ([]string, error) {
	var taken []string
	var ref *RefusedError
	for _, e := range batch {
		source, fp, ev := e.HubEvent()
		err := h.send(ctx, source, fp, ev)
		if errors.Is(err, ErrRefused) {
			// One event the hub will never take does not hold the ones after it.
			if ref == nil {
				ref = &RefusedError{Reason: err.Error()}
			}
			ref.Fingerprints = append(ref.Fingerprints, e.Fingerprint)
			continue
		}
		if err != nil {
			if ref != nil {
				ref.Err = err
				return taken, ref
			}
			return taken, err
		}
		taken = append(taken, e.Fingerprint)
	}
	if ref != nil {
		return taken, ref
	}
	return taken, nil
}

// InboxFeed says where the person's inbox takes signals (POST {origin}/api/ingest) and with which bearer token, read
// at the moment of delivery; ok false while no inbox can take them (events then wait for it).
type InboxFeed func() (ingestURL, token string, ok bool)

// Inbox is the destination of the person's inbox (harnessly-inbox POST /api/ingest): the envelopes of connectors
// whose Spec names an inbox kind, as signals of the same shape its collectors send, with no excerpt.
//
// installed says whether there is an inbox to wait for at all. It is asked for every batch of events, so it must not
// read a secret or go to the network.
func Inbox(installed func() bool, feed InboxFeed, client *http.Client) Destination {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return inboxDest{installed, feed, client}
}

type inboxDest struct {
	installed func() bool
	feed      InboxFeed
	client    *http.Client
}

func (inboxDest) Name() string { return "inbox" }

func (d inboxDest) Absent() bool { return !d.installed() }

func (inboxDest) Wants(e Envelope) bool {
	c, ok := Lookup(e.Connector)
	return ok && c.Spec().Inbox != ""
}

type ingestBody struct {
	Source struct {
		Kind  string `json:"kind"`
		Label string `json:"label"`
	} `json:"source"`
	Signals []InboxSignal `json:"signals"`
}

func (d inboxDest) Deliver(ctx context.Context, batch []Envelope) ([]string, error) {
	u, token, ok := d.feed()
	if !ok {
		return nil, fmt.Errorf("the inbox is not ready")
	}
	// One request per source of the inbox: a connection's kind and account.
	type key struct{ kind, label string }
	groups := map[key][]Envelope{}
	var order []key
	for _, e := range batch {
		c, ok := Lookup(e.Connector)
		if !ok {
			continue
		}
		k := key{c.Spec().Inbox, e.Account}
		if _, seen := groups[k]; !seen {
			order = append(order, k)
		}
		groups[k] = append(groups[k], e)
	}
	var taken []string
	var refused *RefusedError
	// done tells the refusals with what stopped the batch after them.
	done := func(err error) ([]string, error) {
		if refused == nil {
			return taken, err
		}
		refused.Err = err
		return taken, refused
	}
	for _, k := range order {
		var body ingestBody
		body.Source.Kind, body.Source.Label = k.kind, k.label
		for _, e := range groups[k] {
			body.Signals = append(body.Signals, e.Signal())
		}
		raw, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
		if err != nil {
			return done(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := d.client.Do(req)
		if err != nil {
			return done(err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		switch {
		case res.StatusCode >= 200 && res.StatusCode < 300:
			for _, e := range groups[k] {
				taken = append(taken, e.Fingerprint)
			}
		case res.StatusCode == http.StatusBadRequest:
			// The inbox does not take this kind (an older inbox): the envelopes are dropped for it, not retried forever.
			if refused == nil {
				refused = &RefusedError{Reason: "the inbox answered 400"}
			}
			for _, e := range groups[k] {
				refused.Fingerprints = append(refused.Fingerprints, e.Fingerprint)
			}
		default:
			return done(fmt.Errorf("the inbox answered %d", res.StatusCode))
		}
	}
	return done(nil)
}
