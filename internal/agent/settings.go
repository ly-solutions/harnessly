package agent

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The settings of harnessly this machine's person has on all of their machines (docs/hub/settings-sync.md). The runtime
// keeps them; the agent signs its request with the machine's key and hands it to the hub, which says whose they are.

// SettingsRoute is the loopback route the runtime asks through, with the local token of agent.json.
const SettingsRoute = "/settings/hub"

const settingsTimeout = 20 * time.Second

// Why settings do not go to the hub or come from it, besides the hub's own codes (SafeRelink, SafeOwnerOff,
// hubproto.CodePersonChanged, hubproto.CodeSettingsNoOwner) and this machine's (SafeKillSwitch).
const (
	// SettingsNoHub: the machine is in no hub, or has no agent.
	SettingsNoHub = "no_hub"
	// SettingsOlder: the hub or the agent is of before the settings followed anybody.
	SettingsOlder = "older"
	// SettingsObserve: the link only watches, and the machine's operator did not let the settings through.
	SettingsObserve = "observe"
	// SettingsAway: the hub, or the agent, does not answer.
	SettingsAway = "away"
)

// settingsAllowed says why the settings of this machine do not travel, "" when they do. They are no keys, so the policy
// of the machine does not name them; its kill switch stops them as it stops everything of the hub's.
func (h *hub) settingsAllowed() string {
	switch {
	case h == nil || h.machine == nil:
		return SettingsNoHub
	case h.policy.Disabled():
		return SafeKillSwitch
	case h.observe && os.Getenv("AGENT_HUB_SETTINGS") != "on":
		return SettingsObserve
	}
	return ""
}

// settingsRoute is POST SettingsRoute on the loopback: a SettingsSync in, SettingsKept out, or {error, code}.
func (a *Agent) settingsRoute(w http.ResponseWriter, r *http.Request) {
	if !tokenMatches(r.Header.Get(a.cfg.LocalTokenHeader), a.localToken) {
		reply(w, http.StatusForbidden, map[string]string{"error": "no local agent token (agent.json in the data directory)"})
		return
	}
	refuse := func(status int, code, text string) {
		reply(w, status, map[string]string{"error": text, "code": code})
	}
	h := a.hub
	if why := h.settingsAllowed(); why != "" {
		refuse(http.StatusServiceUnavailable, why, "the settings of this machine do not go to a hub: "+why)
		return
	}
	var in hubproto.SettingsSync
	if json.NewDecoder(io.LimitReader(r.Body, hubproto.MaxSettingsBody)).Decode(&in) != nil {
		reply(w, http.StatusBadRequest, map[string]string{"error": "body"})
		return
	}
	raw, err := json.Marshal(in)
	if err != nil {
		reply(w, http.StatusBadRequest, map[string]string{"error": "body"})
		return
	}
	sign := func(key ed25519.PrivateKey, id string, now time.Time, host string) (string, error) {
		return hubproto.SignSettings(key, id, now, host, raw)
	}
	status, data, err := h.signedPost(r.Context(), settingsTimeout, sign, hubproto.SettingsPath, json.RawMessage(raw))
	if err != nil {
		refuse(http.StatusBadGateway, SettingsAway, err.Error())
		return
	}
	if status == http.StatusNotFound {
		// The call has no 404 of its own: the hub does not serve it.
		refuse(http.StatusNotImplemented, SettingsOlder, "the hub is of an earlier version and does not keep settings")
		return
	}
	var out hubproto.SettingsKept
	if err := readSigned(status, data, &out); err != nil || out.Person == "" {
		var said struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &said)
		text := "the hub gave an answer that is not the settings"
		if err != nil {
			text = err.Error()
		}
		refuse(http.StatusBadGateway, said.Error, text)
		return
	}
	if len(in.Set) > 0 {
		keys := make([]string, len(in.Set))
		for i, v := range in.Set {
			keys[i] = v.Key
		}
		h.audit.Record("settings.write", true, map[string]any{"settings": keys})
	}
	reply(w, http.StatusOK, out)
}

// LocalSettings is the hub's list of the person's settings as the runtime sees it: through the machine agent whose
// agent.json lies in DataDir. Its errors carry a code (SafeCode).
type LocalSettings struct {
	DataDir, TokenHeader string
	HTTP                 *http.Client
}

// Sync sends what was set here and gives what the person has.
func (l LocalSettings) Sync(ctx context.Context, in hubproto.SettingsSync) (hubproto.SettingsKept, error) {
	var out hubproto.SettingsKept
	status, _, raw, err := callLocalMax(ctx, l.HTTP, l.DataDir, l.TokenHeader, SettingsRoute, in, 2*settingsTimeout, 16<<20)
	switch {
	case errors.Is(err, ErrNoAgent):
		return out, &SafeSays{SettingsNoHub, "there is no machine agent here"}
	case err != nil:
		return out, &SafeSays{SettingsAway, fmt.Sprintf("the machine agent: %v", err)}
	case status == http.StatusNotFound:
		return out, &SafeSays{SettingsOlder, "the machine agent is of an earlier version and does not carry settings"}
	case status != http.StatusOK:
		var e struct{ Error, Code string }
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = fmt.Sprintf("the machine agent answered %d", status)
		}
		return out, &SafeSays{e.Code, e.Error}
	}
	if json.Unmarshal(raw, &out) != nil || out.Person == "" {
		return out, &SafeSays{"", "the machine agent gave an answer that is not the settings"}
	}
	return out, nil
}
