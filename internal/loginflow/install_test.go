package loginflow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// putCodex is the CLI appearing on the machine.
func (r *rig) putCodex() {
	p := filepath.Join(r.dir, "codex")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+codexDevice), 0o700); err != nil {
		r.t.Error(err)
	}
	r.bins.Store(wire.ProviderCodex, p)
}

func quickWait(t *testing.T, d time.Duration) {
	old := StartWait
	StartWait = d
	t.Cleanup(func() { StartWait = old })
}

// A Codex that is missing is installed by the sign-in, which says so and then goes on to the code by itself.
func TestSignInInstallsAMissingCLI(t *testing.T) {
	quickWait(t, 50*time.Millisecond)
	r := newRig(t, "", "")
	allow := make(chan struct{})
	r.install = func(context.Context) error { <-allow; r.putCodex(); return nil }
	st, err := r.s.StartLogin(context.Background(), wire.ProviderCodex, wire.LoginDevice)
	if err != nil || st.Flow == nil || st.Flow.State != wire.LoginStarting || !st.Flow.Installing || st.Flow.Validate() != nil {
		t.Fatalf("%v %+v", err, st.Flow)
	}
	close(allow)
	f := r.wait(wire.ProviderCodex, wire.LoginAwaiting)
	if f.ID != st.Flow.ID || f.Installing || f.UserCode == nil || f.Validate() != nil {
		t.Fatalf("%+v", f)
	}
	_ = os.WriteFile(filepath.Join(r.dir, "approved"), nil, 0o600)
	r.wait(wire.ProviderCodex, wire.LoginDone)
}

func TestInstallThatFails(t *testing.T) {
	r := newRig(t, "", "")
	r.install = func(context.Context) error { return errors.New("no room on the disk " + strings.Repeat("x", 600)) }
	st, err := r.s.StartLogin(context.Background(), wire.ProviderCodex, wire.LoginDevice)
	f := st.Flow
	if err != nil || f.State != wire.LoginFailed || *f.Reason != wire.LoginNotInstalled || !strings.HasPrefix(f.Detail, "no room") || f.Installing || f.Validate() != nil {
		t.Fatalf("%v %+v", err, f)
	}
	// An install that complained and yet left the CLI is an install.
	r.install = func(context.Context) error { r.putCodex(); return errors.New("a warning") }
	if st, err = r.s.StartLogin(context.Background(), wire.ProviderCodex, wire.LoginDevice); err != nil || st.Flow.State != wire.LoginAwaiting {
		t.Fatalf("%v %+v", err, st.Flow)
	}
	_, _ = r.s.CancelLogin(context.Background(), wire.ProviderCodex)
}

// Cancelling while Codex is being installed answers at once and leaves the install to end; the next sign-in waits for
// that one and starts no second.
func TestCancelDuringTheInstall(t *testing.T) {
	quickWait(t, 50*time.Millisecond)
	r := newRig(t, "", "")
	allow := make(chan struct{})
	var installs atomic.Int32
	r.install = func(context.Context) error { installs.Add(1); <-allow; r.putCodex(); return nil }
	if _, err := r.s.StartLogin(context.Background(), wire.ProviderCodex, wire.LoginDevice); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	st, err := r.s.CancelLogin(context.Background(), wire.ProviderCodex)
	if err != nil || st.Flow.State != wire.LoginCancelled || st.Flow.Installing || time.Since(before) > 2*time.Second {
		t.Fatalf("%v %+v in %s", err, st.Flow, time.Since(before))
	}
	if st, err = r.s.StartLogin(context.Background(), wire.ProviderCodex, wire.LoginDevice); err != nil || !st.Flow.Installing {
		t.Fatalf("%v %+v", err, st.Flow)
	}
	close(allow)
	r.wait(wire.ProviderCodex, wire.LoginAwaiting)
	if n := installs.Load(); n != 1 {
		t.Fatalf("%d installs", n)
	}
	_, _ = r.s.CancelLogin(context.Background(), wire.ProviderCodex)
}

// The request that started a sign-in may end (a phone's browser goes to sleep, a proxy's time runs out): the sign-in
// goes on, and the page finds it when it is back.
func TestFlowOutlivesItsRequest(t *testing.T) {
	r := newRig(t, "", "sleep 0.3\n"+codexDevice)
	ctx, gone := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer gone()
	st, err := r.s.StartLogin(ctx, wire.ProviderCodex, wire.LoginDevice)
	if err != nil || st.Flow == nil || st.Flow.State != wire.LoginStarting {
		t.Fatalf("%v %+v", err, st.Flow)
	}
	if f := r.wait(wire.ProviderCodex, wire.LoginAwaiting); f.ID != st.Flow.ID || f.UserCode == nil {
		t.Fatalf("%+v", f)
	}
	_ = os.WriteFile(filepath.Join(r.dir, "approved"), nil, 0o600)
	r.wait(wire.ProviderCodex, wire.LoginDone)
}
