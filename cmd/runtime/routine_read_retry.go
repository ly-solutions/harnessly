package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// During an update the old local port can close before the agent writes its
// replacement. Only retry known reads after the initial dial failed. Never
// replay after an HTTP response or after a request might have been sent.
func restartableDotRead(call hubproto.RoutinesCall) bool {
	switch call.Op {
	case "chat_search", "dot_replay_result", "dot_cost":
		return true
	}
	var in struct{ Action, Mode, Op string }
	if json.Unmarshal(call.Body, &in) != nil {
		return false
	}
	switch call.Op {
	case "dot_sources", "dot_questions":
		return in.Action == "list"
	case "dot_case":
		return in.Action == "list" || in.Action == "get"
	case "dot_memory":
		return in.Mode == "stats" || in.Mode == "audit"
	case "dot_graph":
		return in.Action == "search" || in.Action == "recall"
	case "watchers":
		switch in.Op {
		case "bus.events", "watcher.recipes", "watcher.list", "watcher.get", "watcher.history", "card.list", "card.get":
			return true
		}
	}
	return false
}

func readDuringRestart(ctx context.Context, read func(context.Context) (int, []byte, error), steps []time.Duration) (int, []byte, error) {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		status, body, err := read(ctx)
		if err == nil || status != 0 || attempt >= len(steps) {
			return status, body, err
		}
		var op *net.OpError
		refused := errors.As(err, &op) && op.Op == "dial" && errors.Is(err, syscall.ECONNREFUSED)
		if !refused && !(attempt > 0 && errors.Is(err, agent.ErrNoAgent)) {
			return status, body, err
		}
		t := time.NewTimer(steps[attempt])
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return 0, nil, ctx.Err()
		}
	}
}

func relayRoutine(ctx context.Context, dataDir, tokenHeader string, call hubproto.RoutinesCall) (int, []byte, error) {
	if !restartableDotRead(call) {
		return agent.CallLocal(nil, dataDir, tokenHeader, agent.RoutinesRoute, call, routinesTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, routinesTimeout)
	defer cancel()
	return readDuringRestart(ctx, func(ctx context.Context) (int, []byte, error) {
		return agent.CallLocalContext(ctx, nil, dataDir, tokenHeader, agent.RoutinesRoute, call, routinesTimeout)
	}, []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second})
}
