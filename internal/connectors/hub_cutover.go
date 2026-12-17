package connectors

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Cutover of this machine's own connections to the hub, one at a time (stage 3, docs/hub/sources.md
// «Переезд»): the source stops, its outbox is pushed to every destination, the connection's definition, its keys (into
// the owner's safe in the hub, only with the owner's consent) and its cursor and memo go to the hub, which keeps it
// managed and binds it to this very machine with epoch 1; the managed path runs it from then on, from that cursor. The
// hub fingerprints its events as this machine did, so an item read on both sides of the move is one event. Back
// (managed off) takes the hub's state now and runs the source here again.
//
// The connection stays in connections.json with HubID: the page shows it and its place in the hub, the runner here
// leaves it alone.

// HubLink is what the cutover needs of the hub, through this machine's agent.
type HubLink interface {
	Cutover(ctx context.Context, c hubproto.Cutover) (hubproto.CutoverAnswer, error)
	Release(ctx context.Context, connection string) (hubproto.Release, error)
	// PutSecret writes a value to the owner's safe in the hub under name.
	PutSecret(ctx context.Context, name, value string) error
	Catalog(ctx context.Context) ([]hubproto.RemoteConn, error)
}

// MCPServerInfo is what a recipe's MCP server is outside this machine: its address, and its key when it signs in with
// one (a header; an OAuth server signs in through the hub, «Войти через хаб»).
type MCPServerInfo struct {
	// LocalAccount is the immutable account:mcp:<id> reference on the origin. No credentials leave it.
	LocalAccount string
	URL          string
	HeaderName   string
	HeaderValue  string
	OAuth        bool
}

// HubView is where the hub runs a connection, for the page; never kept.
type HubView struct {
	SourceRouting string `json:"sourceRouting,omitempty"`
	Managed       bool   `json:"managed"`
	Connection    string `json:"connection"`
	Machine       string `json:"machine"`
	MachineName   string `json:"machineName"`
	Here          bool   `json:"here"`
	Online        bool   `json:"online"`
	Epoch         int64  `json:"epoch"`
	LastOK        int64  `json:"lastOk"`
	Waiting       string `json:"waiting"`
	Auth          string `json:"auth"`
}

// NeedConsent refuses a cutover whose keys the owner has not agreed to keep in the hub's safe.
type NeedConsent struct{ Fields []string }

func (e *NeedConsent) Error() string {
	return "the connection's keys (" + strings.Join(e.Fields, ", ") + ") would be kept in the hub's safe: the owner agrees first"
}

// MergeOffer is a cutover the hub did not make: the same account is managed from another machine already.
type MergeOffer struct{ Proposal hubproto.MergeProposal }

func (e *MergeOffer) Error() string {
	return "the hub runs the same account already (from " + e.Proposal.MachineName + "): merge instead"
}

// ErrNotMovable: a connection whose source the managed path does not run does not move to the hub.
var ErrNotMovable = errors.New("only a connection whose source the hub can run moves to it (RSS, CalDAV, IMAP, a recipe, a Telegram bot, a Telegram account, a folder, Obsidian, a webhook)")

// MovableConnectors are the connectors whose sources run on the managed path: cursor ones, the bot (ack, stage 5) and
// the exclusive ones (pinned to this machine).
var MovableConnectors = []string{"rss", "caldav", "imap", "mcp-recipe", "telegram-bot", "telegram-account", "folder", "obsidian", "webhook"}

// ExclusiveConnectors hold what lives on one machine only (an MTProto session, a folder of its disk): in the hub they are
// pinned to the machine they came from and move by hand only.
var ExclusiveConnectors = []string{"telegram-account", "folder", "obsidian"}

// Movable says whether a connection may move to the hub.
func Movable(c Conn) bool {
	if !slices.Contains(MovableConnectors, c.Connector) {
		return false
	}
	conn, ok := Lookup(c.Connector)
	if !ok {
		return false
	}
	_, poll := conn.(Poller)
	_, watch := conn.(Watcher)
	return poll || watch
}

