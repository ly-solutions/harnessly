package mcpconn

// Keyed servers: a local server (transport stdio) and an API (transport api) both sign in with a set of
// keys the person types into the fields of their catalog entry. The keys are kept in the safe as one credential
// (cred.Env); the server keeps only the fields' names.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/connections"
	"github.com/ly-solutions/harnessly/internal/journal"
)

// envOf checks the keys typed for the fields: every required field has a value (or its default), names not among the
// fields are dropped, values are one line.
func envOf(fields []EnvField, in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for _, f := range fields {
		v := strings.TrimSpace(in[f.Name])
		if v == "" {
			v = f.Default
		}
		if !f.File && strings.ContainsAny(v, "\r\n\x00") {
			return nil, fmt.Errorf("%w: %s is not one line", ErrBadRequest, f.Name)
		}
		if v == "" {
			if f.Optional {
				continue
			}
			return nil, fmt.Errorf("%w: %s is required", ErrBadRequest, f.Name)
		}
		out[f.Name] = v
	}
	return out, nil
}

// problemOf is the few words the page shows for a keyed server that did not answer.
func problemOf(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errPaused):
		return problemPaused
	case errors.Is(err, errTwo):
		return problemTwo
	case errors.Is(err, ErrNoRuntime):
		return strings.TrimPrefix(err.Error(), ErrNoRuntime.Error()+": ") + " is not installed on this machine"
	case errors.Is(err, ErrSignInExpired):
		return "the sign-in expired (HTTP 401): sign in again and paste a new token or session cookie"
	case errors.Is(err, ErrDenied):
		return "the keys were refused"
	case errors.Is(err, errBroken):
		return "the server's package does not run"
	case strings.Contains(err.Error(), "answered HTTP "):
		return err.Error()[strings.Index(err.Error(), "answered HTTP "):]
	default:
		return "did not answer"
	}
}

func (s *Service) keep(srv Server) (Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.readAll()
	if err != nil {
		return Server{}, err
	}
	srv.Slug = uniqueSlug(slugBase(srv), f.Servers, srv.ID)
	f.Servers = append(f.Servers, srv)
	return srv, s.writeAll(f)
}

func (s *Service) newKeyed(entry CatalogEntry, in AddInput) Server {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = entry.Name
	}
	srv := Server{
		ID: newID(), Name: oneLine(name), Transport: entry.Transport, Auth: AuthEnv, CatalogID: entry.ID,
		SeparateAccount: in.AnotherAccountOf != "", Owner: in.Owner,
		Enabled: in.Owner == "", State: StateSignIn, CreatedAt: s.now().UTC(),
		Command: slices.Clone(entry.Command), Env: slices.Clone(entry.Env), FixedEnv: entry.FixedEnv,
		APIHeaders: entry.APIHeaders, APIQuery: entry.APIQuery, CheckPath: entry.CheckPath, Guide: entry.Guide,
	}
	if entry.Transport == Stdio {
		srv.URL = "stdio:" + entry.ID
	} else {
		srv.URL = entry.URL
	}
	if !slices.ContainsFunc(entry.Env, func(f EnvField) bool { return !f.Optional }) {
		srv.Auth = AuthNone
	}
	return srv
}

// addLocal connects a local server of the catalog: the keys are checked by starting it and listing its tools.
func (s *Service) addLocal(ctx context.Context, entry CatalogEntry, in AddInput) (Server, *AuthStart, error) {
	if in.AnotherAccountOf == "" {
		if existing, ok := s.byCatalogAny(entry.ID, in.Owner); ok && len(in.Env) == 0 {
			return existing, nil, nil
		}
	}
	env, err := envOf(entry.Env, in.Env)
	if err != nil {
		return Server{}, nil, err
	}
	srv := s.newKeyed(entry, in)
	tools, cerr := s.inspectLocal(ctx, srv, env)
	s.applyCheck(&srv, tools, cerr)
	srv.Problem = problemOf(cerr)
	if len(env) > 0 {
		if err := s.writeCred(srv.ID, cred{Env: env}); err != nil {
			return Server{}, nil, err
		}
	}
	srv, err = s.keep(srv)
	return srv, nil, err
}

