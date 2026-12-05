package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

type replayChat struct {
	id      string
	expires time.Time
}

// rememberReplayChat is called with the agent lock held. Only replays need a
// second lookup because their spend is accounted to a separate replay budget.
func (a *Agent) rememberReplayChat(runID string, started json.RawMessage) {
	var result struct {
		ConversationID string `json:"conversationId"`
	}
	if json.Unmarshal(started, &result) != nil || !wire.ValidConvID(result.ConversationID) {
		return
	}
	if a.replayChats == nil {
		a.replayChats = map[string]replayChat{}
	}
	now := time.Now()
	for key, chat := range a.replayChats {
		if now.After(chat.expires) {
			delete(a.replayChats, key)
		}
	}
	a.replayChats[runID] = replayChat{id: result.ConversationID, expires: now.Add(10 * time.Minute)}
}

func (a *Agent) replayChatCost(parent context.Context, chat replayChat) *float64 {
	if chat.id == "" || time.Now().After(chat.expires) || a.cfg.RuntimePort == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.runtimeURL("/api/v2/conversations/"+chat.id+"/context"), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("cookie", a.runtimeCookie())
	res, err := a.client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var out wire.ConvContext
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&out) != nil || out.CostUSD <= 0 {
		return nil
	}
	return &out.CostUSD
}
