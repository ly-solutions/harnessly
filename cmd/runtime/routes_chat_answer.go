package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/ly-solutions/harnessly/internal/delegation"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// gateAnswers is what `harnessly chat answer` needs: the chat a request comes from and the delegation's two calls.
type gateAnswers struct {
	// caller is the chat whose agent holds the request's connection, never a name the request gives: a chat that waits
	// for a permission could otherwise call itself its own parent.
	caller func(*http.Request) (conv, why string)
	open   func(ctx context.Context, caller, id string) (string, error)
	answer func(ctx context.Context, caller, id string, a delegation.GateAnswer) (string, error)
}

func gateAnswersOf(c *core) gateAnswers {
	callers := &callerCache{panes: c.cfg.Tmux, convOf: func(session string) string {
		id, _ := convOf(c, session)
		return id
	}}
	service := func() (*delegation.Service, error) {
		v := c.v2.Load()
		if v == nil || v.delegation == nil {
			return nil, errNoCore
		}
		return v.delegation, nil
	}
	return gateAnswers{
		caller: callers.of,
		open: func(ctx context.Context, caller, id string) (string, error) {
			s, err := service()
			if err != nil {
				return "", err
			}
			return s.OpenGate(ctx, caller, id)
		},
		answer: func(ctx context.Context, caller, id string, a delegation.GateAnswer) (string, error) {
			s, err := service()
			if err != nil {
				return "", err
			}
			return s.AnswerGate(ctx, caller, id, a)
		},
	}
}

// chatAnswerRoute is `harnessly chat answer ID [GATE …]`: the gate a delegated chat stands on, and its answer, as the MCP
// tool answer_gate gives it. The agent of a chat with apps stays in its wall and has no delegation, so it has none here.
func chatAnswerRoute(d deps, g gateAnswers) gate.Route {
	return gate.Route{Match: func(r *http.Request) bool { return pathIs(r, "/api/cli/chat/answer") }, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.CLI == nil || !d.CLI.OK(r) {
			secretJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
			return
		}
		if _, walled := d.CLI.AgentOf(r); walled {
			secretJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
			return
		}
		if r.Method != http.MethodPost {
			secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
			return
		}
		var b struct {
			ID       string            `json:"id"`
			Gate     string            `json:"gate"`
			Decision wire.GateDecision `json:"decision"`
			Reason   string            `json:"reason"`
			Pick     []string          `json:"pick"`
		}
		if !readSecretBody(r, &b) || b.ID == "" || (b.Gate == "") != (b.Decision == "") {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		caller, why := g.caller(r)
		if caller == "" {
			secretJSON(w, http.StatusForbidden, map[string]string{"error": "unknown-caller", "detail": "only the agent of the chat that delegated it answers its gate: " + why})
			return
		}
		var text string
		var err error
		switch b.Decision {
		case "":
			text, err = g.open(r.Context(), caller, b.ID)
		case wire.GateAllowed, wire.GateDenied, wire.GatePicked:
			text, err = g.answer(r.Context(), caller, b.ID, delegation.GateAnswer{Gate: b.Gate, Decision: b.Decision, Reason: b.Reason, Pick: b.Pick})
		default:
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		var refusal *delegation.Refusal
		switch {
		case errors.As(err, &refusal):
			status := http.StatusConflict
			switch refusal.Code {
			case "not-allowed", "unknown-caller":
				status = http.StatusForbidden
			case "bad-request":
				status = http.StatusBadRequest
			}
			secretJSON(w, status, map[string]string{"error": refusal.Code, "detail": refusal.Msg})
		case err != nil:
			secretJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable", "detail": err.Error()})
		default:
			secretJSON(w, http.StatusOK, map[string]any{"conversation": b.ID, "text": text})
		}
	})}
}
