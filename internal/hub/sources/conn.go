package sources

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors/telegram/replyspec"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Stage 2 of the protocol (docs/hub/sources.md, «Ключи» and «Вызовы агентов через держателя»): the key of a managed
// connection goes from the hub's safe to the machine that holds it now and to no other; the holder publishes the
// connection's tools; an agent on any machine of the owner calls them, and the hub passes the call to the holder.

// Auth is how a connection signs in: none, a bearer token or a header, whose value is the owner's secret Secret in the
// hub's safe, or oauth2_code, whose tokens the hub keeps and refreshes itself (oauth.go).
type Auth struct {
	Kind   string `json:"kind"`
	Secret string `json:"secret,omitempty"`
	Header string `json:"header,omitempty"`
}

func (a Auth) valid() error {
	switch a.Kind {
	case hubproto.AuthNone:
		if a.Secret != "" || a.Header != "" {
			return invalid("a connection without keys names no secret")
		}
	case hubproto.AuthBearer:
		if a.Secret == "" || a.Header != "" {
			return invalid("a bearer connection names its secret, and no header")
		}
	case hubproto.AuthHeader:
		if a.Secret == "" || !validHeader(a.Header) {
			return invalid("a header connection names its secret and the header")
		}
	case hubproto.AuthOAuth2Code:
		if a.Secret != "" || a.Header != "" {
			return invalid("an OAuth connection keeps its tokens in the hub: no secret, no header")
		}
	default:
		return invalid("auth %q: none, bearer, header or oauth2_code", a.Kind)
	}
	return nil
}