// addAPI connects an API of the catalog: the keys are checked by its CheckPath.
func (s *Service) addAPI(ctx context.Context, entry CatalogEntry, in AddInput) (Server, *AuthStart, error) {
	if in.AnotherAccountOf == "" {
		if existing, ok := s.byCatalogAny(entry.ID, in.Owner); ok && len(in.Env) == 0 {
			return existing, nil, nil
		}
	}
	env, err := envOf(entry.Env, in.Env)
	if err != nil {
		return Server{}, nil, err
	}
	srv := s.newKeyed(entry, in)
	cerr := s.checkAPI(ctx, srv, env)
	if errors.Is(cerr, ErrDenied) {
		return Server{}, nil, cerr
	}
	s.applyCheck(&srv, apiTools(srv), cerr)
	srv.Problem = problemOf(cerr)
	if len(env) > 0 {
		if err := s.writeCred(srv.ID, cred{Env: env}); err != nil {
			return Server{}, nil, err
		}
	}
	srv, err = s.keep(srv)
	return srv, nil, err
}

func (s *Service) byCatalogAny(id, owner string) (Server, bool) {
	list, err := s.List()
	if err != nil {
		return Server{}, false
	}
	for _, srv := range list {
		if srv.CatalogID == id && srv.Owner == owner {
			return srv, true
		}
	}
	return Server{}, false
}

// apiTools is what an API offers agents: one request tool, described by its guide.
func apiTools(srv Server) []Tool {
	d := "An HTTP request to " + srv.URL + " with the keys put in by the runtime."
	if srv.Guide != "" {
		d += " " + oneLine(srv.Guide)
	}
	return []Tool{{Name: "api_request", Description: d}}
}

// SetEnv sets the keys of a keyed server; a local one is started with them and an API asked first, and keys an API
// refuses change nothing.
func (s *Service) SetEnv(ctx context.Context, id string, in map[string]string) (Server, error) {
	return s.setEnv(ctx, id, in, nil)
}

func (s *Service) setEnv(ctx context.Context, id string, in, safeRefs map[string]string) (Server, error) {
	s.endChoices()
	srv, err := s.Get(id)
	if err != nil {
		return Server{}, err
	}
	if srv.Transport != Stdio && srv.Transport != API {
		return Server{}, fmt.Errorf("%w: not a keyed server", ErrBadRequest)
	}
	old, err := s.localEnvOf(srv)
	if errors.Is(err, errSafeAway) {
		return Server{}, err // the fields left empty would lose their keys
	}
	oldCred, _ := s.readCred(id)
	merged := map[string]string{}
	mergedSafe := map[string]string{}
	for _, f := range srv.Env {
		if v := strings.TrimSpace(in[f.Name]); v != "" {
			merged[f.Name] = v
			if sr := strings.TrimSpace(safeRefs[f.Name]); sr != "" {
				mergedSafe[f.Name] = sr
			}
		} else if v := old[f.Name]; v != "" {
			merged[f.Name] = v // a field left empty keeps its key
			if sr := strings.TrimSpace(oldCred.EnvSafe[f.Name]); sr != "" {
				mergedSafe[f.Name] = sr
			}
		}
	}
	env, err := envOf(srv.Env, merged)
	if err != nil {
		return Server{}, err
	}
	if err := s.mayShare(srv, cred{Env: env}); err != nil {
		return Server{}, err
	}
	var tools []Tool
	var cerr error
	if srv.Transport == API {
		if cerr = s.checkAPI(ctx, srv, env); errors.Is(cerr, ErrDenied) {
			return Server{}, cerr
		}
		tools = apiTools(srv)
	} else {
		runner.drop(id)
		tools, cerr = s.inspectLocal(ctx, srv, env)
	}
	if len(mergedSafe) == 0 {
		mergedSafe = nil
	}
	lock := s.refreshLock(id)
	lock.Lock()
	err = s.writeCred(id, cred{Env: env, EnvSafe: mergedSafe})
	lock.Unlock()
	if err != nil {
		return Server{}, err
	}
	return s.update(id, func(x *Server) error {
		if x.Auth == AuthOAuth {
			x.Auth = AuthEnv
			if !slices.ContainsFunc(x.Env, func(f EnvField) bool { return !f.Optional }) {
				x.Auth = AuthNone
			}
			x.Scopes = nil
		}
		x.AuthRevision++
		s.applyCheck(x, tools, cerr)
		x.Problem = problemOf(cerr)
		return nil
	})
}

