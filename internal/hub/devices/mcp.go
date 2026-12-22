package devices

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type mcpToolsList struct {
	Tools []struct {
		Name string `json:"name"`
	} `json:"tools"`
	NextCursor string `json:"nextCursor"`
	Meta       struct {
		Executor bool     `json:"harnessly/executorAvailable"`
		Prompts  []string `json:"harnessly/permissionPrompts"`
	} `json:"_meta"`
}

func mcpRequest(ctx context.Context, l *link.Link, method string, params any) (hubproto.DeviceMCPMessage, error) {
	request := hubproto.DeviceMCPMessage{JSONRPC: "2.0", ID: store.NewID(), Method: method, Params: params}
	var reply hubproto.DeviceMCPMessage
	err := l.CallInto(ctx, hubproto.OpDeviceMCP, hubproto.DeviceMCP{Message: request}, &reply)
	if err != nil {
		return reply, err
	}
	if reply.JSONRPC != "2.0" || request.ID != reply.ID || reply.Method != "" ||
		(reply.Error == nil) == (len(reply.Result) == 0) {
		return reply, errors.New("invalid MCP reply from device")
	}
	return reply, nil
}

func (s *Service) initializeMCP(l *link.Link, dev store.Device) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := mcpRequest(ctx, l, "initialize", map[string]any{
		"protocolVersion": hubproto.DeviceMCPVersion,
		"clientInfo":      map[string]string{"name": "harnessly-hub", "version": "1"},
		"capabilities":    map[string]any{},
	})
	if err != nil || reply.Error != nil {
		return
	}
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools *struct {
				ListChanged bool `json:"listChanged"`
			} `json:"tools"`
		} `json:"capabilities"`
	}
	if json.Unmarshal(reply.Result, &result) != nil || !hubproto.SupportsDeviceMCPVersion(result.ProtocolVersion) ||
		result.Capabilities.Tools == nil || !result.Capabilities.Tools.ListChanged {
		return
	}
	notif := hubproto.DeviceMCPMessage{JSONRPC: "2.0", Method: "notifications/initialized"}
	if err := l.CallInto(ctx, hubproto.OpDeviceMCP, hubproto.DeviceMCP{Message: notif}, nil); err != nil {
		return
	}
	s.refreshMCPTools(l, dev)
}

func (s *Service) refreshMCPTools(l *link.Link, dev store.Device) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := mcpRequest(ctx, l, "tools/list", nil)
	if err != nil || reply.Error != nil {
		return
	}
	var list mcpToolsList
	if json.Unmarshal(reply.Result, &list) != nil || list.Tools == nil || list.NextCursor != "" {
		return
	}
	tools := []string{}
	for _, tool := range list.Tools {
		if hubproto.DeviceMCPGrant(tool.Name) != "" && !slices.Contains(tools, tool.Name) {
			tools = append(tools, tool.Name)
		}
	}
	if list.Meta.Executor {
		tools = append(tools, hubproto.DeviceExecTransport)
	}
	for _, kind := range list.Meta.Prompts {
		grant := map[string]string{"files": hubproto.GrantFiles, "browser": hubproto.GrantBrowser, "computerUse": hubproto.GrantScreen}[kind]
		if grant != "" && !slices.Contains(tools, "ask:"+grant) {
			tools = append(tools, "ask:"+grant)
		}
	}
	slices.Sort(tools)
	if s.d.Reg.Get(dev.ID) == l {
		if err := s.d.DB.S().UpdateDeviceMCPTools(ctx, dev.ID, jsonOf(tools)); err != nil {
			s.d.Log.Warn("device MCP tools not saved", "device", dev.ID, "err", err)
		}
	}
}

func advertisedMCPTools(dev store.Device) []string {
	var tools []string
	_ = json.Unmarshal([]byte(dev.MCPTools), &tools)
	return tools
}

