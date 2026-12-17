package connectors

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/privatefile"
)

// The machine's half of OAuth through a machine (docs/hub/sources.md «OAuth в хабе», route via_machine):
// the hub asks a machine of the owner to post an OAuth request when the hub itself does not reach the provider. The
// machine posts with its own network — the company's proxy, CA and client certificate — but only to a host of its own
// list: hosts of connections made on it, hosts of the catalog, hosts its administrator put in. https on 443 (a port
// only when the entry names it), the name resolved here, a private address only for a host its administrator or a
// connection made here named. A hub that was broken into gets no proxy into the company's network: the operation
// can do nothing but post an OAuth form (or a client registration) to an allowed host.
//
// The provider's answer is written to an encrypted spool on this disk before the hub gets it, and goes again in each
// /agent/sources request until the hub says it took it: a refresh token rotated by the provider is never lost with
// the link.

// OAuthAllow is the machine's list of hosts it posts OAuth requests to: "host" (port 443) or "host:port". Private
// names the entries whose host may resolve to a private address or the loopback.
type OAuthAllow struct {
	Hosts   []string
	Private []string
}

// OAuthNet makes the machine's transport for OAuth requests, around dial (the machine's own resolution and checks):
// the company's proxy, CA and client certificate go in it.
type OAuthNet func(dial func(ctx context.Context, network, addr string) (net.Conn, error)) *http.Transport

// oauthState is what the machine holds of the hub's OAuth requests: those in flight and those given up.
type oauthState struct {
	pending map[string]hubproto.OAuthPending
	aborted map[string]time.Time
}

func spoolKey(connection string, lease int64) string {
	return connection + "-" + strconv.FormatInt(lease, 10)
}

// errHostRefused is an endpoint the machine does not post to.
var errHostRefused = errors.New("host refused")

// allowed says whether the machine posts to host:port, and whether a private address of it is allowed.
func (a OAuthAllow) allowed(host, port string) (ok, private bool) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	match := func(list []string) bool {
		for _, e := range list {
			e = strings.ToLower(strings.TrimSpace(e))
			h, p, err := net.SplitHostPort(e)
			if err != nil {
				h, p = strings.Trim(e, "[]"), "443"
			}
			if strings.TrimSuffix(h, ".") == host && p == port {
				return true
			}
		}
		return false
	}
	return match(a.Hosts) || match(a.Private), match(a.Private)
}

// oauthTarget checks an endpoint against the list: https, a host on it, a port it allows.
func oauthTarget(endpoint string, allow OAuthAllow) (host, port string, private bool, err error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return "", "", false, fmt.Errorf("%w: not an https endpoint", errHostRefused)
	}
	host, port = u.Hostname(), u.Port()
	if port == "" {
		port = "443"
	}
	ok, private := allow.allowed(host, port)
	if !ok {
		return "", "", false, fmt.Errorf("%w: %s is not on this machine's list", errHostRefused, net.JoinHostPort(host, port))
	}
	return host, port, private, nil
}

// oauthAddrOK says whether the machine connects to ip for a host: never a cloud's metadata, a private address only
// when the host's entry allows it.
func oauthAddrOK(ip netip.Addr, private bool) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return private
	}
	return true
}