// checkKeyed is Check of a local server or an API (including managed OAuth-authenticated ones).
func (s *Service) checkKeyed(ctx context.Context, srv Server) (Server, error) {
	if srv.Auth == AuthOAuth {
		prov, _ := managedProviderOf(srv)
		provider := googleProviderName
		if prov != nil {
			provider = prov.Provider
		}
		tok, err := s.accessToken(ctx, srv.ID, false)
		if errors.Is(err, errSafeAway) {
			return s.Get(srv.ID)
		}
		if err != nil {
			return s.update(srv.ID, func(x *Server) error {
				s.applyCheck(x, nil, err)
				x.Problem = managedProblemOf(provider, err)
				return nil
			})
		}
		var tools []Tool
		var cerr error
		if srv.Transport == API {
			cerr = s.checkAPIWithOAuth(ctx, srv, tok)
			if errors.Is(cerr, errHTTP401) {
				if tok2, rerr := s.accessToken(ctx, srv.ID, true); rerr == nil {
					cerr = s.checkAPIWithOAuth(ctx, srv, tok2)
				} else {
					cerr = rerr
				}
			}
			tools = apiTools(srv)
		} else {
			env, lerr := s.localEnvOf(srv)
			if lerr != nil {
				cerr = lerr
			} else {
				var p *localProc
				if p, cerr = runner.get(ctx, srv.ID, s.localSpecOf(srv, env)); cerr == nil {
					tools, cerr = p.tools(ctx)
				}
			}
		}
		return s.update(srv.ID, func(x *Server) error {
			s.applyCheck(x, tools, cerr)
			x.Problem = managedProblemOf(provider, cerr)
			return nil
		})
	}
	env, err := s.localEnvOf(srv)
	if errors.Is(err, errSafeAway) {
		return s.Get(srv.ID)
	}
	if err != nil {
		return s.update(srv.ID, func(x *Server) error {
			x.State, x.CheckedAt = StateSignIn, s.now().UTC()
			return nil
		})
	}
	var tools []Tool
	var cerr error
	if srv.Transport == API {
		cerr = s.checkAPI(ctx, srv, env)
		tools = apiTools(srv)
		if errors.Is(cerr, errHTTP401) && (srv.State == StateOK || srv.State == StateSignIn) {
			// Keys that worked are refused: the session ran out, the person signs in again (not «wrong keys»).
			cerr = fmt.Errorf("%w: HTTP 401", ErrSignInExpired)
		}
	} else {
		var p *localProc
		if p, cerr = runner.get(ctx, srv.ID, s.localSpecOf(srv, env)); cerr == nil {
			tools, cerr = p.tools(ctx)
		}
	}
	return s.update(srv.ID, func(x *Server) error {
		s.applyCheck(x, tools, cerr)
		x.Problem = problemOf(cerr)
		return nil
	})
}

var (
	placeholder = regexp.MustCompile(`\{([A-Z0-9_]+)\}`)
	// basicAuth is {BASIC:LOGIN:PASSWORD}: base64 of "login:password", for an API with HTTP basic auth.
	basicAuth = regexp.MustCompile(`\{BASIC:([A-Z0-9_]+):([A-Z0-9_]+)\}`)
)

// filled is fill, ok false when a key the template names is empty: the header or parameter is then left out.
func filled(tpl string, env map[string]string) (string, bool) {
	for _, m := range placeholder.FindAllStringSubmatch(tpl, -1) {
		if env[m[1]] == "" {
			return "", false
		}
	}
	for _, m := range basicAuth.FindAllStringSubmatch(tpl, -1) {
		if env[m[1]] == "" {
			return "", false
		}
	}
	return fill(tpl, env), true
}

