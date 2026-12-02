package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

const (
	appConfirmationLifetime = 5 * time.Minute
	appConfirmationLimit    = 256
)

type connApproval struct {
	confirmed      bool
	session, nonce string
}

// Only the nonce leaves the runtime. Neither view code nor a replay can carry a pin into another operation.
type appConfirmations struct {
	mu      sync.Mutex
	pending map[string]appConfirmation
}

type appApprovalScope [sha256.Size]byte

type appConfirmation struct {
	scope   appApprovalScope
	pin     mcpconn.AccountPin
	expires time.Time
}

func appConfirmationScope(session, app, account, op, action string, query map[string]string, body json.RawMessage) appApprovalScope {
	raw, _ := json.Marshal([]any{session, app, account, op, action, query, body}) // body was decoded from JSON
	return sha256.Sum256(raw)
}

func (s *appConfirmations) keep(now time.Time, scope appApprovalScope, pin mcpconn.AccountPin) string {
	nonce := rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = make(map[string]appConfirmation)
	}
	var oldest string
	var first time.Time
	for k, v := range s.pending {
		if !now.Before(v.expires) {
			delete(s.pending, k)
		} else if oldest == "" || v.expires.Before(first) {
			oldest, first = k, v.expires
		}
	}
	if len(s.pending) >= appConfirmationLimit {
		delete(s.pending, oldest)
	}
	s.pending[nonce] = appConfirmation{scope: scope, pin: pin, expires: now.Add(appConfirmationLifetime)}
	return nonce
}

func (s *appConfirmations) take(now time.Time, nonce string, scope appApprovalScope) (mcpconn.AccountPin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pending[nonce]
	if !ok || !now.Before(p.expires) || p.scope != scope {
		return mcpconn.AccountPin{}, refuseWith(apps.CodePermissionDenied, "the confirmation no longer matches; review the action and try again", "")
	}
	delete(s.pending, nonce)
	return p.pin, nil
}
