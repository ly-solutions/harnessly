package mcpconn

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
)

// ErrAccountChanged asks the caller to review the operation again rather than use a different sign-in.
var ErrAccountChanged = errors.New("the connection or its sign-in changed; check it and try again")

// AccountPin keeps a local confirmation on the configuration and authorization used for its preview.
// Pins are process-local and never put in the card or the saved recipe.
type AccountPin struct {
	service *Service
	id      string
	stamp   [sha256.Size]byte
}

type accountPinKey struct{}

func (p AccountPin) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, accountPinKey{}, p)
}

// PinAccount captures the effective authorization, refreshing an OAuth login if necessary before the preview.
func (s *Service) PinAccount(ctx context.Context, id string) (AccountPin, error) {
	p := AccountPin{service: s, id: id}
	srv, err := s.activeExact(id)
	if err != nil {
		return p, err
	}
	if srv.Owner != "" {
		return p, ErrNotFound
	}
	header, env, err := s.accountMaterial(ctx, srv, false)
	if err != nil {
		return p, err
	}
	p.stamp = accountStamp(srv, header, env)
	return p, nil
}

// Check also catches a change after a dry run or while waiting for the confirmation card.
func (p AccountPin) Check(ctx context.Context) error {
	fresh, err := p.service.PinAccount(ctx, p.id)
	if err != nil || fresh.stamp != p.stamp {
		return ErrAccountChanged
	}
	return nil
}

// WithPinnedAccount preserves a confirmation pin when present; otherwise it captures authorization for this read.
func (s *Service) WithPinnedAccount(ctx context.Context, id string) (context.Context, error) {
	if p, ok := ctx.Value(accountPinKey{}).(AccountPin); ok {
		if p.service != s || p.id != id {
			return ctx, ErrAccountChanged
		}
		return ctx, nil
	}
	p, err := s.PinAccount(ctx, id)
	if err != nil {
		return ctx, ErrAccountChanged
	}
	return p.Context(ctx), nil
}

// CheckPinnedAccount validates a pin once more before dispatch or storing a confirmed recipe.
func CheckPinnedAccount(ctx context.Context) error {
	if p, ok := ctx.Value(accountPinKey{}).(AccountPin); ok {
		return p.Check(ctx)
	}
	return nil
}

func (s *Service) accountMaterial(ctx context.Context, srv Server, force bool) (http.Header, map[string]string, error) {
	if srv.Transport == API && srv.Auth == AuthOAuth {
		header, err := s.authorize(ctx, srv, force)
		return header, nil, err
	}
	if srv.Transport == API || srv.Transport == Stdio {
		env, err := s.freshEnvOf(ctx, srv)
		return nil, env, err
	}
	header, err := s.authorize(ctx, srv, force)
	return header, nil, err
}

// Inline display data and transient discovery do not invalidate a pending approval.
func accountStamp(srv Server, header http.Header, env map[string]string) [sha256.Size]byte {
	v := struct {
		ID, URL, Owner, CatalogID, HeaderName string
		Transport                             Transport
		Auth                                  Auth
		Command                               []string
		FixedEnv, APIHeaders, APIQuery, Env   map[string]string
		Header                                http.Header
	}{srv.ID, srv.URL, srv.Owner, srv.CatalogID, srv.HeaderName, srv.Transport, srv.Auth,
		srv.Command, srv.FixedEnv, srv.APIHeaders, srv.APIQuery, env, header}
	b, _ := json.Marshal(v) // only strings, string slices and maps
	return sha256.Sum256(b)
}

// checkAccountMaterial compares what this dispatch will actually use, not a second read of the safe.
func (s *Service) checkAccountMaterial(ctx context.Context, srv Server, header http.Header, env map[string]string) error {
	p, ok := ctx.Value(accountPinKey{}).(AccountPin)
	if ok && (p.service != s || p.id != srv.ID || p.stamp != accountStamp(srv, header, env)) {
		return ErrAccountChanged
	}
	return nil
}