func fill(tpl string, env map[string]string) string {
	tpl = basicAuth.ReplaceAllStringFunc(tpl, func(m string) string {
		p := basicAuth.FindStringSubmatch(m)
		return base64.StdEncoding.EncodeToString([]byte(env[p[1]] + ":" + env[p[2]]))
	})
	return placeholder.ReplaceAllStringFunc(tpl, func(m string) string { return env[m[1:len(m)-1]] })
}

// APIRequest is one request of an agent to an API: a path under its base, a query and a JSON body.
type APIRequest struct {
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Query  map[string]string `json:"query,omitempty"`
	Body   json.RawMessage   `json:"body,omitempty"`
}

// APIAnswer is the API's answer as the agent gets it.
type APIAnswer struct {
	safeFailure string
	retryAfter  string
	Status      int    `json:"status"`
	ContentType string `json:"contentType,omitempty"`
	Body        []byte `json:"-"`
}

// apiAnswerMax caps an API's answer.
const apiAnswerMax = 8 << 20

// errOutsideBase never names the base: it may hold a key (https://api.telegram.org/bot{TOKEN}).
var errOutsideBase = fmt.Errorf("%w: the path must stay under the connection's base address", ErrBadRequest)

// keyForms is a key as it is and as a URL writes it.
func keyForms(v string) []string { return []string{v, url.QueryEscape(v), url.PathEscape(v)} }

// scrubKeys replaces the keys of env in text.
func scrubKeys(text string, env map[string]string) string {
	for _, v := range env {
		if v == "" {
			continue
		}
		for _, form := range keyForms(v) {
			text = strings.ReplaceAll(text, form, "…")
		}
	}
	return text
}

// apiURL is the request's address: the path must stay under the base (no other host, no climbing out of it).
func apiURL(base, path string, query map[string]string) (*url.URL, error) {
	b, err := url.Parse(base)
	if err != nil || b.Scheme != "https" && b.Scheme != "http" || b.Hostname() == "" || b.User != nil {
		return nil, fmt.Errorf("%w: bad base", ErrBadRequest)
	}
	path = strings.TrimSpace(path)
	// Only the path can leave the base: an address or «..» in the query is the request's own text.
	bare := path
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		bare = path[:i]
	}
	if strings.Contains(bare, "://") || strings.HasPrefix(bare, "//") || strings.Contains(bare, "..") {
		return nil, errOutsideBase
	}
	rel, err := url.Parse(strings.TrimPrefix(path, "/"))
	if err != nil {
		return nil, fmt.Errorf("%w: bad path", ErrBadRequest)
	}
	if !strings.HasSuffix(b.Path, "/") {
		b.Path += "/"
	}
	u := b.ResolveReference(rel)
	if u.Scheme != b.Scheme || u.User != nil || u.Host != b.Host || !strings.HasPrefix(u.Path, b.Path) || strings.Contains(u.Path, "\\") || strings.Contains("/"+u.Path+"/", "/../") {
		return nil, errOutsideBase
	}
	q := u.Query()
	for k, v := range query {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u, nil
}

func (s *Service) doAPI(ctx context.Context, srv Server, env map[string]string, in APIRequest) (APIAnswer, error) {
	return s.doAPIWithBearer(ctx, srv, env, "", in)
}

