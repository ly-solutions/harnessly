package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The person's devices — the desktop app paired with the hub, reached with its window closed (HRN-1900,
// docs/hub/devices.md). The runtime only carries the calls of the page and of the `harnessly device` command (the CLI
// token): the machine's agent signs them and the hub reaches the device of the machine's owner.
//
//	GET  <p>/devices        the owner's devices: online, rights, tools
//	POST <p>/devices/call   call a tool of one {device, tool, params}

// devicesCallTimeout: the hub waits for the shell up to a minute.
const devicesCallTimeout = 80 * time.Second

func devicesPath(r *http.Request) (string, bool) {
	p := strings.TrimPrefix(r.URL.Path, "/agents")
	for _, base := range []string{platformAPI + "/devices", "/api/cli/devices"} {
		switch {
		case p == base && r.Method == http.MethodGet:
			return agent.DevicesListRoute, true
		case p == base+"/call" && r.Method == http.MethodPost:
			return agent.DevicesCallRoute, true
		}
	}
	return "", false
}

func devicesRoutes(d deps) []gate.Route {
	return []gate.Route{{
		Match: func(r *http.Request) bool { _, ok := devicesPath(r); return ok },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !(d.SessionOK != nil && d.SessionOK(r)) && !(d.CLI != nil && d.CLI.OK(r)) {
				peerJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
				return
			}
			route, _ := devicesPath(r)
			var body any = hubproto.DevicesList{}
			if route == agent.DevicesCallRoute {
				var call hubproto.DevicesCall
				raw, err := io.ReadAll(io.LimitReader(r.Body, 200<<10))
				if err != nil || json.Unmarshal(raw, &call) != nil || call.Tool == "" {
					peerJSON(w, http.StatusBadRequest, map[string]string{"error": "Вызов — JSON {device, tool, params}"})
					return
				}
				if hubproto.DeviceMCPGrant(call.Tool) != "" || call.Tool == hubproto.DeviceExecTransport || call.Tool == hubproto.DeviceSleepMove {
					peerJSON(w, http.StatusBadRequest, map[string]string{"error": "Use the conversation's desktop MCP tools with a device ID"})
					return
				}
				body = call
			}
			status, raw, err := agent.CallLocal(nil, d.DataDir, os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), route, body, devicesCallTimeout)
			if err != nil {
				peerJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Устройства достаются через хаб, а эта машина не подключена к нему: " + err.Error()})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(status)
			_, _ = w.Write(raw)
		}),
	}}
}
