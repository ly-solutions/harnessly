package sources

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Reasons of a binding.
const (
	ReasonUnbound  = "unbound"   // the connection was bound nowhere
	ReasonRevoked  = "revoked"   // its machine was revoked, switched off or lost its owner
	ReasonNoAck    = "no_ack"    // the machine did not acknowledge the binding in time
	ReasonLinkDead = "link_dead" // the machine's link was dead for longer than the grace
	ReasonStalled  = "stalled"   // the worker made no attempt while the link was alive
)

// UnplacedAlert is how long a connection may wait for a machine before it is an alert.
const UnplacedAlert = 15 * time.Minute

// tickEvery is how often the leader looks at the bindings.
const tickEvery = 5 * time.Second

// Run is the rebinder, run by the leader of the replicas until ctx ends (leader.Lead).
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.leaderSince = s.now()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.leaderSince = time.Time{}
		s.mu.Unlock()
	}()
	if gone, err := s.RetireScoutTwins(ctx); err != nil && ctx.Err() == nil {
		s.log.Warn("scout twin connections not retired", "error", err)
	} else if len(gone) > 0 {
		s.log.Info("scout twin connections retired (HRN-1991)", "count", len(gone), "ids", gone)
	}
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("bindings not looked at", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// LeadSince sets when this replica began to lead, for Tick run without Run (a test, a command).
func (s *Service) LeadSince(at time.Time) {
	s.mu.Lock()
	s.leaderSince = at
	s.mu.Unlock()
}

type connRow struct {
	Connection
	BindingRow
}

type beatRow struct {
	at   int64
	beat hubproto.Beat
}

// Tick looks at every managed connection once and binds again what has to move (docs/hub/sources.md, «Перепривязка»).
func (s *Service) Tick(ctx context.Context) error {
	now := s.now()
	s.mu.Lock()
	if s.leaderSince.IsZero() {
		s.leaderSince = now
	}
	since := s.leaderSince
	s.mu.Unlock()

	if err := s.sweepSpool(ctx); err != nil {
		s.log.Warn("webhook spool not swept", "error", err)
	}
	conns, err := s.managed(ctx)
	if err != nil {
		return err
	}
	beats, err := s.beats(ctx)
	if err != nil {
		return err
	}
	machines := map[string]*store.Machine{}
	machine := func(id string) *store.Machine {
		if m, ok := machines[id]; ok {
			return m
		}
		m, err := s.db.S().MachineByID(ctx, id)
		if err != nil {
			machines[id] = nil
			return nil
		}
		machines[id] = &m
		return &m
	}
	count := map[string]int{}
	for _, c := range conns {
		if c.Machine != "" {
			count[c.Machine]++
		}
	}
	var alerts []Alert
	chainMax, unplaced := 0, 0
	for _, b := range beats {
		for _, src := range b.beat.Sources {
			chainMax = max(chainMax, src.Chain)
		}
	}
	for _, c := range conns {
		reason, al := s.why(ctx, c, now, since, machine, beats)
		alerts = append(alerts, al...)
		if reason == "" {
			continue
		}
		exclude := []string{}
		if c.Machine != "" && reason != ReasonUnbound {
			exclude = append(exclude, c.Machine)
		}
		target, need := s.place(ctx, c, exclude, count, machine, beats, now)
		if target == "" && (reason == ReasonNoAck || reason == ReasonStalled) && s.candidate(ctx, c, c.Machine, machine, beats) {
			// No other machine: binding the same one again restarts its worker.
			target = c.Machine
		}
		if target == "" {
			unplaced++
			s.wait(ctx, c, need)
			if c.Machine == "" || reason == ReasonRevoked || reason == ReasonLinkDead {
				if waited := now.Sub(time.UnixMilli(max(c.BoundAt, c.CreatedAt.UnixMilli()))); waited > UnplacedAlert {
					alerts = append(alerts, Alert{Kind: AlertUnplaced, Connection: c.ID, Machine: c.Machine, Detail: need})
				}
			}
			continue
		}
		if _, err := s.Bind(ctx, c.ID, target, reason); err != nil {
			s.log.Warn("connection not bound", "connection", c.ID, "machine", target, "error", err)
			continue
		}
		if c.Machine != "" {
			count[c.Machine]--
		}
		count[target]++
	}
	s.stats.mu.Lock()
	s.stats.alerts, s.stats.chainMax, s.stats.unplaced = alerts, chainMax, unplaced
	s.stats.perMach = map[string]int{}
	for m, n := range count {
		if m != "" && n > 0 {
			s.stats.perMach[m] = n
		}
	}
	s.stats.mu.Unlock()
	for _, a := range alerts {
		s.log.Warn("managed connection needs attention", "kind", a.Kind, "connection", a.Connection, "source", a.Source, "machine", a.Machine, "detail", a.Detail)
	}
	s.oauthTick(ctx)
	return nil
}

// why says whether a connection has to move now, and what an operator should see about it.
func (s *Service) why(ctx context.Context, c connRow, now, since time.Time, machine func(string) *store.Machine, beats map[string]beatRow) (string, []Alert) {
	if c.SourceClass == hubproto.ClassExclusive {
		return s.whyExclusive(ctx, c, now, since, machine, beats)
	}
	if c.Machine == "" {
		return ReasonUnbound, nil
	}
	m := machine(c.Machine)
	if m == nil || m.RevokedAt != nil || m.DisabledAt != nil {
		return ReasonRevoked, nil
	}
	if st, err := s.db.S().MachinePerson(ctx, *m); err != nil || st != store.PersonOK {
		return ReasonRevoked, nil
	}
	if c.AckedAt == 0 && now.Sub(laterOf(time.UnixMilli(c.BoundAt), since)) > AckGrace {
		return ReasonNoAck, nil
	}
	grace := Grace
	if c.SourceClass == hubproto.ClassAck {
		grace = AckClassGrace
	}
	if s.link == nil || !s.link.Online(c.Machine) {
		// After the hub itself was down the count starts no earlier than 2 × grace after this replica began to lead:
		// the machines need that long to come back, and a hub that was away must not move them all.
		seen := time.Time{}
		if m.LastSeenAt != nil {
			seen = *m.LastSeenAt
		}
		if b, ok := beats[c.Machine]; ok {
			seen = laterOf(seen, time.UnixMilli(b.at))
		}
		start := laterOf(seen, since.Add(2*grace))
		if now.Sub(start) > grace {
			return ReasonLinkDead, nil
		}
		return "", nil
	}
	if c.AckedAt == 0 || c.SourceClass != hubproto.ClassCursor {
		return "", nil
	}
	srcs, err := s.Sources(ctx, c.ID)
	if err != nil {
		return "", nil
	}
	b := beats[c.Machine]
	var alerts []Alert
	stalled := false
	for _, src := range srcs {
		if !src.Enabled || src.ApprovedVersion == "" {
			continue
		}
		var e *hubproto.BeatSource
		for i := range b.beat.Sources {
			if b.beat.Sources[i].Source == src.ID && b.beat.Sources[i].Epoch == c.Epoch {
				e = &b.beat.Sources[i]
			}
		}
		last, lastOK, every := c.AckedAt, int64(0), int64(60)
		if e != nil {
			last, lastOK = max(e.LastAttempt, c.AckedAt), e.LastOK
			if e.Every > 0 {
				every = e.Every
			}
			if e.Status == hubproto.SourcePaused {
				alerts = append(alerts, Alert{Kind: AlertChainFull, Connection: c.ID, Source: src.ID, Machine: c.Machine, Detail: "chain " + strconv.Itoa(e.Chain)})
				continue
			}
		}
		limit := min(3*time.Duration(every)*time.Second, StallMax)
		if now.Sub(laterOf(time.UnixMilli(last), since)) > limit {
			stalled = true
			alerts = append(alerts, Alert{Kind: AlertStalled, Connection: c.ID, Source: src.ID, Machine: c.Machine})
			continue
		}
		if e != nil && now.Sub(time.UnixMilli(max(lastOK, c.AckedAt))) > limit {
			// The worker tries and the service does not answer: not the machine's fault, nothing moves.
			alerts = append(alerts, Alert{Kind: AlertServiceDown, Connection: c.ID, Source: src.ID, Machine: c.Machine, Detail: e.LastError})
		}
	}
	if stalled {
		return ReasonStalled, alerts
	}
	return "", alerts
}

// WaitingMachine starts the waiting of an exclusive connection whose machine is away: it moves by hand only.
const WaitingMachine = "ждёт машину "

// whyExclusive is why for an exclusive connection (stage 5): pinned to its machine, placed only the first time (on the
// machine it was made on, when it names one), never moved by the hub. Its machine away (gone, revoked, the link dead
// longer than grace) makes it wait for that machine, with an alert after UnplacedAlert; the person moves it by hand
// (Move). Back online, the wait is over.
func (s *Service) whyExclusive(ctx context.Context, c connRow, now, since time.Time, machine func(string) *store.Machine, beats map[string]beatRow) (string, []Alert) {
	if c.Machine == "" {
		return ReasonUnbound, nil
	}
	m := machine(c.Machine)
	away := m == nil || m.RevokedAt != nil || m.DisabledAt != nil
	if !away && (s.link == nil || !s.link.Online(c.Machine)) {
		seen := time.Time{}
		if m.LastSeenAt != nil {
			seen = *m.LastSeenAt
		}
		if b, ok := beats[c.Machine]; ok {
			seen = laterOf(seen, time.UnixMilli(b.at))
		}
		away = now.Sub(laterOf(seen, since.Add(2*Grace))) > Grace
	}
	if !away {
		if c.Waiting != "" {
			s.wait(ctx, c, "")
		}
		return "", nil
	}
	name := c.Machine
	if m != nil && m.Name != "" {
		name = m.Name
	}
	s.wait(ctx, c, WaitingMachine+name)
	var alerts []Alert
	if since := laterOf(time.UnixMilli(max(c.BoundAt, c.AckedAt)), since); now.Sub(since) > UnplacedAlert {
		alerts = append(alerts, Alert{Kind: AlertUnplaced, Connection: c.ID, Machine: c.Machine, Detail: WaitingMachine + name})
	}
	return "", alerts
}

// place chooses the machine a connection goes to (docs/hub/sources.md, «Размещение»): the owner's machines that speak
// the protocol, are online and meet its requirements; the current one first, then the one it was made on, then the
// least loaded. A machine it left less than ReturnEvery ago is not taken back. need says what is missing when none is.
func (s *Service) place(ctx context.Context, c connRow, exclude []string, count map[string]int, machine func(string) *store.Machine, beats map[string]beatRow, now time.Time) (string, string) {
	q, arg := `SELECT m.id FROM machines m JOIN executor_beats e ON e.machine_id = m.id
		WHERE m.created_by = ? AND m.revoked_at IS NULL AND m.disabled_at IS NULL ORDER BY m.id`, c.Owner
	if c.Scope == ScopeOrg {
		// A connection of the organization (a service account) runs on the organization's builders.
		q, arg = `SELECT m.id FROM machines m JOIN executor_beats e ON e.machine_id = m.id JOIN spaces sp ON sp.id = m.space_id
			JOIN machine_builders b ON b.machine_id = m.id
			WHERE sp.org_id = ? AND b.role = 'builder' AND m.revoked_at IS NULL AND m.disabled_at IS NULL ORDER BY m.id`, c.Org
	}
	rows, err := s.db.Query(ctx, q, arg)
	if err != nil {
		return "", "the owner's machines are not read"
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return "", "the owner's machines are not read"
	}
	var cands []string
	for _, id := range ids {
		if slices.Contains(exclude, id) {
			continue
		}
		if c.SourceClass == hubproto.ClassExclusive && c.Origin != "" && id != c.Origin {
			continue // an exclusive connection is placed only on the machine it was made on
		}
		if id == c.Prev && now.Sub(time.UnixMilli(c.ReboundAt)) < ReturnEvery {
			continue
		}
		if s.candidate(ctx, c, id, machine, beats) {
			cands = append(cands, id)
		}
	}
	if len(cands) == 0 {
		need := "an online machine of the owner with harnessly that runs managed connections"
		if c.Scope == ScopeOrg {
			need = "an online builder machine of the organization that runs managed connections"
		}
		if req := s.requires(ctx, c); len(req) > 0 {
			need += " and " + strings.Join(req, ", ")
		}
		if c.SourceClass == hubproto.ClassExclusive && c.Origin != "" {
			need = WaitingMachine + c.Origin
		}
		return "", need
	}
	slices.SortStableFunc(cands, func(a, b string) int {
		rank := func(id string) int {
			switch id {
			case c.Machine:
				return 0
			case c.Origin:
				return 1
			}
			return 2
		}
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return count[a] - count[b]
	})
	return cands[0], ""
}

// candidate says whether a machine may take a connection now: the owner's, accepted, online, meeting its requirements.
func (s *Service) candidate(ctx context.Context, c connRow, id string, machine func(string) *store.Machine, beats map[string]beatRow) bool {
	if id == "" {
		return false
	}
	m := machine(id)
	if m == nil || m.RevokedAt != nil || m.DisabledAt != nil {
		return false
	}
	if c.Scope == ScopeOrg {
		if !s.orgBuilder(ctx, c.Org, *m) {
			return false
		}
	} else {
		if m.CreatedBy != c.Owner {
			return false
		}
		if st, err := s.db.S().MachinePerson(ctx, *m); err != nil || st != store.PersonOK {
			return false
		}
	}
	if s.link == nil || !s.link.Online(id) {
		return false
	}
	b, ok := beats[id]
	if !ok {
		return false
	}
	return satisfies(s.requires(ctx, c), id, b.beat.Caps)
}

// orgBuilder says the machine is a builder of the organization: its tenant is the organization's and its role in the
// pool is builder.
func (s *Service) orgBuilder(ctx context.Context, org string, m store.Machine) bool {
	if org == "" || m.SpaceID == "" {
		return false
	}
	var n int
	err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM spaces sp JOIN machine_builders b ON b.machine_id = ? WHERE sp.id = ? AND sp.org_id = ? AND b.role = 'builder'`,
		m.ID, m.SpaceID, org).Scan(&n)
	return err == nil && n > 0
}

// requires is what a connection needs of a machine: its own requirements and those of its sources' approved versions
// (a spec's "requires").
func (s *Service) requires(ctx context.Context, c connRow) []string {
	out := slices.Clone(c.Requires)
	rows, err := s.db.Query(ctx, `SELECT v.spec FROM sources src JOIN source_versions v ON v.source_id = src.id AND v.hash = src.approved_version
		WHERE src.connection_id = ? AND src.enabled = 1`, c.ID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var spec struct {
			Requires []string `json:"requires"`
		}
		if json.Unmarshal([]byte(raw), &spec) == nil {
			for _, r := range spec.Requires {
				if !slices.Contains(out, r) {
					out = append(out, r)
				}
			}
		}
	}
	return out
}

// satisfies checks a connection's requirements against a machine: machine:<id> names it, engine>=N asks for a protocol
// version, anything else must be among the machine's capabilities.
func satisfies(reqs []string, id string, caps []string) bool {
	for _, r := range reqs {
		switch {
		case strings.HasPrefix(r, "machine:"):
			if strings.TrimPrefix(r, "machine:") != id {
				return false
			}
		case strings.HasPrefix(r, "engine>="):
			n, err := strconv.Atoi(strings.TrimPrefix(r, "engine>="))
			if err != nil || n > 1 {
				return false
			}
		default:
			if !slices.Contains(caps, r) {
				return false
			}
		}
	}
	return true
}

// wait keeps why a connection has no machine, for the page and the alert.
func (s *Service) wait(ctx context.Context, c connRow, need string) {
	if c.Waiting == need {
		return
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO connection_bindings (connection_id, waiting) VALUES (?, ?) ON CONFLICT (connection_id) DO UPDATE SET waiting = excluded.waiting`, c.ID, need); err != nil {
		s.log.Warn("waiting not kept", "connection", c.ID, "error", err)
	}
}

