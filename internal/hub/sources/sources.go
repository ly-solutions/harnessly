// Package sources keeps the connections and their sources of events in the hub and binds each managed connection to
// one machine that runs it (docs/hub/sources.md). The hub owns the definitions, the state and the placement;
// a machine is the hands: losing it loses neither a connection nor a trigger.
//
// A binding has an epoch, counted on with every new binding; a machine commits a source's frames with the epoch it
// holds and the hub's seq it builds on (CAS), and the hub sets the owner of every event from the binding. The machine
// talks to the hub in signed POST /agent/sources (the beat, the acknowledgements of bindings and the commits in one
// request); the hub tells it over the link (conn.bind, conn.sync) and in the answer to each beat. A connection that is
// not managed is the machine's own, as before.
package sources

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Link is what the service needs of the machines' links: whether a machine is online on any replica, and a call to it.
type Link interface {
	Online(machineID string) bool
	Do(ctx context.Context, machineID, op string, params any, timeout time.Duration) (json.RawMessage, error)
}

// Deps are what the service is made of.
type Deps struct {
	DB  *store.DB
	Bus *eventbus.Bus
	// Link reaches the machines; nil in a test of the store alone.
	Link Link
	// MasterKey seals the memos of sources (the hub's own secret); nil keeps no memo.
	MasterKey []byte
	Log       *slog.Logger
	Now       func() time.Time
	// Secret reads a secret of an owner's safe by its name (a managed webhook's signing secret); ErrNotFound when it is
	// not there. nil: managed webhooks are not taken.
	Secret func(ctx context.Context, owner, name string) (string, error)
	// NoSpool says an organization keeps no webhook bodies in the hub (its flag hooks.nospool).
	NoSpool func(ctx context.Context, org string) bool
	// OAuth is how the hub reaches OAuth providers itself (route direct); CallbackURL is where the providers send the
	// person back after a sign-in (<hub>/oauth/callback).
	OAuth       OAuthNet
	CallbackURL string
	// Transport reaches a machine's runtime through a tunnel of its link (on this replica or over the owner replica's
	// hop): where the hub reads an answer of a call too large for a frame. nil: such answers are refused.
	Transport func(machine string) http.RoundTripper
	// LocalTools says a person's machine may publish its connections with their keys left on it (the rollout
	// switch connections-local-tools). nil: publish_local is refused.
	LocalTools func(ctx context.Context, by Caller) bool
	ScoutLocal func(ctx context.Context, by Caller) bool
}

// Timings of the protocol (docs/hub/sources.md, «Перепривязка»).
const (
	// Grace is how long a holder's link may be dead before a cursor connection moves.
	Grace = 2 * time.Minute
	// AckGrace is how long a binding waits for the machine's acknowledgement before it is chosen again.
	AckGrace = 30 * time.Second
	// AckClassGrace is Grace for an ack source.
	AckClassGrace = 10 * time.Minute
	// StallMax bounds how long a worker may make no attempt (3 × its interval, at most this).
	StallMax = 15 * time.Minute
	// ReturnEvery is how often a connection may go back to the machine it left.
	ReturnEvery = 30 * time.Minute
	// callTimeout bounds conn.bind and conn.sync.
	callTimeout = 10 * time.Second
)

// Service is the connections and sources of one hub.
type Service struct {
	db    *store.DB
	bus   *eventbus.Bus
	link  Link
	log   *slog.Logger
	now   func() time.Time
	memo  *sealer
	stats stats

	secret      func(ctx context.Context, owner, name string) (string, error)
	noSpool     func(ctx context.Context, org string) bool
	oauthNet    OAuthNet
	oauthHTTP   *http.Client
	callbackURL string
	transport   func(machine string) http.RoundTripper
	localTools  func(ctx context.Context, by Caller) bool
	scoutLocal  func(context.Context, Caller) bool

	mu sync.Mutex
	// leaderSince is when this replica began to lead the rebinding (zero while it does not).
	leaderSince time.Time
	// route says whom the events of an organization's connection go to (UseRouter).
	route Router
	// swept is when the spool was last swept.
	swept time.Time
}

func msNow(s *Service) int64 { return store.Ms(s.now()) }

