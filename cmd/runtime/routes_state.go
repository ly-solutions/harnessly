package main

import (
	_ "embed"
	"math"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
	"github.com/ly-solutions/harnessly/internal/settings"
)

// The state slice: the settings files the cluster serves from its database first (this runtime is their fallback and
// their writer), the automation routes, the little routes nothing else took, and the old runtime's dead routes answered
// as it answered them on a machine without pages.

func stateSettings(d deps) *settings.Store {
	return &settings.Store{DataDir: d.DataDir, ConfigFile: d.ConfigFile}
}

// accessHost is the deployment's explicit access rule: RUNTIME_ACCESS_HOST, the previous runtime's HOST.
func accessHost() string { return env("RUNTIME_ACCESS_HOST", os.Getenv("HOST")) }

// bindsLoopback says whether the previous runtime listened on the loopback address only: an explicit rule, else the
// config's network access, read once at start as it did.
func bindsLoopback(store *settings.Store) bool {
	spec := jscompat.Trim(accessHost())
	if spec == "" {
		switch get(store.ReadConfig(), "networkAccess") {
		case "localhost":
			spec = "localhost"
		case "tailscale":
			spec = "localhost,tailscale"
		default:
			spec = "all"
		}
	}
	for _, part := range strings.Split(spec, ",") {
		t := strings.ToLower(strings.TrimSpace(part))
		switch t {
		case "":
			continue
		case "all", "*", "0.0.0.0":
			return false
		case "localhost":
			continue
		case "tailscale", "lan":
			return false
		}
		addr, bits, hasBits := strings.Cut(strings.TrimSpace(part), "/")
		a, err := netip.ParseAddr(strings.TrimPrefix(addr, "::ffff:"))
		if err != nil {
			continue
		}
		a = a.WithZone("")
		n := a.BitLen()
		if hasBits {
			if n, err = strconv.Atoi(bits); err != nil || n < 0 || n > a.BitLen() {
				continue
			}
		}
		if a.Is4() {
			if a.As4()[0] != 127 {
				return false
			}
		} else if a != netip.IPv6Loopback() || n != 128 {
			return false
		}
	}
	return true
}

func get(v any, k string) any {
	o, _ := v.(*jsvalue.Object)
	x, _ := o.Get(k)
	return x
}

// handlerFailed is the old runtime's answer when a handler throws.
var handlerFailed = gate.Raw{ContentType: "text/plain", Body: []byte("Internal Server Error")}

func noStore() http.Header { return http.Header{"Cache-Control": {"no-store"}} }

func empty(status int, h http.Header) (int, any, http.Header) { return status, nil, h }

func stateAnswer(r *http.Request, status int, v any, h http.Header) (int, any, http.Header) {
	return settings.Answer(r, status, v, h)
}

func errBody(msg string) *jsvalue.Object { return jsvalue.NewObject("error", msg) }

// stateRoutes are the state slice's routes that need no core; validate checks a launch choice against the catalog.
func stateRoutes(d deps, store *settings.Store, validate func(provider string, model, effort any) (*agents.Launch, string)) []gate.JSONRoute {
	at := func(p string) func(*http.Request) bool { return func(r *http.Request) bool { return pathIs(r, p) } }
	guarded := func(h settings.Handler) func(*http.Request) (int, any, http.Header) {
		return settings.Guarded(d.APIRefusal, h)
	}
	open := func(h settings.Handler) func(*http.Request) (int, any, http.Header) { return settings.Guarded(nil, h) }
	route := func(p string, h settings.Handler) gate.JSONRoute {
		return gate.JSONRoute{Slice: settings.Slice, Match: at(p), Compute: guarded(h)}
	}
	routes := settings.Routes(settings.Config{
		Store:          store,
		LayoutKey:      env("RUNTIME_LAYOUT_KEY", "layout"),
		DefaultsKey:    env("RUNTIME_LAUNCH_DEFAULTS_KEY", "launchDefaults"),
		AccessHost:     accessHost(),
		BindsLoopback:  bindsLoopback(store),
		ValidateLaunch: validate,
		APIRefusal:     d.APIRefusal,
	})
	routes = append(routes,
		route(platformAPI+"/net-events", netEvents(d)),
		route(platformAPI+"/gateway-ping", func(*http.Request, any) (int, any, http.Header) { return empty(http.StatusNoContent, noStore()) }),
	)
	guide := releaseStatic("RUNTIME_API_GUIDE_FILE", "api-guide.md")
	// With no guide file a standalone runtime answers with the built-in one.
	builtIn := d.Upstream == ""
	routes = append(routes, gate.JSONRoute{Slice: settings.Slice,
		Match: func(r *http.Request) bool {
			return pathIs(r, "/api/cli/api-guide") && ((guide != "" && fileExists(guide)) || builtIn)
		},
		Compute: open(func(r *http.Request, _ any) (int, any, http.Header) {
			if r.Method != http.MethodGet {
				return stateAnswer(r, http.StatusMethodNotAllowed, errBody("Method not allowed"), http.Header{"Allow": {"GET"}})
			}
			if !d.CLI.OK(r) {
				return stateAnswer(r, http.StatusForbidden, errBody("Forbidden"), nil)
			}
			text := []byte(builtInAPIGuide)
			if guide != "" && fileExists(guide) {
				var err error
				if text, err = os.ReadFile(guide); err != nil {
					return http.StatusInternalServerError, handlerFailed, nil
				}
			}
			return settings.AnswerRaw(r, 200, "text/markdown; charset=utf-8", text, nil)
		})})
	routes = append(routes, authRoutes(d, store, open)...)
	return routes
}