// OAuth posts one OAuth request of the hub. The answer is in the spool before it is returned.
func (m *Managed) OAuth(ctx context.Context, p hubproto.OAuthPost, allow OAuthAllow) hubproto.OAuthReply {
	rep := hubproto.OAuthReply{Connection: p.Connection, Lease: p.Lease}
	if !validCallID(p.Connection) || p.Lease < 0 || (p.Kind != hubproto.OAuthKindToken && p.Kind != hubproto.OAuthKindRegister) ||
		len(p.JSON) > 16<<10 || (p.Kind == hubproto.OAuthKindRegister && !json.Valid(p.JSON)) || len(p.Form) > 32 {
		rep.Outcome, rep.Error = hubproto.OAuthBusy, "not an OAuth request this machine makes"
		return rep
	}
	host, port, private, err := oauthTarget(p.Endpoint, allow)
	if err != nil {
		rep.Outcome, rep.Error = hubproto.OAuthHostRefused, err.Error()
		m.log.Warn("an OAuth request of the hub refused", "connection", p.Connection, "endpoint", p.Endpoint, "error", err)
		return rep
	}
	key := spoolKey(p.Connection, p.Lease)
	m.mu.Lock()
	if _, gone := m.oauth.aborted[key]; gone {
		m.mu.Unlock()
		rep.Outcome, rep.Error = hubproto.OAuthBusy, "the hub gave this request up"
		return rep
	}
	if m.oauth.pending == nil {
		m.oauth.pending = map[string]hubproto.OAuthPending{}
	}
	if p.Lease != 0 {
		m.oauth.pending[key] = hubproto.OAuthPending{Connection: p.Connection, Lease: p.Lease}
	}
	m.mu.Unlock()

	var proxyAddr string // the company's proxy, when the machine's network has one for this request
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if proxyAddr != "" && addr == proxyAddr {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, addr)
		}
		h, pt, err := net.SplitHostPort(addr)
		if err != nil || !strings.EqualFold(h, host) || pt != port {
			return nil, errHostRefused // only the endpoint's own host, never somewhere a proxy or a redirect points
		}
		var ips []netip.Addr
		if ip, err := netip.ParseAddr(h); err == nil {
			ips = []netip.Addr{ip}
		} else if ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", h); err != nil {
			return nil, err
		}
		d := &net.Dialer{Timeout: 10 * time.Second}
		var last error = fmt.Errorf("%s resolves to no address this machine may reach", h)
		for _, ip := range ips {
			if !oauthAddrOK(ip, private) {
				continue
			}
			c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), pt))
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}
	var tr *http.Transport
	if m.OAuthNet != nil {
		tr = m.OAuthNet(dial)
	} else {
		tr = &http.Transport{DialContext: dial, TLSHandshakeTimeout: 10 * time.Second}
	}
	tr.DisableKeepAlives = true
	client := &http.Client{Transport: tr, Timeout: hubproto.OAuthTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("the provider redirected") }}

	var body io.Reader
	ctype := "application/x-www-form-urlencoded"
	if p.Kind == hubproto.OAuthKindRegister {
		body, ctype = bytes.NewReader(p.JSON), "application/json"
	} else {
		v := url.Values{}
		for k, x := range p.Form {
			v.Set(k, x)
		}
		body = strings.NewReader(v.Encode())
	}
	var sent bool
	rctx, cancel := context.WithTimeout(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { sent = true }}), hubproto.OAuthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, p.Endpoint, body)
	if err == nil && tr.Proxy != nil {
		if pu, perr := tr.Proxy(req); perr == nil && pu != nil {
			pp := pu.Port()
			if pp == "" {
				pp = map[string]string{"https": "443"}[pu.Scheme]
				if pp == "" {
					pp = "80"
				}
			}
			proxyAddr = net.JoinHostPort(pu.Hostname(), pp)
			// Through the proxy the name is still checked here when it resolves here.
			if ips, lerr := net.DefaultResolver.LookupNetIP(rctx, "ip", host); lerr == nil {
				for _, ip := range ips {
					if !oauthAddrOK(ip, private) {
						err = fmt.Errorf("%w: %s resolves to %s", errHostRefused, host, ip)
						break
					}
				}
			}
		}
	}
	if err != nil && errors.Is(err, errHostRefused) {
		m.mu.Lock()
		delete(m.oauth.pending, key)
		m.mu.Unlock()
		rep.Outcome, rep.Error = hubproto.OAuthHostRefused, err.Error()
		return rep
	}
	if err == nil {
		req.Header.Set("Content-Type", ctype)
		req.Header.Set("Accept", "application/json")
		var res *http.Response
		if res, err = client.Do(req); err == nil {
			raw, rerr := io.ReadAll(io.LimitReader(res.Body, hubproto.OAuthMaxAnswer))
			res.Body.Close()
			if rerr == nil {
				rep.Outcome, rep.Sent, rep.Status, rep.Body = hubproto.OAuthPosted, true, res.StatusCode, raw
			} else {
				err = rerr
			}
		}
	}
	if rep.Outcome == "" {
		rep.Outcome, rep.Sent, rep.Error = hubproto.OAuthNetwork, sent, trimText(err.Error(), 300)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.oauth.pending, key)
	if rep.Outcome == hubproto.OAuthPosted && p.Lease != 0 {
		if _, gone := m.oauth.aborted[key]; !gone {
			if err := m.spoolWrite(rep); err != nil {
				m.log.Warn("an OAuth answer not spooled", "connection", p.Connection, "error", err)
			}
		}
	}
	return rep
}