func allowedMCPTool(g hubproto.DeviceGrants, name string) bool {
	switch hubproto.DeviceMCPGrant(name) {
	case hubproto.GrantScreen:
		// Observing the apps of the computer (Harnessly Desktop's executor): the screen right.
		return g.Screen
	case hubproto.GrantInput:
		// Acting in them: input, and the screen the action is checked against.
		return g.Screen && g.Input
	case "":
		return false
	default:
		return g.Has(hubproto.DeviceMCPGrant(name))
	}
}

func canAskPermission(dev store.Device, grant string) bool {
	if !slices.Contains(advertisedMCPTools(dev), "ask:"+grant) {
		return false
	}
	var revoked []string
	_ = json.Unmarshal([]byte(dev.RevokedGrants), &revoked)
	return !slices.Contains(revoked, grant) && (grant != hubproto.GrantInput || !slices.Contains(revoked, hubproto.GrantScreen))
}

func effectiveTools(dev store.Device, g hubproto.DeviceGrants) []string {
	if dev.MCPTools == "" {
		return g.Tools()
	}
	tools := []string{}
	for _, name := range advertisedMCPTools(dev) {
		if grant := hubproto.DeviceMCPGrant(name); grant != "" && (allowedMCPTool(g, name) || canAskPermission(dev, grant)) {
			tools = append(tools, name)
		}
	}
	return tools
}

func validDeviceCallKey(key string, deadlineMS int64) bool {
	prefix := strconv.FormatInt(deadlineMS, 10) + ":"
	return strings.HasPrefix(key, prefix) && len(key) > len(prefix) && len(key) <= 128
}

func (s *Service) callMCP(w http.ResponseWriter, r *http.Request, d store.Device, l *link.Link, in hubproto.DevicesCall, machineID string) error {
	if !slices.Contains(advertisedMCPTools(d), in.Tool) {
		return httpx.New(http.StatusServiceUnavailable, hubproto.DeviceUIUnavailable, "The device has not exposed this tool")
	}
	now := s.d.Now()
	deadline := time.UnixMilli(in.DeadlineUnixMS)
	if !validDeviceCallKey(in.IdempotencyKey, in.DeadlineUnixMS) ||
		len(in.Conversation) > 128 || (hubproto.DeviceMCPGrant(in.Tool) != hubproto.GrantFiles && in.Conversation == "") ||
		deadline.After(now.Add(callTimeout)) {
		return httpx.New(http.StatusBadRequest, hubproto.DeviceInvalidRequest, "A bounded deadline, call key and browser conversation are required")
	}
	if !deadline.After(now) {
		return httpx.New(http.StatusRequestTimeout, hubproto.DeviceUIUnavailable, "Tool deadline expired before dispatch")
	}
	args := bytes.TrimSpace(in.Params)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if args[0] != '{' {
		return httpx.New(http.StatusBadRequest, hubproto.DeviceInvalidRequest, "Tool arguments must be an object")
	}
	approval := ""
	if hubproto.AnyOSDeviceTool(in.Tool) {
		args, approval = hubproto.ComputerApprovalID(args)
		if approval != "" && !permissionID.MatchString(approval) {
			return httpx.New(http.StatusBadRequest, hubproto.DeviceInvalidRequest, "approval_id is the requestId of needs_permission")
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), deadline.Sub(now))
	defer cancel()
	reply, err := mcpRequest(ctx, l, "tools/call", hubproto.DeviceMCPCall{
		Name: in.Tool, Arguments: args,
		Meta: hubproto.DeviceMCPMeta{DeadlineUnixMS: in.DeadlineUnixMS, IdempotencyKey: in.IdempotencyKey, Conversation: in.Conversation, MachineID: machineID, ApprovalID: approval},
	})
	if err != nil {
		return httpx.New(http.StatusBadGateway, hubproto.DeviceOutcomeUnknown, "The device may have received this call. Check its state before issuing further input.")
	}
	if reply.Error != nil {
		refusal := deviceMCPError(reply.Error)
		if refusal.Code == hubproto.DeviceNeedsPermission && reply.Error.Data != nil {
			if pending := reply.Error.Data.PermissionRequest; pending != nil &&
				permissionID.MatchString(pending.RequestID) && pending.Tool == in.Tool &&
				pending.Agent.MachineID == machineID && pending.Agent.ConversationID == in.Conversation {
				pending.DeviceID = d.ID
				return refusal.With("permissionRequest", pending)
			}
		}
		return refusal
	}
	if raw := bytes.TrimSpace(reply.Result); len(raw) == 0 || raw[0] != '{' {
		return httpx.New(http.StatusBadGateway, hubproto.DeviceOutcomeUnknown, "Invalid tool result from the device")
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, hubproto.DevicesCallAnswer{Device: d.ID, Tool: in.Tool, Result: reply.Result})
	return nil
}

