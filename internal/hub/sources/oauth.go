package sources

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/textcut"
)

// OAuth of a managed connection lives in the hub (docs/hub/sources.md «OAuth в хабе», decision of 27.11): the client
// and its registration, the tokens, and when to refresh. Machines get only a short access token, from SecretsConn, and
// only the holder of the binding now. The request to the provider goes by the connection's route: the hub itself
// (direct, oauthnet.go) or a machine of the owner (via_machine, hubproto.OpOAuthRefresh), which writes the answer to its
// spool and gives it again until the hub took it.
//
// A refresh runs under a lease, not a transaction: the lease has an epoch, a result is taken only with the epoch it
// was started under, and no lock of the database is held over the network. Two replicas that both want a fresh token
// make one request: the second waits for the first's tokens. A replica that got its answer after its lease was taken
// over (a «zombie») writes nothing. A request whose outcome is unknown is never repeated blind: through a machine, the
// hub waits for it to come back with the answer from its spool (OAuthSpoolWait); directly, the old refresh token is
// tried once more at once, within the provider's window for reuse. A refusal of the old token is «sign in again».

// OAuthConfig is how an OAuth connection signs in: its endpoints, pinned when it is made (the machine that makes the
// connection discovered them; the hub never fetches metadata), its client when one is known, and its route.
type OAuthConfig struct {
	AuthorizeEndpoint string `json:"authorizeEndpoint"`
	TokenEndpoint     string `json:"tokenEndpoint"`
	RegisterEndpoint  string `json:"registerEndpoint,omitempty"`
	Scope             string `json:"scope,omitempty"`
	Resource          string `json:"resource,omitempty"`
	ClientID          string `json:"clientId,omitempty"`
	ClientSecret      string `json:"clientSecret,omitempty"`
	// AuthMethod is how the client proves itself at the token endpoint: none (PKCE only), client_secret_post or
	// client_secret_basic.
	AuthMethod string `json:"authMethod,omitempty"`
	// Route is auto, direct or via_machine (an identity provider with mTLS, or one inside the company's network).
	Route string `json:"route,omitempty"`
}

// Timings of OAuth.
const (
	// oauthLease is how long a refresh lease holds: longer than a request to a provider by either route.
	oauthLease = 2*hubproto.OAuthTimeout + 15*time.Second
	// oauthEarly is how long before its expiry an access token is refreshed by the leader.
	oauthEarly = 5 * time.Minute
	// oauthMinValid is the least life an access token given to a machine has left; less, and it is refreshed first.
	oauthMinValid = time.Minute
	// oauthDirectCheck is how often a connection on via_machine tries whether direct works again.
	oauthDirectCheck = time.Hour
	// oauthFlowTTL is how long a sign-in waits for its callback.
	oauthFlowTTL = 10 * time.Minute
	// oauthRetry is how often a connection without a network path is tried again.
	oauthRetry = time.Minute
)

// Statuses of an OAuth connection.
const (
	oauthNew     = "new"     // nobody signed in yet
	oauthOK      = "ok"      // tokens are good
	oauthRelogin = "relogin" // the provider refused the refresh token
	oauthNoPath  = "no_path" // neither the hub nor a machine of the owner reached the provider
	oauthPending = "pending" // a refresh waits for a machine's spool
)

// OAuthError is a refusal of an OAuth connection's key or sign-in: Code is a hubproto.OAuth* value.
type OAuthError struct {
	Code    string
	Message string
}

func (e *OAuthError) Error() string { return e.Message }

var (
	errNoPath  = &OAuthError{Code: hubproto.OAuthNoPath, Message: "Нет сетевого пути к провайдеру: ни хаб, ни машины владельца сейчас его не видят"}
	errRelogin = &OAuthError{Code: hubproto.OAuthRelogin, Message: "Провайдер не принял ключ обновления: войдите заново"}
	errWaiting = &OAuthError{Code: hubproto.OAuthWaiting, Message: "Обновление ключа ждёт ответа машины, которая его делала"}
)

// intent is the refresh in flight, written before the request goes: what a replica that comes after needs to know.
type intent struct {
	Epoch   int64  `json:"epoch"`
	Route   string `json:"route"`
	Machine string `json:"machine,omitempty"`
	Started int64  `json:"started"`
	// State is posting (the request is being made) or await (its outcome is unknown: the machine's spool is awaited
	// until Deadline).
	State    string `json:"state"`
	Deadline int64  `json:"deadline,omitempty"`
}

// oauthRow is a connection's OAuth row, its secrets opened.
type oauthRow struct {
	conn                                                Connection
	authorize, token, register, scope, resource         string
	clientID, clientSecret, authMethod                  string
	access                                              string
	accessExpires                                       int64
	refresh                                             string
	route, routeNow                                     string
	directChecked, leaseEpoch, leaseUntil, appliedLease int64
	intent                                              *intent
	status, lastError                                   string
	refreshes                                           int64
}

const oauthCols = `authorize_endpoint, token_endpoint, register_endpoint, scope, resource, client_id, client_secret, auth_method,
	access_token, access_expires, refresh_token, route, route_now, direct_checked_at, lease_epoch, lease_until, intent,
	applied_lease, status, last_error, refreshes`

// field binds a sealed secret to its connection and its column, so a value copied to another row does not open.
func field(connection, name string) string { return "oauth:" + connection + ":" + name }

func (s *Service) sealField(c Connection, name, value string) string {
	if value == "" {
		return ""
	}
	return s.memo.seal(c.Owner, field(c.ID, name), []byte(value))
}

func (s *Service) openField(c Connection, name, sealed string) string {
	if sealed == "" {
		return ""
	}
	return string(s.memo.open(c.Owner, field(c.ID, name), sealed))
}

