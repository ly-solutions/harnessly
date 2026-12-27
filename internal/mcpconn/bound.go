package mcpconn

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// BoundRemote speaks MCP for an externally managed account. It has no local registration or stored credentials.
// Each operation asks the holder's credential source anew; an unrelated local sign-in is never consulted.
type BoundRemote struct {
	service *Service
	server  Server
	address string
	order   [2]Transport
	key     func(context.Context) (*HeaderInput, error)
}

func (s *Service) BindRemote(id, name, address string, key func(context.Context) (*HeaderInput, error)) (*BoundRemote, error) {
	address, u, err := canonical(address)
	if err != nil {
		return nil, err
	}
	order := [2]Transport{HTTP, SSE}
	if strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/sse") {
		order = [2]Transport{SSE, HTTP}
	}
	return &BoundRemote{service: s, server: Server{ID: id, Name: name, Enabled: true, Transport: order[0]}, address: address, order: order, key: key}, nil
}

func (b *BoundRemote) List() ([]Server, error) { return []Server{b.server}, nil }

func (b *BoundRemote) ToolSpecs(ctx context.Context, id string) ([]ToolSpec, error) {
	raw, err := b.run(ctx, id, false, func(ctx context.Context, c caller) (json.RawMessage, error) {
		tools, err := readToolSpecs(ctx, c)
		if err != nil {
			return nil, err
		}
		return json.Marshal(tools)
	})
	if err != nil {
		return nil, err
	}
	var tools []ToolSpec
	if err := json.Unmarshal(raw, &tools); err != nil {
		return nil, err
	}
	return tools, nil
}

func (b *BoundRemote) CallTool(ctx context.Context, id, tool string, args json.RawMessage) (json.RawMessage, error) {
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	return b.run(ctx, id, true, func(ctx context.Context, c caller) (json.RawMessage, error) {
		return c.call(ctx, "tools/call", map[string]any{"name": tool, "arguments": args})
	})
}

type boundReadKey struct{}

type boundReadPin struct {
	remote *BoundRemote
	stamp  [sha256.Size]byte
}

func boundKeyStamp(key *HeaderInput) [sha256.Size]byte {
	raw, _ := json.Marshal(key)
	return sha256.Sum256(raw)
}

// PinRead keeps discovery and every page of a recipe on the same authorization. The key source also checks the
// binding's epoch and version. Check again before accepting the result in case access changed during the last call.
func (b *BoundRemote) PinRead(ctx context.Context, id string) (context.Context, func(context.Context) error, error) {
	if id != b.server.ID {
		return ctx, nil, ErrNotFound
	}
	key, err := b.key(ctx)
	if err != nil {
		return ctx, nil, ErrAccountChanged
	}
	pin := boundReadPin{remote: b, stamp: boundKeyStamp(key)}
	if old, ok := ctx.Value(boundReadKey{}).(boundReadPin); ok && old != pin {
		return ctx, nil, ErrAccountChanged
	}
	ctx = context.WithValue(ctx, boundReadKey{}, pin)
	return ctx, func(ctx context.Context) error {
		key, err := b.key(ctx)
		return pin.check(b, key, err)
	}, nil
}

func (p boundReadPin) check(b *BoundRemote, key *HeaderInput, err error) error {
	if err != nil || b != p.remote || boundKeyStamp(key) != p.stamp {
		return ErrAccountChanged
	}
	return nil
}

func (b *BoundRemote) run(ctx context.Context, id string, dispatchedTool bool, fn func(context.Context, caller) (json.RawMessage, error)) (json.RawMessage, error) {
	if id != b.server.ID {
		return nil, ErrNotFound
	}
	ctx, cancel := timeoutCtx(ctx)
	defer cancel()
	raw, err := b.runOnce(ctx, dispatchedTool, fn)
	if errors.Is(err, errSessionExpired) && ctx.Err() == nil {
		// Start at page one with fresh holder authorization. A dispatched
		// tool never returns this error: its outcome is unknown.
		return b.runOnce(ctx, dispatchedTool, fn)
	}
	return raw, err
}

func (b *BoundRemote) runOnce(ctx context.Context, dispatchedTool bool, fn func(context.Context, caller) (json.RawMessage, error)) (json.RawMessage, error) {
	key, err := b.key(ctx)
	if pin, ok := ctx.Value(boundReadKey{}).(boundReadPin); ok {
		err = pin.check(b, key, err)
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var header http.Header
	var keys []string
	if key != nil {
		name, value, err := headerOf(key.Name, key.Value)
		if err != nil {
			return nil, err
		}
		header = http.Header{name: {value}}
		keys = append(keys, value)
		if name == "Authorization" {
			if _, token, ok := strings.Cut(value, " "); ok {
				keys = append(keys, token)
			}
		}
	}
	client := *b.service.http.Client
	// A redirect may replay a POST and move it away from the pinned endpoint. Store the final endpoint at setup instead.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, t := range b.order {
		sess, e := open(ctx, &client, t, b.address, header)
		if e == nil {
			_, e = handshake(ctx, sess)
			if e == nil {
				defer sess.close()
				// After dispatch, any failure may mean the operation ran. Do not retry it on another session.
				raw, e := fn(ctx, remoteCaller{sess})
				if e != nil {
					if dispatchedTool && errors.Is(toolOutcome(e), ErrOutcomeUnknown) {
						return nil, ErrOutcomeUnknown
					}
					return nil, boundError(ctx, e)
				}
				raw = redactKeys(raw, keys...)
				if !json.Valid(raw) {
					return nil, errors.New("the managed MCP response is not valid JSON after removing credentials")
				}
				return raw, nil
			}
			sess.close()
		}
		err = e
		var status *statusError
		if !(errors.Is(err, errNotMCP) || errors.As(err, &status) && (status.Status == 404 || status.Status == 405 || status.Status == 406 || status.Status == 415)) {
			break
		}
	}
	return nil, boundError(ctx, err)
}

// Provider errors can contain credentials or private URLs. Keep known classes, not the provider's text.
func boundError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, class := range []error{ErrDenied, ErrBadRequest, errSessionExpired, ErrUnreachable, errNotMCP} {
		if errors.Is(err, class) {
			return class
		}
	}
	return errors.New("the managed MCP server did not accept the request")
}

func readToolSpecs(ctx context.Context, c caller) ([]ToolSpec, error) {
	var tools []ToolSpec
	seen := map[string]bool{}
	cursor := ""
	for range maxToolPages {
		var params any
		if cursor != "" {
			params = map[string]string{"cursor": cursor}
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var page struct {
			Tools      []ToolSpec `json:"tools"`
			NextCursor string     `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil || page.Tools == nil {
			return nil, notMCP("bad tools/list result")
		}
		for _, tool := range page.Tools {
			if strings.TrimSpace(tool.Name) == "" {
				return nil, notMCP("tool without a name")
			}
			tools = append(tools, tool)
			if len(tools) == maxTools {
				return tools, nil
			}
		}
		if page.NextCursor == "" {
			return tools, nil
		}
		if seen[page.NextCursor] {
			return nil, notMCP("repeated tools/list cursor")
		}
		seen[page.NextCursor] = true
		cursor = page.NextCursor
	}
	return nil, notMCP("too many tools/list pages")
}