// New makes the service.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{db: d.DB, bus: d.Bus, link: d.Link, log: d.Log.With("part", "sources"), now: d.Now, memo: newSealer(d.MasterKey),
		secret: d.Secret, noSpool: d.NoSpool,
		oauthNet: d.OAuth, oauthHTTP: d.OAuth.client(), callbackURL: d.CallbackURL, transport: d.Transport,
		localTools: d.LocalTools, scoutLocal: d.ScoutLocal}
}

// ErrNotFound is a connection or a source that is not there.
var ErrNotFound = errors.New("sources: not found")

// ErrInvalid wraps a refusal of what a caller asked.
var ErrInvalid = errors.New("sources: invalid")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Connection is one connection as the hub keeps it.
type Connection struct {
	ID          string            `json:"id"`
	Scope       string            `json:"scope"`
	Owner       string            `json:"owner"`
	Org         string            `json:"org,omitempty"`
	Space       string            `json:"space,omitempty"`
	Kind        string            `json:"kind"`
	Name        string            `json:"name,omitempty"`
	Config      map[string]string `json:"config,omitempty"`
	SourceClass string            `json:"sourceClass"`
	Requires    []string          `json:"requires,omitempty"`
	Origin      string            `json:"origin,omitempty"`
	Version     int64             `json:"version"`
	Managed     bool              `json:"managed"`
	CreatedAt   time.Time         `json:"createdAt"`
	// Auth is how the holder signs in: the kind, the header and the name of the owner's secret in the hub's safe.
	Auth Auth `json:"auth"`
}

// Source is one source of a connection.
type Source struct {
	ID              string `json:"id"`
	Connection      string `json:"connection"`
	Owner           string `json:"owner"`
	Enabled         bool   `json:"enabled"`
	ApprovedVersion string `json:"approvedVersion,omitempty"`
	StartMode       string `json:"startMode,omitempty"`
}

// Scopes of a connection: a person's own, or the organization's (a service account of a trigger template, HRN-1819:
// it runs on the organization's builders and its events go to the members the template routes them to).
const (
	ScopeUser = "user"
	ScopeOrg  = "org"
)

// Kinds of a connection.
var kinds = []string{"mcp", "api", "connector"}

// CreateConnection keeps a new connection; it is not managed until SetManaged says so.
func (s *Service) CreateConnection(ctx context.Context, c Connection) (Connection, error) {
	if c.Owner == "" || !slices.Contains(kinds, c.Kind) {
		return c, invalid("a connection needs an owner and a kind (mcp, api, connector)")
	}
	if c.Scope == "" {
		c.Scope = ScopeUser
	}
	if c.Scope != ScopeUser && c.Scope != ScopeOrg {
		return c, invalid("scope %q: user or org", c.Scope)
	}
	if c.Scope == ScopeOrg && c.Org == "" {
		return c, invalid("a connection of an organization names the organization")
	}
	if c.SourceClass == "" {
		c.SourceClass = hubproto.ClassCursor
	}
	if !slices.Contains([]string{hubproto.ClassCursor, hubproto.ClassAck, hubproto.ClassExclusive}, c.SourceClass) {
		return c, invalid("source class %q", c.SourceClass)
	}
	if c.ID == "" {
		c.ID = "conn_" + store.RandomBase32(12)
	}
	if c.Config == nil {
		c.Config = map[string]string{}
	}
	if c.Requires == nil {
		c.Requires = []string{}
	}
	if c.Auth.Kind == "" {
		c.Auth.Kind = hubproto.AuthNone
	}
	if err := c.Auth.valid(); err != nil {
		return c, err
	}
	cfg, _ := json.Marshal(c.Config)
	req, _ := json.Marshal(c.Requires)
	auth, _ := json.Marshal(c.Auth)
	now := s.now()
	c.Version, c.CreatedAt = 1, now.UTC().Truncate(time.Millisecond)
	_, err := s.db.Exec(ctx, `INSERT INTO connections (id, scope, owner_id, org_id, space_id, kind, name, config, auth, source_class, requires, origin, version, managed, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)`,
		c.ID, c.Scope, c.Owner, c.Org, c.Space, c.Kind, c.Name, string(cfg), string(auth), c.SourceClass, string(req), c.Origin, boolInt(c.Managed), store.Ms(now), store.Ms(now))
	return c, err
}

