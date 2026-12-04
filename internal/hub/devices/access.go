package devices

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

var permissionID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (s *Service) permissions(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if p.Token != nil {
		return httpx.ErrForbidden
	}
	dev, err := s.own(r, p)
	if err != nil {
		return err
	}
	l := s.d.Reg.Get(dev.ID)
	if l == nil {
		return httpx.New(http.StatusServiceUnavailable, hubproto.DeviceUIUnavailable, "Устройство не на связи")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	reply, err := mcpRequest(ctx, l, "harnessly/access/list", nil)
	if err != nil {
		return httpx.New(http.StatusServiceUnavailable, hubproto.DeviceUIUnavailable, "Устройство не ответило")
	}
	if reply.Error != nil {
		return httpx.ErrNotFound
	}
	var out struct {
		Requests []hubproto.DevicePermissionRequest `json:"requests"`
	}
	if json.Unmarshal(reply.Result, &out) != nil || len(out.Requests) > 96 {
		return httpx.New(http.StatusServiceUnavailable, hubproto.DeviceUIUnavailable, "Устройство вернуло неверный список")
	}
	if out.Requests == nil {
		out.Requests = []hubproto.DevicePermissionRequest{}
	}
	for i := range out.Requests {
		out.Requests[i].DeviceID = dev.ID
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) decidePermission(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if p.Token != nil {
		return httpx.ErrForbidden
	}
	dev, err := s.own(r, p)
	if err != nil {
		return err
	}
	requestID := r.PathValue("requestId")
	if !permissionID.MatchString(requestID) {
		return httpx.ErrNotFound
	}
	var in struct {
		Decision string `json:"decision"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil || (in.Decision != "allow" && in.Decision != "deny") {
		return httpx.Invalid("decision", "Укажите allow или deny")
	}
	l := s.d.Reg.Get(dev.ID)
	if l == nil {
		return httpx.New(http.StatusServiceUnavailable, hubproto.DeviceUIUnavailable, "Устройство не на связи")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	reply, err := mcpRequest(ctx, l, "harnessly/access/decide", map[string]string{
		"requestId": requestID, "decision": in.Decision,
	})
	if err != nil {
		return httpx.New(http.StatusServiceUnavailable, hubproto.DeviceUIUnavailable, "Устройство не ответило")
	}
	if reply.Error != nil {
		if reply.Error.Data != nil && reply.Error.Data.Code == hubproto.DeviceTargetClosed {
			return httpx.ErrNotFound
		}
		return deviceMCPError(reply.Error)
	}
	var out struct {
		State string `json:"state"`
	}
	if json.Unmarshal(reply.Result, &out) != nil || (out.State != "allowed" && out.State != "denied") {
		return httpx.New(http.StatusServiceUnavailable, hubproto.DeviceUIUnavailable, "Устройство вернуло неверный ответ")
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