func (s *Service) oauthRow(ctx context.Context, q store.Q, id string, lock bool) (oauthRow, error) {
	var r oauthRow
	c, err := scanConnection(q.QueryRow(ctx, `SELECT `+connCols+` FROM connections WHERE id = ?`, id))
	if err != nil {
		return r, err
	}
	r.conn = c
	query := `SELECT ` + oauthCols + ` FROM connection_oauth WHERE connection_id = ?`
	if lock {
		query += forUpdate(s.db)
	}
	var secret, access, refresh, in string
	err = q.QueryRow(ctx, query, id).Scan(&r.authorize, &r.token, &r.register, &r.scope, &r.resource, &r.clientID, &secret, &r.authMethod,
		&access, &r.accessExpires, &refresh, &r.route, &r.routeNow, &r.directChecked, &r.leaseEpoch, &r.leaseUntil, &in,
		&r.appliedLease, &r.status, &r.lastError, &r.refreshes)
	if errors.Is(err, sql.ErrNoRows) {
		return r, invalid("the connection does not sign in with OAuth")
	}
	if err != nil {
		return r, err
	}
	r.clientSecret, r.access, r.refresh = s.openField(c, "client_secret", secret), s.openField(c, "access", access), s.openField(c, "refresh", refresh)
	if in != "" {
		var x intent
		if json.Unmarshal([]byte(in), &x) == nil {
			r.intent = &x
		}
	}
	return r, nil
}

// SetOAuth makes a connection sign in with OAuth: its endpoints pinned, its client if known. Tokens it had are gone,
// and the owner signs in again (StartOAuth). The holder hears it with its next binding.
func (s *Service) SetOAuth(ctx context.Context, id string, cfg OAuthConfig) error {
	if s.memo == nil {
		return invalid("the hub has no key to keep OAuth tokens (HUB_SECRET_KEY)")
	}
	if err := validEndpoint(cfg.AuthorizeEndpoint, true); err != nil {
		return err
	}
	if err := validEndpoint(cfg.TokenEndpoint, true); err != nil {
		return err
	}
	if err := validEndpoint(cfg.RegisterEndpoint, false); err != nil {
		return err
	}
	if cfg.ClientID == "" && cfg.RegisterEndpoint == "" {
		return invalid("an OAuth connection names its client or where to register one")
	}
	switch cfg.AuthMethod {
	case "":
		cfg.AuthMethod = "none"
	case "none", "client_secret_post", "client_secret_basic":
	default:
		return invalid("auth method %q", cfg.AuthMethod)
	}
	switch cfg.Route {
	case "":
		cfg.Route = hubproto.OAuthRouteAuto
	case hubproto.OAuthRouteAuto, hubproto.OAuthRouteDirect, hubproto.OAuthRouteViaMachine:
	default:
		return invalid("route %q: auto, direct or via_machine", cfg.Route)
	}
	c, err := s.Connection(ctx, id)
	if err != nil {
		return err
	}
	routeNow := hubproto.OAuthRouteDirect
	if cfg.Route == hubproto.OAuthRouteViaMachine || (cfg.Route == hubproto.OAuthRouteAuto && s.oauthNet.Route == hubproto.OAuthRouteViaMachine) {
		routeNow = hubproto.OAuthRouteViaMachine
	}
	now := store.Ms(s.now())
	auth, _ := json.Marshal(Auth{Kind: hubproto.AuthOAuth2Code})
	return s.db.Tx(ctx, func(st store.Store) error {
		q := st.Q()
		if _, err := q.Exec(ctx, `INSERT INTO connection_oauth (connection_id, authorize_endpoint, token_endpoint, register_endpoint, scope, resource, client_id, client_secret, auth_method, route, route_now, status, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'new', ?)
			ON CONFLICT (connection_id) DO UPDATE SET authorize_endpoint = excluded.authorize_endpoint, token_endpoint = excluded.token_endpoint,
				register_endpoint = excluded.register_endpoint, scope = excluded.scope, resource = excluded.resource, client_id = excluded.client_id,
				client_secret = excluded.client_secret, auth_method = excluded.auth_method, route = excluded.route, route_now = excluded.route_now,
				access_token = '', access_expires = 0, refresh_token = '', intent = '', lease_until = 0, status = 'new', last_error = '', updated_at = excluded.updated_at`,
			id, cfg.AuthorizeEndpoint, cfg.TokenEndpoint, cfg.RegisterEndpoint, cfg.Scope, cfg.Resource, cfg.ClientID,
			s.sealField(c, "client_secret", cfg.ClientSecret), cfg.AuthMethod, cfg.Route, routeNow, now); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `UPDATE connections SET auth = ?, version = version + 1, updated_at = ? WHERE id = ?`, string(auth), now, id)
		return err
	})
}

// OAuthState is what a person and the tests see of a connection's OAuth: never a token.
type OAuthState struct {
	Status        string `json:"status"`
	Route         string `json:"route"`
	RouteNow      string `json:"routeNow"`
	AccessExpires int64  `json:"accessExpires,omitempty"`
	LeaseEpoch    int64  `json:"leaseEpoch"`
	Refreshes     int64  `json:"refreshes"`
	Pending       bool   `json:"pending,omitempty"`
	LastError     string `json:"lastError,omitempty"`
}

// OAuth is the state of a connection's OAuth.
func (s *Service) OAuth(ctx context.Context, id string) (OAuthState, error) {
	r, err := s.oauthRow(ctx, s.db.S().Q(), id, false)
	if err != nil {
		return OAuthState{}, err
	}
	return OAuthState{Status: r.status, Route: r.route, RouteNow: r.routeNow, AccessExpires: r.accessExpires, LeaseEpoch: r.leaseEpoch,
		Refreshes: r.refreshes, Pending: r.intent != nil, LastError: r.lastError}, nil
}

// refreshOpen says whether a refresh of the connection is in flight: then it does not move on demand.
func (s *Service) refreshOpen(ctx context.Context, id string) bool {
	var in string
	err := s.db.QueryRow(ctx, `SELECT intent FROM connection_oauth WHERE connection_id = ?`, id).Scan(&in)
	return err == nil && in != ""
}

// --- the access token for the holder ---