// SetManaged switches the hub's running of a connection on or off. Off, the connection leaves its machine's list of
// bindings at its next beat, and the machine stops it; the binding row stays for the way back.
func (s *Service) SetManaged(ctx context.Context, id string, managed bool) error {
	res, err := s.db.Exec(ctx, `UPDATE connections SET managed = ?, updated_at = ? WHERE id = ?`, boolInt(managed), store.Ms(s.now()), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if managed {
		// The owner's machines that were told nothing so far (Connected) hear their list now, and beat from then on.
		if c, err := s.Connection(ctx, id); err == nil {
			if c.Scope == ScopeOrg {
				s.syncOrgBuilders(ctx, c.Org)
			} else {
				s.syncOwner(ctx, c.Owner)
			}
		}
	}
	return nil
}

// syncOwner sends each online executor of an owner its list of bindings.
func (s *Service) syncOwner(ctx context.Context, owner string) {
	s.syncMachines(ctx, `SELECT m.id FROM machines m JOIN executor_beats e ON e.machine_id = m.id WHERE m.created_by = ? AND m.revoked_at IS NULL`, owner)
}

// syncOrgBuilders sends each online builder of an organization that speaks the protocol its list of bindings.
func (s *Service) syncOrgBuilders(ctx context.Context, org string) {
	s.syncMachines(ctx, `SELECT m.id FROM machines m JOIN executor_beats e ON e.machine_id = m.id JOIN spaces sp ON sp.id = m.space_id
		JOIN machine_builders b ON b.machine_id = m.id WHERE sp.org_id = ? AND b.role = 'builder' AND m.revoked_at IS NULL`, org)
}

func (s *Service) syncMachines(ctx context.Context, query string, arg string) {
	if s.link == nil {
		return
	}
	rows, err := s.db.Query(ctx, query, arg)
	if err != nil {
		return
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
		return
	}
	for _, id := range ids {
		if !s.link.Online(id) {
			continue
		}
		list, err := s.ListFor(ctx, id)
		if err != nil {
			continue
		}
		if _, err := s.link.Do(ctx, id, hubproto.OpConnSync, list, callTimeout); err != nil {
			s.log.Info("conn.sync not delivered", "machine", id, "error", err)
		}
	}
}

// Connection reads one connection.
func (s *Service) Connection(ctx context.Context, id string) (Connection, error) {
	return scanConnection(s.db.QueryRow(ctx, `SELECT `+connCols+` FROM connections WHERE id = ?`, id))
}

const connCols = `id, scope, owner_id, org_id, space_id, kind, name, config, source_class, requires, origin, version, managed, created_at, auth`

type scanner interface{ Scan(...any) error }

func scanConnection(r scanner) (Connection, error) {
	var c Connection
	var cfg, req, auth string
	var managed int
	var created int64
	err := r.Scan(&c.ID, &c.Scope, &c.Owner, &c.Org, &c.Space, &c.Kind, &c.Name, &cfg, &c.SourceClass, &req, &c.Origin, &c.Version, &managed, &created, &auth)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	_ = json.Unmarshal([]byte(cfg), &c.Config)
	_ = json.Unmarshal([]byte(req), &c.Requires)
	if json.Unmarshal([]byte(auth), &c.Auth) != nil || c.Auth.Kind == "" {
		c.Auth = Auth{Kind: hubproto.AuthNone}
	}
	c.Managed, c.CreatedAt = managed == 1, time.UnixMilli(created).UTC()
	return c, nil
}

// AddSource adds a source to a connection, with its state at seq 0. It runs once a version of it is approved.
func (s *Service) AddSource(ctx context.Context, connection, startMode string) (Source, error) {
	c, err := s.Connection(ctx, connection)
	if err != nil {
		return Source{}, err
	}
	src := Source{ID: "src_" + store.RandomBase32(12), Connection: c.ID, Owner: c.Owner, Enabled: true, StartMode: startMode}
	ms := store.Ms(s.now())
	err = s.db.Tx(ctx, func(st store.Store) error {
		q := st.Q()
		if _, err := q.Exec(ctx, `INSERT INTO sources (id, connection_id, owner_id, enabled, approved_version, start_mode, created_at, updated_at) VALUES (?, ?, ?, 1, '', ?, ?, ?)`,
			src.ID, src.Connection, src.Owner, src.StartMode, ms, ms); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `INSERT INTO source_state (source_id, seq, updated_at) VALUES (?, 0, ?)`, src.ID, ms)
		return err
	})
	return src, err
}

