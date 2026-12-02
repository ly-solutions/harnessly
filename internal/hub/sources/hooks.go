package sources

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hookauth"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// Webhooks the hub keeps (stage 4, docs/hub/sources.md «Вебхуки»). A managed webhook source's address is
// /hook/t/<source>/<token> (the token derived from the secret the service signs with, hookauth.RouteToken), and the
// machine's old address /hook/m/<machine>/<connection> stays an alias of it for good. The hub checks the signature by
// the secret in the owner's safe, refuses a delivery it took already, and keeps the body sealed in hook_spool before it
// answers 202: the holder may be away, the service does not send again. The holder takes the bodies by id in
// /agent/sources and consumes them in the transaction of its commit (Commit.SpoolIDs): exactly one event per
// delivery, whatever restarts in between. An organization that keeps no bodies (hooks.nospool) has a request passed to
// the holder over the link while it is online, and 503 otherwise.

// ConnectorWebhook is the connector of a webhook source.
const ConnectorWebhook = "webhook"

// Limits of the spool.
const (
	// SpoolPerSource bounds the bodies waiting for one source, SpoolBytesPerSource their size: past either the sender
	// gets 503 and sends again later.
	SpoolPerSource      = 1000
	SpoolBytesPerSource = 64 << 20
	// SeenDelivery is how long a delivery id is remembered; SeenBody how long the digest of a body from a service that
	// sends no id is: a quick retry is the same delivery, the same alert sent again later is a new one.
	SeenDelivery = hubproto.SpoolTTL
	SeenBody     = 10 * time.Minute
	// hookPassTimeout bounds conn.hook (a body passed to the holder without the spool).
	hookPassTimeout = 15 * time.Second
	spoolInfo       = "harnessly-hook-spool/v1"
)

// HookRequest is a request to a managed webhook as the hub's route took it.
type HookRequest struct {
	Source string
	// Token is the secret part of /hook/t/<source>/<token>.
	Token string
	// Alias says it came by the machine's old address; Path is then the secret that address carried ("" for none).
	Alias bool
	Path  string
	// Header holds only what the presets read (hookauth.Headers).
	Header http.Header
	Body   []byte
}

// Statuses Accept answers; the route writes them without words.
const (
	HookAccepted     = http.StatusAccepted
	HookUnauthorized = http.StatusUnauthorized
	HookUnavailable  = http.StatusServiceUnavailable
	HookTooLarge     = http.StatusRequestEntityTooLarge
)

// hookTarget is what the hub needs of a webhook source to take a request.
type hookTarget struct {
	conn   Connection
	source string
	preset string
	auth   string
	secret string // the name in the owner's safe
}

func (t hookTarget) org() string {
	if t.conn.Org != "" {
		return t.conn.Org
	}
	return "space:" + t.conn.Space
}

// webhookTarget reads a managed webhook source: its connection's config with its approved version's on top.
func (s *Service) webhookTarget(ctx context.Context, source string) (hookTarget, error) {
	var t hookTarget
	var conn, spec string
	var enabled int
	err := s.db.QueryRow(ctx, `SELECT src.connection_id, src.enabled, v.spec FROM sources src
		JOIN source_versions v ON v.source_id = src.id AND v.hash = src.approved_version WHERE src.id = ?`, source).Scan(&conn, &enabled, &spec)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	c, err := s.Connection(ctx, conn)
	if err != nil {
		return t, err
	}
	if !c.Managed || enabled == 0 {
		return t, ErrNotFound
	}
	var sp struct {
		Connector string            `json:"connector"`
		Config    map[string]string `json:"config"`
	}
	_ = json.Unmarshal([]byte(spec), &sp)
	cfg := maps.Clone(c.Config)
	if cfg == nil {
		cfg = map[string]string{}
	}
	maps.Copy(cfg, sp.Config)
	connector := sp.Connector
	if connector == "" {
		connector = cfg["connector"]
	}
	if connector != ConnectorWebhook || !hookauth.Known(cfg["preset"]) {
		return t, ErrNotFound
	}
	t = hookTarget{conn: c, source: source, preset: cfg["preset"], auth: cfg["auth"], secret: cfg[SafePrefix+hookauth.SecretKey(cfg["preset"])]}
	if t.secret == "" {
		return t, ErrNotFound
	}
	return t, nil
}

