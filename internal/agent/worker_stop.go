package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// A hidden worker can be refused before it has an opportunity to call dot report.
// Read only the runtime's structured marker (not a substring of model output),
// for the newly created chat, and fence the notification with that attempt's token.
func (h *hub) monitorWorkerStop(req map[string]json.RawMessage, started json.RawMessage, runID, token string) {
	var r struct {
		ConversationID string `json:"conversationId"`
	}
	if json.Unmarshal(started, &r) != nil || !wire.ValidConvID(r.ConversationID) {
		return
	}
	timeout, _ := field[int](req, "timeoutSec")
	if timeout <= 0 || timeout > 3600 {
		timeout = 900
	}
	ctx, cancel := context.WithTimeout(h.ctx, time.Duration(timeout)*time.Second)
	go func() {
		defer cancel()
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			h.a.mu.Lock()
			active := h.a.automationTokens[runID] == token
			h.a.mu.Unlock()
			if !active {
				return
			}
			raw, err := h.a.callRuntimeWithin(h.a.cfg.RuntimePlatformAPI+"/automations/provider-stop", map[string]string{"conversationId": r.ConversationID}, 3*time.Second)
			if err != nil {
				continue
			}
			var stop struct {
				Limited bool
				ResetAt int64
				Code    string
			}
			if json.Unmarshal(raw, &stop) != nil || (!stop.Limited && stop.Code == "") || !h.a.connected() {
				continue
			}
			code := stop.Code
			if stop.Limited {
				code = "quota"
				if d := time.Until(time.UnixMilli(stop.ResetAt)); d > 0 {
					code = fmt.Sprintf("quota: Retry-After: %d", int64(d/time.Second)+1)
				}
			}
			h.emitAutomationResult(evAutomationResult{Event: "automations.result", RunID: runID, ResultToken: token, Error: code})
			h.refreshWorkerLimits()
			return
		}
	}()
}
