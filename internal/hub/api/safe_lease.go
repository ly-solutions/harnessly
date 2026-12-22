package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/hubsafe"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// The leases of the hub's safe (docs/safe.md, "One machine at a time"): a service with one-time refresh tokens takes a
// renewal from one machine only, so the machine holds the secret's lease while it asks the service and writes the new
// sign-in under it. A lease is a row of job_leases, so the replicas of a hub agree on it.

const (
	// safeLeaseTTL outlives the longest renewal: the read, the service's answer (30 s) and the write.
	safeLeaseTTL = 2 * time.Minute
	// safeWriteMax bounds the write under a lease. safeWriteHold outlives it: for that long nobody takes the lease from
	// the writer, not even by force, so a write that was let through is never the older one of two.
	safeWriteMax  = 15 * time.Second
	safeWriteHold = 25 * time.Second
)

var holderRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

func isLeaseOp(op string) bool {
	return op == hubproto.SecretsLease || op == hubproto.SecretsSwap || op == hubproto.SecretsRelease
}

func (h *Hub) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func safeLeaseName(owner, name string) string { return "safe:" + owner + ":" + name }

// safeWriting takes the right to change the secret for the length of one write; done gives it back.
func (h *Hub) safeWriting(ctx context.Context, lease string) (done func(), err error) {
	st, key, me := h.db.S(), lease+":write", link.NewID()
	ok, err := st.TakeLease(ctx, key, me, h.clock(), safeWriteHold)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &secrets.Refusal{Reason: secrets.ReasonBusy, Err: errors.New("another write of this secret is on its way")}
	}
	return func() { _ = st.ReleaseLease(context.WithoutCancel(ctx), key, me) }, nil
}

// safeLease serves lease, swap and release for a machine of owner.
func (h *Hub) safeLease(ctx context.Context, broker *hubsafe.Broker, owner string, req hubproto.SecretsRequest) (state string, err error) {
	switch {
	case !secrets.ValidName(req.Name):
		return "", &secrets.Refusal{Reason: secrets.ReasonBadName}
	case req.Person == "" || !holderRe.MatchString(req.Holder):
		return "", &secrets.Refusal{Reason: secrets.ReasonFailed, Err: errors.New("a lease needs the person and a holder")}
	}
	st, lease := h.db.S(), safeLeaseName(owner, req.Name)
	switch req.Op {
	case hubproto.SecretsRelease:
		return "", st.ReleaseLease(ctx, lease, req.Holder)
	case hubproto.SecretsLease:
		if req.Force {
			done, err := h.safeWriting(ctx, lease)
			if secrets.ReasonOf(err) == secrets.ReasonBusy {
				return hubproto.LeaseBusy, nil
			}
			if err != nil {
				return "", err
			}
			defer done()
			return hubproto.LeaseGranted, st.StealLease(ctx, lease, req.Holder, h.clock(), safeLeaseTTL)
		}
		ok, expired, err := st.ClaimLease(ctx, lease, req.Holder, h.clock(), safeLeaseTTL)
		switch {
		case err != nil:
			return "", err
		case ok:
			return hubproto.LeaseGranted, nil
		case expired:
			return hubproto.LeaseAbandoned, nil
		}
		return hubproto.LeaseBusy, nil
	}
	done, err := h.safeWriting(ctx, lease)
	if err != nil {
		return "", err
	}
	defer done()
	ok, err := st.HoldLease(ctx, lease, req.Holder, h.clock(), safeLeaseTTL)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", &secrets.Refusal{Reason: secrets.ReasonLeaseLost, Err: errors.New("the lease is somebody else's by now")}
	}
	wctx, cancel := context.WithTimeout(ctx, safeWriteMax)
	defer cancel()
	if _, _, err := broker.Do(wctx, owner, hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: req.Name, Data: req.Data}); err != nil {
		return "", err
	}
	return "", st.ReleaseLease(ctx, lease, req.Holder)
}

// safeForget deletes a secret with its lease, so a renewal that was on its way does not bring the secret back.
func (h *Hub) safeForget(ctx context.Context, broker *hubsafe.Broker, owner string, req hubproto.SecretsRequest) error {
	if secrets.ValidName(req.Name) {
		lease := safeLeaseName(owner, req.Name)
		done, err := h.safeWriting(ctx, lease)
		if secrets.ReasonOf(err) == secrets.ReasonBusy {
			return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: err}
		}
		if err != nil {
			return err
		}
		defer done()
		if err := h.db.S().DropLease(ctx, lease); err != nil {
			return err
		}
	}
	_, _, err := broker.Do(ctx, owner, req)
	return err
}

func writeLease(w http.ResponseWriter, state string) error {
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, hubproto.SecretsAnswer{Lease: state})
	return nil
}
