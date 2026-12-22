package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/limits"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The limits of the machine's accounts asked again: by the person who looks at them, and after a sign-in.
//
//	POST <platform>/limits/refresh  {accounts: ["claude", "codex", "cx-…", "api:glm/<id>"]}
//	     -> {accounts: [{key, state: read|wait|failed|expired|none, nextAt?}]}
//
// An empty list asks for every account. The pace is the provider's (internal/limits/refresh.go), so a press that comes
// too soon asks nobody and says when it may. The numbers themselves are in GET <platform>/machines, as always.

const (
	limitsRefreshBodyMax = 8 << 10
	limitsRefreshMax     = 64
	limitsRefreshTimeout = 45 * time.Second
)

// ownSignIns are the accounts of the agents themselves, the ones of rate-limits.json.
var ownSignIns = []string{"claude", "codex", "antigravity"}

// limitsDesk holds the askers of this runtime: the pollers of the agents' own accounts while the core runs, and the
// other accounts' (more sign-ins of Codex, subscriptions, providers by API).
type limitsDesk struct {
	own   atomic.Pointer[limits.Pollers]
	other atomic.Pointer[limits.Profiles]
}

var limitsAskers limitsDesk

// refresh asks for the accounts side by side, one request at a time to each provider's pace.
func (l *limitsDesk) refresh(ctx context.Context, keys []string) []limits.Asked {
	own, other := l.own.Load(), l.other.Load()
	if len(keys) == 0 {
		keys = slices.Clone(ownSignIns)
		if other != nil {
			for _, a := range other.Accounts() {
				keys = append(keys, a.Key())
			}
		}
	}
	out := make([]limits.Asked, len(keys))
	var wg sync.WaitGroup
	for i, key := range keys {
		out[i] = limits.Asked{Key: key, State: limits.AskedNone}
		wg.Add(1)
		safego.Go("limits refresh", func() {
			defer wg.Done()
			switch {
			case slices.Contains(ownSignIns, key):
				if own != nil {
					out[i] = own.Refresh(ctx, key)
				}
			case other != nil:
				out[i] = other.RefreshAccount(ctx, key)
			}
		})
	}
	wg.Wait()
	return out
}

// signedIn is told after a sign-in or a sign-out of an agent's own account; it returns at once.
func (l *limitsDesk) signedIn(p wire.Provider) {
	if own := l.own.Load(); own != nil {
		safego.Go("limits of a new sign-in", func() {
			ctx, cancel := context.WithTimeout(context.Background(), limitsRefreshTimeout)
			defer cancel()
			own.AccountChanged(ctx, string(p))
		})
	}
}

// accountSignedIn is signedIn for an account kept beside the agents' own.
func (l *limitsDesk) accountSignedIn(key string) {
	if other := l.other.Load(); other != nil {
		safego.Go("limits of a new sign-in", func() {
			ctx, cancel := context.WithTimeout(context.Background(), limitsRefreshTimeout)
			defer cancel()
			other.AccountChanged(ctx, key)
		})
	}
}

func limitsRefreshRoute(d deps) gate.Route {
	return gate.Route{
		Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/limits/refresh") },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				peerJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
				return
			}
			if sameorigin.Refuse(w, r) {
				return
			}
			if !d.SessionOK(r) {
				peerJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
				return
			}
			var in struct {
				Accounts []string `json:"accounts"`
			}
			raw, err := io.ReadAll(io.LimitReader(r.Body, limitsRefreshBodyMax+1))
			if err != nil || len(raw) > limitsRefreshBodyMax || (len(raw) > 0 && json.Unmarshal(raw, &in) != nil) || len(in.Accounts) > limitsRefreshMax {
				peerJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
				return
			}
			slices.Sort(in.Accounts)
			// A page that closed does not break off a request whose answer the next page needs.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), limitsRefreshTimeout)
			defer cancel()
			peerJSON(w, http.StatusOK, map[string]any{"accounts": limitsAskers.refresh(ctx, slices.Compact(in.Accounts))})
		}),
	}
}