func (s *Service) doAPIWithBearer(ctx context.Context, srv Server, env map[string]string, bearer string, in APIRequest) (APIAnswer, error) {
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = http.MethodGet
	}
	if !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"}, method) {
		return APIAnswer{}, fmt.Errorf("%w: method %s", ErrBadRequest, method)
	}
	q := map[string]string{}
	for k, v := range in.Query {
		q[k] = v
	}
	if bearer == "" {
		for k, v := range srv.APIQuery {
			if fv, ok := filled(v, env); ok {
				q[k] = fv
			}
		}
	}
	u, err := apiURL(strings.TrimRight(fill(srv.URL, env), "/"), in.Path, q)
	if err != nil {
		return APIAnswer{}, err
	}
	var body io.Reader
	if len(in.Body) > 0 && string(in.Body) != "null" {
		body = bytes.NewReader(in.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return APIAnswer{}, fmt.Errorf("%w: %s", ErrBadRequest, scrubKeys(redactErr(err).Error(), env))
	}
	req.Header.Set("Accept", "application/json, */*;q=0.5")
	req.Header.Set("User-Agent", "harnessly/1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		prov, _ := managedProviderOf(srv)
		req.Header.Set("Authorization", authHeaderPrefix(prov)+bearer)
	} else {
		for k, v := range srv.APIHeaders {
			if fv, ok := filled(v, env); ok {
				req.Header.Set(k, fv)
			}
		}
	}
	var res *http.Response
	if method == http.MethodGet || method == http.MethodHead {
		res, err = sendSameOrigin(s.http.Client, req)
	} else {
		res, err = sendOperation(s.http.Client, req)
	}
	write := !APIReads(srv.CatalogID, method, in.Path)
	if err != nil {
		if write {
			return APIAnswer{}, ErrOutcomeUnknown
		}
		return APIAnswer{}, fmt.Errorf("%w: %s", ErrUnreachable, scrubKeys(redactErr(err).Error(), env))
	}
	defer res.Body.Close()
	if write && res.StatusCode >= 300 && res.StatusCode < 400 {
		return APIAnswer{}, ErrOutcomeUnknown
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, apiAnswerMax))
	if err != nil {
		if write {
			return APIAnswer{}, ErrOutcomeUnknown
		}
		return APIAnswer{}, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	answer := APIAnswer{Status: res.StatusCode, ContentType: res.Header.Get("Content-Type"), Body: raw}
	if res.StatusCode >= 300 {
		detail := scrubKeys(redactHeaders(apiErrorDetail(raw), req.Header), env)
		answer.safeFailure = oneLine(journal.Redact(detail))
		answer.retryAfter = res.Header.Get("Retry-After")
	}
	return answer, nil
}

