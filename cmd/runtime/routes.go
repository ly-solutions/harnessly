package main

import (
	"context"
	"net/http"
	"time"

	browsertools "github.com/ly-solutions/harnessly/internal/agentbrowser/tools"
	"github.com/ly-solutions/harnessly/internal/catalog"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/machine"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/tmux"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// deps is what a group of routes may use.
type deps struct {
	BrowserTools *browsertools.Service
	Home         string
	DataDir      string
	// ConfigFile is the runtime's config (the pair's secret, the remembered launch choices).
	ConfigFile string
	// Secret is the pair's secret, which signs page sessions and the tokens derived from it.
	Secret        []byte
	WorkspaceRoot string
	Tmux          *tmux.Tmux
	// TokenHeaders carry the runtime's cli-token, the current name first.
	TokenHeaders []string
	CLI          *gate.CLIToken
	// SessionOK: the request carries a page session.
	SessionOK func(*http.Request) bool
	// Claims are those of the request's session cookie when its token is signed with the pair's secret (any token,
	// audience or not); nil otherwise.
	Claims func(*http.Request) map[string]any
	// APIRefusal is the old runtime API's answer to a caller with neither a page session nor the cli-token; refused is
	// false for anyone else.
	APIRefusal func(*http.Request) (status int, body any, h http.Header, refused bool)
	// MachineAgent: the request is the machine agent's own (loopback, a session it signed with its name).
	MachineAgent func(*http.Request) bool
	// Cookie is the page session's cookie name; SignSession a new page session signed with the pair's secret.
	Cookie      string
	SignSession func() string
	// Tools is the machine's tool check (tmux, git, the agent CLIs), one cache for every route that shows it.
	Tools *preflight.Checker
	// Upstream is the previous runtime's inner address; Standalone: there is none (RUNTIME_GATE_UPSTREAM empty).
	Upstream   string
	Standalone bool
	// SliceOn says whether a slice is on now (all but the shadows on a standalone gate).
	SliceOn func(string) bool
	// RuntimePort is the port the previous runtime reported as its own.
	RuntimePort int
	// CoreRunning says whether the core (the layout store's keeper) runs in this process; FirstWorkspace makes a
	// machine's first workspace there.
	CoreRunning func() bool
	// Busy is how many chats have an agent at work now (0 while the core is not up).
	Busy func() int
	// Answered says a chat on this provider's own account got an answer since then (convo.Runtime.Answered).
	Answered       func(provider wire.Provider, since time.Time) bool
	FirstWorkspace func() error
	// MachineKit hands the v2's Machine tool what the machine slice looks at the machine with (nil in a test that has none).
	MachineKit *machineKitRef
	// UsageRefresh is how often the usage collector passes over the transcripts in the background, so the facts file
	// the machine's agent reads stays current (RUNTIME_USAGE_REFRESH, 2m; 0 or off: only when the report is asked for).
	UsageRefresh time.Duration

	// ChatWork is the live chats' work registry and their list (nil while the core is not up; chat_work.go).
	ChatWork func() chatWork
	// MediaChat returns the folder of a live conversation and whether its sender attached the named upload.
	MediaChat func(ctx context.Context, chat, upload string) (cwd string, attached bool)
	// ReadChat is a live conversation's last turns as text, for the voice assistant to answer from.
	ReadChat func(ctx context.Context, chat string) (string, error)
	// GPTModelsChanged rewrites the running GPT proxy after Codex refreshes its model manifest.
	GPTModelsChanged func()
	ClaudeLive       *catalog.ClaudeCatalog
	// RefreshMachine pushes fresh agent/tool availability to the hub after a runtime install.
	RefreshMachine func()
}

// platformAPI is the prefix of the routes the platform's own pages call (peers, commands, file previews…); the
// deployment names it, as its pages do.
var platformAPI = env("RUNTIME_PLATFORM_API", "/api/platform")

// routeGroups are the JSON routes of the slices; each file adds its group in init.
var routeGroups []func(deps) []gate.JSONRoute

// bodyRouteGroups are the slices' read-only routes that answer more than JSON (files, pictures); added the same way.
var bodyRouteGroups []func(deps) []gate.BodyRoute

func init() { routeGroups = append(routeGroups, machineRoutes) }

// machineRoutes: read-only answers about this machine and a tab's working folder (slice fsread).
func machineRoutes(d deps) []gate.JSONRoute {
	return []gate.JSONRoute{
		{
			Slice: "fsread",
			Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/peers") },
			Compute: func(r *http.Request) (int, any, http.Header) {
				if status, v, h, refused := d.APIRefusal(r); refused {
					return status, v, h
				}
				if !d.SessionOK(r) { // a cli-token alone is not a person
					return http.StatusForbidden, nil, nil
				}
				return 200, map[string]any{"peers": machine.Peers(d.Home)}, http.Header{"Cache-Control": {"no-store"}}
			},
		},
		{
			Slice: "fsread",
			Match: func(r *http.Request) bool { return pathIs(r, "/api/layout/cwd") },
			Compute: func(r *http.Request) (int, any, http.Header) {
				if status, v, h, refused := d.APIRefusal(r); refused {
					return status, v, h
				}
				if r.Method != http.MethodGet {
					return 405, map[string]string{"error": "Method not allowed"}, http.Header{"Allow": {"GET"}}
				}
				s := r.URL.Query().Get("session")
				if s == "" {
					return 400, map[string]string{"error": "session parameter required"}, nil
				}
				if !d.Tmux.HasSession(s) {
					return 404, map[string]string{"error": "Session not found"}, nil
				}
				cwd, last := machine.SessionCwd(d.Tmux, s)
				if cwd == "" {
					return 500, map[string]string{"error": "Failed to get CWD"}, nil
				}
				return 200, map[string]any{"cwd": cwd, "lastCommand": last}, nil
			},
		},
	}
}