// SpecHash is the version of a spec: the digest of its bytes.
func SpecHash(spec []byte) string {
	h := sha256.Sum256(spec)
	return hex.EncodeToString(h[:16])
}

// ProposeVersion keeps a version of a source's spec, not approved yet, and gives its hash.
func (s *Service) ProposeVersion(ctx context.Context, source string, spec json.RawMessage, readTools []string) (string, error) {
	if !json.Valid(spec) {
		return "", invalid("a spec is JSON")
	}
	if readTools == nil {
		readTools = []string{}
	}
	tools, _ := json.Marshal(readTools)
	hash := SpecHash(spec)
	_, err := s.db.Exec(ctx, `INSERT INTO source_versions (source_id, hash, spec, read_tools, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (source_id, hash) DO NOTHING`, source, hash, string(spec), string(tools), store.Ms(s.now()))
	return hash, err
}

// ApproveVersion makes a version the one the source runs: a person (by) confirmed it and its read tools.
func (s *Service) ApproveVersion(ctx context.Context, source, hash, by string) error {
	if by == "" {
		return invalid("approved by whom")
	}
	ms := store.Ms(s.now())
	return s.db.Tx(ctx, func(st store.Store) error {
		q := st.Q()
		res, err := q.Exec(ctx, `UPDATE source_versions SET approved_by = ?, approved_at = ? WHERE source_id = ? AND hash = ?`, by, ms, source, hash)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = q.Exec(ctx, `UPDATE sources SET approved_version = ?, updated_at = ? WHERE id = ?`, hash, ms, source)
		return err
	})
}

// Sources lists a connection's sources.
func (s *Service) Sources(ctx context.Context, connection string) ([]Source, error) {
	rows, err := s.db.Query(ctx, `SELECT id, connection_id, owner_id, enabled, approved_version, start_mode FROM sources WHERE connection_id = ? ORDER BY id`, connection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Source
	for rows.Next() {
		var src Source
		var en int
		if err := rows.Scan(&src.ID, &src.Connection, &src.Owner, &en, &src.ApprovedVersion, &src.StartMode); err != nil {
			return nil, err
		}
		src.Enabled = en == 1
		out = append(out, src)
	}
	return out, rows.Err()
}

// State reads a source's state in the hub (the memo opened).
func (s *Service) State(ctx context.Context, source string) (hubproto.SourceState, error) {
	return s.readState(ctx, s.db.S().Q(), source, false)
}

func (s *Service) readState(ctx context.Context, q store.Q, source string, lock bool) (hubproto.SourceState, error) {
	var st hubproto.SourceState
	var memo, owner string
	sqlq := `SELECT ss.seq, ss.last_commit_id, ss.cursor, ss.memo, src.owner_id FROM source_state ss JOIN sources src ON src.id = ss.source_id WHERE ss.source_id = ?`
	if lock && s.db.Driver() == store.Postgres {
		sqlq += ` FOR UPDATE OF ss`
	}
	err := q.QueryRow(ctx, sqlq, source).Scan(&st.Seq, &st.LastCommitID, &st.Cursor, &memo, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNotFound
	}
	if err != nil {
		return st, err
	}
	if memo != "" {
		st.Memo = s.memo.open(owner, source, memo)
	}
	return st, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func forUpdate(db *store.DB) string {
	if db.Driver() == store.Postgres {
		return " FOR UPDATE"
	}
	return ""
}

// busSource is the source an event of the connection is journaled under: the connector's id, or mcp:<connection>.
func busSource(c Connection) string {
	switch c.Kind {
	case "connector":
		if id := strings.ToLower(c.Config["connector"]); id != "" {
			return id
		}
	case "mcp":
		return "mcp:" + strings.ToLower(c.ID)
	}
	return c.Kind
}