// OAuthAccess is the access token of a connection for its holder now (ConnSecret already checked the binding): fresh
// for at least oauthMinValid, refreshed first when it is not.
func (s *Service) OAuthAccess(ctx context.Context, id string) (token string, expires int64, err error) {
	r, err := s.oauthRow(ctx, s.db.S().Q(), id, false)
	if err != nil {
		return "", 0, err
	}
	if r.fresh(s.now(), oauthMinValid) {
		return r.access, r.accessExpires, nil
	}
	if err := s.ensureFresh(ctx, id, oauthMinValid); err != nil {
		// A token that still lives is better than none while a refresh waits.
		if r.access != "" && r.accessExpires > store.Ms(s.now()) {
			return r.access, r.accessExpires, nil
		}
		return "", 0, err
	}
	r, err = s.oauthRow(ctx, s.db.S().Q(), id, false)
	if err != nil {
		return "", 0, err
	}
	return r.access, r.accessExpires, nil
}

// fresh says the access token lives at least d more (a token without an expiry counts as fresh).
func (r oauthRow) fresh(now time.Time, d time.Duration) bool {
	if r.access == "" || r.status == oauthRelogin {
		return false
	}
	return r.accessExpires == 0 || r.accessExpires-store.Ms(now) >= d.Milliseconds()
}