// Accept takes one request to a managed webhook and says what the sender gets. Nothing of why is said: a source that
// is not there, a wrong token and a wrong signature are the same 401.
func (s *Service) Accept(ctx context.Context, req HookRequest) int {
	t, err := s.webhookTarget(ctx, req.Source)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			s.log.Warn("webhook source not read", "source", req.Source, "error", err)
			return s.hookOutcome(HookUnavailable, "error")
		}
		return s.hookOutcome(HookUnauthorized, "unauthorized")
	}
	if len(req.Body) > hubproto.SpoolBodyMax {
		return s.hookOutcome(HookTooLarge, "too_large")
	}
	if s.secret == nil {
		return s.hookOutcome(HookUnavailable, "no_safe")
	}
	secret, err := s.secret(ctx, t.conn.Owner, t.secret)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return s.hookOutcome(HookUnauthorized, "unauthorized")
		}
		s.log.Warn("webhook secret not read", "source", req.Source, "error", err)
		return s.hookOutcome(HookUnavailable, "error")
	}
	now := s.now()
	ok := false
	if req.Alias {
		ok = hookauth.Verify(t.preset, t.auth, secret, req.Header, req.Body, req.Path, now)
	} else if hookauth.Equal(req.Token, hookauth.RouteToken(secret, t.source)) {
		ok = hookauth.PathAuth(t.preset, t.auth) || hookauth.VerifyHeaders(t.preset, secret, req.Header, req.Body, now)
	}
	if !ok {
		return s.hookOutcome(HookUnauthorized, "unauthorized")
	}
	id := "hk_" + store.RandomBase32(16)
	seen, ttl, key := "", SeenBody, ""
	if d := hookauth.DeliveryID(req.Header); d != "" {
		seen, ttl, key = "d:"+digest(d), SeenDelivery, digest(t.source + "\n" + d)[:32]
	} else {
		// No id: a quick retry has the same body; the delivery's key is its own, so the same alert sent again after the
		// window makes a new event.
		seen, key = "b:"+digest(string(req.Body)), digest(t.source + "\n" + id)[:32]
	}
	header := map[string]string{}
	for k := range req.Header {
		header[http.CanonicalHeaderKey(k)] = req.Header.Get(k)
	}
	if s.noSpool != nil && s.noSpool(ctx, t.org()) {
		return s.passHook(ctx, t, seen, ttl, key, header, req.Body)
	}
	return s.spoolHook(ctx, t, id, seen, ttl, key, header, req.Body)
}

func digest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func (s *Service) hookOutcome(status int, outcome string) int {
	s.stats.count(&s.stats.hooks, outcome, 1)
	return status
}

// spoolBody is what a spool row seals.
type spoolBody struct {
	Header map[string]string `json:"h,omitempty"`
	Body   []byte            `json:"b"`
}

// spoolHook keeps the body in the spool with the delivery's key in one transaction, then tells the holder: 202 only
// once the body is in the database.
func (s *Service) spoolHook(ctx context.Context, t hookTarget, id, seen string, ttl time.Duration, key string, header map[string]string, body []byte) int {
	raw, _ := json.Marshal(spoolBody{Header: header, Body: body})
	sealed := s.memo.sealWith(spoolInfo, t.conn.Owner, id, raw)
	if sealed == "" {
		// Without the hub's key nothing is kept in the clear.
		return s.hookOutcome(HookUnavailable, "no_key")
	}
	now := s.now()
	outcome := "spooled"
	err := s.db.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		outcome = "spooled"
		ms := store.Ms(now)
		if _, err := q.Exec(ctx, `DELETE FROM hook_seen WHERE source_id = ? AND seen_key = ? AND expires_at <= ?`, t.source, seen, ms); err != nil {
			return err
		}
		var n, size int64
		if err := q.QueryRow(ctx, `SELECT COUNT(*), COALESCE(SUM(size), 0) FROM hook_spool WHERE source_id = ? AND expires_at > ?`, t.source, ms).Scan(&n, &size); err != nil {
			return err
		}
		res, err := q.Exec(ctx, `INSERT INTO hook_seen (source_id, seen_key, expires_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, t.source, seen, store.Ms(now.Add(ttl)))
		if err != nil {
			return err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			outcome = "duplicate"
			return nil
		}
		if n >= SpoolPerSource || size+int64(len(body)) > SpoolBytesPerSource {
			outcome = "full"
			return errSpoolFull
		}
		_, err = q.Exec(ctx, `INSERT INTO hook_spool (id, source_id, connection_id, owner_id, delivery_key, sealed, size, received_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, t.source, t.conn.ID, t.conn.Owner, key, sealed, len(body), ms, store.Ms(now.Add(hubproto.SpoolTTL)))
		return err
	})
	switch {
	case errors.Is(err, errSpoolFull):
		// Rolled back: the delivery is not remembered, its retry is taken when there is room.
		return s.hookOutcome(HookUnavailable, "full")
	case err != nil:
		s.log.Warn("webhook body not spooled", "source", t.source, "error", err)
		return s.hookOutcome(HookUnavailable, "error")
	}
	if outcome == "spooled" {
		s.nudge(t)
	}
	return s.hookOutcome(HookAccepted, outcome)
}

