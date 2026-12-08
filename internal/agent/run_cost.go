package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// runChat is the chat a Metis run (dr_…) started in, kept until its report to tell the hub what the run cost.
type runChat struct {
	id      string
	expires time.Time
}

// runChatTTL outlives the longest run of a worker (a long routine runs up to an hour).
const runChatTTL = 2 * time.Hour

// rememberRunChat is called with the agent lock held.
func (a *Agent) rememberRunChat(runID string, started json.RawMessage) {
	var result struct {
		ConversationID string `json:"conversationId"`
	}
	if json.Unmarshal(started, &result) != nil || !wire.ValidConvID(result.ConversationID) {
		return
	}
	if a.runChats == nil {
		a.runChats = map[string]runChat{}
	}
	now := time.Now()
	for key, chat := range a.runChats {
		if now.After(chat.expires) {
			delete(a.runChats, key)
		}
	}
	a.runChats[runID] = runChat{id: result.ConversationID, expires: now.Add(runChatTTL)}
}

// runChatSpend is what the run's chat cost so far by the agent's own count (at API prices, a subscription too) and
// the agent's session of it; nil and "" where the runtime does not say.
func (a *Agent) runChatSpend(parent context.Context, chat runChat) (*float64, string) {
	if chat.id == "" || time.Now().After(chat.expires) || a.cfg.RuntimePort == 0 {
		return nil, ""
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	var out wire.ConvContext
	var cost *float64
	if a.runtimeGetJSON(ctx, "/api/v2/conversations/"+chat.id+"/context", &out) && out.CostUSD > 0 {
		cost = &out.CostUSD
	}
	var tab wire.LegacyTab
	var session string
	if a.runtimeGetJSON(ctx, "/api/v2/conversations/"+chat.id+"/legacy", &tab) && tab.AgentSessionID != nil {
		session = *tab.AgentSessionID
	}
	return cost, session
}

func (a *Agent) runtimeGetJSON(ctx context.Context, path string, out any) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.runtimeURL(path), nil)
	if err != nil {
		return false
	}
	req.Header.Set("cookie", a.runtimeCookie())
	res, err := a.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(out) == nil
}
