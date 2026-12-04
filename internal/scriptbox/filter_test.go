package scriptbox

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFilterBroker(t *testing.T) {
	need(t)
	var calls []FilterRequest
	broker := func(_ context.Context, req FilterRequest) (json.RawMessage, error) {
		calls = append(calls, req)
		return json.RawMessage(`{"active":true}`), nil
	}
	got, err := RunFilter(context.Background(), opts(), `e => ({
		decision: call("a", "list", {id:e.id}).active && api("b", "GET", "/items").active ? "match" : "skip",
		reason: typeof bridge + "/" + typeof process + "/" + typeof fetch
	})`, map[string]string{"id": "test"}, broker)
	if err != nil || got.Decision != "match" || got.Reason != "undefined/undefined/undefined" || len(calls) != 2 {
		t.Fatalf("result=%+v calls=%+v err=%v", got, calls, err)
	}
	if calls[0].Target != "list" || string(calls[0].Args) != `{"id":"test"}` ||
		calls[1].Operation != "api" || calls[1].Target != "GET" || string(calls[1].Args) != `"/items"` {
		t.Fatalf("incorrect requests: %+v", calls)
	}

	calls = nil
	_, err = RunFilter(context.Background(), opts(), `() => {
		for (let i=0; i<21; i++) call("a", "list");
		return {decision:"match"};
	}`, nil, broker)
	if err == nil || !strings.Contains(err.Error(), "budget") || len(calls) != 20 {
		t.Fatalf("calls=%d err=%v", len(calls), err)
	}

	denied := errors.New("denied")
	_, err = RunFilter(context.Background(), opts(), `() => {
		try { call("a","list"); } catch {}
		return {decision:"match"};
	}`, nil, func(context.Context, FilterRequest) (json.RawMessage, error) { return nil, denied })
	if !errors.Is(err, denied) {
		t.Fatalf("filter swallowed a broker denial: %v", err)
	}
}

func TestFilterBrokerTimeout(t *testing.T) {
	need(t)
	o := opts()
	o.Timeout = 500 * time.Millisecond
	started := false
	_, err := RunFilter(context.Background(), o, `() => call("a", "list")`, nil,
		func(ctx context.Context, _ FilterRequest) (json.RawMessage, error) {
			started = true
			<-ctx.Done()
			return nil, ctx.Err()
		})
	if !started || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("started=%v err=%v", started, err)
	}
}
