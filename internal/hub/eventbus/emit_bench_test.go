package eventbus

import (
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestEmitThroughput measures POST /events in batches of EmitBatch through the handler, the database as
// HUB_TEST_POSTGRES_URL or SQLite gives it (docs/hub/event-bus.md, «Замер»). It runs with HUB_EMIT_BENCH=1 only.
func TestEmitThroughput(t *testing.T) {
	if os.Getenv("HUB_EMIT_BENCH") == "" {
		t.Skip("HUB_EMIT_BENCH=1 runs the measure")
	}
	e := newEmitEnv(t)
	e.b.SetEmitLimits(EmitLimit{Rate: 1_000_000, Burst: 1_000_000}, EmitLimit{Rate: 1_000_000, Burst: 1_000_000})
	tok := e.token("ann")
	for _, size := range []int{1, 50, EmitBatch} {
		rounds := max(2000/size, 10)
		start := time.Now()
		for r := range rounds {
			var body any
			if size == 1 {
				body = deploy(fmt.Sprintf("s%d-%d", size, r), map[string]any{"env": "prod"})
			} else {
				batch := make([]any, size)
				for i := range batch {
					batch[i] = deploy(fmt.Sprintf("s%d-%d-%d", size, r, i), map[string]any{"env": "prod", "n": fmt.Sprint(i)})
				}
				body = batch
			}
			if code, out, _ := e.post(tok, body); code != http.StatusOK && code != http.StatusCreated {
				t.Fatalf("%d: %v", code, out)
			}
		}
		took := time.Since(start)
		n := rounds * size
		t.Logf("batch %4d: %6d events in %v — %.0f events/s, %.1f ms a request", size, n, took.Round(time.Millisecond),
			float64(n)/took.Seconds(), float64(took.Milliseconds())/float64(rounds))
	}
}