func deviceMCPError(refusal *hubproto.DeviceMCPError) *httpx.Error {
	code := hubproto.DeviceOutcomeUnknown
	if refusal.Data != nil {
		code = refusal.Data.Code
	}
	status := http.StatusBadGateway
	switch code {
	case hubproto.DeviceNeedsPermission, hubproto.DeviceProtected:
		status = http.StatusForbidden
	case hubproto.DeviceUIUnavailable, hubproto.DeviceBackgroundUnavailable:
		status = http.StatusServiceUnavailable
	case hubproto.DeviceStaleDocument, hubproto.DeviceTargetClosed, hubproto.DeviceStaleTarget,
		hubproto.DeviceIdempotencyConflict, hubproto.DeviceLeaseHeld, hubproto.DeviceHumanActive:
		status = http.StatusConflict
	case hubproto.DeviceInvalidRequest:
		status = http.StatusBadRequest
	case hubproto.DeviceOutcomeUnknown:
	default:
		code = hubproto.DeviceOutcomeUnknown
	}
	return httpx.New(status, code, refusal.Message)
}

func (s *Service) callExecutor(w http.ResponseWriter, r *http.Request, d store.Device, l *link.Link, in hubproto.DevicesCall) error {
	if !slices.Contains(advertisedMCPTools(d), hubproto.DeviceExecTransport) {
		return httpx.New(http.StatusForbidden, hubproto.DeviceNeedsPermission, "This workspace has not enabled Mac CLI tools")
	}
	if s.d.Limiter != nil {
		if allowed, _ := s.d.Limiter.Allow("desktop-stream:"+d.ID, 1800, time.Minute); !allowed {
			return httpx.RateLimited(60)
		}
	}
	var req hubproto.DeviceExecRequest
	if json.Unmarshal(in.Params, &req) != nil || len(req.Conversation) == 0 || len(req.Conversation) > 128 ||
		len(req.Session) > 128 || len(req.Message) >= maxBody-1024 || len(req.Segment) > 44<<10 ||
		!slices.Contains([]string{"open", "read", "write", "write_segment", "close"}, req.Action) {
		return httpx.New(http.StatusBadRequest, hubproto.DeviceInvalidRequest, "Invalid executor request")
	}
	if req.Action == "open" && s.d.Limiter != nil {
		if allowed, _ := s.d.Limiter.Allow("desktop-exec:"+d.ID, 10, time.Minute); !allowed {
			return httpx.RateLimited(60)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	reply, err := mcpRequest(ctx, l, hubproto.DeviceExecMethod, req)
	if err != nil {
		return httpx.New(http.StatusBadGateway, hubproto.DeviceOutcomeUnknown, "The Mac executor connection was interrupted")
	}
	if reply.Error != nil {
		return deviceMCPError(reply.Error)
	}
	httpx.WriteJSON(w, http.StatusOK, hubproto.DevicesCallAnswer{Device: d.ID, Tool: in.Tool, Result: reply.Result})
	return nil
}
