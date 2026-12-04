package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The loopback routes of the person's devices (docs/hub/devices.md): the runtime posts a DevicesList or a
// DevicesCall with the local token, the agent signs it with the machine's key and hands it to the hub, which reaches
// the desktop shell of the machine's owner over the shell's own link, with the app's window closed or open.
const (
	DevicesListRoute = "/devices/list"
	DevicesCallRoute = "/devices/call"
)

// devicesTimeout covers the hub's own wait for the shell (a minute) and the way there and back.
const devicesTimeout = 75 * time.Second

func (a *Agent) devicesRoute(w http.ResponseWriter, r *http.Request) {
	if !tokenMatches(r.Header.Get(a.cfg.LocalTokenHeader), a.localToken) {
		reply(w, http.StatusForbidden, map[string]string{"error": "no local agent token (agent.json in the data directory)"})
		return
	}
	path, op := hubproto.DevicesListPath, "list"
	var body any
	if r.URL.Path == DevicesCallRoute {
		var in hubproto.DevicesCall
		if json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in) != nil || in.Tool == "" {
			reply(w, http.StatusBadRequest, map[string]string{"error": "bad json: a call names its tool"})
			return
		}
		path, op, body = hubproto.DevicesCallPath, in.Tool, in
	} else {
		var in hubproto.DevicesList
		_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in)
		body = in
	}
	if !a.hub.routinesServed() {
		reply(w, http.StatusServiceUnavailable, map[string]string{"error": "this machine is not connected to a hub"})
		return
	}
	status, data, err := a.hub.signedPost(r.Context(), devicesTimeout, hubproto.SignDevices, path, body)
	if err != nil {
		if hubproto.DeviceMCPGrant(op) != "" || op == hubproto.DeviceExecTransport {
			reply(w, http.StatusBadGateway, map[string]string{
				"error": hubproto.DeviceOutcomeUnknown, "message": "The hub reply was lost. Check the device state before sending input.",
			})
			return
		}
		reply(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	var said struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(data, &said)
	if status == http.StatusNotFound && (said.Error == "" || said.Error == "not_found") {
		// A hub without devices, or devices not turned on for the machine's owner, answers a plain 404.
		reply(w, http.StatusNotImplemented, map[string]string{"error": "devices_off",
			"message": "the hub does not reach the owner's devices: the desktop app is not paired, or devices are not on for them"})
		return
	}
	a.hub.audit.Record("devices."+op, status == http.StatusOK, map[string]any{"status": status})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