// ClassOf is the class of a connection's source in the hub: exclusive for what lives on one machine, ack for a source
// whose reading acknowledges (a bot's getUpdates, a recipe with ack), cursor otherwise.
func ClassOf(c Conn) string {
	if slices.Contains(ExclusiveConnectors, c.Connector) {
		return hubproto.ClassExclusive
	}
	if conn, ok := Lookup(c.Connector); ok && acks(conn, Instance{Config: c.Config}) {
		return hubproto.ClassAck
	}
	return hubproto.ClassCursor
}

// hubState is the cutover's memory: the moves in flight, and the hub's catalog for the page.
type hubState struct {
	mu      sync.Mutex
	moving  map[string]bool
	catalog []hubproto.RemoteConn
	at      time.Time
	ok      bool
}

// Fingerprint prefix of a connection's events on this machine (seal: "<connector>:<connection>:<event id>").
func fpPrefix(c Conn) string { return c.Connector + ":" + c.ID + ":" }

// AccountDigest is the digest of the account a connection reads: its connector and its settings, never a secret. Two
// machines with the same digest read the same thing.
func AccountDigest(c Conn) string {
	keys := make([]string, 0, len(c.Config))
	for k := range c.Config {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", c.Connector)
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%s\n", k, c.Config[k])
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// ToHub hands a connection to the hub. consent says the owner agreed to keep its keys in the hub's safe.
func (s *Service) ToHub(ctx context.Context, id string, consent bool) (Conn, error) {
	if s.Hub == nil {
		return Conn{}, errors.New("this machine has no hub that keeps connections")
	}
	if !s.setMoving(id, true) {
		return Conn{}, errors.New("the connection is moving already")
	}
	var c Conn
	// The source stops — and is over: a bot's long poll ends here before the hub's path reads the token — and its outbox
	// goes out first: nothing the machine read is left behind. A batch read and not yet kept was not acknowledged to the
	// service (the offset moves with the next read only), so the hub's path reads it again.
	// start refuses a moving connection. Clear the flag before restarting on failure.
	restart := false
	defer func() {
		s.setMoving(id, false)
		if restart {
			s.runner.start(c)
		}
	}()
	c, err := s.Get(id)
	if err != nil {
		return c, err
	}
	if c.HubID != "" {
		return c, nil
	}
	if !Movable(c) {
		return c, ErrNotMovable
	}
	if len(c.Secrets) > 0 && !consent {
		return c, &NeedConsent{Fields: slices.Clone(c.Secrets)}
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	stopped := s.runner.stopWait(pctx, id)
	pushed := stopped && s.runner.drained(pctx, id)
	cancel()
	if !pushed {
		restart = true
		return c, errors.New("the connection's outbox could not be pushed to the hub now: try again when the hub is reachable")
	}
	in, err := s.cutoverOf(ctx, c, consent)
	if err != nil {
		restart = true
		return c, err
	}
	in.NewSource = c.HubPending && !c.HubLegacyMove
	// A lost reply can also follow an explicitly approved legacy transfer. Fence its
	// local worker durably before sending, and retry the original operation after restart.
	if !c.HubPending {
		next, e := s.update(id, func(x *Conn) { x.HubPending = true; x.HubLegacyMove = true; x.HubError = "waiting_for_hub" })
		if e != nil {
			restart = true
			return c, e
		}
		c = next
		s.changed()
	}
	ans, err := s.Hub.Cutover(ctx, in)
	if err != nil {
		restart = true
		return c, err
	}
	if ans.Merge != nil {
		if c.HubLegacyMove {
			next, e := s.update(id, func(x *Conn) { x.HubPending = false; x.HubLegacyMove = false; x.HubError = "" })
			if e != nil {
				return c, e
			}
			c = next
		}
		restart = true
		return c, &MergeOffer{Proposal: *ans.Merge}
	}
	if ans.Connection == "" {
		restart = true
		return c, errors.New("empty connection from the hub")
	}
	c, err = s.update(id, func(x *Conn) { x.HubID, x.HubPending, x.HubLegacyMove, x.HubError = ans.Connection, false, false, "" })
	if err != nil {
		return c, err
	}
	if _, ok := s.Hub.(hubCredentials); ok && len(c.Secrets) > 0 {
		_ = s.secrets.Remove(SecretName(c.ID))
	}
	s.forgetCatalog()
	s.changed()
	return c, nil
}

// cutoverOf is a connection as it goes to the hub, its keys written to the owner's safe there.
func (s *Service) cutoverOf(ctx context.Context, c Conn, consent bool) (hubproto.Cutover, error) {
	if c.HubPending && !c.HubLegacyMove && c.Connector == "telegram-bot" {
		// The creation response may precede the first assignment. Generate its one-time /start
		// link before snapshotting the memo, not later against an unassigned local copy.
		conn, _ := Lookup(c.Connector)
		if _, ok := conn.(Stepper).Next(ctx, s.ownInstance(c, nil)); !ok {
			return hubproto.Cutover{}, errors.New("the bot's pairing link is not ready")
		}
	}
	st := s.runner.load(c.ID)
	memo, _ := os.ReadFile(s.memoFile(c.ID))
	var lastOK int64
	if c.State == StateOK && !c.CheckedAt.IsZero() {
		lastOK = c.CheckedAt.UnixMilli()
	}
	if c.LastEventAt.After(c.CheckedAt) {
		lastOK = c.LastEventAt.UnixMilli()
	}
	out := hubproto.Cutover{Origin: c.ID, Name: c.Name, Account: AccountDigest(c), FP: fpPrefix(c), Class: ClassOf(c),
		State: hubproto.SourceState{Cursor: string(st.Cursor), Memo: memo}, LastOK: lastOK, Config: map[string]string{}}
	// A path or matching preferences do not identify two sessions/accounts. Never
	// offer to discard another connection on that evidence alone.
	if out.Class == hubproto.ClassExclusive || len(c.Secrets) > 0 {
		out.Account = AccountDigest(Conn{Connector: c.Connector, Config: map[string]string{"origin_id": c.ID}})
	}
	if len(c.Secrets) > 0 {
		values := map[string]string{}
		if raw, err := s.secrets.Reveal(SecretName(c.ID)); err == nil {
			_ = json.Unmarshal([]byte(raw), &values)
		}
		for _, f := range c.Secrets {
			if values[f] == "" {
				return out, fmt.Errorf("the key %s of the connection is not in this machine's safe", f)
			}
			name := "connector-" + c.ID + "-" + f
			if err := s.Hub.PutSecret(ctx, name, values[f]); err != nil {
				return out, fmt.Errorf("the key %s did not reach the hub's safe: %w", f, err)
			}
			out.Config["safe."+f] = name
		}
	}
	if c.Connector != "mcp-recipe" {
		out.Kind = "connector"
		if c.Connector == "webhook" {
			out.Kind = hubproto.CutoverWebhook
		}
		out.Config["connector"] = c.Connector
		spec, _ := json.Marshal(SourceSpec{Connector: c.Connector, Config: c.Config})
		out.Spec = spec
		return out, nil
	}
	// A recipe: the hub's connection is its MCP server by address; the recipe and the rest of the settings are the spec.
	if s.MCPServer == nil {
		return out, errors.New("this machine cannot say where the recipe's MCP server is")
	}
	info, err := s.MCPServer(ctx, c.Config["server"])
	if err != nil {
		return out, err
	}
	if info.LocalAccount != "" {
		out.Kind, out.Class = hubproto.CutoverLocalRecipe, hubproto.ClassExclusive
		out.Config["connector"], out.Config[hubproto.ConfigLocalAccount] = c.Connector, info.LocalAccount
		out.Spec = LocalRecipeSpec(c.Config)
		return out, nil
	}
	if info.URL == "" {
		return out, errors.New("the recipe's MCP server runs on this machine only (no address): it stays here")
	}
	out.Kind = "mcp"
	out.Config["url"] = info.URL
	if info.HeaderValue != "" {
		if !consent {
			return out, &NeedConsent{Fields: []string{"MCP server key"}}
		}
		name := "connector-" + c.ID + "-key"
		value := info.HeaderValue
		if strings.EqualFold(info.HeaderName, "Authorization") && strings.HasPrefix(value, "Bearer ") {
			value = strings.TrimPrefix(value, "Bearer ")
			out.Auth = &hubproto.CutoverAuth{Kind: hubproto.AuthBearer, Secret: name}
		} else {
			out.Auth = &hubproto.CutoverAuth{Kind: hubproto.AuthHeader, Secret: name, Header: info.HeaderName}
		}
		if err := s.Hub.PutSecret(ctx, name, value); err != nil {
			return out, fmt.Errorf("the server's key did not reach the hub's safe: %w", err)
		}
	}
	rest := map[string]string{}
	for k, v := range c.Config {
		if k != "server" && k != "recipe" {
			rest[k] = v
		}
	}
	spec, _ := json.Marshal(SourceSpec{Config: rest, Recipe: json.RawMessage(c.Config["recipe"])})
	out.Spec = spec
	out.Account = AccountDigest(Conn{Connector: "mcp:" + info.URL, Config: map[string]string{"recipe": c.Config["recipe"]}})
	return out, nil
}

// FromHub takes a connection back from the hub: the hub's state now is this machine's, and its source runs here again.
func (s *Service) FromHub(ctx context.Context, id string) (Conn, error) {
	if s.Hub == nil {
		return Conn{}, errors.New("this machine has no hub that keeps connections")
	}
	if !s.setMoving(id, true) {
		return Conn{}, errors.New("connection is changing")
	}
	var start *Conn
	defer func() {
		s.setMoving(id, false)
		if start != nil {
			s.runner.start(*start)
		}
	}()
	c, err := s.Get(id)
	if err != nil {
		return c, err
	}
	if c.HubID == "" {
		return c, nil
	}
	if err := s.restoreStaging(ctx, c); err != nil {
		return c, err
	}
	rel, err := s.Hub.Release(ctx, c.HubID)
	if err != nil {
		return c, err
	}
	// The hub's path stops here before the machine's own starts: never two readers of a bot's token or a session.
	s.runner.managed.StopAndWait(c.HubID)
	s.runner.stateMu.Lock()
	st := s.runner.load(id)
	st.Cursor, st.Outbox = Cursor(rel.State.Cursor), nil
	err = s.runner.save(id, st)
	s.runner.stateMu.Unlock()
	if err != nil {
		return c, err
	}
	if len(rel.State.Memo) > 0 {
		if err := s.writeState(id, ".memo.json", rel.State.Memo); err != nil {
			return c, err
		}
	} else {
		_ = os.Remove(s.memoFile(id))
	}
	c, err = s.update(id, func(x *Conn) {
		x.HubID = ""
		if x.Connector == "mcp-recipe" && rel.LocalAccount != "" {
			// A legacy slug may have been reassigned during the move. Never revive that lookup.
			x.Config["server"] = rel.LocalAccount
		}
	})
	if err != nil {
		return c, err
	}
	s.forgetCatalog()
	start = &c
	s.changed()
	return c, nil
}

// MergeHub settles a merge offer: the hub's connection of the same account stays, this machine's copy goes.
func (s *Service) MergeHub(ctx context.Context, id, connection string) error {
	if s.Hub == nil {
		return errors.New("this machine has no hub that keeps connections")
	}
	c, err := s.Get(id)
	if err != nil {
		return err
	}
	if c.HubID != "" {
		return errors.New("the connection is in the hub already")
	}
	cat, err := s.Hub.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, rc := range cat {
		if rc.ID == connection {
			return s.Remove(id)
		}
	}
	return errors.New("the hub has no such connection to merge with")
}

func (s *Service) setMoving(id string, on bool) bool {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if s.hub.moving == nil {
		s.hub.moving = map[string]bool{}
	}
	if on && s.hub.moving[id] {
		return false
	}
	if on {
		s.hub.moving[id] = true
	} else {
		delete(s.hub.moving, id)
	}
	return true
}

func (s *Service) isMoving(id string) bool {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return s.hub.moving[id]
}

func (s *Service) forgetCatalog() {
	s.hub.mu.Lock()
	s.hub.at = time.Time{}
	s.hub.mu.Unlock()
}

// hubCatalog is the hub's catalog, kept 10 s for the page; ok says the hub answered.
func (s *Service) hubCatalog(ctx context.Context) ([]hubproto.RemoteConn, bool) {
	if s.Hub == nil {
		return nil, false
	}
	s.hub.mu.Lock()
	if !s.hub.at.IsZero() && time.Since(s.hub.at) < 10*time.Second {
		cat, ok := s.hub.catalog, s.hub.ok
		s.hub.mu.Unlock()
		return cat, ok
	}
	s.hub.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	cat, err := s.Hub.Catalog(cctx)
	cancel()
	s.hub.mu.Lock()
	s.hub.catalog, s.hub.ok, s.hub.at = cat, err == nil, time.Now()
	s.hub.mu.Unlock()
	return cat, err == nil
}

// HubMover moves a managed connection to this machine by hand (stage 5): the only way an exclusive connection whose
// machine is away moves. A hub link without it offers no move.
type HubMover interface {
	Move(ctx context.Context, connection string) error
}

// HubWaiting is a managed connection of the person that waits for a machine, for the page of another one.
type HubWaiting struct {
	Connection  string `json:"connection"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Class       string `json:"class"`
	Waiting     string `json:"waiting"`
	MachineName string `json:"machineName,omitempty"`
}

// HubWaitingHere lists the person's managed connections that wait for a machine and that this one may take by hand.
func (s *Service) HubWaitingHere(ctx context.Context) []HubWaiting {
	if _, ok := s.Hub.(HubMover); !ok {
		return nil
	}
	cat, ok := s.hubCatalog(ctx)
	if !ok {
		return nil
	}
	var out []HubWaiting
	for _, rc := range cat {
		if rc.Mine && rc.Waiting != "" && !rc.Held && !rc.OriginOnly {
			out = append(out, HubWaiting{Connection: rc.ID, Name: rc.Name, Kind: rc.Kind, Class: rc.Class, Waiting: rc.Waiting, MachineName: rc.MachineName})
		}
	}
	return out
}

// MoveHere asks the hub to bind a managed connection of the person to this machine.
func (s *Service) MoveHere(ctx context.Context, connection string) error {
	mv, ok := s.Hub.(HubMover)
	if !ok {
		return errors.New("this machine has no hub that keeps connections")
	}
	if err := mv.Move(ctx, connection); err != nil {
		return err
	}
	s.hub.mu.Lock()
	s.hub.at = time.Time{} // the next page reads the hub's catalog again
	s.hub.mu.Unlock()
	return nil
}

// HubAvailable says the page may offer the hub's running of connections: this machine has a hub that answers about
// them.
func (s *Service) HubAvailable(ctx context.Context) bool {
	_, ok := s.hubCatalog(ctx)
	return ok
}

// withHub fills in where the hub runs a connection.
func (s *Service) withHub(ctx context.Context, c *Conn) {
	if c.HubID == "" {
		return
	}
	cat, _ := s.hubCatalog(ctx)
	v := &HubView{Managed: true, Connection: c.HubID}
	for _, rc := range cat {
		if rc.ID != c.HubID {
			continue
		}
		if rc.Class == hubproto.ClassExclusive || rc.OriginOnly {
			v.SourceRouting = "exclusive"
		} else if rc.Class != "" {
			v.SourceRouting = "portable"
		}
		v.Machine, v.MachineName, v.Here, v.Online, v.Epoch, v.LastOK, v.Waiting, v.Auth =
			rc.Machine, rc.MachineName, rc.Held, rc.Online, rc.Epoch, rc.LastOK, rc.Waiting, rc.Auth
	}
	c.Hub = v
}

// LocalRecipeSpec is the canonical spec for create and compare-and-set edits. The binding selects the account.
func LocalRecipeSpec(cfg map[string]string) json.RawMessage {
	rest := maps.Clone(cfg)
	delete(rest, "server")
	raw, _ := json.Marshal(SourceSpec{Connector: "mcp-recipe", Config: rest})
	return raw
}
