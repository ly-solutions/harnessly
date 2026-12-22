package extproviders

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// The loop: it waits for a hub that is away longer and longer, syncs shortly after a change, leaves a hub that refused
// alone for ten minutes, does nothing while it is off, and ends with its context.
func TestSharedRun(t *testing.T) {
	kv := secretstest.New()
	m := machine(t, kv, "p1")
	m.shared.Now, m.svc.Store.Now = time.Now, time.Now
	var asks atomic.Int32
	var on atomic.Bool
	on.Store(true)
	m.shared.On = on.Load
	var reason atomic.Value // what the hub refuses with, "" for nothing
	reason.Store("")
	synctest.Test(t, func(t *testing.T) {
		m.hub.fail = func(op, path string) error {
			if op == "read" {
				asks.Add(1)
			}
			if r := reason.Load().(string); r != "" {
				return &secrets.Refusal{Reason: r}
			}
			return nil
		}
		// asked says how many rounds came within d.
		asked := func(d time.Duration, want int32, when string) {
			t.Helper()
			n := asks.Load()
			time.Sleep(d)
			synctest.Wait()
			if got := asks.Load() - n; got != want {
				t.Fatalf("%s: %d rounds in %s, want %d", when, got, d, want)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		ended := make(chan struct{})
		reason.Store(secrets.ReasonUnavailable)
		go func() { m.shared.Run(ctx); close(ended) }()
		asked(4*time.Second, 1, "at the start")
		asked(2*time.Second, 1, "the first retry after 5 s")
		asked(10*time.Second, 1, "the second after 10 s")
		reason.Store("")
		asked(20*time.Second, 1, "the hub is back")
		asked(4*time.Minute, 0, "nothing happens")
		asked(2*time.Minute, 1, "every five minutes")
		m.shared.Soon()
		m.shared.Soon()
		asked(time.Second, 0, "a moment after a change")
		asked(2*time.Second, 1, "two seconds after a change")
		m.shared.Look()
		asked(5*time.Second, 0, "a look at a fresh list")
		time.Sleep(syncOnList)
		m.shared.Look()
		asked(5*time.Second, 1, "a look at an old list")

		reason.Store(secrets.ReasonDenied)
		m.shared.Soon()
		asked(5*time.Second, 1, "refused")
		m.shared.Soon()
		asked(9*time.Minute, 0, "a hub that refused is left alone")
		reason.Store("")
		asked(2*time.Minute, 1, "and asked again after ten minutes")

		on.Store(false)
		asked(20*time.Minute, 0, "switched off")
		on.Store(true)
		asked(6*time.Second, 1, "switched on")
		cancel()
		<-ended
	})
}
