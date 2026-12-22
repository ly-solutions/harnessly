package connectors

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/privatefile"
)

// Secrets is the machine's safe, by name (the same as internal/connections uses).
type Secrets interface {
	Put(name, value string) error
	Reveal(name string) (string, error)
	Remove(name string) error
}

// Conn is a kept connection as the page and the agent see it: never a secret value.
type Conn struct {
	RemoteOnly bool              `json:"remoteOnly,omitempty"` // catalog view, never persisted
	ID         string            `json:"id"`
	Connector  string            `json:"connector"`
	Kind       Kind              `json:"kind"`
	Name       string            `json:"name"`
	Config     map[string]string `json:"config"`
	// Secrets are the ids of the secret fields that have a value in the safe.
	Secrets []string `json:"secrets,omitempty"`
	Account string   `json:"account,omitempty"`
	// State of the last check or run: "ok" or "error", with Error in words.
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	// Warning is what the person should know while it works: a loss the runner saw (LossWarning), then what its source
	// said (Instance.Warn, SourceWarning). Each part has its owner, so a source taking back its words never takes back a
	// loss; a check the person asks for clears both.
	Warning       string    `json:"warning,omitempty"`
	LossWarning   string    `json:"lossWarning,omitempty"`
	SourceWarning string    `json:"sourceWarning,omitempty"`
	CheckedAt     time.Time `json:"checkedAt,omitzero"`
	CreatedAt     time.Time `json:"createdAt"`
	// LastEventAt is when its source last gave an event.
	LastEventAt time.Time `json:"lastEventAt,omitzero"`
	// Next is the step the person still has to do (a Stepper's), filled in by Views; never kept.
	Next *Step `json:"next,omitempty"`
	// Shown is what the person sees once: only in the answer of Connect and Reissue, never kept.
	Shown []Shown `json:"shown,omitempty"`
	// HubID is the hub's connection this one moved to (stage 3): the managed path runs it, the runner here
	// leaves it alone. Hub is where the hub runs it, for the page; never kept.
	HubPending    bool     `json:"hubPending,omitempty"`    // durable intent; the local poller must not take ownership
	HubLegacyMove bool     `json:"hubLegacyMove,omitempty"` // resume a manual transfer using its original wire operation
	HubError      string   `json:"hubError,omitempty"`      // safe, generic status, never an upstream error body
	HubID         string   `json:"hubId,omitempty"`
	Hub           *HubView `json:"hub,omitempty"`
}

// State values.
const (
	StateOK    = "ok"
	StateError = "error"
)

// SecretName is the safe's name of a connection's secret fields (a JSON object).
func SecretName(id string) string { return "connector-" + id }

// Service keeps the connections of one runtime, runs their sources and their actions.
type Service struct {
	dir     string
	secrets Secrets
	http    *http.Client
	now     func() time.Time
	// OnChange is told when something the page shows moved: a connection, a proposed action. May be nil.
	OnChange func()
	// OnPropose is told of every new proposal that waits for the person (a push to their devices). May be nil; it is
	// called in its own goroutine.
	OnPropose func(Proposal)
	// ConfirmActions reports whether non-Direct connector actions wait for a confirmation card in chat before running.
	// Nil or false (the default): connector actions run directly in read-write mode and are recorded in the journal of sends.
	ConfirmActions func() bool

	watchMu sync.Mutex
	rev     uint64
	moved   chan struct{}

	trustMu sync.Mutex

	mu      sync.Mutex
	pending map[string]*pending
	runner  *runner

	// Hub is this machine's hub for the cutover of connections (nil: none); MCPServer says where a recipe's MCP server
	// is outside this machine; MCP routes `mcp-...` calls in `connector read` and `connector act` to local MCP servers.
	Hub       HubLink
	MCPServer func(ctx context.Context, id string) (MCPServerInfo, error)
	MCP       MCPDispatch
	hub       hubState
}

// MCPToolSpec is one tool exposed by a connected MCP server.
type MCPToolSpec struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// MCPServerRef is a local MCP server resolved from a ref such as "mcp-<id>" or "mcp-<slug>".
type MCPServerRef struct {
	ID    string
	Slug  string
	Name  string
	Tools []MCPToolSpec
}

