package connections

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/egress"
	"github.com/ly-solutions/harnessly/internal/journal"
)

// maxBody caps what is read of one answer.
const maxBody = 8 << 20

// HTTP is how providers call an instance: a client that refuses cloud metadata addresses, follows redirects only on
// the same host, and reads at most maxBody of an answer.
type HTTP struct {
	Client *http.Client
	// UserAgent of every request.
	UserAgent string
}

// metadataNet is the link-local range cloud metadata services answer on: never a tracker.
var metadataNet = mustCIDR("169.254.0.0/16")

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// NewHTTP is the default client: 20 s per request, through transport (nil is a fresh one that refuses link-local
// addresses). Self-hosted instances on private addresses are allowed: the runtime runs next to them.
func NewHTTP(transport http.RoundTripper) *HTTP {
	if transport == nil {
		// The company's CA, proxy and client certificate (internal/egress) are read when a request goes, so a client made
		// before the runtime knew the policy follows it. Self-hosted instances on private addresses stay allowed.
		transport = egress.Follow(func(p *egress.Policy) *http.Transport {
			dialer := &net.Dialer{
				Timeout: 8 * time.Second,
				Control: func(_, address string, _ syscall.RawConn) error {
					host, _, err := net.SplitHostPort(address)
					if err != nil {
						return err
					}
					if ip := net.ParseIP(host); ip != nil && metadataNet.Contains(ip) {
						return fmt.Errorf("refused address %s", host)
					}
					return nil
				},
			}
			return &http.Transport{
				Proxy:                 p.ProxyFunc(),
				TLSClientConfig:       p.TLSConfig(),
				DialContext:           dialer.DialContext,
				TLSHandshakeTimeout:   8 * time.Second,
				ResponseHeaderTimeout: 15 * time.Second,
				MaxIdleConnsPerHost:   4,
				IdleConnTimeout:       60 * time.Second,
			}
		})
	}
	return &HTTP{
		Client: &http.Client{
			Transport: transport,
			Timeout:   20 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				if req.URL.Host != via[0].URL.Host {
					return http.ErrUseLastResponse
				}
				return nil
			},
		},
		UserAgent: "harnessly-connections/1",
	}
}

// Request is one call.
type Request struct {
	Method string
	URL    string
	Header http.Header
	// Body is sent as JSON unless it is a []byte or an io.Reader.
	Body any
}

// Response is an answer, its body read.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
	// URL is where the answer finally came from (after same-host redirects).
	URL         *url.URL
	credentials []string
}

// JSON says whether the answer is JSON by its type.
func (r *Response) JSON() bool {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	return strings.Contains(ct, "json")
}

// Decode reads the body into out. Invalid JSON is a service response error.
func (r *Response) Decode(out any) error {
	if err := json.Unmarshal(r.Body, out); err != nil {
		return &RejectedError{Status: r.Status, Message: "service returned invalid JSON", reason: ErrServiceResponse}
	}
	return nil
}

// Do sends a request and reads the answer whatever its status.
func (h *HTTP) Do(ctx context.Context, req Request) (*Response, error) {
	var body io.Reader
	header := http.Header{}
	for k, v := range req.Header {
		header[k] = v
	}
	switch b := req.Body.(type) {
	case nil:
	case []byte:
		body = bytes.NewReader(b)
	case io.Reader:
		body = b
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
		if header.Get("Content-Type") == "" {
			header.Set("Content-Type", "application/json")
		}
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	r, err := http.NewRequestWithContext(ctx, method, req.URL, body)
	if err != nil {
		return nil, fmt.Errorf("%w: could not build the service request", ErrBadRequest)
	}
	r.Header = header
	if r.Header.Get("Accept") == "" {
		r.Header.Set("Accept", "application/json")
	}
	if r.Header.Get("User-Agent") == "" {
		r.Header.Set("User-Agent", h.UserAgent)
	}
	res, err := h.Client.Do(r)
	if err != nil {
		return nil, fmt.Errorf("%w: could not connect to the service", ErrUnreachable)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("%w: connection interrupted while reading the service response", ErrUnreachable)
	}
	var credentials []string
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		for name, values := range header {
			switch strings.ToLower(name) {
			case "accept", "content-type", "user-agent":
				continue
			}
			for _, value := range values {
				credentials = append(credentials, value)
				if scheme, encoded, ok := strings.Cut(value, " "); ok {
					credentials = append(credentials, encoded)
					if strings.EqualFold(scheme, "Basic") {
						if decoded, err := base64.StdEncoding.DecodeString(encoded); err == nil {
							_, password, _ := strings.Cut(string(decoded), ":")
							credentials = append(credentials, string(decoded), password)
						}
					}
				}
			}
		}
	}
	return &Response{Status: res.StatusCode, Header: res.Header, Body: raw, URL: res.Request.URL, credentials: credentials}, nil
}

// JSON sends a request and decodes a successful JSON answer into out (nil skips decoding).
func (h *HTTP) JSON(ctx context.Context, req Request, out any) (*Response, error) {
	res, err := h.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := StatusErr(res); err != nil {
		return res, err
	}
	if out != nil {
		return res, res.Decode(out)
	}
	return res, nil
}

