package eventbus

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func txEvent(ext string) Event {
	return Event{Owner: "u1", Type: "feed.item", Source: "rss", Connection: "c1", Ext: ext, Via: []string{ViaConnector}}
}

func TestAppendTxGivesEachEventItsOutcome(t *testing.T) {
	db, _ := openDB(t)
	b := New(db, nil, nil)
	ctx := context.Background()
	if err := b.SetMode(ctx, "u1", Trigger{Source: "rss", Connection: "c1", Type: "feed.off", Mode: ModeOff}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Append(ctx, txEvent("had")); err != nil {
		t.Fatal(err)
	}
	off := txEvent("x-off")
	off.Type = "feed.off"
	bad := txEvent("x-bad")
	bad.Type = "Not A Type"
	var got []Outcome
	err := db.TxRetry(ctx, func(s store.Store) error {
		var err error
		got, err = b.AppendTx(ctx, s.Q(), []Event{txEvent("new"), txEvent("had"), off, bad, txEvent("new")})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	b.Committed()
	want := []string{StateOK, StateDup, StateOff, StateInvalid, StateDup}
	for i, a := range got {
		if a.State != want[i] {
			t.Fatalf("outcome %d: %s, want %s (%v)", i, a.State, want[i], a.Err)
		}
	}
	evs, err := b.List(ctx, Query{Owner: "u1"})
	if err != nil || len(evs) != 2 {
		t.Fatalf("journal %+v %v, want had and new", evs, err)
	}
	if got[0].Event.Seq <= evs[0].Seq {
		t.Fatalf("the new event's seq %d follows the one before it", got[0].Event.Seq)
	}
}

// Scenario (Postgres in CI): Append and AppendTx of the same fingerprint at once — one event, no deadlock, no batch
// rolled back.
func TestAppendAndAppendTxOfOneFingerprintAtOnce(t *testing.T) {
	a, bdb := openDB(t)
	busA, busB := New(a, nil, nil), New(bdb, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for round := range 20 {
		ext := "same-" + strconv.Itoa(round)
		for i := range 4 {
			wg.Add(2)
			go func() {
				defer wg.Done()
				if _, _, err := busA.Append(ctx, txEvent(ext)); err != nil {
					errs <- err
				}
			}()
			go func() {
				defer wg.Done()
				err := bdb.TxRetry(ctx, func(s store.Store) error {
					got, err := busB.AppendTx(ctx, s.Q(), []Event{txEvent(ext), txEvent("own-" + strconv.Itoa(round) + "-" + strconv.Itoa(i))})
					if err == nil && (got[0].State == StateInvalid || got[1].State == StateInvalid) {
						t.Errorf("outcomes %+v", got)
					}
					return err
				})
				if err != nil {
					errs <- err
				}
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var same, own int
	_ = a.QueryRow(ctx, `SELECT COUNT(*) FROM bus_events WHERE ext LIKE 'same-%'`).Scan(&same)
	_ = a.QueryRow(ctx, `SELECT COUNT(*) FROM bus_events WHERE ext LIKE 'own-%'`).Scan(&own)
	if same != 20 || own != 80 {
		t.Fatalf("%d shared and %d own events, want 20 and 80: one per fingerprint, no batch lost", same, own)
	}
}
