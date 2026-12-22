package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

var errWatchRead = errors.New("watch filter: connection read denied")

// WatchBroker binds a filter to the owner's approved connection IDs.
func (s *Service) WatchBroker(owner, watchID string, allowed []string) scriptbox.FilterBroker {
	allowed = slices.Clone(allowed)
	return func(ctx context.Context, req scriptbox.FilterRequest) (out json.RawMessage, err error) {
		start := s.now()
		defer func() {
			s.log.InfoContext(ctx, "dot watch connection read", "watch", watchID, "user", owner,
				"operation", req.Operation, "connection", req.Connection, "ok", err == nil, "duration", s.now().Sub(start))
		}()
		if !slices.Contains(allowed, req.Connection) {
			return nil, errWatchRead
		}
		c, err := s.Connection(ctx, req.Connection)
		if err != nil || c.Owner != owner || c.Scope != ScopeUser || !c.Managed || c.Version <= 0 {
			return nil, errWatchRead
		}
		tools, err := s.Tools(ctx, c.ID)
		if err != nil {
			return nil, errWatchRead
		}
		tool, args, err := watchTool(c.Kind, tools, req)
		if err != nil {
			return nil, err
		}
		callPrefix := "watch_"
		if watchID == "dot-case" {
			callPrefix = "case_"
		}
		res, stream, err := s.CallStreaming(context.WithValue(ctx, scoutCallKey{}, true), Caller{User: owner}, hubproto.ConnCall{
			CallID: callPrefix + store.RandomBase32(12), Connection: c.ID, Version: c.Version, Tool: tool, Args: args,
		})
		if stream != nil {
			_ = stream.Close()
			return nil, errors.New("watch filter: connection response exceeds limit")
		}
		if cause := watchOutage(res, err); cause != nil {
			return nil, fmt.Errorf("watch filter: %w", cause)
		}
		if err != nil || res.Outcome != hubproto.CallOK {
			return nil, errors.New("watch filter: connection did not return a result")
		}
		var status struct {
			IsError bool `json:"isError"`
		}
		if json.Unmarshal(res.Result, &status) != nil || status.IsError {
			return nil, errors.New("watch filter: connection returned an error")
		}
		return res.Result, nil
	}
}

// watchOutage tells a holder that does not answer now from a call that failed: a read waits for the first and is tried
// again. nil: the call was answered, or refused for what it is.
func watchOutage(res hubproto.ConnCallResult, err error) error {
	var he *httpx.Error
	switch {
	case err == nil && res.Outcome == hubproto.CallNotHolder:
		return watchspec.ErrNoAnswer // the binding is on its way to the machine
	case !errors.As(err, &he):
		return nil
	}
	switch he.Code {
	case hubproto.ConnOffline, hubproto.ConnMoving, hubproto.ConnNoHolder:
		return watchspec.ErrOffline
	case hubproto.ConnUnknown:
		return watchspec.ErrNoAnswer
	}
	return nil
}

func watchTool(kind string, tools []hubproto.ConnTool, req scriptbox.FilterRequest) (string, json.RawMessage, error) {
	if req.Operation == "api" {
		var path string
		if kind != "api" || req.Target != http.MethodGet || json.Unmarshal(req.Args, &path) != nil ||
			!strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || len(path) > 2048 {
			return "", nil, errWatchRead
		}
		u, err := url.ParseRequestURI(path)
		if err != nil || u.Host != "" || u.IsAbs() || u.Fragment != "" || u.RawPath != "" || strings.Contains(u.Path, "..") {
			return "", nil, errWatchRead
		}
		// Only the documented GET operations exported by the holder are dispatchable.
		for _, t := range tools {
			if t.Description != "GET "+u.Path || !strings.HasPrefix(t.Name, "list_api_") || !watchReadTool(t) {
				continue
			}
			query := map[string]string{}
			for key, values := range u.Query() {
				if len(values) != 1 {
					return "", nil, errWatchRead
				}
				query[key] = values[0]
			}
			args, err := json.Marshal(query)
			return t.Name, args, err
		}
		return "", nil, errWatchRead
	}
	if req.Operation != "call" || kind == "api" {
		return "", nil, errWatchRead
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(req.Args, &args) != nil || args == nil {
		return "", nil, errWatchRead
	}
	for _, t := range tools {
		if t.Name == req.Target && watchReadTool(t) {
			return t.Name, req.Args, nil
		}
	}
	return "", nil, errWatchRead
}

// AutomationReadTool is the catalog predicate used at both planning and dispatch.
func AutomationReadTool(t hubproto.ConnTool) bool { return watchReadTool(t) }

func watchReadTool(t hubproto.ConnTool) bool {
	spec := mcpconn.ToolSpec{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema}
	if json.Unmarshal(t.Annotations, &spec.Annotations) != nil {
		return false
	}
	return mcpconn.ReadOnlyTool(spec)
}