// ensureFresh refreshes a connection's token unless it lives at least d more. A refresh another replica (or another
// call here) is making is waited for, not made twice.
func (s *Service) ensureFresh(ctx context.Context, id string, d time.Duration) error {
	deadline := time.Now().Add(oauthLease + 5*time.Second)
	for {
		r, err := s.oauthRow(ctx, s.db.S().Q(), id, false)
		if err != nil {
			return err
		}
		if r.fresh(s.now(), d) {
			return nil
		}
		switch r.status {
		case oauthRelogin:
			return errRelogin
		case oauthNew:
			return &OAuthError{Code: hubproto.OAuthRelogin, Message: "Владелец ещё не вошёл в подключение"}
		}
		if r.refresh == "" {
			return errRelogin
		}
		if r.intent != nil && r.intent.State == "await" {
			return errWaiting
		}
		epoch, ok, err := s.takeLease(ctx, id)
		if err != nil {
			return err
		}
		if ok {
			// Another refresh may have ended between the read above and the lease: its token counts.
			if cur, err := s.oauthRow(ctx, s.db.S().Q(), id, false); err == nil && cur.fresh(s.now(), d) {
				s.releaseLease(ctx, id, epoch)
				return nil
			}
			return s.refreshUnder(ctx, id, epoch)
		}
		if time.Now().After(deadline) {
			return &OAuthError{Code: hubproto.OAuthWaiting, Message: "Ключ обновляет другая реплика хаба, ответа ещё нет"}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// RefreshNow refreshes a connection's token now, whatever its age: the leader's early refresh and the tests. A refresh
// in flight elsewhere is waited for and counts.
func (s *Service) RefreshNow(ctx context.Context, id string) error {
	r, err := s.oauthRow(ctx, s.db.S().Q(), id, false)
	if err != nil {
		return err
	}
	before := r.refreshes
	deadline := time.Now().Add(oauthLease + 5*time.Second)
	for {
		if r.status == oauthRelogin || r.refresh == "" {
			return errRelogin
		}
		if r.intent != nil && r.intent.State == "await" {
			return errWaiting
		}
		epoch, ok, err := s.takeLease(ctx, id)
		if err != nil {
			return err
		}
		if ok {
			// Someone refreshed while this one waited: that is the refresh asked for.
			if cur, err := s.oauthRow(ctx, s.db.S().Q(), id, false); err == nil && cur.refreshes != before {
				s.releaseLease(ctx, id, epoch)
				return nil
			}
			return s.refreshUnder(ctx, id, epoch)
		}
		if time.Now().After(deadline) {
			return &OAuthError{Code: hubproto.OAuthWaiting, Message: "Ключ обновляет другая реплика хаба, ответа ещё нет"}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		if r, err = s.oauthRow(ctx, s.db.S().Q(), id, false); err != nil {
			return err
		}
		if r.refreshes != before && r.intent == nil {
			return nil
		}
	}
}

// --- the lease ---

// takeLease takes the connection's refresh lease when nobody holds it: a new epoch.
func (s *Service) takeLease(ctx context.Context, id string) (int64, bool, error) {
	now := store.Ms(s.now())
	res, err := s.db.Exec(ctx, `UPDATE connection_oauth SET lease_epoch = lease_epoch + 1, lease_until = ? WHERE connection_id = ? AND lease_until <= ?`,
		now+oauthLease.Milliseconds(), id, now)
	if err != nil {
		return 0, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, false, nil
	}
	var epoch int64
	if err := s.db.QueryRow(ctx, `SELECT lease_epoch FROM connection_oauth WHERE connection_id = ?`, id).Scan(&epoch); err != nil {
		return 0, false, err
	}
	return epoch, true, nil
}

// releaseLease gives the lease back when it is still epoch's, its intent closed.
func (s *Service) releaseLease(ctx context.Context, id string, epoch int64) {
	if _, err := s.db.Exec(ctx, `UPDATE connection_oauth SET lease_until = 0, intent = '' WHERE connection_id = ? AND lease_epoch = ?`, id, epoch); err != nil {
		s.log.Warn("oauth lease not released", "connection", id, "error", err)
	}
}

// setIntent writes the intent of epoch's refresh, only while the lease is still epoch's.
func (s *Service) setIntent(ctx context.Context, id string, x intent, until int64) bool {
	raw, _ := json.Marshal(x)
	res, err := s.db.Exec(ctx, `UPDATE connection_oauth SET intent = ?, lease_until = ? WHERE connection_id = ? AND lease_epoch = ?`, string(raw), until, id, x.Epoch)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// finish closes epoch's refresh: tokens from body (status ok), or a status and an error. Nothing is written when the
// lease is no longer epoch's — the answer of a zombie.
func (s *Service) finish(ctx context.Context, id string, epoch int64, body []byte, status, lastErr string) (bool, error) {
	var applied, bad bool
	err := s.db.Tx(ctx, func(st store.Store) error {
		q := st.Q()
		r, err := s.oauthRow(ctx, q, id, true)
		if err != nil {
			return err
		}
		if r.leaseEpoch != epoch || r.intent == nil || r.intent.Epoch != epoch {
			return nil // a zombie's answer, or one taken already
		}
		now := s.now()
		if body == nil {
			_, err := q.Exec(ctx, `UPDATE connection_oauth SET status = ?, last_error = ?, intent = '', lease_until = 0, updated_at = ? WHERE connection_id = ? AND lease_epoch = ?`,
				status, trimErr(lastErr), store.Ms(now), id, epoch)
			applied = err == nil
			return err
		}
		tok, err := parseTokens(body)
		if err != nil {
			_, err := q.Exec(ctx, `UPDATE connection_oauth SET last_error = ?, intent = '', lease_until = 0, updated_at = ? WHERE connection_id = ? AND lease_epoch = ?`,
				trimErr("the provider's answer: "+err.Error()), store.Ms(now), id, epoch)
			bad = err == nil
			return err
		}
		refresh := r.refresh
		if tok.Refresh != "" {
			refresh = tok.Refresh
		}
		var expires int64
		if tok.ExpiresIn > 0 {
			expires = store.Ms(now) + tok.ExpiresIn*1000
		}
		_, err = q.Exec(ctx, `UPDATE connection_oauth SET access_token = ?, access_expires = ?, refresh_token = ?, status = 'ok', last_error = '',
			intent = '', lease_until = 0, applied_lease = ?, refreshes = refreshes + 1, updated_at = ? WHERE connection_id = ? AND lease_epoch = ?`,
			s.sealField(r.conn, "access", tok.Access), expires, s.sealField(r.conn, "refresh", refresh), epoch, store.Ms(now), id, epoch)
		applied = err == nil
		return err
	})
	if err == nil && bad {
		return true, errBadAnswer
	}
	return applied, err
}

// errBadAnswer is a provider's answer of 200 that carries no usable token.
var errBadAnswer = &OAuthError{Code: hubproto.OAuthWaiting, Message: "Провайдер ответил без ключа доступа"}

func trimErr(s string) string {
	return textcut.Bytes(s, 300)
}

// tokens is a token endpoint's answer.
type tokens struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	ExpiresIn int64  `json:"expires_in"`
	Type      string `json:"token_type"`
}

func parseTokens(body []byte) (tokens, error) {
	var t tokens
	if err := json.Unmarshal(body, &t); err != nil {
		return t, errors.New("not JSON")
	}
	if t.Access == "" {
		return t, errors.New("no access_token")
	}
	if t.Type != "" && !strings.EqualFold(t.Type, "bearer") && !strings.EqualFold(t.Type, "dpop") {
		return t, fmt.Errorf("token type %q", t.Type)
	}
	return t, nil
}

// providerError is the OAuth error code of a provider's refusal (invalid_grant...), "" when there is none.
func providerError(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &e)
	return e.Error
}

// --- the refresh ---

// refreshUnder makes the refresh of epoch's lease.
func (s *Service) refreshUnder(ctx context.Context, id string, epoch int64) error {
	r, err := s.oauthRow(ctx, s.db.S().Q(), id, false)
	if err != nil {
		s.releaseLease(ctx, id, epoch)
		return err
	}
	if r.leaseEpoch != epoch {
		return nil
	}
	form := map[string]string{"grant_type": "refresh_token", "refresh_token": r.refresh}
	if r.resource != "" {
		form["resource"] = r.resource
	}
	res := s.post(ctx, r, epoch, hubproto.OAuthKindToken, form, nil)
	if res.unknown && (res.route == hubproto.OAuthRouteDirect || res.retry) {
		// Directly, an answer that did not come: the old refresh token once more, at once, while the provider still
		// takes it again.
		s.log.Info("oauth refresh: outcome unknown, the old token again", "connection", id, "route", "direct")
		res = s.post(ctx, r, epoch, hubproto.OAuthKindToken, form, nil)
	}
	return s.settle(ctx, r, epoch, res)
}

// settle writes what a refresh came to.
func (s *Service) settle(ctx context.Context, r oauthRow, epoch int64, res postResult) error {
	id := r.conn.ID
	switch {
	case res.unknown && res.route == hubproto.OAuthRouteViaMachine && !res.retry:
		// The machine may have the answer in its spool: the lease stays, and the hub waits for it to come back.
		now := store.Ms(s.now())
		deadline := now + hubproto.OAuthSpoolWait.Milliseconds()
		x := intent{Epoch: epoch, Route: res.route, Machine: res.machine, Started: now, State: "await", Deadline: deadline}
		raw, _ := json.Marshal(x)
		// Only while the request is still open: the spool may have brought the answer already.
		res2, err := s.db.Exec(ctx, `UPDATE connection_oauth SET intent = ?, lease_until = ?, status = 'pending', last_error = ?
			WHERE connection_id = ? AND lease_epoch = ? AND intent <> '' AND applied_lease <> ?`,
			string(raw), deadline, "the machine "+res.machine+" did not answer: waiting for its spool", id, epoch, epoch)
		if err != nil {
			return err
		}
		if n, _ := res2.RowsAffected(); n == 0 {
			return nil // taken from the spool meanwhile
		}
		return errWaiting
	case res.unknown:
		_, err := s.finish(ctx, id, epoch, nil, r.status, "no answer from the provider")
		if err != nil {
			return err
		}
		return &OAuthError{Code: hubproto.OAuthWaiting, Message: "Провайдер не ответил на обновление ключа"}
	case res.noPath:
		if _, err := s.finish(ctx, id, epoch, nil, oauthNoPath, res.why); err != nil {
			return err
		}
		return errNoPath
	case res.refused != "":
		if _, err := s.finish(ctx, id, epoch, nil, r.status, res.refused); err != nil {
			return err
		}
		return &OAuthError{Code: hubproto.OAuthNoPath, Message: "Машина отказалась обращаться к провайдеру: " + res.refused}
	}
	return s.apply(ctx, id, epoch, res.status, res.body)
}

// apply takes a provider's answer to epoch's refresh.
func (s *Service) apply(ctx context.Context, id string, epoch int64, status int, body []byte) error {
	switch {
	case status == http.StatusOK:
		ok, err := s.finish(ctx, id, epoch, body, "", "")
		if err != nil {
			return err
		}
		if !ok {
			s.log.Info("oauth answer of an old lease dropped", "connection", id, "epoch", epoch)
			return &OAuthError{Code: hubproto.OAuthWaiting, Message: "Ответ пришёл после того, как обновление перехватили"}
		}
		return nil
	case status >= 400 && status < 500 && (providerError(body) == "invalid_grant" || status == http.StatusUnauthorized):
		if _, err := s.finish(ctx, id, epoch, nil, oauthRelogin, "the provider refused the refresh token: "+providerError(body)); err != nil {
			return err
		}
		return errRelogin
	default:
		if _, err := s.finish(ctx, id, epoch, nil, oauthOK, fmt.Sprintf("the provider answered %d %s", status, providerError(body))); err != nil {
			return err
		}
		return &OAuthError{Code: hubproto.OAuthWaiting, Message: fmt.Sprintf("Провайдер ответил %d на обновление ключа", status)}
	}
}

// --- the routes ---

// postResult is what a request to a provider came to.
type postResult struct {
	route, machine string
	status         int
	body           []byte
	// unknown: the request went and no answer came.
	unknown bool
	// noPath: no route reached the provider; nothing was sent.
	noPath bool
	why    string
	// refused: every machine refused the endpoint's host.
	refused string
	// retry: a machine sent and got nothing back, so it has no answer to wait for: the old token again at once.
	retry bool
}

// post makes one OAuth request by the connection's route: directly first unless it is on via_machine, through a
// machine of the owner on a network error of the direct route.
func (s *Service) post(ctx context.Context, r oauthRow, epoch int64, kind string, form map[string]string, js []byte) postResult {
	endpoint := r.token
	if kind == hubproto.OAuthKindRegister {
		endpoint = r.register
	} else {
		form = withClient(form, r)
	}
	route := r.routeNow
	switch r.route {
	case hubproto.OAuthRouteDirect, hubproto.OAuthRouteViaMachine:
		route = r.route
	}
	var why string
	s.intentNow(ctx, r.conn.ID, epoch, route, "")
	if route == hubproto.OAuthRouteDirect {
		res, sent, err := s.direct(ctx, r, endpoint, kind, form, js)
		switch {
		case err == nil:
			s.stats.count(&s.stats.oauth, "direct/answered", 1)
			res.route = hubproto.OAuthRouteDirect
			return res
		case sent:
			s.stats.count(&s.stats.oauth, "direct/unknown", 1)
			return postResult{route: hubproto.OAuthRouteDirect, unknown: true}
		}
		s.stats.count(&s.stats.oauth, "direct/network", 1)
		why = "direct: " + err.Error()
		if r.route == hubproto.OAuthRouteDirect {
			return postResult{route: hubproto.OAuthRouteDirect, noPath: true, why: why}
		}
		// A network error before anything was sent: the provider is not reachable from the hub — through a machine
		// from now on, direct tried again hourly.
		s.log.Info("oauth: the provider is not reachable directly, through a machine from now on", "connection", r.conn.ID, "error", err)
		_, _ = s.db.Exec(ctx, `UPDATE connection_oauth SET route_now = ?, direct_checked_at = ? WHERE connection_id = ?`,
			hubproto.OAuthRouteViaMachine, store.Ms(s.now()), r.conn.ID)
	}
	return s.viaMachine(ctx, r, epoch, endpoint, kind, form, js, why)
}

// withClient adds the client's proof to a token form.
func withClient(form map[string]string, r oauthRow) map[string]string {
	out := make(map[string]string, len(form)+2)
	for k, v := range form {
		out[k] = v
	}
	if r.authMethod != "client_secret_basic" {
		out["client_id"] = r.clientID
	}
	if r.authMethod == "client_secret_post" {
		out["client_secret"] = r.clientSecret
	}
	return out
}

// intentNow writes the intent of a request about to go, while epoch holds the lease (a code exchange holds it too).
func (s *Service) intentNow(ctx context.Context, id string, epoch int64, route, machine string) {
	if epoch == 0 {
		return
	}
	now := store.Ms(s.now())
	s.setIntent(ctx, id, intent{Epoch: epoch, Route: route, Machine: machine, Started: now, State: "posting"}, now+oauthLease.Milliseconds())
}

// direct posts by the hub's own transport. sent says whether the request went (its headers were written): an error
// before is a network error, after it the outcome is unknown.
func (s *Service) direct(ctx context.Context, r oauthRow, endpoint, kind string, form map[string]string, js []byte) (postResult, bool, error) {
	var body io.Reader
	ctype := "application/x-www-form-urlencoded"
	if kind == hubproto.OAuthKindRegister {
		body, ctype = bytes.NewReader(js), "application/json"
	} else {
		v := url.Values{}
		for k, x := range form {
			v.Set(k, x)
		}
		body = strings.NewReader(v.Encode())
	}
	var sent bool
	trace := &httptrace.ClientTrace{WroteHeaders: func() { sent = true }}
	ctx, cancel := context.WithTimeout(httptrace.WithClientTrace(ctx, trace), hubproto.OAuthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return postResult{}, false, err
	}
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("Accept", "application/json")
	if kind == hubproto.OAuthKindToken && r.authMethod == "client_secret_basic" {
		req.SetBasicAuth(url.QueryEscape(r.clientID), url.QueryEscape(r.clientSecret))
	}
	res, err := s.oauthHTTP.Do(req)
	if err != nil {
		return postResult{}, sent, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, hubproto.OAuthMaxAnswer))
	if err != nil {
		return postResult{}, true, err
	}
	return postResult{status: res.StatusCode, body: raw}, true, nil
}

// oauthMachines are the machines a request may go through: the owner's, online, the holder first.
func (s *Service) oauthMachines(ctx context.Context, c Connection) []string {
	if s.link == nil {
		return nil
	}
	b, _ := s.Binding(ctx, c.ID)
	rows, err := s.db.Query(ctx, `SELECT m.id FROM machines m JOIN executor_beats e ON e.machine_id = m.id
		WHERE m.created_by = ? AND m.revoked_at IS NULL ORDER BY m.id`, c.Owner)
	if err != nil {
		return nil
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
		return nil
	}
	out := []string{}
	if b.Machine != "" && s.link.Online(b.Machine) {
		for _, id := range ids {
			if id == b.Machine {
				out = append(out, id)
			}
		}
	}
	for _, id := range ids {
		if id != b.Machine && s.link.Online(id) {
			if m, err := s.db.S().MachineByID(ctx, id); err == nil && m.DisabledAt == nil {
				out = append(out, id)
			}
		}
	}
	return out
}

// viaMachine asks the owner's machines in turn. A machine that refuses the host, or could not send, gives way to the
// next; one that sent and gave no answer ends it: the outcome is unknown and the spool is awaited.
func (s *Service) viaMachine(ctx context.Context, r oauthRow, epoch int64, endpoint, kind string, form map[string]string, js []byte, why string) postResult {
	var refused []string
	for _, m := range s.oauthMachines(ctx, r.conn) {
		s.intentNow(ctx, r.conn.ID, epoch, hubproto.OAuthRouteViaMachine, m)
		p := hubproto.OAuthPost{Connection: r.conn.ID, Lease: epoch, Kind: kind, Endpoint: endpoint, Form: form, JSON: js}
		if !s.link.Online(m) {
			continue // no link: nothing went
		}
		raw, err := s.link.Do(ctx, m, hubproto.OpOAuthRefresh, p, hubproto.OAuthTimeout+15*time.Second)
		if err != nil {
			var he *httpx.Error
			if errors.As(err, &he) && (he.Code == "provider_off" || he.Code == "machine_policy" || he.Code == "invalid_request" || he.Code == "not_found") {
				continue // the machine refused the operation itself: nothing went
			}
			// The link broke or no answer came after the request went to the machine: it may have posted, and its spool
			// may hold the answer.
			s.stats.count(&s.stats.oauth, "via_machine/unknown", 1)
			return postResult{route: hubproto.OAuthRouteViaMachine, machine: m, unknown: true}
		}
		var rep hubproto.OAuthReply
		if json.Unmarshal(raw, &rep) != nil {
			s.stats.count(&s.stats.oauth, "via_machine/unknown", 1)
			return postResult{route: hubproto.OAuthRouteViaMachine, machine: m, unknown: true}
		}
		switch rep.Outcome {
		case hubproto.OAuthPosted:
			s.stats.count(&s.stats.oauth, "via_machine/answered", 1)
			return postResult{route: hubproto.OAuthRouteViaMachine, machine: m, status: rep.Status, body: rep.Body}
		case hubproto.OAuthHostRefused:
			s.stats.count(&s.stats.oauth, "via_machine/refused", 1)
			refused = append(refused, m+": "+rep.Error)
			continue
		case hubproto.OAuthNetwork:
			if rep.Sent {
				s.stats.count(&s.stats.oauth, "via_machine/unknown", 1)
				// The machine knows it sent and got nothing: no spool to wait for — the old token again.
				return postResult{route: hubproto.OAuthRouteViaMachine, machine: m, unknown: true, retry: true}
			}
			s.stats.count(&s.stats.oauth, "via_machine/network", 1)
			why += "; " + m + ": " + rep.Error
			continue
		default:
			why += "; " + m + ": " + rep.Error
		}
	}
	if len(refused) > 0 {
		return postResult{route: hubproto.OAuthRouteViaMachine, refused: strings.Join(refused, "; ")}
	}
	if why == "" {
		why = "no machine of the owner is online"
	}
	return postResult{route: hubproto.OAuthRouteViaMachine, noPath: true, why: why}
}

// --- the machines' spool ---

// takeSpool takes the answers a machine kept in its spool, and notices a machine that came back without the answer of
// a lease the hub waits for. Each answer is taken only from the machine the lease's request went to, with that lease.
func (s *Service) takeSpool(ctx context.Context, machine string, batch hubproto.SourcesBatch) []hubproto.SpoolResult {
	var out []hubproto.SpoolResult
	seen := map[string]bool{}
	for _, rep := range batch.OAuth {
		seen[fmt.Sprintf("%s/%d", rep.Connection, rep.Lease)] = true
		out = append(out, hubproto.SpoolResult{Connection: rep.Connection, Lease: rep.Lease, Result: s.fromSpool(ctx, machine, rep)})
	}
	for _, p := range batch.OAuthPending {
		seen[fmt.Sprintf("%s/%d", p.Connection, p.Lease)] = true
	}
	if batch.Beat == nil {
		return out
	}
	// A beat without the answer and without the request in flight: the machine came back without it.
	rows, err := s.db.Query(ctx, `SELECT connection_id, intent FROM connection_oauth WHERE intent <> ''`)
	if err != nil {
		return out
	}
	type waiting struct {
		id string
		x  intent
	}
	var lost []waiting
	for rows.Next() {
		var id, raw string
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		var x intent
		if json.Unmarshal([]byte(raw), &x) == nil && x.State == "await" && x.Machine == machine && !seen[fmt.Sprintf("%s/%d", id, x.Epoch)] {
			lost = append(lost, waiting{id, x})
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return out
	}
	for _, w := range lost {
		s.log.Info("oauth: the machine came back without the answer, the old token again", "connection", w.id, "machine", machine, "epoch", w.x.Epoch)
		s.abortRefresh(ctx, w.id, w.x, "the machine came back without the answer")
	}
	return out
}

// fromSpool takes one answer from a machine's spool.
func (s *Service) fromSpool(ctx context.Context, machine string, rep hubproto.OAuthReply) string {
	r, err := s.oauthRow(ctx, s.db.S().Q(), rep.Connection, false)
	if err != nil {
		return hubproto.SpoolStale
	}
	if r.appliedLease == rep.Lease && rep.Lease != 0 {
		return hubproto.SpoolTaken
	}
	if rep.Lease == 0 || r.leaseEpoch != rep.Lease || r.intent == nil || r.intent.Epoch != rep.Lease || r.intent.Machine != machine {
		return hubproto.SpoolStale
	}
	switch rep.Outcome {
	case hubproto.OAuthPosted:
		s.log.Info("oauth answer taken from a machine's spool", "connection", rep.Connection, "machine", machine, "epoch", rep.Lease)
		_ = s.apply(ctx, rep.Connection, rep.Lease, rep.Status, rep.Body)
	default:
		// The machine kept no answer of the provider: the old token again.
		s.abortRefresh(ctx, rep.Connection, *r.intent, "the machine got no answer: "+rep.Error)
	}
	return hubproto.SpoolTaken
}

// abortRefresh gives up on a refresh whose answer is awaited: the machine is told to drop it (refresh_abort), the
// lease is closed, and the old refresh token is tried again (in the background: the caller is a machine's request).
func (s *Service) abortRefresh(ctx context.Context, id string, x intent, why string) {
	res, err := s.db.Exec(ctx, `UPDATE connection_oauth SET intent = '', lease_until = 0, status = 'ok', last_error = ? WHERE connection_id = ? AND lease_epoch = ? AND intent <> ''`,
		trimErr(why), id, x.Epoch)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	if x.Machine != "" && s.link != nil && s.link.Online(x.Machine) {
		m := x.Machine
		safego.Go("oauth-abort", func() {
			actx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if _, err := s.link.Do(actx, m, hubproto.OpOAuthAbort, hubproto.OAuthAbort{Connection: id, Lease: x.Epoch}, 10*time.Second); err != nil {
				s.log.Info("oauth.refresh_abort not delivered", "machine", m, "error", err)
			}
		})
	}
	safego.Go("oauth-retry", func() {
		rctx, cancel := context.WithTimeout(context.Background(), oauthLease+10*time.Second)
		defer cancel()
		if err := s.RefreshNow(rctx, id); err != nil {
			s.log.Info("oauth refresh with the old token failed", "connection", id, "error", err)
		}
	})
}

// --- the leader's care ---

// oauthTick is the leader's pass over OAuth connections: refresh early, give up on spools awaited too long, try again
// what had no network path, check hourly whether direct works again, forget sign-ins nobody finished.
func (s *Service) oauthTick(ctx context.Context) {
	now := s.now()
	ms := store.Ms(now)
	_, _ = s.db.Exec(ctx, `DELETE FROM connection_oauth_flows WHERE created_at < ?`, ms-oauthFlowTTL.Milliseconds())
	rows, err := s.db.Query(ctx, `SELECT o.connection_id, o.status, o.access_expires, o.intent, o.route, o.route_now, o.direct_checked_at, o.token_endpoint, o.updated_at
		FROM connection_oauth o JOIN connections c ON c.id = o.connection_id WHERE c.managed = 1`)
	if err != nil {
		return
	}
	type row struct {
		id, status, in, route, routeNow, endpoint string
		expires, checked, updated                 int64
	}
	var all []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.id, &r.status, &r.expires, &r.in, &r.route, &r.routeNow, &r.checked, &r.endpoint, &r.updated) == nil {
			all = append(all, r)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return
	}
	for _, r := range all {
		if r.in != "" {
			var x intent
			if json.Unmarshal([]byte(r.in), &x) == nil && x.State == "await" && x.Deadline <= ms {
				s.abortRefresh(ctx, r.id, x, "no machine came back with the answer in time")
			}
			continue
		}
		if r.route == hubproto.OAuthRouteAuto && r.routeNow == hubproto.OAuthRouteViaMachine && ms-r.checked >= oauthDirectCheck.Milliseconds() {
			if err := s.oauthNet.probe(ctx, r.endpoint); err == nil {
				s.log.Info("oauth: the provider is reachable directly again", "connection", r.id)
				_, _ = s.db.Exec(ctx, `UPDATE connection_oauth SET route_now = 'direct', direct_checked_at = ? WHERE connection_id = ?`, ms, r.id)
			} else {
				_, _ = s.db.Exec(ctx, `UPDATE connection_oauth SET direct_checked_at = ? WHERE connection_id = ?`, ms, r.id)
			}
		}
		due := r.status == oauthOK && r.expires != 0 && r.expires-ms <= oauthEarly.Milliseconds()
		retry := r.status == oauthNoPath && ms-r.updated >= oauthRetry.Milliseconds()
		if due || retry {
			id := r.id
			safego.Go("oauth-refresh", func() {
				rctx, cancel := context.WithTimeout(context.Background(), oauthLease+10*time.Second)
				defer cancel()
				if err := s.RefreshNow(rctx, id); err != nil {
					s.log.Info("oauth early refresh failed", "connection", id, "error", err)
				}
			})
		}
	}
}

// --- the sign-in ---

// StartOAuth begins the owner's sign-in into a connection: the client registered first when none is known, a PKCE
// verifier kept sealed until the callback. The answer is the provider's address to open.
func (s *Service) StartOAuth(ctx context.Context, by Caller, id string) (string, error) {
	r, err := s.oauthRow(ctx, s.db.S().Q(), id, false)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
		}
		return "", err
	}
	if r.conn.Owner != by.User {
		return "", httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
	}
	if s.callbackURL == "" {
		return "", invalid("the hub has no public address for the OAuth callback")
	}
	if r.clientID == "" {
		if r, err = s.register(ctx, r); err != nil {
			return "", err
		}
	}
	verifier := randomURL(32)
	state := randomURL(24)
	sum := sha256.Sum256([]byte(verifier))
	if _, err := s.db.Exec(ctx, `INSERT INTO connection_oauth_flows (state, connection_id, owner_id, verifier, redirect_uri, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		state, id, r.conn.Owner, s.memo.seal(r.conn.Owner, field(id, "verifier:"+state), []byte(verifier)), s.callbackURL, store.Ms(s.now())); err != nil {
		return "", err
	}
	u, err := url.Parse(r.authorize)
	if err != nil {
		return "", invalid("the authorization endpoint")
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", r.clientID)
	q.Set("redirect_uri", s.callbackURL)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	if r.scope != "" {
		q.Set("scope", r.scope)
	}
	if r.resource != "" {
		q.Set("resource", r.resource)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func randomURL(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// register registers the hub as the connection's client (RFC 7591) by the connection's route.
func (s *Service) register(ctx context.Context, r oauthRow) (oauthRow, error) {
	if r.register == "" {
		return r, invalid("the connection has no client and no registration endpoint")
	}
	js, _ := json.Marshal(map[string]any{
		"client_name": "harnessly", "redirect_uris": []string{s.callbackURL}, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "none",
	})
	res := s.post(ctx, r, 0, hubproto.OAuthKindRegister, nil, js)
	switch {
	case res.noPath:
		return r, errNoPath
	case res.refused != "":
		return r, &OAuthError{Code: hubproto.OAuthNoPath, Message: "Машина отказалась обращаться к провайдеру: " + res.refused}
	case res.unknown:
		return r, &OAuthError{Code: hubproto.OAuthWaiting, Message: "Провайдер не ответил на регистрацию клиента: попробуйте ещё раз"}
	case res.status != http.StatusOK && res.status != http.StatusCreated:
		return r, &OAuthError{Code: hubproto.OAuthRelogin, Message: fmt.Sprintf("Провайдер не зарегистрировал клиента: %d %s", res.status, providerError(res.body))}
	}
	var reg struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		AuthMethod   string `json:"token_endpoint_auth_method"`
	}
	if json.Unmarshal(res.body, &reg) != nil || reg.ClientID == "" {
		return r, &OAuthError{Code: hubproto.OAuthRelogin, Message: "Провайдер не дал клиента"}
	}
	method := "none"
	if reg.ClientSecret != "" {
		method = "client_secret_post"
		if reg.AuthMethod == "client_secret_basic" {
			method = reg.AuthMethod
		}
	}
	if _, err := s.db.Exec(ctx, `UPDATE connection_oauth SET client_id = ?, client_secret = ?, auth_method = ? WHERE connection_id = ?`,
		reg.ClientID, s.sealField(r.conn, "client_secret", reg.ClientSecret), method, r.conn.ID); err != nil {
		return r, err
	}
	r.clientID, r.clientSecret, r.authMethod = reg.ClientID, reg.ClientSecret, method
	return r, nil
}

// Callback is the provider's redirect back: the code exchanged for tokens by the connection's route, with its PKCE
// verifier, under the refresh lease (a refresh never runs beside it). The sign-in's row goes before the exchange: a code
// is exchanged once, and kept nowhere.
func (s *Service) Callback(ctx context.Context, state, code, providerErr string) (string, error) {
	if state == "" {
		return "", invalid("no state")
	}
	var id, owner, sealed, redirect string
	var created int64
	err := s.db.Tx(ctx, func(st store.Store) error {
		q := st.Q()
		err := q.QueryRow(ctx, `SELECT connection_id, owner_id, verifier, redirect_uri, created_at FROM connection_oauth_flows WHERE state = ?`+forUpdate(s.db), state).
			Scan(&id, &owner, &sealed, &redirect, &created)
		if err != nil {
			return err
		}
		_, err = q.Exec(ctx, `DELETE FROM connection_oauth_flows WHERE state = ?`, state)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", invalid("the sign-in is unknown or was used")
	}
	if err != nil {
		return "", err
	}
	if store.Ms(s.now())-created > oauthFlowTTL.Milliseconds() {
		return id, invalid("the sign-in took too long: start it again")
	}
	if providerErr != "" {
		return id, invalid("the provider refused: %s", providerErr)
	}
	if code == "" {
		return id, invalid("no code")
	}
	verifier := string(s.memo.open(owner, field(id, "verifier:"+state), sealed))
	if verifier == "" {
		return id, invalid("the sign-in does not open")
	}
	var epoch int64
	for deadline := time.Now().Add(oauthLease); ; {
		e, ok, err := s.takeLease(ctx, id)
		if err != nil {
			return id, err
		}
		if ok {
			epoch = e
			break
		}
		if time.Now().After(deadline) {
			return id, &OAuthError{Code: hubproto.OAuthWaiting, Message: "Подключение сейчас обновляет ключ: войдите через минуту"}
		}
		time.Sleep(50 * time.Millisecond)
	}
	r, err := s.oauthRow(ctx, s.db.S().Q(), id, false)
	if err != nil {
		s.releaseLease(ctx, id, epoch)
		return id, err
	}
	form := map[string]string{"grant_type": "authorization_code", "code": code, "redirect_uri": redirect, "code_verifier": verifier}
	if r.resource != "" {
		form["resource"] = r.resource
	}
	res := s.post(ctx, r, epoch, hubproto.OAuthKindToken, form, nil)
	switch {
	case res.noPath:
		_, _ = s.finish(ctx, id, epoch, nil, oauthNoPath, res.why)
		return id, errNoPath
	case res.refused != "":
		_, _ = s.finish(ctx, id, epoch, nil, r.status, res.refused)
		return id, &OAuthError{Code: hubproto.OAuthNoPath, Message: "Машина отказалась обращаться к провайдеру: " + res.refused}
	case res.unknown:
		// A code is used once: no answer means signing in again.
		s.releaseLease(ctx, id, epoch)
		return id, &OAuthError{Code: hubproto.OAuthRelogin, Message: "Провайдер не ответил на обмен кода: войдите ещё раз"}
	case res.status != http.StatusOK:
		_, _ = s.finish(ctx, id, epoch, nil, r.status, fmt.Sprintf("the code exchange: %d %s", res.status, providerError(res.body)))
		return id, &OAuthError{Code: hubproto.OAuthRelogin, Message: "Провайдер не обменял код: " + providerError(res.body)}
	}
	ok, err := s.finish(ctx, id, epoch, res.body, "", "")
	if err != nil {
		return id, err
	}
	if !ok {
		return id, &OAuthError{Code: hubproto.OAuthRelogin, Message: "Вход перехватили: войдите ещё раз"}
	}
	if st, _ := s.OAuth(ctx, id); st.Status != oauthOK {
		return id, &OAuthError{Code: hubproto.OAuthRelogin, Message: "Провайдер дал непонятный ответ: " + st.LastError}
	}
	return id, nil
}