var errSpoolFull = errors.New("sources: the spool of the source is full")

// nudge tells the holder that a body waits, so it does not wait for its next beat; best effort.
func (s *Service) nudge(t hookTarget) {
	if s.link == nil {
		return
	}
	b, err := s.Binding(context.Background(), t.conn.ID)
	if err != nil || b.Machine == "" || !s.link.Online(b.Machine) {
		return
	}
	safego.Go("webhook nudge", func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		_, _ = s.link.Do(ctx, b.Machine, hubproto.OpConnSpool, hubproto.SpoolNudge{Connection: t.conn.ID, Source: t.source}, callTimeout)
	})
}

// passHook is the path of an organization that keeps no bodies: the request goes to the holder over the link and the
// sender gets 202 when the holder has the frame on its disk; without a holder online, 503 — the sender sends again.
func (s *Service) passHook(ctx context.Context, t hookTarget, seen string, ttl time.Duration, key string, header map[string]string, body []byte) int {
	b, err := s.Binding(ctx, t.conn.ID)
	if err != nil || b.Machine == "" || s.link == nil || !s.link.Online(b.Machine) {
		return s.hookOutcome(HookUnavailable, "no_holder")
	}
	now := s.now()
	var dup int64
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM hook_seen WHERE source_id = ? AND seen_key = ? AND expires_at > ?`, t.source, seen, store.Ms(now)).Scan(&dup); err != nil {
		return s.hookOutcome(HookUnavailable, "error")
	}
	if dup > 0 {
		return s.hookOutcome(HookAccepted, "duplicate")
	}
	cctx, cancel := context.WithTimeout(ctx, hookPassTimeout)
	defer cancel()
	raw, err := s.link.Do(cctx, b.Machine, hubproto.OpConnHook, hubproto.HookDelivery{Connection: t.conn.ID, Epoch: b.Epoch, Source: t.source,
		Key: key, Header: header, Body: body}, hookPassTimeout)
	var got hubproto.HookTaken
	if err != nil || json.Unmarshal(raw, &got) != nil || !got.OK {
		s.log.Info("webhook not passed to the holder", "source", t.source, "machine", b.Machine, "error", errText(err, got.Error))
		return s.hookOutcome(HookUnavailable, "holder_refused")
	}
	if err := s.db.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		if _, err := q.Exec(ctx, `DELETE FROM hook_seen WHERE source_id = ? AND seen_key = ? AND expires_at <= ?`, t.source, seen, store.Ms(now)); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `INSERT INTO hook_seen (source_id, seen_key, expires_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, t.source, seen, store.Ms(now.Add(ttl)))
		return err
	}); err != nil {
		s.log.Warn("webhook delivery not remembered", "source", t.source, "error", err)
	}
	return s.hookOutcome(HookAccepted, "passed")
}

func errText(err error, said string) string {
	if err != nil {
		return err.Error()
	}
	return said
}