// MCPDispatch routes `mcp-<id>` requests from `connector read` and `connector act` to the runtime's MCP service.
type MCPDispatch interface {
	ResolveMCP(ctx context.Context, ref string) (MCPServerRef, error)
	CallMCP(ctx context.Context, id, tool string, args json.RawMessage) (string, error)
}

// ErrUnknown: no such connector or connection.
var ErrUnknown = errors.New("unknown")

// New keeps connections under dir (dir/connections.json, dir/state, dir/sent.jsonl) and their secrets in the safe.
func New(dir string, secrets Secrets, client *http.Client) *Service {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	s := &Service{dir: dir, secrets: secrets, http: client, now: time.Now, pending: map[string]*pending{}, rev: uint64(time.Now().UnixMilli())}
	s.runner = newRunner(s)
	return s
}

// Touch moves the revision the page's card waits on: something it shows beside the proposals changed.
func (s *Service) Touch() { s.changed() }

func (s *Service) changed() {
	s.watchMu.Lock()
	s.rev++
	if s.moved != nil {
		close(s.moved)
	}
	s.moved = make(chan struct{})
	s.watchMu.Unlock()
	if s.OnChange != nil {
		s.OnChange()
	}
}

// Rev moves with every change the page shows (a connection, a proposal): the page waits on it instead of asking every
// few seconds.
func (s *Service) Rev() uint64 {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	return s.rev
}

// WaitRev answers the revision as soon as it is not after, or after d.
func (s *Service) WaitRev(ctx context.Context, after uint64, d time.Duration) uint64 {
	s.watchMu.Lock()
	if s.moved == nil {
		s.moved = make(chan struct{})
	}
	rev, ch := s.rev, s.moved
	s.watchMu.Unlock()
	if rev != after {
		return rev
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
	case <-t.C:
	case <-ctx.Done():
	}
	return s.Rev()
}

func (s *Service) file() string { return filepath.Join(s.dir, "connections.json") }

// dataDir is a connection's own folder (Instance.Dir).
func (s *Service) dataDir(id string) string { return filepath.Join(s.dir, "data", id) }

type connsFile struct {
	Version     int    `json:"version"`
	Connections []Conn `json:"connections"`
}

