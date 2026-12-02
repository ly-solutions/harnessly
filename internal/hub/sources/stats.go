package sources

import (
	"sort"
	"strings"
	"sync"

	"github.com/ly-solutions/harnessly/internal/hub/metrics"
)

// Alerts a pass of the rebinder raises (docs/hub/sources.md, «Наблюдаемость»).
const (
	AlertUnplaced    = "unplaced"     // a connection without a machine for longer than UnplacedAlert
	AlertStalled     = "stalled"      // a worker that makes no attempts (rebound)
	AlertServiceDown = "service_down" // the worker tries, the service does not answer (not rebound)
	AlertChainFull   = "chain_full"   // a source paused at the ceiling of its chain
)

// Alert is one condition the hub's operator should see.
type Alert struct {
	Kind       string `json:"kind"`
	Connection string `json:"connection"`
	Source     string `json:"source,omitempty"`
	Machine    string `json:"machine,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

// stats are the counters of this replica and the gauges of the last pass of the rebinder.
type stats struct {
	mu      sync.Mutex
	rebinds map[string]int64 // by reason
	commits map[string]int64 // by result
	events  map[string]int64 // by outcome
	calls   map[string]int64 // calls through the holder, by outcome
	hooks   map[string]int64 // requests to managed webhooks, by outcome
	// spoolCount and spoolBytes are the webhook bodies waiting in the spool (the last sweep).
	spoolCount, spoolBytes int64
	alerts                 []Alert
	chainMax               int
	unplaced               int
	perMach                map[string]int
	oauth                  map[string]int64 // requests to OAuth providers, by route and outcome
}

func (s *stats) count(m *map[string]int64, key string, n int64) {
	s.mu.Lock()
	if *m == nil {
		*m = map[string]int64{}
	}
	(*m)[key] += n
	s.mu.Unlock()
}

// Alerts are the conditions of the last pass of the rebinder.
func (s *Service) Alerts() []Alert {
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	return append([]Alert(nil), s.stats.alerts...)
}

// Rebinds is how many bindings this replica moved for a reason since it started.
func (s *Service) Rebinds(reason string) int64 {
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	return s.stats.rebinds[reason]
}

// Collect writes the gauges and counters of the sources for the hub's metrics.
func (s *Service) Collect(w *metrics.Writer) {
	st := &s.stats
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, k := range sortedKeys(st.rebinds) {
		w.Counter("source_rebinds_total", "Managed connections bound to another machine, by reason.", float64(st.rebinds[k]), "reason", k)
	}
	for _, k := range sortedKeys(st.commits) {
		w.Counter("source_commits_total", "Commits of managed sources, by result.", float64(st.commits[k]), "result", k)
	}
	for _, k := range sortedKeys(st.events) {
		w.Counter("source_events_total", "Events of commits of managed sources, by outcome.", float64(st.events[k]), "outcome", k)
	}
	for _, k := range sortedKeys(st.calls) {
		w.Counter("source_calls_total", "Calls of agents through the holder of a managed connection, by outcome.", float64(st.calls[k]), "outcome", k)
	}
	for _, k := range sortedKeys(st.hooks) {
		w.Counter("source_hooks_total", "Requests to managed webhooks, by outcome.", float64(st.hooks[k]), "outcome", k)
	}
	w.Gauge("source_spool_bodies", "Webhook bodies waiting in the spool for their holder.", float64(st.spoolCount))
	w.Gauge("source_spool_bytes", "Bytes of webhook bodies waiting in the spool.", float64(st.spoolBytes))
	for _, k := range sortedKeys(st.oauth) {
		route, outcome, _ := strings.Cut(k, "/")
		w.Counter("source_oauth_requests_total", "Requests to OAuth providers of managed connections, by route and outcome.", float64(st.oauth[k]), "route", route, "outcome", outcome)
	}
	byKind := map[string]int{}
	for _, a := range st.alerts {
		byKind[a.Kind]++
	}
	for _, k := range []string{AlertUnplaced, AlertStalled, AlertServiceDown, AlertChainFull} {
		w.Gauge("source_alerts", "Conditions of managed connections an operator should see, by kind.", float64(byKind[k]), "kind", k)
	}
	w.Gauge("source_connections_unplaced", "Managed connections waiting for a machine.", float64(st.unplaced))
	w.Gauge("source_chain_max", "The longest chain of unacknowledged frames a machine reported.", float64(st.chainMax))
	for _, m := range sortedKeys(st.perMach) {
		w.Gauge("source_bindings", "Managed connections bound to a machine.", float64(st.perMach[m]), "machine", m)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