// StatusErr is the error a status stands for, nil for 2xx.
func StatusErr(res *Response) error {
	if res.Status >= 200 && res.Status < 300 {
		return nil
	}
	reason := ErrServiceResponse
	switch res.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		reason = ErrDenied
	case http.StatusNotFound, http.StatusGone:
		reason = ErrNotFound
	case http.StatusTooManyRequests:
		reason = ErrRateLimited
	default:
		if res.Status >= 400 && res.Status < 500 && res.Status != http.StatusRequestTimeout {
			reason = ErrBadRequest
		}
	}
	message := cleanServiceMessage(serviceMessage(res.Body), res.credentials...)
	if reason == ErrRateLimited {
		if wait := RetryAfter(res.Header.Get("Retry-After")); wait != "" {
			if message != "" {
				message += ". "
			}
			message += wait
		}
	}
	return &RejectedError{Status: res.Status, Message: message, reason: reason}
}

// RetryAfter renders a valid Retry-After header without repeating arbitrary provider text.
func RetryAfter(header string) string {
	header = strings.TrimSpace(header)
	if seconds, err := strconv.ParseUint(header, 10, 32); err == nil {
		return fmt.Sprintf("Retry after %d s", seconds)
	}
	if at, err := http.ParseTime(header); err == nil {
		return "Retry at " + at.UTC().Format(time.RFC3339)
	}
	return ""
}

// RejectedError carries the HTTP status and a safe, bounded explanation from the provider.
type RejectedError struct {
	Status  int
	Message string
	reason  error
}

func (e *RejectedError) Error() string { return e.Unwrap().Error() + ": " + Detail(e) }

func (e *RejectedError) Unwrap() error {
	if e.reason != nil {
		return e.reason
	}
	return ErrBadRequest
}

// Detail is the service's reason of a refusal, "" for any other error.
func Detail(err error) string {
	var r *RejectedError
	if errors.As(err, &r) {
		if r.Status == 0 {
			return r.Message
		}
		if r.Message == "" {
			return fmt.Sprintf("HTTP %d", r.Status)
		}
		if r.Unwrap() == ErrBadRequest {
			return r.Message
		}
		return fmt.Sprintf("HTTP %d: %s", r.Status, r.Message)
	}
	return ""
}

// serviceMessage is the reason in a refusal's body as trackers and code hosts write it (YouTrack error_description,
// GitLab and GitHub message, Jira errorMessages and errors), cut to one short line.
func serviceMessage(body []byte) string {
	var v struct {
		Error            any      `json:"error"`
		ErrorDescription string   `json:"error_description"`
		Message          any      `json:"message"`
		ErrorMessages    []string `json:"errorMessages"`
		Errors           any      `json:"errors"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	var parts []string
	add := func(x any) {
		if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
			parts = append(parts, strings.TrimSpace(s))
		} else if x != nil {
			if b, err := json.Marshal(x); err == nil && string(b) != "null" {
				parts = append(parts, string(b))
			}
		}
	}
	if v.ErrorDescription != "" {
		add(v.ErrorDescription)
	} else {
		add(v.Error)
	}
	add(v.Message)
	parts = append(parts, v.ErrorMessages...)
	if len(parts) == 0 && v.Errors != nil {
		add(v.Errors)
	}
	return strings.Join(parts, "; ")
}

func cleanServiceMessage(msg string, credentials ...string) string {
	for _, credential := range credentials {
		if credential != "" {
			msg = strings.ReplaceAll(msg, credential, "…")
		}
	}
	msg = journal.Redact(msg)
	msg = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, msg)
	msg = strings.Join(strings.Fields(msg), " ")
	if r := []rune(msg); len(r) > 200 {
		msg = string(r[:200]) + "…"
	}
	return msg
}

// Basic is an Authorization header value for user and secret.
func Basic(user, secret string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+secret))
}

// Bearer is an Authorization header value for a token.
func Bearer(token string) string { return "Bearer " + token }

// Header is a one-entry header set.
func Header(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			h.Set(kv[i], kv[i+1])
		}
	}
	return h
}

// Join is base plus path, with exactly one slash between them; path may carry a query.
func Join(base, path string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
}

// Q encodes query parameters as key, value pairs.
func Q(kv ...string) string {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v.Encode()
}

// ParseTime reads the timestamp formats products use; zero when it is none of them.
func ParseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC3339Nano, time.RFC3339,
		"2006-01-02T15:04:05.000-0700", // Jira, Confluence
		"2006-01-02T15:04:05-0700",
		"2006-01-02T15:04:05.000Z0700",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// Millis is a timestamp in milliseconds since the epoch (YouTrack); zero for 0.
func Millis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// repoNameRe is one owner or repository name as code hosts allow them.
var repoNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// ValidRepo says whether s is exactly "owner/repo" with safe names, so it can go into an API path as it is: no
// "..", no extra segments, no characters a path or query would read differently.
func ValidRepo(s string) bool {
	owner, name, ok := strings.Cut(s, "/")
	if !ok {
		return false
	}
	for _, part := range []string{owner, name} {
		if !repoNameRe.MatchString(part) || part == "." || part == ".." {
			return false
		}
	}
	return true
}