func (s *Service) read() ([]Conn, error) {
	raw, err := os.ReadFile(s.file())
	if errors.Is(err, os.ErrNotExist) {
		return []Conn{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f connsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	if f.Connections == nil {
		f.Connections = []Conn{}
	}
	return f.Connections, nil
}

func (s *Service) write(list []Conn) error {
	for i := range list {
		list[i].Hub = nil // the page's view of the hub, never kept
	}
	raw, err := json.MarshalIndent(connsFile{Version: 1, Connections: list}, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(s.file(), raw)
}

// writeFile writes atomically: a crash leaves the old file or the new one, never half of one.
func writeFile(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	return privatefile.Write(root, filepath.Base(path), raw)
}

// List is every connection.
func (s *Service) List() ([]Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read()
}

// Get is one connection by id.
func (s *Service) Get(id string) (Conn, error) {
	list, err := s.List()
	if err != nil {
		return Conn{}, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
	}
	return Conn{}, ErrUnknown
}

func (s *Service) update(id string, change func(*Conn)) (Conn, error) {
	return s.updateIf(id, func(c *Conn) error { change(c); return nil })
}

func (s *Service) updateIf(id string, change func(*Conn) error) (Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.read()
	if err != nil {
		return Conn{}, err
	}
	for i := range list {
		if list[i].ID == id {
			if err := change(&list[i]); err != nil {
				return Conn{}, err
			}
			return list[i], s.write(list)
		}
	}
	return Conn{}, ErrUnknown
}

func newID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// instance is a connection as its connector sees it. secret reads the safe unless values are given (a check before
// the connection is kept). A connection the hub runs here reads and writes the record its managed source commits.
func (s *Service) instance(c Conn, values map[string]string) Instance {
	in := s.ownInstance(c, values)
	if c.HubID != "" && s.runner != nil && s.runner.managed != nil {
		if load, store, ok := s.runner.managed.memoOf(c.HubID); ok {
			in.Load, in.Store = load, store
		}
	}
	return in
}

func (s *Service) ownInstance(c Conn, values map[string]string) Instance {
	var once sync.Once
	var kept map[string]string
	var keptErr error
	in := Instance{
		ID: c.ID, Connector: c.Connector, Name: c.Name, Config: c.Config, HTTP: s.http, Dir: s.dataDir(c.ID),
		Load: func(v any) error {
			raw, err := s.readMemo(c.ID)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			return json.Unmarshal(raw, v)
		},
		Store: func(v any) error {
			raw, err := json.Marshal(v)
			if err != nil {
				return err
			}
			if err := s.writeState(c.ID, ".memo.json", raw); err != nil {
				return err
			}
			s.changed()
			return nil
		},
		Secret: func(field string) (string, error) {
			if values != nil {
				return values[field], nil
			}
			if h, ok := s.Hub.(hubCredentials); ok && c.HubID != "" {
				return h.HeldField(context.Background(), c.HubID, field)
			}
			once.Do(func() {
				raw, err := s.secrets.Reveal(SecretName(c.ID))
				if err != nil {
					keptErr = err
					return
				}
				keptErr = json.Unmarshal([]byte(raw), &kept)
			})
			if keptErr != nil {
				return "", keptErr
			}
			return kept[field], nil
		},
	}
	if conn, ok := Lookup(c.Connector); ok {
		if _, relay := conn.(Relay); relay {
			by := "relay:" + c.ID
			in.Answer = func(ctx context.Context, id string, approve bool) (Proposal, error) {
				return s.answer(ctx, id, approve, by)
			}
		}
	}
	return in
}

// memoFile is where a connection's own record is kept (Instance.Load, Instance.Store).
// Connector IDs are single names, including when a restored hub binding supplies one.
func stateName(id string) bool {
	return id != "." && filepath.IsLocal(id) && filepath.Base(id) == id && !strings.ContainsAny(id, "/\\")
}

func (s *Service) readMemo(id string) ([]byte, error) {
	if !stateName(id) {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot(filepath.Join(s.dir, "state"))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(id + ".memo.json")
}

func (s *Service) removeMemo(id string) error {
	if !stateName(id) {
		return os.ErrInvalid
	}
	root, err := os.OpenRoot(filepath.Join(s.dir, "state"))
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Remove(id + ".memo.json")
}

// Views are the connections for the page: List, with the step each still waits for from the person.
func (s *Service) Views(ctx context.Context) ([]Conn, error) {
	list, err := s.List()
	if err != nil {
		return nil, err
	}
	for i := range list {
		s.withNext(ctx, &list[i])
		s.withHub(ctx, &list[i])
		if c := &list[i]; c.Hub != nil && c.Hub.Machine != "" && !c.Hub.Here && !s.assigned(*c) {
			// Another machine holds it: the step is shown there.
			c.Next = nil
		}
	}
	return list, nil
}

// Listed is the connections as an agent sees them: a step the person still has to do is named in words only, never with
// its link or code, and asking starts no sign-in.
func (s *Service) Listed() ([]Conn, error) {
	list, err := s.List()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if !list[i].HubPending && !s.assigned(list[i]) {
			// Another machine may hold it, signed in: this one cannot tell.
			continue
		}
		if text, waits := s.waits(list[i]); waits {
			list[i].Next = &Step{Text: text}
		}
	}
	return list, nil
}

// assigned says this machine can reach the connection's record: it is this machine's own, or the hub runs it here.
func (s *Service) assigned(c Conn) bool {
	if c.HubID == "" {
		return true
	}
	_, _, ok := s.runner.managed.memoOf(c.HubID)
	return ok
}

// waits asks the connector what the person still has to do, without doing anything.
func (s *Service) waits(c Conn) (Text, bool) {
	conn, ok := Lookup(c.Connector)
	if !ok {
		return Text{}, false
	}
	w, ok := conn.(Waiter)
	if !ok {
		return Text{}, false
	}
	in := s.instance(c, nil)
	if !s.assigned(c) {
		in.Load = nil
	}
	return w.Waits(in)
}

// withNext fills in the step a connection still waits for from the person.
func (s *Service) withNext(ctx context.Context, c *Conn) {
	// The hub has not taken the connection, or has not handed it to this machine yet: its step cannot run, but the page
	// must know one is coming (it asks again only while there is a step).
	if c.HubPending || !s.assigned(*c) {
		if _, waits := s.waits(*c); waits {
			text := T("Waiting for the hub to assign the connection to this machine: the sign-in appears here after that",
				"Жду, когда хаб закрепит подключение за этой машиной: после этого здесь появится вход")
			if c.HubPending {
				text = T("Waiting for the hub to save the connection: the sign-in appears here after that",
					"Жду, когда хаб сохранит подключение: после этого здесь появится вход")
			}
			c.Next = &Step{Text: text}
		}
		return
	}
	conn, ok := Lookup(c.Connector)
	if !ok {
		return
	}
	if st, ok := conn.(Stepper); ok {
		if step, has := st.Next(ctx, s.instance(*c, nil)); has {
			c.Next = &step
		}
	}
}

var numberRe = regexp.MustCompile(`^\d{1,9}$`)

// form checks the person's values against the spec: the non-secret ones and the secret ones, each by its field.
func form(sp Spec, values map[string]string) (config, secret map[string]string, err error) {
	config, secret = map[string]string{}, map[string]string{}
	for _, f := range sp.Fields {
		if f.Generate {
			secret[f.ID] = generated()
			continue
		}
		if !shown(sp, f, values) {
			continue
		}
		v := strings.TrimSpace(values[f.ID])
		if v == "" {
			v = f.Default
		}
		if v == "" {
			if !f.Optional {
				return nil, nil, Sayf("%s: required", f.Label.En)
			}
			continue
		}
		switch f.Type {
		case FieldURL:
			u, perr := url.Parse(v)
			if perr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return nil, nil, Sayf("%s: an http(s) address", f.Label.En)
			}
		case FieldEmail:
			if _, perr := mail.ParseAddress(v); perr != nil {
				return nil, nil, Sayf("%s: an email address", f.Label.En)
			}
		case FieldNumber:
			if !numberRe.MatchString(v) {
				return nil, nil, Sayf("%s: a number", f.Label.En)
			}
		case FieldChoice:
			ok := false
			for _, c := range f.Choices {
				ok = ok || c.Value == v
			}
			if !ok && !f.Discover {
				return nil, nil, Sayf("%s: one of the choices", f.Label.En)
			}
		case FieldChoices:
			var picked []string
			for _, one := range strings.Split(v, ",") {
				one = strings.TrimSpace(one)
				if one == "" {
					continue
				}
				ok := f.Discover
				for _, c := range f.Choices {
					ok = ok || c.Value == one
				}
				if !ok {
					return nil, nil, Sayf("%s: one of the choices", f.Label.En)
				}
				picked = append(picked, one)
			}
			v = strings.Join(picked, ",")
			if v == "" {
				if !f.Optional {
					return nil, nil, Sayf("%s: required", f.Label.En)
				}
				continue
			}
		}
		if f.Secret {
			secret[f.ID] = v
		} else {
			config[f.ID] = v
		}
	}
	return config, secret, nil
}

// shown says whether a field is asked with these values: a field with When only while its choice has one of the values.
func shown(sp Spec, f Field, values map[string]string) bool {
	if f.When == nil {
		return true
	}
	v := strings.TrimSpace(values[f.When.Field])
	if v == "" {
		for _, g := range sp.Fields {
			if g.ID == f.When.Field {
				v = g.Default
			}
		}
	}
	for _, want := range f.When.Values {
		if v == want {
			return true
		}
	}
	return false
}

// Discover lists the choices of a field marked Discover from the values of the form filled in so far, without keeping
// anything: the calendars of an account before the person picks the ones to connect.
func (s *Service) Discover(ctx context.Context, connector, field string, values map[string]string) ([]Choice, error) {
	c, ok := Lookup(connector)
	if !ok {
		return nil, ErrUnknown
	}
	d, ok := c.(Discoverer)
	if !ok {
		return nil, ErrUnknownTool
	}
	sp := c.Spec()
	known := false
	for _, f := range sp.Fields {
		known = known || (f.ID == field && f.Discover)
	}
	if !known {
		return nil, ErrUnknownTool
	}
	// Only the fields before the discovered one are needed: the form asks before the person picked.
	var before []Field
	for _, f := range sp.Fields {
		if f.ID == field {
			break
		}
		before = append(before, f)
	}
	config, secret, err := form(Spec{ID: sp.ID, Fields: before}, values)
	if err != nil {
		return nil, err
	}
	conn := Conn{ID: "discover", Connector: sp.ID, Kind: sp.Kind, Config: config}
	choices, err := d.Discover(ctx, s.instance(conn, secret), field)
	if err != nil {
		return nil, err
	}
	if choices == nil {
		choices = []Choice{}
	}
	return choices, nil
}

// generated is a value of a Generate field: 32 random bytes, hex.
func generated() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// revealed is what the person sees once of a connection: the connector's Reveal, or its generated fields.
func revealed(c Connector, in Instance, secret map[string]string) []Shown {
	if r, ok := c.(Revealer); ok {
		out, err := r.Reveal(in)
		if err == nil {
			return out
		}
	}
	var out []Shown
	for _, f := range c.Spec().Fields {
		if v, ok := secret[f.ID]; ok && f.Generate {
			out = append(out, Shown{Label: f.Label, Value: v})
		}
	}
	return out
}

// Connect checks the values against the service and keeps the connection: its secret fields in the safe, the others
// in connections.json. Nothing is kept when the check fails.
func (s *Service) Connect(ctx context.Context, connector, name string, values map[string]string) (Conn, error) {
	return s.ConnectNew(ctx, connector, name, values, false)
}

// ConnectNew stages a hub-owned source before either runner is allowed to start.
// A true hubStorage comes from the creation form that disclosed the destination of its keys.
func (s *Service) ConnectNew(ctx context.Context, connector, name string, values map[string]string, hubStorage bool) (Conn, error) {
	c, ok := Lookup(connector)
	if !ok {
		return Conn{}, ErrUnknown
	}
	sp := c.Spec()
	config, secret, err := form(sp, values)
	if err != nil {
		return Conn{}, err
	}
	conn := Conn{ID: newID("cx"), Connector: sp.ID, Kind: sp.Kind, Name: strings.TrimSpace(name), Config: config, CreatedAt: s.now().UTC()}
	began := time.Now()
	acc, err := c.Check(ctx, s.instance(conn, secret))
	traceCheck(conn.ID, acc, err, time.Since(began))
	if err != nil {
		return Conn{}, err
	}
	conn.Account, conn.State, conn.CheckedAt = acc.Label, StateOK, s.now().UTC()
	if conn.Name == "" {
		conn.Name = acc.Label
	}
	if conn.Name == "" {
		conn.Name = sp.Title.En
	}
	if len(secret) > 0 {
		raw, _ := json.Marshal(secret)
		if err := s.secrets.Put(SecretName(conn.ID), string(raw)); err != nil {
			return Conn{}, err
		}
		for _, f := range sp.Fields {
			if _, has := secret[f.ID]; has {
				conn.Secrets = append(conn.Secrets, f.ID)
			}
		}
	}
	conn.HubPending = s.Hub != nil && Movable(conn) && hubStorage
	s.mu.Lock()
	list, err := s.read()
	if err == nil {
		err = s.write(append(list, conn))
	}
	s.mu.Unlock()
	if err != nil {
		if len(secret) > 0 {
			_ = s.secrets.Remove(SecretName(conn.ID))
		}
		return Conn{}, err
	}
	if conn.HubPending {
		conn = s.finishHubCreate(ctx, conn)
	} else {
		s.runner.start(conn)
	}
	s.changed()
	s.withNext(ctx, &conn)
	conn.Shown = revealed(c, s.instance(conn, secret), secret)
	return conn, nil
}

// Reconfigure gives a connection new values of its non-secret fields (a recipe's new version): they are
// checked against the service like a new connection's, and kept only when the check passes. Its source starts again
// with the new values; its cursor and memo stay. Secret fields are not changed here.
func (s *Service) Reconfigure(ctx context.Context, id string, values map[string]string) (Conn, error) {
	return s.ReconfigureIfConfig(ctx, id, values, nil)
}

var ErrConfigChanged = errors.New("the trigger was changed; check the new version and try again")

// ReconfigureIfConfig checks the previous configuration before calling the connector and again when storing the new version.
// A nil expected configuration preserves the unconditional path used by older clients.
func (s *Service) ReconfigureIfConfig(ctx context.Context, id string, values, expected map[string]string) (Conn, error) {
	conn, c, err := s.open(id)
	if err != nil {
		return Conn{}, err
	}
	if conn.HubPending || expected != nil && !maps.Equal(conn.Config, expected) || conn.HubID != "" && (expected == nil || conn.Connector != "mcp-recipe" || !strings.HasPrefix(conn.Config["server"], "account:mcp:")) {
		return Conn{}, ErrConfigChanged
	}
	sp := c.Spec()
	merged := map[string]string{}
	for k, v := range conn.Config {
		merged[k] = v
	}
	// The secret fields stay in the safe: the form sees them as given, with a mark that is not a value.
	const kept = "\x00kept"
	for _, f := range sp.Fields {
		if f.Secret || f.Generate {
			merged[f.ID] = kept
		}
	}
	for k, v := range values {
		merged[k] = v
	}
	config, secret, err := form(sp, merged)
	if err != nil {
		return Conn{}, err
	}
	for id, v := range secret {
		if v != kept && !slices.ContainsFunc(sp.Fields, func(f Field) bool { return f.ID == id && f.Generate }) {
			return Conn{}, fmt.Errorf("%w: secret fields are not changed here", ErrBadArgs)
		}
	}
	if conn.HubID != "" && config["server"] != conn.Config["server"] {
		return Conn{}, ErrConfigChanged
	}
	next := conn
	next.Config = config
	began := time.Now()
	acc, err := c.Check(ctx, s.instance(next, nil))
	traceCheck(id, acc, err, time.Since(began))
	if err != nil {
		return Conn{}, err
	}
	if conn.HubID != "" {
		edit, ok := s.Hub.(sourceEditor)
		if !ok {
			return Conn{}, ErrConfigChanged
		}
		if err := edit.EditSource(ctx, conn, "", conn.Config, config); err != nil {
			return Conn{}, err
		}
	}
	out, err := s.updateIf(id, func(x *Conn) error {
		if x.HubID != conn.HubID || x.HubPending || expected != nil && !maps.Equal(x.Config, expected) {
			return ErrConfigChanged
		}
		x.Config, x.Account, x.State, x.Error, x.CheckedAt = config, acc.Label, StateOK, "", s.now().UTC()
		return nil
	})
	if err != nil {
		return Conn{}, err
	}
	s.runner.start(out)
	s.changed()
	return out, nil
}

// Reissue makes new values of a connection's generated secrets (a webhook's key) and keeps the others: the old values
// stop working at once. The answer shows the new ones, once.
func (s *Service) Reissue(id string) (Conn, error) {
	conn, c, err := s.open(id)
	if err != nil {
		return Conn{}, err
	}
	if conn.HubID != "" || conn.HubPending {
		return Conn{}, Sayf("Disconnect and reconnect to change a hub-managed webhook signing key")
	}
	secret := map[string]string{}
	if raw, rerr := s.secrets.Reveal(SecretName(id)); rerr == nil {
		_ = json.Unmarshal([]byte(raw), &secret)
	}
	has := false
	for _, f := range c.Spec().Fields {
		if f.Generate {
			secret[f.ID], has = generated(), true
		}
	}
	if !has {
		return Conn{}, Sayf("Nothing to reissue")
	}
	raw, _ := json.Marshal(secret)
	if err := s.secrets.Put(SecretName(id), string(raw)); err != nil {
		return Conn{}, err
	}
	s.runner.start(conn)
	s.changed()
	conn.Shown = revealed(c, s.instance(conn, secret), secret)
	return conn, nil
}

// Receive hands a request pushed to a connection's address to its connector (a Receiver) and keeps the events it
// makes, as a source's batch: the cursor stays, repeats are dropped, the envelopes wait in the outbox for delivery.
func (s *Service) Receive(ctx context.Context, id string, req Incoming) (int, error) {
	conn, c, err := s.open(id)
	if err != nil {
		return 0, err
	}
	if !s.setMoving(id, true) {
		return 0, errors.New("connection is busy; retry delivery")
	}
	defer s.setMoving(id, false)
	conn, err = s.Get(id)
	if err != nil {
		return 0, err
	}
	if conn.HubID != "" || conn.HubPending {
		return 0, errors.New("the hub now receives this webhook")
	}
	rc, ok := c.(Receiver)
	if !ok {
		return 0, ErrUnknown
	}
	in := s.instance(conn, nil)
	in.Warn = s.runner.sourceWarn(id)
	events, err := rc.Receive(ctx, in, req)
	if err != nil {
		return 0, err
	}
	s.runner.stateMu.Lock()
	cur := s.runner.load(id).Cursor
	s.runner.stateMu.Unlock()
	if err := s.runner.commit(c.Spec(), in, conn.Account, events, cur); err != nil {
		return 0, err
	}
	if len(events) > 0 {
		s.changed()
	}
	return len(events), nil
}

// Check tries a kept connection again and keeps the outcome; an error of the service is the connection's state, not
// an error of the call.
func (s *Service) Check(ctx context.Context, id string) (Conn, error) {
	conn, c, err := s.open(id)
	if err != nil {
		return Conn{}, err
	}
	began := time.Now()
	acc, cerr := c.Check(ctx, s.instance(conn, nil))
	traceCheck(id, acc, cerr, time.Since(began))
	out, err := s.update(id, func(x *Conn) {
		x.CheckedAt = s.now().UTC()
		if cerr != nil {
			x.State, x.Error = StateError, sayOf(cerr)
			return
		}
		// A check the person asked for takes back the warnings of earlier losses: the source says again what still holds.
		x.State, x.Error, x.Account = StateOK, "", acc.Label
		x.Warning, x.LossWarning, x.SourceWarning = "", "", ""
	})
	if err == nil {
		s.runner.start(out)
		s.changed()
		s.withNext(ctx, &out)
	}
	return out, err
}

// Rename names a connection.
func (s *Service) Rename(id, name string) (Conn, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Conn{}, Sayf("a name is required")
	}
	if !s.setMoving(id, true) {
		return Conn{}, errors.New("connection is changing")
	}
	defer s.setMoving(id, false)
	conn, err := s.Get(id)
	if err != nil {
		return Conn{}, err
	}
	if conn.HubPending {
		return Conn{}, Sayf("the connection is waiting for hub storage")
	}
	if conn.HubID != "" {
		edit, ok := s.Hub.(sourceEditor)
		if !ok {
			return Conn{}, errors.New("hub cannot rename this source")
		}
		if err := edit.EditSource(context.Background(), conn, name, nil, nil); err != nil {
			return Conn{}, err
		}
		s.forgetCatalog()
	}
	out, err := s.update(id, func(x *Conn) { x.Name = name })
	if err == nil {
		s.changed()
	}
	return out, err
}

// Remove stops a connection's source and forgets it, its secrets and its cursor. The journal of sends stays.
func (s *Service) Remove(id string) error {
	if !stateName(id) {
		return ErrUnknown
	}
	if !s.setMoving(id, true) {
		return errors.New("connection is changing; retry disconnect")
	}
	defer s.setMoving(id, false)
	current, err := s.Get(id)
	if err != nil {
		return err
	}
	if current.HubID != "" || current.HubPending {
		h, ok := s.Hub.(interface {
			ForgetSource(context.Context, Conn, func([]byte)) error
		})
		if !ok {
			return errors.New("hub unavailable; connection not disconnected")
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		// Unregister a provider webhook using the hub's committed registration ID.
		// The key stays in the safe until this best-effort callback has finished.
		cleanup := func(memo []byte) {
			if c, ok := Lookup(current.Connector); ok {
				if f, ok := c.(Forgetter); ok {
					in := s.ownInstance(current, nil)
					if len(memo) > 0 {
						in.Load = func(v any) error { return json.Unmarshal(memo, v) }
					}
					if keys, ok := s.Hub.(hubCredentials); ok {
						in.Secret = func(field string) (string, error) {
							if !slices.Contains(current.Secrets, field) {
								return "", nil
							}
							return keys.OwnField(ctx, current.ID, field)
						}
					}
					f.Forget(ctx, in)
				}
			}
		}
		if err := h.ForgetSource(ctx, current, cleanup); err != nil {
			return err
		}
		s.runner.managed.StopAndWait(current.HubID)
		s.forgetCatalog()
	}
	s.runner.stop(id)
	Trace.Forget(id)
	s.mu.Lock()
	list, err := s.read()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	out, found := list[:0], false
	var gone Conn
	for _, c := range list {
		if c.ID == id {
			found, gone = true, c
			continue
		}
		out = append(out, c)
	}
	if !found {
		s.mu.Unlock()
		return ErrUnknown
	}
	err = s.write(out)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if c, ok := Lookup(gone.Connector); ok && gone.HubID == "" && !gone.HubPending {
		if f, ok := c.(Forgetter); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			f.Forget(ctx, s.instance(gone, nil))
			cancel()
		}
	}
	if s.secrets != nil {
		_ = s.secrets.Remove(SecretName(id))
	}
	if root, err := os.OpenRoot(s.dir); err == nil {
		defer root.Close()
		_ = root.Remove(filepath.Join("state", id+".json"))
		_ = root.Remove(filepath.Join("state", id+".memo.json"))
		_ = root.RemoveAll(filepath.Join("data", id))
	}
	s.changed()
	return nil
}

func (s *Service) open(id string) (Conn, Connector, error) {
	conn, err := s.Get(id)
	if err != nil {
		return Conn{}, nil, err
	}
	c, ok := Lookup(conn.Connector)
	if !ok {
		return Conn{}, nil, ErrUnknown
	}
	return conn, c, nil
}

// Read runs a read tool. What came from outside is marked as data, not instructions, before it reaches the agent.
func (s *Service) Read(ctx context.Context, id, tool string, args map[string]string) (string, error) {
	return s.readWithFields(ctx, id, tool, args, nil)
}

func (s *Service) readWithFields(ctx context.Context, id, tool string, args map[string]string, fields *map[string]any) (string, error) {
	conn, c, err := s.open(id)
	if err != nil {
		return "", err
	}
	r, ok := c.(Reader)
	if !ok || !hasTool(c.Spec(), tool) {
		return "", ErrUnknownTool
	}
	res, err := r.Read(ctx, s.instance(conn, nil), tool, args)
	if err != nil {
		return "", err
	}
	if fields != nil {
		*fields = res.Structured
	}
	return res.agentText(conn), nil
}

func (r Result) agentText(conn Conn) string {
	out := strings.TrimRight(r.Text, "\n")
	if r.Data != "" {
		from := r.From
		if from == "" {
			from = conn.Connector + ": " + conn.Name
		}
		if out != "" {
			out += "\n"
		}
		out += Untrusted(from, r.Data)
	}
	return out
}

func hasTool(sp Spec, name string) bool {
	for _, t := range sp.Tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func actionOf(sp Spec, name string) (Action, bool) {
	for _, a := range sp.Actions {
		if a.Name == name {
			return a, true
		}
	}
	return Action{}, false
}

// sayOf is an error in words for the person: a connector's Said as it is, anything else as a short line.
func sayOf(err error) string {
	var said *Said
	if errors.As(err, &said) {
		return said.Message
	}
	msg := err.Error()
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}

// Say is an error of the Service in words for the person and the agent.
func Say(err error) string { return sayOf(err) }

// Start runs the sources of every kept connection until ctx ends, and delivers their events with deliver.
func (s *Service) Start(ctx context.Context, deliver ...Destination) {
	s.runner.run(ctx, deliver)
}

// WaitStopped waits, after the context given to Start is done, until every source it started has returned and every
// proposal sent to a chat has been sent: a test that starts a second runtime on the same folder, or changes a
// connector's package state, waits for the first one's sources and relays.
func (s *Service) WaitStopped() {
	s.runner.sources.Wait()
	s.runner.relays.Wait()
}

// traceCheck writes a check of a connection to the developer mode's trace.
func traceCheck(id string, acc Account, err error, took time.Duration) {
	if !Trace.On() {
		return
	}
	data := map[string]any{"ms": took.Milliseconds(), "account": acc.Label}
	if err != nil {
		data["error"] = sayOf(err)
		Trace.Add(id, "check", TraceError, "check failed: "+sayOf(err), data)
		return
	}
	Trace.Add(id, "check", TraceInfo, "check ok: "+acc.Label, data)
}
