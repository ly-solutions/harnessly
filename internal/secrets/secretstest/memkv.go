// Package secretstest has a Vault-compatible store in memory for the tests of the safe's servers.
package secretstest

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// MemKV is a secrets.KV in memory: paths as keys, List answering like a KV mount (folders end in "/").
type MemKV struct {
	mu   sync.Mutex
	Data map[string]map[string]string
	// Down makes every call refused as unavailable.
	Down bool
	// Now is the clock of the leases; nil means time.Now.
	Now    func() time.Time
	leases map[string]lease
}

type lease struct {
	holder string
	until  time.Time
}

// LeaseTTL is how long a lease of MemKV lasts, as on the hub.
const LeaseTTL = 2 * time.Minute

// New is an empty store.
func New() *MemKV { return &MemKV{Data: map[string]map[string]string{}} }

var (
	_ secrets.KV     = (*MemKV)(nil)
	_ secrets.Leaser = (*MemKV)(nil)
)

func (m *MemKV) clock() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Lease, Swap and Release answer as the hub does (internal/hub/api/safe_lease.go).
func (m *MemKV) Lease(_ context.Context, p, holder string, force bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Down {
		return "", down()
	}
	l, ok := m.leases[p]
	switch {
	case !ok, l.holder == holder, force:
		if m.leases == nil {
			m.leases = map[string]lease{}
		}
		m.leases[p] = lease{holder, m.clock().Add(LeaseTTL)}
		return hubproto.LeaseGranted, nil
	case l.until.After(m.clock()):
		return hubproto.LeaseBusy, nil
	}
	return hubproto.LeaseAbandoned, nil
}

func (m *MemKV) Swap(_ context.Context, p, holder string, d map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Down {
		return down()
	}
	if m.leases[p].holder != holder {
		return &secrets.Refusal{Reason: secrets.ReasonLeaseLost, Err: errors.New("the lease is somebody else's by now")}
	}
	m.Data[p] = d
	delete(m.leases, p)
	return nil
}

func (m *MemKV) Release(_ context.Context, p, holder string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Down {
		return down()
	}
	if m.leases[p].holder == holder {
		delete(m.leases, p)
	}
	return nil
}

func down() error {
	return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("down")}
}

func (m *MemKV) Read(_ context.Context, p string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Down {
		return nil, down()
	}
	d, ok := m.Data[p]
	if !ok {
		return nil, &secrets.Refusal{Reason: secrets.ReasonNotFound, Err: errors.New("no such path")}
	}
	out := map[string]string{}
	for k, v := range d {
		out[k] = v
	}
	return out, nil
}

func (m *MemKV) Write(ctx context.Context, p string, d map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Down {
		return down()
	}
	if _, taken := m.Data[p]; taken && secrets.OnlyNew(ctx) {
		return &secrets.Refusal{Reason: secrets.ReasonExists, Err: errors.New("the name is taken")}
	}
	m.Data[p] = d
	return nil
}

func (m *MemKV) Delete(_ context.Context, p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Down {
		return down()
	}
	delete(m.Data, p)
	delete(m.leases, p)
	return nil
}

func (m *MemKV) List(_ context.Context, p string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Down {
		return nil, down()
	}
	seen := map[string]bool{}
	for k := range m.Data {
		if rest, ok := strings.CutPrefix(k, p+"/"); ok {
			if i := strings.Index(rest, "/"); i >= 0 {
				seen[rest[:i+1]] = true
			} else {
				seen[rest] = true
			}
		}
	}
	if len(seen) == 0 {
		return nil, &secrets.Refusal{Reason: secrets.ReasonNotFound, Err: errors.New("no such folder")}
	}
	out := []string{}
	for k := range seen {
		out = append(out, k)
	}
	return out, nil
}