// validHeader is a header name a connection may set: a token of letters, digits and dashes, never one the transport
// owns.
func validHeader(h string) bool {
	if h == "" || len(h) > 64 {
		return false
	}
	for _, r := range h {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	switch strings.ToLower(h) {
	case "host", "content-length", "content-type", "transfer-encoding", "connection", "cookie":
		return false
	}
	return true
}

// SetAuth changes how a connection signs in. The holder hears it with the connection's next binding: a new auth is a
// new version of the connection, and the holder reads the key again.
func (s *Service) SetAuth(ctx context.Context, id string, a Auth) error {
	if err := a.valid(); err != nil {
		return err
	}
	if a.Kind == hubproto.AuthOAuth2Code {
		return invalid("an OAuth connection is set with SetOAuth: its endpoints and client")
	}
	raw, _ := json.Marshal(a)
	res, err := s.db.Exec(ctx, `UPDATE connections SET auth = ?, version = version + 1, updated_at = ? WHERE id = ?`, string(raw), store.Ms(s.now()), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SafePrefix starts a config key that names a secret of the owner's safe: "safe.<field>" = <name>. The holder never sees
// the name: the binding carries the fields only (Binding.Secrets).
const SafePrefix = "safe."

// ErrNotHolder refuses the key of a connection to a machine that does not hold its binding now.
var ErrNotHolder = errors.New("sources: the machine does not hold the connection")

// ConnSecret says which secret of whose folder the key of a connection is, for the machine that asks: only its holder
// now gets an answer. The header is set for a header connection. field names another secret of the connection kept in
// the owner's safe (config "safe.<field>": a webhook's signing secret, a token to register it); "" is its auth key.
func (s *Service) ConnSecret(ctx context.Context, machine, connection, field string, pin *hubproto.SecretBinding) (owner, secret string, a Auth, err error) {
	// Read the holder and the config from the same database snapshot.
	query := `SELECT ` + connCols + ` FROM connections WHERE id = ? AND managed = 1 AND EXISTS (
		SELECT 1 FROM connection_bindings WHERE connection_id = connections.id AND machine_id = ? AND machine_id <> ''`
	args := []any{connection, machine}
	if pin != nil {
		if pin.Epoch <= 0 || pin.Version <= 0 {
			return "", "", a, ErrNotHolder
		}
		query += ` AND epoch = ?`
		args = append(args, pin.Epoch)
	}
	query += `)`
	if pin != nil {
		query += ` AND version = ?`
		args = append(args, pin.Version)
	}
	c, err := scanConnection(s.db.QueryRow(ctx, query, args...))
	if errors.Is(err, ErrNotFound) {
		err = ErrNotHolder
	}
	if err != nil {
		return "", "", a, err
	}
	if field != "" {
		name := c.Config[SafePrefix+field]
		if name == "" {
			return "", "", a, invalid("the connection keeps no %s", field)
		}
		return c.Owner, name, Auth{Kind: hubproto.AuthNone}, nil
	}
	if c.Auth.Kind == hubproto.AuthOAuth2Code {
		return c.Owner, "", c.Auth, nil // the access token: OAuthAccess
	}
	if c.Auth.Kind == hubproto.AuthNone && pin != nil {
		return c.Owner, "", c.Auth, nil // a keyless call still verifies that its binding is current
	}
	if c.Auth.Kind == hubproto.AuthNone || c.Auth.Secret == "" {
		return "", "", a, invalid("the connection has no key")
	}
	return c.Owner, c.Auth.Secret, c.Auth, nil
}

// publishTools keeps the catalogs a machine sent: only of a connection it holds at that epoch, and only when changed.
func (s *Service) publishTools(ctx context.Context, machine string, cats []hubproto.ConnTools) error {
	for _, cat := range cats {
		if len(cat.Tools) > 2000 {
			continue
		}
		b, err := s.Binding(ctx, cat.Connection)
		if err != nil || b.Machine != machine || b.Epoch != cat.Epoch {
			continue
		}
		if cat.Tools == nil {
			cat.Tools = []hubproto.ConnTool{}
		}
		hash := hubproto.ToolsHash(cat.Tools)
		raw, _ := json.Marshal(cat.Tools)
		if len(raw) > 4<<20 {
			s.log.Warn("catalog too large, not kept", "connection", cat.Connection, "bytes", len(raw))
			continue
		}
		var previous string
		_ = s.db.QueryRow(ctx, "SELECT hash FROM connection_tools WHERE connection_id = ? AND epoch = ?", cat.Connection, cat.Epoch).Scan(&previous)
		if _, err := s.db.Exec(ctx, `INSERT INTO connection_tools (connection_id, epoch, hash, tools, updated_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (connection_id) DO UPDATE SET epoch = excluded.epoch, hash = excluded.hash, tools = excluded.tools, updated_at = excluded.updated_at`,
			cat.Connection, cat.Epoch, hash, string(raw), store.Ms(s.now())); err != nil {
			return err
		}
		if previous != hash {
			c, err := s.Connection(ctx, cat.Connection)
			if err == nil && (c.Kind == "api" || c.Kind == "mcp" && c.Config[hubproto.ConfigLocal] != hubproto.LocalConn) {
				s.bus.Signal(eventbus.TypeConnectionReady, cat.Connection, map[string]string{"connection": cat.Connection, "machine": machine})
			}
		}

	}
	return nil
}

// Tools are a connection's tools as its holder published them last (nil: never).
func (s *Service) Tools(ctx context.Context, connection string) ([]hubproto.ConnTool, error) {
	var raw string
	err := s.db.QueryRow(ctx, `SELECT tools FROM connection_tools WHERE connection_id = ?`, connection).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tools []hubproto.ConnTool
	_ = json.Unmarshal([]byte(raw), &tools)
	return tools, nil
}

// Caller is who calls a connection: the machine the request came from, its owner and the owner's organization there.
type Caller struct {
	Machine string
	User    string
	Org     string
}

// may says whether a caller may call a connection: its owner, or a member of the organization it is open to.
func (c Connection) may(by Caller) bool {
	if by.User == "" {
		return false
	}
	if c.Owner == by.User {
		return true
	}
	return (c.Scope == "team" || c.Scope == "org") && c.Org != "" && c.Org == by.Org
}

// Catalog is every managed connection a caller may call, with its tools.
func (s *Service) Catalog(ctx context.Context, by Caller) ([]hubproto.RemoteConn, error) {
	rows, err := s.db.Query(ctx, `SELECT `+connCols+` FROM connections WHERE managed = 1 AND (owner_id = ? OR (org_id <> '' AND org_id = ? AND scope IN ('team', 'org'))) ORDER BY id`, by.User, by.Org)
	if err != nil {
		return nil, err
	}
	var conns []Connection
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		if c.may(by) && (c.Config[configScoutOnly] != "yes" || c.Origin == by.Machine && c.Owner == by.User) {
			conns = append(conns, c)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]hubproto.RemoteConn, 0, len(conns))
	for _, c := range conns {
		b, err := s.Binding(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		tools, err := s.Tools(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if tools == nil {
			tools = []hubproto.ConnTool{}
		}
		rc := hubproto.RemoteConn{ID: c.ID, Name: c.Name, Kind: c.Kind, Connector: c.Config["connector"], Held: b.Machine != "" && b.Machine == by.Machine,
			Online: b.Machine != "" && s.link != nil && s.link.Online(b.Machine), Tools: tools,
			Machine: b.Machine, Epoch: b.Epoch, Version: c.Version, Waiting: b.Waiting, OriginMachine: c.Origin, OriginID: c.Config[hubproto.ConfigOriginID],
			Class: c.SourceClass, OriginOnly: c.originOnly(), Mine: c.Owner == by.User, Local: c.Config[hubproto.ConfigLocal]}
		if b.Machine != "" {
			if m, err := s.db.S().MachineByID(ctx, b.Machine); err == nil {
				rc.MachineName = m.Name
			}
		}
		_ = s.db.QueryRow(ctx, `SELECT COALESCE(MAX(ss.last_ok), 0) FROM source_state ss JOIN sources src ON src.id = ss.source_id WHERE src.connection_id = ?`, c.ID).Scan(&rc.LastOK)
		if c.Auth.Kind == hubproto.AuthOAuth2Code {
			if st, err := s.OAuth(ctx, c.ID); err == nil {
				rc.Auth = st.Status
			}
		}
		out = append(out, rc)
	}
	return out, nil
}

// Demand: a connection whose holder is offline moves to the caller's machine at once when it may (docs/hub/sources.md,
// «по спросу»).
const (
	// DemandOffline is how long a holder must be offline.
	DemandOffline = 30 * time.Second
	// DemandEvery is the least time since the last move.
	DemandEvery = 30 * time.Minute
)

// Call passes a call of a tool to the machine that holds the connection, and gives its answer back. The call is
// recorded in connection_calls (who, which connection and tool, sizes, outcome, time), never its arguments or answer.
func (s *Service) Call(ctx context.Context, by Caller, call hubproto.ConnCall) (hubproto.ConnCallResult, error) {
	res, body, err := s.CallStreaming(ctx, by, call)
	if err != nil || body == nil {
		return res, err
	}
	defer body.Close()
	raw, err := io.ReadAll(body)
	if err != nil {
		return hubproto.ConnCallResult{}, httpx.New(http.StatusBadGateway, hubproto.ConnUnknown, "Большой ответ оборвался")
	}
	res.Result, res.Stream = raw, nil
	return res, nil
}

// CallStreaming is Call whose answer, when it is larger than a frame, comes as a stream read from the holder's runtime
// through a tunnel of its link (body, its size in res.Stream.Size, checked against the holder's digest as it is read):
// the link's frames and pings never wait behind it. body is nil for an answer in a frame.
func (s *Service) CallStreaming(ctx context.Context, by Caller, call hubproto.ConnCall) (hubproto.ConnCallResult, io.ReadCloser, error) {
	res, holder, start, err := s.call(ctx, by, call)
	if err != nil || res.Stream == nil {
		return res, nil, err
	}
	st := *res.Stream
	if st.Size > hubproto.CallStreamMax || s.transport == nil {
		s.journal(ctx, by, call, holder, int(st.Size), hubproto.CallTooLarge, start)
		return hubproto.ConnCallResult{Outcome: hubproto.CallTooLarge, Error: "the answer is too large"}, nil, nil
	}
	body, err := s.openStream(ctx, holder, call.CallID, st)
	if err != nil {
		s.log.Info("a large answer not read", "connection", call.Connection, "machine", holder, "error", err)
		s.journal(ctx, by, call, holder, 0, "unknown", start)
		return hubproto.ConnCallResult{}, nil, httpx.New(http.StatusBadGateway, hubproto.ConnUnknown, "Инструмент ответил, но большой ответ не удалось забрать с машины подключения")
	}
	s.journal(ctx, by, call, holder, int(st.Size), res.Outcome, start)
	s.stats.count(&s.stats.calls, "stream", 1)
	return res, body, nil
}

// openStream reads a holder's large answer through a tunnel: GET CallStreamPath/<call id> with its token.
func (s *Service) openStream(ctx context.Context, holder, callID string, st hubproto.CallStream) (io.ReadCloser, error) {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hubproto.CallTimeout)
	req, err := http.NewRequestWithContext(sctx, http.MethodGet, "http://runtime"+hubproto.CallStreamPath+"/"+url.PathEscape(callID), nil)
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set(hubproto.CallStreamHeader, st.Token)
	res, err := (&http.Client{Transport: s.transport(holder), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	if res.StatusCode != http.StatusOK || (res.ContentLength >= 0 && res.ContentLength != st.Size) {
		res.Body.Close()
		cancel()
		return nil, fmt.Errorf("the runtime answered %d with %d bytes", res.StatusCode, res.ContentLength)
	}
	return &checked{r: res.Body, want: st.Size, sum: st.SHA256, h: sha256.New(), cancel: cancel}, nil
}

// checked reads a stream and fails at its end unless its size and digest are the holder's.
type checked struct {
	r      io.ReadCloser
	want   int64
	n      int64
	sum    string
	h      hash.Hash
	cancel context.CancelFunc
}

func (c *checked) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	c.h.Write(p[:n])
	if c.n > c.want {
		return n, errors.New("the stream is longer than said")
	}
	if errors.Is(err, io.EOF) && (c.n != c.want || hex.EncodeToString(c.h.Sum(nil)) != c.sum) {
		return n, fmt.Errorf("%w: %d of %d bytes, digest matches %v", io.ErrUnexpectedEOF, c.n, c.want, hex.EncodeToString(c.h.Sum(nil)) == c.sum)
	}
	return n, err
}

func (c *checked) Close() error {
	c.cancel()
	return c.r.Close()
}

// call passes the call to the holder and gives its answer as it came: a result, or where its stream is (journaled by
// the caller then).
func (s *Service) call(ctx context.Context, by Caller, call hubproto.ConnCall) (hubproto.ConnCallResult, string, time.Time, error) {
	start := s.now()
	res, holder, err := s.callHolder(ctx, by, call, start)
	return res, holder, start, err
}

type approvedNativeKey struct{}

func (s *Service) callHolder(ctx context.Context, by Caller, call hubproto.ConnCall, start time.Time) (hubproto.ConnCallResult, string, error) {
	if call.CallID == "" || len(call.CallID) > 64 || call.Tool == "" || len(call.Tool) > 200 {
		return hubproto.ConnCallResult{}, "", httpx.Invalid("call", "Вызов без id или инструмента")
	}
	c, err := s.Connection(ctx, call.Connection)
	if err != nil || !c.Managed || !c.may(by) {
		if err != nil && !errors.Is(err, ErrNotFound) {
			return hubproto.ConnCallResult{}, "", err
		}
		s.journal(ctx, by, call, "", 0, "denied", start)
		return hubproto.ConnCallResult{}, "", httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
	}
	if c.Config[configScoutOnly] == "yes" && ctx.Value(scoutCallKey{}) != true {
		return hubproto.ConnCallResult{}, "", httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
	}
	approved, _ := ctx.Value(approvedNativeKey{}).(bool)
	if c.Kind == "connector" && c.Config["connector"] == "telegram-bot" && (call.Tool == replyspec.Tool || call.Tool == replyspec.ReadTool) {
		if approved != (call.Tool == replyspec.Tool) || by.Machine != "" || call.Chat != "" || !call.ViaHolder || call.Version <= 0 || ctx.Value(automationReplyKey{}) != call.CallID {
			s.journal(ctx, by, call, "", 0, "denied", start)
			return hubproto.ConnCallResult{}, "", httpx.New(http.StatusForbidden, "action_denied", "Для ответа требуется разрешение автоматизации")
		}
	}
	if approved && (c.Kind != "connector" || c.Scope != ScopeUser || c.Owner != by.User || c.Config[hubproto.ConfigOriginID] == "" || call.Version <= 0) {
		return hubproto.ConnCallResult{}, "", httpx.New(http.StatusForbidden, "action_denied", "Нет доступа к действию подключения")
	}
	if call.Version != 0 && c.Version != call.Version {
		s.journal(ctx, by, call, "", 0, hubproto.CallChanged, start)
		return hubproto.ConnCallResult{}, "", httpx.New(http.StatusConflict, hubproto.ConnChanged, "Подключение изменилось. Проверьте его перед вызовом.")
	}
	b, err := s.Binding(ctx, c.ID)
	if err != nil {
		return hubproto.ConnCallResult{}, "", err
	}
	switch {
	case b.Machine == "":
		s.journal(ctx, by, call, "", 0, "no_executor", start)
		return hubproto.ConnCallResult{}, "", httpx.New(http.StatusServiceUnavailable, hubproto.ConnNoHolder, "Подключение ждёт исполнителя").With("waiting", b.Waiting)
	case b.Machine == by.Machine && !call.ViaHolder:
		return hubproto.ConnCallResult{}, "", httpx.New(http.StatusConflict, hubproto.ConnLocal, "Подключение держит эта же машина")
	}
	if s.link == nil || !s.link.Online(b.Machine) {
		s.journal(ctx, by, call, b.Machine, 0, "offline", start)
		if s.demand(ctx, c, b, by) {
			return hubproto.ConnCallResult{}, "", httpx.New(http.StatusConflict, hubproto.ConnMoving, "Машина подключения не на связи: оно переезжает на эту машину, повторите вызов через полминуты")
		}
		return hubproto.ConnCallResult{}, "", httpx.New(http.StatusServiceUnavailable, hubproto.ConnOffline, "Подключение на машине "+b.Machine+", она не на связи").With("machine", b.Machine)
	}
	auditCall := call
	if !approved || by.Machine != b.Machine {
		if approved && c.Config["connector"] == "telegram-bot" && call.Tool == "notify" && call.Chat != "" {
			return hubproto.ConnCallResult{}, "", httpx.New(http.StatusConflict, "chat_return_unavailable", "Этот бот принимает ответы на уведомление только на машине исходного чата")
		}
		call.Chat = ""
	}
	call.Epoch = b.Epoch
	op := hubproto.OpConnCall
	if call.Version != 0 {
		op = hubproto.OpConnCallPinned
	}
	if approved {
		op = hubproto.OpConnApprovedAction
	}
	raw, err := s.link.Do(ctx, b.Machine, op, call, hubproto.CallTimeout)
	if err != nil {
		var he *httpx.Error
		if errors.As(err, &he) {
			switch {
			case he.Code == httpx.ErrMachineOffline.Code:
				s.journal(ctx, by, call, b.Machine, 0, "offline", start)
				return hubproto.ConnCallResult{}, "", httpx.New(http.StatusServiceUnavailable, hubproto.ConnOffline, "Подключение на машине "+b.Machine+", она не на связи").With("machine", b.Machine)
			case op == hubproto.OpConnCallPinned && he.Code == "provider_off":
				s.journal(ctx, by, call, b.Machine, 0, "unsupported", start)
				return hubproto.ConnCallResult{}, "", httpx.New(http.StatusUnprocessableEntity, "provider_off", "Обновите агент на машине подключения: он не проверяет версию подключения")
			}
		}
		// The call went out and no answer came: it may have been made. A tool that changes something is never called
		// again by itself; the agent or the person decides.
		s.journal(ctx, by, call, b.Machine, 0, "unknown", start)
		s.stats.count(&s.stats.calls, "unknown", 1)
		return hubproto.ConnCallResult{}, "", httpx.New(http.StatusGatewayTimeout, hubproto.ConnUnknown, "Вызов ушёл на машину подключения, ответа нет: он мог выполниться")
	}
	var res hubproto.ConnCallResult
	if err := json.Unmarshal(raw, &res); err != nil || res.Outcome == "" {
		s.journal(ctx, by, call, b.Machine, len(raw), "unreadable", start)
		return hubproto.ConnCallResult{}, "", httpx.New(http.StatusBadGateway, "machine_error", "Машина подключения ответила непонятно")
	}
	if res.Stream == nil {
		s.journal(ctx, by, auditCall, b.Machine, len(res.Result), res.Outcome, start)
		s.stats.count(&s.stats.calls, res.Outcome, 1)
	}
	return res, b.Machine, nil
}

// demand binds a connection whose holder is offline to the caller's machine, when everything allows it: a cursor
// connection, its holder offline for DemandOffline, the caller's machine a candidate, no move in DemandEvery.
func (s *Service) demand(ctx context.Context, c Connection, b BindingRow, by Caller) bool {
	if c.SourceClass != hubproto.ClassCursor || by.Machine == "" {
		return false
	}
	if c.Auth.Kind == hubproto.AuthOAuth2Code && s.refreshOpen(ctx, c.ID) {
		return false // a refresh in flight: the connection stays where it is until it is settled
	}
	now := s.now()
	if b.ReboundAt != 0 && now.Sub(time.UnixMilli(b.ReboundAt)) < DemandEvery {
		return false
	}
	var lastSeen sql.NullInt64
	if err := s.db.QueryRow(ctx, `SELECT at FROM executor_beats WHERE machine_id = ?`, b.Machine).Scan(&lastSeen); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if lastSeen.Valid && now.Sub(time.UnixMilli(lastSeen.Int64)) < DemandOffline {
		return false
	}
	beats, err := s.beats(ctx)
	if err != nil {
		return false
	}
	machine := func(id string) *store.Machine {
		m, err := s.db.S().MachineByID(ctx, id)
		if err != nil {
			return nil
		}
		return &m
	}
	if !s.candidate(ctx, connRow{Connection: c, BindingRow: b}, by.Machine, machine, beats) {
		return false
	}
	if _, err := s.Bind(ctx, c.ID, by.Machine, "demand"); err != nil {
		s.log.Info("demand binding failed", "connection", c.ID, "machine", by.Machine, "error", err)
		return false
	}
	s.stats.count(&s.stats.rebinds, "demand", 1)
	return true
}

// journal records one call: never its arguments nor its answer.
func (s *Service) journal(ctx context.Context, by Caller, call hubproto.ConnCall, holder string, size int, outcome string, start time.Time) {
	if outcome == hubproto.CallOK && call.Chat != "" && by.User != "" && by.Machine != "" {
		var run string
		if err := s.db.QueryRow(ctx, `SELECT id FROM dot_worker_runs WHERE user_id=? AND machine_id=? AND conversation_id=?
            AND status='running' LIMIT 1`, by.User, by.Machine, call.Chat).Scan(&run); err == nil {
			tools, err := s.Tools(ctx, call.Connection)
			if err == nil {
				for _, tool := range tools {
					if tool.Name == call.Tool && watchReadTool(tool) {
						call.CallID = "dot_read_" + call.CallID
						break
					}
				}
			}
		}
	}
	took := s.now().Sub(start).Milliseconds()
	if _, err := s.db.Exec(ctx, `INSERT INTO connection_calls (id, call_id, connection_id, caller_user, caller_machine, holder, tool, args_bytes, result_bytes, outcome, took_ms, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"cc_"+store.RandomBase32(12), call.CallID, call.Connection, by.User, by.Machine, holder, call.Tool, len(call.Args), size, outcome, took, store.Ms(start)); err != nil {
		s.log.Warn("call not journaled", "connection", call.Connection, "error", err)
	}
}

// Calls are the journal of a connection's calls, newest first.
func (s *Service) Calls(ctx context.Context, connection string, limit int) ([]CallRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(ctx, `SELECT call_id, caller_user, caller_machine, holder, tool, args_bytes, result_bytes, outcome, took_ms, at
		FROM connection_calls WHERE connection_id = ? ORDER BY at DESC, id DESC LIMIT ?`, connection, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallRow
	for rows.Next() {
		var r CallRow
		if err := rows.Scan(&r.CallID, &r.User, &r.Machine, &r.Holder, &r.Tool, &r.ArgsBytes, &r.ResultBytes, &r.Outcome, &r.TookMs, &r.At); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CallRow is one call in the journal.
type CallRow struct {
	CallID      string `json:"callId"`
	User        string `json:"user"`
	Machine     string `json:"machine"`
	Holder      string `json:"holder"`
	Tool        string `json:"tool"`
	ArgsBytes   int64  `json:"argsBytes"`
	ResultBytes int64  `json:"resultBytes"`
	Outcome     string `json:"outcome"`
	TookMs      int64  `json:"tookMs"`
	At          int64  `json:"at"`
}
