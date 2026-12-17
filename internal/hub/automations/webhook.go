package automations

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hookauth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A person's incoming webhook (docs/connectors.md, «Incoming webhook»): POST <automations>/hook/m/<machine>/<connection>
// [/<secret>]. The hub keeps nothing of the request: it passes the body and the headers that prove where it came from
// over the machine's link (connectors.webhook), where the runtime checks the signature by the connection's secret from
// the machine's safe, keeps the body for the agent and makes the event without text that comes back to the rules as
// automations.event. Here: a size limit, a rate limit per address, and answers without details. The body and the path
// are never logged; the hub holds them only for the time of the call.

const (
	webhookMaxBody = 1 << 20
	webhookTimeout = 15 * time.Second
	// webhookRate requests a minute per address, webhookBurst at once.
	webhookRate  = 60
	webhookBurst = 30
	// The same for one sender's address, whatever it names: GitHub or Sentry call many people's webhooks from a few
	// addresses, so it is well above one webhook's own.
	webhookSenderRate  = 600
	webhookSenderBurst = 300
	// limiterKeys is the most buckets a limiter keeps.
	limiterKeys = 10000
)

var (
	webhookMachineRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	webhookConnRe    = regexp.MustCompile(`^cx[0-9a-f]{12}$`)
	webhookSecretRe  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// webhookHeaders are passed on: what the presets read and check. Nothing else of the request goes.
var webhookHeaders = hookauth.Headers

// Hooks takes the webhooks the hub keeps itself (HRN-1822 stage 4, docs/hub/sources.md «Вебхуки»): /hook/t/<source>/
// <token>, and an old /hook/m/<machine>/<connection> that is an alias of such a source. An address that is no alias
// goes to the machine as before.
type Hooks interface {
	Accept(ctx context.Context, req sources.HookRequest) int
	HookAlias(ctx context.Context, machine, local string) (string, bool, error)
}

// UseHooks sets the managed webhooks (the sources service, made after this one).
func (s *Service) UseHooks(h Hooks) { s.hooks = h; s.replies, _ = h.(replyTransport) }

var webhookSourceRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// webhookStatuses are the answers a sender may get; anything else from a machine is 503.
var webhookStatuses = map[int]bool{http.StatusOK: true, http.StatusAccepted: true, http.StatusBadRequest: true,
	http.StatusUnauthorized: true, http.StatusRequestEntityTooLarge: true, http.StatusServiceUnavailable: true}

type bucket struct {
	tokens float64
	at     time.Time
}

// limiter is a token bucket per key, in memory: a flood of one webhook or from one sender does not reach a machine.
type limiter struct {
	mu    sync.Mutex
	m     map[string]*bucket
	swept time.Time
}

var (
	webhookLimits  = &limiter{m: map[string]*bucket{}}
	webhookSenders = &limiter{m: map[string]*bucket{}}
)

func (l *limiter) allow(key string, now time.Time, rate, burst float64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.m[key]
	if b == nil {
		l.makeRoom(now)
		b = &bucket{tokens: burst, at: now}
		l.m[key] = b
	}
	// A clock that went back (another replica's, a test's) refills nothing and takes nothing away.
	b.tokens = min(burst, b.tokens+max(0, now.Sub(b.at).Minutes())*rate)
	if now.After(b.at) {
		b.at = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// makeRoom keeps the map under its ceiling: idle buckets go, looked for once a minute at most, and when none is idle
// any one does.
func (l *limiter) makeRoom(now time.Time) {
	if len(l.m) < limiterKeys {
		return
	}
	if now.Sub(l.swept) >= time.Minute {
		l.swept = now
		for k, b := range l.m {
			if now.Sub(b.at) > 10*time.Minute {
				delete(l.m, k)
			}
		}
	}
	for k := range l.m {
		if len(l.m) < limiterKeys {
			return
		}
		delete(l.m, k)
	}
}

func webhookAnswer(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	switch status {
	case http.StatusOK, http.StatusAccepted:
		_, _ = w.Write([]byte(`{"ok":true}`))
	default:
		_, _ = w.Write([]byte(`{"ok":false}`))
	}
}

func webhookTooMany(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	webhookAnswer(w, http.StatusTooManyRequests)
}

// webhookHub takes a request to a webhook the hub keeps: /hook/t/<source>/<token>.
func (s *Service) webhookHub(w http.ResponseWriter, r *http.Request) {
	source, token := r.PathValue("source"), r.PathValue("secret")
	if s.hooks == nil || !webhookSourceRe.MatchString(source) || !webhookSecretRe.MatchString(token) {
		webhookAnswer(w, http.StatusUnauthorized)
		return
	}
	if !webhookSenders.allow(s.sender(r), s.now(), webhookSenderRate, webhookSenderBurst) {
		webhookTooMany(w)
		return
	}
	s.webhookAccept(w, r, sources.HookRequest{Source: source, Token: token})
}

// webhookAccept limits a managed webhook's source, reads the body and lets the sources service take it.
func (s *Service) webhookAccept(w http.ResponseWriter, r *http.Request, req sources.HookRequest) {
	if !webhookLimits.allow("t/"+req.Source, s.now(), webhookRate, webhookBurst) {
		webhookTooMany(w)
		return
	}
	body, ok := s.webhookBody(w, r)
	if !ok {
		return
	}
	req.Header, req.Body = s.webhookHeader(r), body
	status := s.hooks.Accept(r.Context(), req)
	s.log.Info("webhook taken by the hub", "source", req.Source, "alias", req.Alias, "status", status)
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "60")
	}
	webhookAnswer(w, status)
}

func (s *Service) sender(r *http.Request) string {
	return ratelimit.IPKey(httpx.ClientIP(r, s.cfg.TrustedProxies))
}

// webhookBody reads the body within its limit; false when it answered already.
func (s *Service) webhookBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookMaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			webhookAnswer(w, http.StatusRequestEntityTooLarge)
			return nil, false
		}
		webhookAnswer(w, http.StatusBadRequest)
		return nil, false
	}
	return body, true
}