func trimText(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// OAuthAbort drops the answer of a lease the hub gave up on: from the spool, and from a request still in flight.
func (m *Managed) OAuthAbort(a hubproto.OAuthAbort) {
	key := spoolKey(a.Connection, a.Lease)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.oauth.aborted == nil {
		m.oauth.aborted = map[string]time.Time{}
	}
	now := m.now()
	for k, at := range m.oauth.aborted {
		if now.Sub(at) > hubproto.OAuthSpoolWait {
			delete(m.oauth.aborted, k)
		}
	}
	m.oauth.aborted[key] = now
	if validCallID(a.Connection) {
		m.dropSpool(key)
	}
}

// --- the spool: sealed with a key of this machine's own, next to it ---

func (m *Managed) spoolDir() string { return filepath.Join(m.dir, "oauth") }
func (m *Managed) dropSpool(key string) {
	if !stateName(key) {
		return
	}
	root, err := os.OpenRoot(m.spoolDir())
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(key + ".spool")
}

func spoolAEAD(root *os.Root, create bool) (cipher.AEAD, error) {
	key, err := root.ReadFile("key")
	if errors.Is(err, os.ErrNotExist) && create {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		if err = privatefile.Write(root, "key", key); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("invalid OAuth spool key length")
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// spoolWrite keeps an answer, sealed, until the hub took it. Caller holds m.mu.
func (m *Managed) spoolWrite(rep hubproto.OAuthReply) error {
	if !validCallID(rep.Connection) {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(m.spoolDir(), 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(m.spoolDir())
	if err != nil {
		return err
	}
	defer root.Close()
	a, err := spoolAEAD(root, true)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(rep)
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	key := spoolKey(rep.Connection, rep.Lease)
	return privatefile.Write(root, key+".spool", a.Seal(nonce, nonce, raw, []byte(key)))
}

// spoolLocked are the answers in the spool. Caller holds m.mu.
func (m *Managed) spoolLocked() []hubproto.OAuthReply {
	root, err := os.OpenRoot(m.spoolDir())
	if err != nil {
		return nil
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil
	}
	var out []hubproto.OAuthReply
	var a cipher.AEAD
	for _, e := range entries {
		key, ok := strings.CutSuffix(e.Name(), ".spool")
		if !ok {
			continue
		}
		if a == nil {
			if a, err = spoolAEAD(root, false); err != nil {
				return nil
			}
		}
		sealed, err := root.ReadFile(e.Name())
		if err != nil || len(sealed) < a.NonceSize() {
			continue
		}
		raw, err := a.Open(nil, sealed[:a.NonceSize()], sealed[a.NonceSize():], []byte(key))
		if err != nil {
			_ = root.Remove(e.Name()) // another key: never readable again
			continue
		}
		var rep hubproto.OAuthReply
		if json.Unmarshal(raw, &rep) == nil && spoolKey(rep.Connection, rep.Lease) == key {
			out = append(out, rep)
		}
		if len(out) == 50 {
			break
		}
	}
	slices.SortFunc(out, func(x, y hubproto.OAuthReply) int {
		return cmpStr(spoolKey(x.Connection, x.Lease), spoolKey(y.Connection, y.Lease))
	})
	return out
}

// oauthPendingLocked are the leases in flight. Caller holds m.mu.
func (m *Managed) oauthPendingLocked() []hubproto.OAuthPending {
	out := make([]hubproto.OAuthPending, 0, len(m.oauth.pending))
	for _, p := range m.oauth.pending {
		out = append(out, p)
	}
	slices.SortFunc(out, func(x, y hubproto.OAuthPending) int {
		return cmpStr(spoolKey(x.Connection, x.Lease), spoolKey(y.Connection, y.Lease))
	})
	return out
}

// spoolTakenLocked drops what the hub took or refused as stale. Caller holds m.mu.
func (m *Managed) spoolTakenLocked(results []hubproto.SpoolResult) {
	for _, r := range results {
		if r.Result == hubproto.SpoolTaken || r.Result == hubproto.SpoolStale {
			if validCallID(r.Connection) {
				m.dropSpool(spoolKey(r.Connection, r.Lease))
			}
		}
	}
}

// SpoolLen is how many answers wait in the spool (tests).
func (m *Managed) SpoolLen() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.spoolLocked())
}
