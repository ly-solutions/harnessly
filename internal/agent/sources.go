package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The managed connections of the hub (docs/hub/sources.md) pass through this agent both ways: the hub's
// conn.bind, conn.unbind and conn.sync go on to the runtime, whose connectors run them; the runtime's batches (the
// beat, the acknowledgements, the commits) come here on the loopback and go to the hub's /agent/sources signed with
// the machine's key. Only the machine's own hub link serves them, never an observe link.

// SourcesRoute is the loopback route the runtime sends its batches of managed sources through.
const SourcesRoute = "/sources/hub"

// sourcesTimeout bounds one batch to the hub.
const sourcesTimeout = 30 * time.Second

// sourcesServed says whether this link takes the hub's managed connections: the machine's own hub, with a runtime the
// hub may reach.
func (h *hub) sourcesServed(pol hubproto.Policy) bool {
	return !h.observe && h.a.cfg.RuntimePort != 0 && h.a.cfg.Machine != nil && !h.policy.Disabled() && pol.RuntimeSession
}

// opSources passes conn.bind, conn.unbind, conn.sync, conn.call, conn.hook and conn.spool on to the runtime.
func (h *hub) opSources(op string, req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if !h.sourcesServed(pol) {
		return nil, nil, h.allow(op, false, "connections the hub keeps")
	}
	within := runtimeCallTO
	fwd := map[string]any{"op": op, "params": body(req)}
	switch op {
	case hubproto.OpConnCall, hubproto.OpConnCallPinned:
		// A tool may take as long as the hub waits for it.
		within = hubproto.CallTimeout
	case hubproto.OpOAuthRefresh:
		// The hosts this machine's administrator allows OAuth requests to, from the local policy the hub cannot change;
		// the runtime adds the hosts of connections made here and of the catalog.
		within = hubproto.OAuthTimeout + 10*time.Second
		fwd["allow"] = pol.OAuthHosts
	}
	res, err := h.a.callRuntimeWithin(h.a.cfg.RuntimeAPI+"/connectors-managed", fwd, within)
	if err != nil {
		return nil, nil, hubproto.Errf(hubproto.CodeFailed, "the runtime did not take %s", op)
	}
	return res, nil, nil
}

// RequestSources sends one batch to the hub's /agent/sources (the host the dial URL points at), signed with the
// machine's key over the body.
func RequestSources(ctx context.Context, m *MachineFile, client *http.Client, now time.Time, batch hubproto.SourcesBatch) (hubproto.SourcesAnswer, error) {
	var ans hubproto.SourcesAnswer
	host, err := hubproto.DialHost(m.DialURL)
	if err != nil {
		return ans, err
	}
	u, err := url.Parse(m.DialURL)
	if err != nil {
		return ans, err
	}
	switch u.Scheme {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	}
	u.Path, u.RawQuery = hubproto.SourcesPath, ""
	raw, err := json.Marshal(batch)
	if err != nil {
		return ans, err
	}
	if len(raw) > hubproto.MaxSourcesBody {
		return ans, errors.New("the batch is larger than the hub takes")
	}
	auth, err := hubproto.SignSources(m.SigningKey(), m.MachineID, now, host, raw)
	if err != nil {
		return ans, err
	}
	ctx, cancel := context.WithTimeout(ctx, sourcesTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(raw))
	if err != nil {
		return ans, err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = &http.Client{Timeout: sourcesTimeout}
	}
	res, err := client.Do(req)
	if err != nil {
		return ans, fmt.Errorf("could not reach the hub at %s: %w", m.HubURL, err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if res.StatusCode != http.StatusOK {
		return ans, fmt.Errorf("the hub answered %d", res.StatusCode)
	}
	if err := json.Unmarshal(out, &ans); err != nil {
		return ans, errors.New("the hub gave an answer that is not the sources'")
	}
	return ans, nil
}

// sourcesRoute is POST /sources/hub on the loopback: the runtime's batch of managed sources, sent on to the hub.
func (a *Agent) sourcesRoute(w http.ResponseWriter, r *http.Request) {
	if !tokenMatches(r.Header.Get(a.cfg.LocalTokenHeader), a.localToken) {
		reply(w, 403, map[string]string{"error": "no local agent token (agent.json in the data directory)"})
		return
	}
	if a.cfg.Machine == nil {
		reply(w, 409, map[string]string{"error": "this machine has no hub that keeps its connections"})
		return
	}
	var batch hubproto.SourcesBatch
	if err := json.NewDecoder(io.LimitReader(r.Body, hubproto.MaxSourcesBody)).Decode(&batch); err != nil {
		reply(w, 400, map[string]string{"error": "not a batch of managed sources"})
		return
	}
	ans, err := RequestSources(r.Context(), a.cfg.Machine, nil, time.Now(), batch)
	if err != nil {
		reply(w, 502, map[string]string{"error": err.Error()})
		return
	}
	reply(w, 200, ans)
}

// LocalSources is the hub's /agent/sources as the runtime sees it: through the machine agent whose agent.json lies in
// DataDir. It is the runtime's connectors.HubSources.
type LocalSources struct {
	DataDir, TokenHeader string
	HTTP                 *http.Client
}

// Send sends one batch through the agent.
func (l LocalSources) Send(_ context.Context, batch hubproto.SourcesBatch) (hubproto.SourcesAnswer, error) {
	var ans hubproto.SourcesAnswer
	status, raw, err := CallLocal(l.HTTP, l.DataDir, l.TokenHeader, SourcesRoute, batch, sourcesTimeout+5*time.Second)
	if err != nil {
		return ans, fmt.Errorf("the machine agent: %w", err)
	}
	if status != http.StatusOK {
		var e struct{ Error string }
		_ = json.Unmarshal(raw, &e)
		return ans, fmt.Errorf("the machine agent answered %d: %s", status, e.Error)
	}
	if err := json.Unmarshal(raw, &ans); err != nil {
		return ans, errors.New("the machine agent gave an answer that is not the sources'")
	}
	return ans, nil
}