// webhookHeader is what of the request's headers is passed on: what the presets read, short, and never the gateway's
// sign-in assertion (it signs its bearer in to the hub: no proof of a webhook's sender).
func (s *Service) webhookHeader(r *http.Request) http.Header {
	assertion := ""
	if s.cfg.ProxyJWT.On() && strings.EqualFold(r.Host, s.cfg.ProxyJWT.Host) {
		assertion = s.cfg.ProxyJWT.Header
	}
	h := http.Header{}
	for _, name := range webhookHeaders {
		if v := r.Header.Get(name); v != "" && len(v) <= 2048 && !strings.EqualFold(name, assertion) {
			h.Set(name, v)
		}
	}
	return h
}

// webhook takes a request to a person's webhook address and passes it to the machine; an address the hub took over
// (an alias of a managed source) the hub takes itself.
func (s *Service) webhook(w http.ResponseWriter, r *http.Request) {
	machine, conn, secret := r.PathValue("machine"), r.PathValue("conn"), r.PathValue("secret")
	if !webhookMachineRe.MatchString(machine) || !webhookConnRe.MatchString(conn) || (secret != "" && !webhookSecretRe.MatchString(secret)) {
		webhookAnswer(w, http.StatusUnauthorized)
		return
	}
	// Anybody calls this route: the sender's address is limited first, and an address of a webhook costs memory and a
	// body is read only for a machine the hub has.
	if !webhookSenders.allow(s.sender(r), s.now(), webhookSenderRate, webhookSenderBurst) {
		webhookTooMany(w)
		return
	}
	if s.hooks != nil {
		src, ok, err := s.hooks.HookAlias(r.Context(), machine, conn)
		if err != nil {
			s.log.Warn("webhook alias not read", "error", err)
			webhookAnswer(w, http.StatusServiceUnavailable)
			return
		}
		if ok {
			// An alias lives for good, whatever became of the machine.
			s.webhookAccept(w, r, sources.HookRequest{Source: src, Alias: true, Path: secret})
			return
		}
	}
	m, err := s.db.S().MachineByID(r.Context(), machine)
	if err != nil || m.RevokedAt != nil {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("webhook machine not read", "error", err)
		}
		// The same answer as for a machine that is away: the route does not say which machines exist.
		webhookAnswer(w, http.StatusServiceUnavailable)
		return
	}
	if !webhookLimits.allow(machine+"/"+conn, s.now(), webhookRate, webhookBurst) {
		webhookTooMany(w)
		return
	}
	body, ok := s.webhookBody(w, r)
	if !ok {
		return
	}
	if s.links == nil {
		webhookAnswer(w, http.StatusServiceUnavailable)
		return
	}
	header := map[string]string{}
	for name := range s.webhookHeader(r) {
		header[name] = r.Header.Get(name)
	}
	ctx, cancel := context.WithTimeout(r.Context(), webhookTimeout)
	defer cancel()
	raw, err := s.links.Do(ctx, machine, hubproto.OpConnectorsWebhook,
		map[string]any{"connection": conn, "path": secret, "header": header, "body": body}, webhookTimeout)
	if err != nil {
		// The machine is away or refused: the sender tries again later. The reason stays out of the answer.
		s.log.Info("webhook not passed to the machine", "machine", machine, "connection", conn, "error", err.Error())
		webhookAnswer(w, http.StatusServiceUnavailable)
		return
	}
	var out struct {
		Status int `json:"status"`
	}
	if json.Unmarshal(raw, &out) != nil || !webhookStatuses[out.Status] {
		out.Status = http.StatusServiceUnavailable
	}
	s.log.Info("webhook passed to the machine", "machine", machine, "connection", conn, "status", out.Status)
	webhookAnswer(w, out.Status)
}
