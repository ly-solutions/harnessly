package env

import (
	"context"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// SetMaxDeliveryMachines changes the bound past which the screen's delivery is not computed; it returns the undo.
func SetMaxDeliveryMachines(n int) func() {
	old := maxDeliveryMachines
	maxDeliveryMachines = n
	return func() { maxDeliveryMachines = old }
}

// SetApplyDelay changes how long a machine that just connected waits before its pending run; it returns the undo.
func SetApplyDelay(d time.Duration) func() {
	old := applyDelay
	applyDelay = d
	return func() { applyDelay = old }
}

// DeliveryFor answers whether a hash is the current list of a machine that said hello with the features, over one memo
// as the screen uses it; forget makes the process one that has not heard from the machine yet.
func DeliveryFor(t *testing.T, db *store.DB, orgID, spaceID, machineID string, features []string, inst InstallationFunc, providers ...InstallationProvider) (current func(hash string) bool, forget func()) {
	t.Helper()
	ctx := context.Background()
	o, err := db.S().OrgByID(ctx, orgID)
	if err != nil {
		t.Fatal(err)
	}
	w, err := loadWorld(ctx, db.S(), o, builtIns{providers: providers})
	if err != nil {
		t.Fatal(err)
	}
	m, err := db.S().MachineByID(ctx, machineID)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db, Installation: inst})
	s.push = NewPusher(PushDeps{DB: db, Reg: noLink{}, Every: time.Hour})
	t.Cleanup(s.push.Close)
	s.push.Connected(machineID, hubproto.Hello{Features: features})
	memo := map[string]wantList{}
	return func(hash string) bool { return s.machineListMemo(w, spaceID, m, memo).holds(hash) },
		func() {
			s.push.mu.Lock()
			defer s.push.mu.Unlock()
			delete(s.push.setup, machineID)
			delete(s.push.extra, machineID)
		}
}

type noLink struct{}

func (noLink) DoInto(context.Context, string, string, any, any, time.Duration) error { return nil }
func (noLink) OnlineHere() []string                                                  { return nil }
func (noLink) Online() []string                                                      { return nil }