func (s *Service) managed(ctx context.Context) ([]connRow, error) {
	rows, err := s.db.Query(ctx, `SELECT c.id, c.scope, c.owner_id, c.org_id, c.space_id, c.kind, c.name, c.config, c.source_class, c.requires, c.origin, c.version, c.managed, c.created_at,
		COALESCE(b.machine_id, ''), COALESCE(b.epoch, 0), COALESCE(b.bound_at, 0), COALESCE(b.acked_at, 0), COALESCE(b.prev_machine, ''), COALESCE(b.rebound_at, 0), COALESCE(b.reason, ''), COALESCE(b.waiting, '')
		FROM connections c LEFT JOIN connection_bindings b ON b.connection_id = c.id WHERE c.managed = 1 ORDER BY c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []connRow
	for rows.Next() {
		var r connRow
		var cfg, req string
		var managed int
		var created int64
		if err := rows.Scan(&r.ID, &r.Scope, &r.Owner, &r.Org, &r.Space, &r.Kind, &r.Name, &cfg, &r.SourceClass, &req, &r.Origin, &r.Version, &managed, &created,
			&r.Machine, &r.Epoch, &r.BoundAt, &r.AckedAt, &r.Prev, &r.ReboundAt, &r.Reason, &r.Waiting); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(cfg), &r.Config)
		_ = json.Unmarshal([]byte(req), &r.Requires)
		r.Managed, r.CreatedAt, r.BindingRow.Connection = managed == 1, time.UnixMilli(created).UTC(), r.ID
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) beats(ctx context.Context) (map[string]beatRow, error) {
	rows, err := s.db.Query(ctx, `SELECT machine_id, beat, at FROM executor_beats`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]beatRow{}
	for rows.Next() {
		var id, raw string
		var b beatRow
		if err := rows.Scan(&id, &raw, &b.at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &b.beat); err != nil && !errors.Is(err, context.Canceled) {
			b.beat = hubproto.Beat{}
		}
		out[id] = b
	}
	return out, rows.Err()
}

func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