func apiErrorDetail(raw []byte) string {
	var body struct {
		Message          string          `json:"message"`
		Error            json.RawMessage `json:"error"`
		ErrorDescription string          `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &body)
	if body.ErrorDescription != "" {
		return body.ErrorDescription
	}
	if body.Message != "" {
		return body.Message
	}
	var text string
	if json.Unmarshal(body.Error, &text) == nil {
		return text
	}
	var nested struct{ Message string }
	_ = json.Unmarshal(body.Error, &nested)
	return nested.Message
}

func apiFailure(a APIAnswer) string {
	message := fmt.Sprintf("HTTP %d %s", a.Status, http.StatusText(a.Status))
	if a.safeFailure != "" {
		message += ": " + a.safeFailure
	}
	switch {
	case a.Status == http.StatusUnauthorized || a.Status == http.StatusForbidden:
		return message + ". Ask the person to check this connection in Settings → Connections."
	case a.Status == http.StatusTooManyRequests:
		if wait := connections.RetryAfter(a.retryAfter); wait != "" {
			return message + ". " + wait + "."
		}
		return message + ". Wait before retrying."
	case a.Status >= 400 && a.Status < 500 && a.Status != http.StatusRequestTimeout:
		return message + ". Check the method, path and arguments before retrying."
	default:
		return message + ". Check the outcome before repeating a write."
	}
}

// errHTTP401 is an API's 401 «who are you»: wrong keys when they are new, a token or a session cookie that ran out
// when they worked.
var errHTTP401 = errors.New("HTTP 401")

func (s *Service) checkAPI(ctx context.Context, srv Server, env map[string]string) error {
	if srv.CheckPath == "" {
		return nil
	}
	ctx, cancel := timeoutCtx(ctx)
	defer cancel()
	a, err := s.doAPI(ctx, srv, env, APIRequest{Method: http.MethodGet, Path: srv.CheckPath})
	switch {
	case err != nil:
		return err
	case a.Status == http.StatusUnauthorized:
		return fmt.Errorf("%w: %w", ErrDenied, errHTTP401)
	case a.Status == http.StatusForbidden:
		return fmt.Errorf("%w: %d", ErrDenied, a.Status)
	case a.Status >= 400:
		return fmt.Errorf("%w: answered HTTP %d", ErrUnreachable, a.Status)
	}
	return nil
}

// CallAPI makes an agent's request to the API id with the person's keys.
func (s *Service) CallAPI(ctx context.Context, id string, in APIRequest) (APIAnswer, error) {
	return s.callAPI(ctx, id, in, s.Get)
}

// CallAPIExact makes a request on the selected account, without following stored account aliases.
func (s *Service) CallAPIExact(ctx context.Context, id string, in APIRequest) (APIAnswer, error) {
	return s.callAPI(ctx, id, in, s.activeExact)
}

func (s *Service) callAPI(ctx context.Context, id string, in APIRequest, lookup func(string) (Server, error)) (APIAnswer, error) {
	srv, err := lookup(id)
	if err != nil {
		return APIAnswer{}, err
	}
	if srv.Transport != API {
		return APIAnswer{}, fmt.Errorf("%w: not an API", ErrBadRequest)
	}
	if srv.Auth == AuthOAuth {
		prov, _ := managedProviderOf(srv)
		provider := googleProviderName
		if prov != nil {
			provider = prov.Provider
		}
		tok, err := s.accessToken(ctx, srv.ID, false)
		if err != nil {
			return APIAnswer{}, err
		}
		header := http.Header{"Authorization": {authHeaderPrefix(prov) + tok}}
		if err := s.checkAccountMaterial(ctx, srv, header, nil); err != nil {
			return APIAnswer{}, err
		}
		if err := CheckPinnedAccount(ctx); err != nil {
			return APIAnswer{}, err
		}
		a, err := s.doAPIWithBearer(ctx, srv, nil, tok, in)
		if err != nil {
			return a, err
		}
		if a.Status == http.StatusUnauthorized {
			// Refused before anything was done, a write too: with a renewed token the request goes once more.
			tok2, rerr := s.accessToken(ctx, srv.ID, true)
			switch {
			case rerr == nil:
				tok = tok2
				a, err = s.doAPIWithBearer(ctx, srv, nil, tok, in)
				if err != nil {
					return a, err
				}
			case !errors.Is(rerr, ErrSignInRequired):
				return APIAnswer{}, rerr // the token endpoint did not answer: the sign-in may be good
			}
		}
		if a.Status == http.StatusUnauthorized && srv.State == StateOK {
			expired := fmt.Errorf("%w: HTTP 401", ErrSignInExpired)
			_, _ = s.update(srv.ID, func(x *Server) error {
				x.State, x.Problem, x.CheckedAt = StateSignIn, managedProblemOf(provider, expired), s.now().UTC()
				return nil
			})
		}
		if len(tok) >= 8 {
			a.Body = bytes.ReplaceAll(a.Body, []byte(tok), []byte("[key]"))
		}
		return a, nil
	}
	env, err := s.localEnvOf(srv)
	if err != nil {
		return APIAnswer{}, err
	}
	if err := s.checkAccountMaterial(ctx, srv, nil, env); err != nil {
		return APIAnswer{}, err
	}
	if err := CheckPinnedAccount(ctx); err != nil {
		return APIAnswer{}, err
	}
	a, err := s.doAPI(ctx, srv, env, in)
	if err != nil {
		return a, err
	}
	if a.Status == http.StatusUnauthorized && srv.State == StateOK {
		// The keys worked and now are refused: the session ran out. The connection asks to sign in again (its page
		// and the agent's connections list say so) until the person pastes a new key and it checks out.
		expired := fmt.Errorf("%w: HTTP 401", ErrSignInExpired)
		_, _ = s.update(id, func(x *Server) error {
			x.State, x.Problem, x.CheckedAt = StateSignIn, problemOf(expired), s.now().UTC()
			return nil
		})
	}
	// A key never comes back in an answer, even when an API echoes the request.
	for _, v := range env {
		if len(v) >= 8 {
			for _, form := range keyForms(v) {
				a.Body = bytes.ReplaceAll(a.Body, []byte(form), []byte("[key]"))
			}
		}
	}
	return a, nil
}

// slugBase is what a new server's slug is made of: its catalog id (a Russian name would lose its letters: «Московская
// биржа (ISS)» is not «iss»), else its name.
func slugBase(srv Server) string {
	if srv.Custom != nil {
		return slugOf(strings.TrimPrefix(srv.CatalogID, CustomPrefix))
	}
	if srv.CatalogID != "" {
		return slugOf(srv.CatalogID)
	}
	return slugOf(srv.Name)
}