// --- the page's socket telemetry -----------------------------------------------------------------------------------------

var (
	netKeyRe = regexp.MustCompile(`^[\w:.-]{1,64}$`)
	mobileRe = regexp.MustCompile(`(?i)Android|iPhone|iPad`)
)

func netCount(v any) float64 {
	n, ok := v.(float64)
	if !ok || math.IsInf(n, 0) || math.Trunc(n) != n || n < 0 {
		return 0
	}
	return min(n, 10_000)
}

// netEvents: what the page saw of its sockets over the last minute, logged as one line.
func netEvents(d deps) settings.Handler {
	return func(r *http.Request, body any) (int, any, http.Header) {
		if r.Method != http.MethodPost {
			return empty(http.StatusMethodNotAllowed, http.Header{"Allow": {"POST"}})
		}
		if !d.SessionOK(r) {
			return empty(http.StatusForbidden, nil)
		}
		if text, ok := body.(string); ok {
			body, _ = jsvalue.Parse([]byte(text))
		}
		raw := get(body, "sockets")
		all := jsvalue.NewObject()
		switch raw.(type) {
		case *jsvalue.Object, []any:
			settings.Spread(all, raw)
		default:
			return empty(http.StatusBadRequest, nil)
		}
		sockets := jsvalue.NewObject()
		for i, key := range all.Keys() {
			if i >= 24 {
				break
			}
			v, _ := all.Get(key)
			switch v.(type) {
			case *jsvalue.Object, []any:
			default:
				continue
			}
			if !netKeyRe.MatchString(key) {
				continue
			}
			downMs := []any{}
			if arr, ok := get(v, "downMs").([]any); ok {
				for j, e := range arr {
					if j >= 20 {
						break
					}
					downMs = append(downMs, netCount(e))
				}
			}
			sockets.Set(key, jsvalue.NewObject("drops", netCount(get(v, "drops")), "dead", netCount(get(v, "dead")),
				"recovered", netCount(get(v, "recovered")), "downMs", downMs))
		}
		agent.Log("info", "socket report", agent.F{K: "sockets", V: sockets}, agent.F{K: "mobile", V: mobileRe.MatchString(r.Header.Get("User-Agent"))},
			agent.F{K: "hidden", V: get(body, "hidden") == true}, agent.F{K: "online", V: get(body, "online") != false})
		return empty(http.StatusNoContent, nil)
	}
}

// --- sign-in: the cluster signs the sessions; these pages are not served any more --------------------------------------------

type signIn struct {
	mu       sync.Mutex
	failures int
	first    time.Time
	initMode bool
	initHash string
	setup    sync.Mutex
}