// spool answers a machine's ask of the spool: the ids waiting for the sources it holds, and the bodies of the ids it
// asked for, opened, within SpoolTakeBytes. An id that is gone, or of a source the machine does not hold, is Gone.
func (s *Service) spool(ctx context.Context, machine string, ask hubproto.SpoolAsk) (*hubproto.SpoolAnswer, error) {
	ans := &hubproto.SpoolAnswer{}
	now := store.Ms(s.now())
	const held = ` FROM hook_spool h JOIN connection_bindings b ON b.connection_id = h.connection_id JOIN connections c ON c.id = h.connection_id
		WHERE b.machine_id = ? AND c.managed = 1 AND h.expires_at > ?`
	if ask.List {
		rows, err := s.db.Query(ctx, `SELECT h.id, h.source_id`+held+` ORDER BY h.received_at, h.id LIMIT ?`, machine, now, hubproto.SpoolListMax)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r hubproto.SpoolRef
			if err := rows.Scan(&r.ID, &r.Source); err != nil {
				rows.Close()
				return nil, err
			}
			ans.Pending = append(ans.Pending, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	take := ask.Take
	if len(take) > hubproto.SpoolListMax {
		take = take[:hubproto.SpoolListMax]
	}
	if len(take) == 0 {
		return ans, nil
	}
	args := []any{machine, now}
	for _, id := range take {
		args = append(args, id)
	}
	rows, err := s.db.Query(ctx, `SELECT h.id, h.source_id, h.connection_id, h.owner_id, h.delivery_key, h.sealed, h.size, h.received_at`+held+
		` AND h.id IN (`+placeholders(len(take))+`) ORDER BY h.received_at, h.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[string]bool{}
	budget := hubproto.SpoolTakeBytes
	for rows.Next() {
		var b hubproto.SpoolBody
		var owner, sealed string
		var size, at int64
		if err := rows.Scan(&b.ID, &b.Source, &b.Connection, &owner, &b.Key, &sealed, &size, &at); err != nil {
			return nil, err
		}
		found[b.ID] = true
		if len(ans.Bodies) > 0 && int(size) > budget {
			continue // the next answer
		}
		raw := s.memo.openWith(spoolInfo, owner, b.ID, sealed)
		var sb spoolBody
		if raw == nil || json.Unmarshal(raw, &sb) != nil {
			// A body that does not open (the hub's key changed) is gone: the holder consumes it as unparsed.
			s.log.Warn("webhook body does not open", "id", b.ID, "source", b.Source)
			sb = spoolBody{}
		}
		b.Header, b.Body, b.At = sb.Header, sb.Body, time.UnixMilli(at).UTC()
		budget -= len(b.Body)
		ans.Bodies = append(ans.Bodies, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range take {
		if !found[id] {
			ans.Gone = append(ans.Gone, id)
		}
	}
	return ans, nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// consumeSpool is the spool's step of a commit, inside its transaction after the source's state: the ids must be of the
// commit's source (else the frame is invalid), and are deleted whether their bodies made events or not. It answers the
// skips: the unparsed ids that were there.
func consumeSpool(ctx context.Context, q store.Q, source string, ids, unparsed []string) (skips int64, bad string, err error) {
	if len(ids) == 0 {
		return 0, "", nil
	}
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := q.Query(ctx, `SELECT id, source_id FROM hook_spool WHERE id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return 0, "", err
	}
	there := map[string]bool{}
	for rows.Next() {
		var id, src string
		if err := rows.Scan(&id, &src); err != nil {
			rows.Close()
			return 0, "", err
		}
		if src != source {
			rows.Close()
			return 0, "a webhook body of another source", nil
		}
		there[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, "", err
	}
	if len(there) > 0 {
		if _, err := q.Exec(ctx, `DELETE FROM hook_spool WHERE source_id = ? AND id IN (`+placeholders(len(ids))+`)`, append([]any{source}, args...)...); err != nil {
			return 0, "", err
		}
	}
	for _, id := range unparsed {
		if there[id] {
			skips++
		}
	}
	return skips, "", nil
}

// sweepSpool drops the bodies and the deliveries past their term; the leader runs it once a minute.
func (s *Service) sweepSpool(ctx context.Context) error {
	now := s.now()
	s.mu.Lock()
	due := now.Sub(s.swept) >= time.Minute
	if due {
		s.swept = now
	}
	s.mu.Unlock()
	if !due {
		return nil
	}
	ms := store.Ms(now)
	res, err := s.db.Exec(ctx, `DELETE FROM hook_spool WHERE expires_at <= ?`, ms)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.log.Warn("webhook bodies expired before their holder took them", "count", n)
		s.stats.count(&s.stats.hooks, "expired", n)
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM hook_seen WHERE expires_at <= ?`, ms); err != nil {
		return err
	}
	var n, size int64
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*), COALESCE(SUM(size), 0) FROM hook_spool`).Scan(&n, &size); err != nil {
		return err
	}
	s.stats.mu.Lock()
	s.stats.spoolCount, s.stats.spoolBytes = n, size
	s.stats.mu.Unlock()
	return nil
}

// AddHookAlias keeps the machine's old address of a webhook (/hook/m/<machine>/<local>) as an alias of a source the hub
// took over: for good. The cutover of a webhook connection calls it.
func (s *Service) AddHookAlias(ctx context.Context, machine, local, source string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO hook_aliases (machine_id, local_id, source_id, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (machine_id, local_id) DO UPDATE SET source_id = excluded.source_id`, machine, local, source, msNow(s))
	return err
}

// HookAlias is the source an old address names; ok is false for an address the machine still serves itself.
func (s *Service) HookAlias(ctx context.Context, machine, local string) (string, bool, error) {
	var src string
	err := s.db.QueryRow(ctx, `SELECT source_id FROM hook_aliases WHERE machine_id = ? AND local_id = ?`, machine, local).Scan(&src)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return src, err == nil, err
}