func authRoutes(d deps, store *settings.Store, open func(settings.Handler) func(*http.Request) (int, any, http.Header)) []gate.JSONRoute {
	s := &signIn{}
	initPW := os.Getenv("INIT_PASSWORD")
	if len(utf16.Encode([]rune(initPW))) < 4 {
		initPW = ""
	}
	cfg, _ := store.ReadConfig().(*jsvalue.Object)
	pw, _ := cfg.Get("authPassword")
	secret, _ := cfg.Get("authSecret")
	if !settings.IsHashedPassword(pw) || !jsvalue.Truthy(secret) {
		// Not set up yet. Without an INIT_PASSWORD a runtime that others can reach makes one, so the first visitor cannot
		// choose the password (init_password.go).
		generated := initPW == "" && wantsGeneratedInitPassword(d.Upstream)
		if generated {
			initPW = newInitPassword()
		}
		if initPW != "" {
			s.initMode = true
			s.initHash = settings.HashPassword(initPW)
			if generated {
				announceInitPassword(initPW)
			}
		}
	}
	route := func(p string, h settings.Handler) gate.JSONRoute {
		return gate.JSONRoute{Slice: settings.Slice, Match: func(r *http.Request) bool { return pathIs(r, p) }, Compute: open(h)}
	}
	needsSetup := func() bool { return !settings.IsHashedPassword(get(store.ReadConfig(), "authPassword")) }
	hostLocked := func() bool { return jscompat.Trim(accessHost()) != "" }
	return []gate.JSONRoute{
		route("/api/auth/login", func(r *http.Request, body any) (int, any, http.Header) {
			if r.Method != http.MethodPost {
				return stateAnswer(r, http.StatusMethodNotAllowed, errBody("Method not allowed"), http.Header{"Allow": {"POST"}})
			}
			if sameorigin.CrossSite(r) {
				return stateAnswer(r, http.StatusForbidden, errBody("This request comes from a page of another site."), nil)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			const window = 15 * time.Minute
			if s.failures > 0 && time.Since(s.first) > window {
				s.failures = 0
			}
			if s.failures >= 16 {
				return stateAnswer(r, http.StatusTooManyRequests, errBody("Too many login attempts. Please try again later."), nil)
			}
			if body == nil {
				body = jsvalue.NewObject()
			}
			password := get(body, "password")
			stored := os.Getenv("AUTH_PASSWORD")
			if pw, _ := get(store.ReadConfig(), "authPassword").(string); settings.IsHashedPassword(pw) {
				stored = pw
			} else if s.initMode {
				stored = s.initHash
			}
			ok := false
			if jsvalue.Truthy(password) && stored != "" {
				p, isStr := password.(string)
				if !isStr && settings.IsHashedPassword(stored) {
					return http.StatusInternalServerError, handlerFailed, nil // scrypt of a non-string threw
				}
				ok = isStr && settings.VerifyPassword(p, stored)
			}
			if !ok {
				if s.failures == 0 || time.Since(s.first) > window {
					s.failures, s.first = 1, time.Now()
				} else {
					s.failures++
				}
				return stateAnswer(r, http.StatusUnauthorized, errBody("Invalid password."), nil)
			}
			s.failures = 0
			cookie := d.Cookie + "=" + d.SignSession() + "; HttpOnly; SameSite=Lax; Path=/; Max-Age=" + strconv.Itoa(int(sessionMaxAge/time.Second))
			if r.Header.Get("X-Forwarded-Proto") == "https" {
				cookie += "; Secure"
			}
			return stateAnswer(r, 200, jsvalue.NewObject("ok", true), http.Header{"Set-Cookie": {cookie}})
		}),
		route("/api/auth/logout", func(r *http.Request, _ any) (int, any, http.Header) {
			return stateAnswer(r, 200, jsvalue.NewObject("ok", true), http.Header{"Set-Cookie": {d.Cookie + "=; HttpOnly; SameSite=Lax; Path=/; Max-Age=0"}})
		}),
		route("/api/auth/setup", func(r *http.Request, body any) (int, any, http.Header) {
			switch r.Method {
			case http.MethodGet:
				setup := needsSetup()
				return stateAnswer(r, 200, jsvalue.NewObject("needsSetup", setup, "requiresAuth", setup && s.initMode && !d.SessionOK(r),
					"hostEnvLocked", hostLocked()), nil)
			case http.MethodPost:
				s.setup.Lock()
				guarded := s.initMode
				s.setup.Unlock()
				if why := setupRefusal(r, guarded); why != "" {
					return stateAnswer(r, http.StatusForbidden, errBody(why), nil)
				}
				if body == nil {
					body = jsvalue.NewObject()
				}
				pw, isStr := get(body, "authPassword").(string)
				if !isStr || pw == "" {
					return stateAnswer(r, 400, errBody("Password is required."), nil)
				}
				access := get(body, "networkAccess")
				valid := access == "localhost" || access == "tailscale" || access == "all"
				s.setup.Lock()
				defer s.setup.Unlock()
				if !needsSetup() {
					return stateAnswer(r, 400, errBody("Setup already completed."), nil)
				}
				if s.initMode && !d.SessionOK(r) {
					return stateAnswer(r, 401, errBody("Authentication required."), nil)
				}
				hashed := store.HashPassword(pw)
				or := func(k string, fallback any) any {
					if v := get(body, k); jsvalue.Truthy(v) {
						return v
					}
					return fallback
				}
				skip := get(body, "dangerouslySkipPermissions")
				if o, ok := body.(*jsvalue.Object); !ok || !o.Has("dangerouslySkipPermissions") || skip == nil {
					skip = false
				}
				theme, hasTheme := any(jsvalue.Undefined), false
				if o, ok := body.(*jsvalue.Object); ok {
					theme, hasTheme = o.Get("terminalTheme")
				}
				if !hasTheme {
					theme = jsvalue.Undefined
				}
				// The pair's secret is replaced in the file as before; this process keeps the one it started with.
				updates := jsvalue.NewObject("authPassword", hashed, "authSecret", store.Secret(), "locale", or("locale", "en"),
					"appTheme", or("appTheme", "dark"))
				err := store.ChangeConfig(func(data *jsvalue.Object) {
					data.Assign(updates)
					data.Set("terminalTheme", theme)
					data.Set("dangerouslySkipPermissions", skip)
					if valid {
						data.Set("networkAccess", access)
					}
				})
				if err != nil {
					return http.StatusInternalServerError, handlerFailed, nil
				}
				s.initMode = false
				return stateAnswer(r, 200, jsvalue.NewObject("ok", true), nil)
			}
			return stateAnswer(r, http.StatusMethodNotAllowed, errBody("Method not allowed"), http.Header{"Allow": {"GET, POST"}})
		}),
	}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// builtInAPIGuide is what /api/cli/api-guide answers when the deployment names no guide file.
//
//go:embed api-guide.md
var builtInAPIGuide string
