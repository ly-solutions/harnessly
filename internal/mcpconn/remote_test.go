package mcpconn

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type managedTestHub struct {
	rows       []hubproto.RemoteConn
	calls      []string
	err        error
	catalogErr error
}

func (m *managedTestHub) Catalog(context.Context) ([]hubproto.RemoteConn, error) {
	return m.rows, m.catalogErr
}
func (m *managedTestHub) Call(_ context.Context, account hubproto.RemoteConn, _ string, _ json.RawMessage) (json.RawMessage, error) {
	m.calls = append(m.calls, account.ID)
	return json.RawMessage(`{"content":[{"type":"text","text":"selected account"}]}`), m.err
}

func TestHubManagedAccountsRequireAnExactChoiceWhenAmbiguous(t *testing.T) {
	ctx := context.Background()
	remote := &managedTestHub{rows: []hubproto.RemoteConn{
		{ID: "conn_here", Name: "Issues", Held: true, Online: true, Version: 1},
		{ID: "conn_away", Name: "Issues", Version: 8},
		{ID: "conn_legacy", Name: "Older hub"},
	}}
	h := &Hub{S: New(t.TempDir(), nil, nil), Remote: remote, StrictAccounts: true}
	call := func(ref string) map[string]any {
		raw, _ := json.Marshal(map[string]string{"connection": ref, "tool": "read"})
		return h.tool(ctx, "call", raw)
	}
	if got := call("Issues"); got["isError"] != true || len(remote.calls) != 0 {
		t.Fatal("ambiguous name dispatched a call")
	}
	if got := h.remoteLines(ctx, nil); !strings.Contains(got, "hub-conn_here") || !strings.Contains(got, "hub-conn_away") {
		t.Fatal("the target catalog hides the account held here or the offline account")
	}
	if got := call("hub-conn_here"); got["isError"] == true || len(remote.calls) != 1 || remote.calls[0] != "conn_here" {
		t.Fatal("exact account on this machine did not go through its holder")
	}
	remote.err = errors.New("no holder available")
	if got := call("hub-conn_away"); got["isError"] != true || len(remote.calls) != 2 || remote.calls[1] != "conn_away" {
		t.Fatal("an offline account was not selected exactly once")
	}
	for _, ref := range []string{"hub-conn_unknown", "hub-conn_legacy"} {
		if got := call(ref); got["isError"] != true || len(remote.calls) != 2 {
			t.Fatalf("unknown or unpinnable account %q was dispatched or fell back: %+v", ref, got)
		}
	}
}

func TestToolAccountDoesNotSwitchWhenLocalAccountIsOff(t *testing.T) {
	ctx := context.Background()
	s := New(t.TempDir(), nil, nil)
	if err := s.writeAll(stored{Servers: []Server{
		{ID: "first", Slug: "linear", CatalogID: "linear", Name: "Linear", Enabled: false},
		{ID: "second", Slug: "linear-2", CatalogID: "linear", Name: "Linear", Enabled: true, Aliases: []string{"retired"}},
	}}); err != nil {
		t.Fatal(err)
	}
	h := &Hub{S: s, StrictAccounts: true}
	for _, ref := range []string{"linear", "mcp-linear", "first", "mcp-first", "mcp-retired"} {
		if got, remote, err := h.resolveToolAccount(ctx, ref); got.ID != "" || remote.ID != "" || err == nil {
			t.Fatalf("%q resolved to a replacement: %+v %+v %v", ref, got, remote, err)
		}
	}
	if got, _, err := h.resolveToolAccount(ctx, "mcp-second"); got.ID != "second" || err != nil {
		t.Fatalf("exact enabled account: %+v %v", got, err)
	}
	if got, err := s.Get("retired"); got.ID != "second" || err != nil {
		t.Fatalf("legacy alias must keep working: %+v %v", got, err)
	}
	if _, err := s.CallToolExact(ctx, "retired", "write", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("exact dispatch accepted an alias: %v", err)
	}
	if got := h.find(ctx, ""); !strings.Contains(got, "mcp-first") || !strings.Contains(got, "mcp-second") || !strings.Contains(got, "[off:") {
		t.Fatalf("discovery hid an account or omitted its exact ID: %s", got)
	}
	_ = h.manage(ctx, "Linear", "off")
	if got, err := s.GetExact("second"); err != nil || !got.Enabled {
		t.Fatalf("ambiguous manage turned off an account: %+v %v", got, err)
	}
	_ = h.manage(ctx, "mcp-first", "on")
	if got, err := s.GetExact("first"); err != nil || !got.Enabled {
		t.Fatalf("exact manage could not turn on the selected account: %+v %v", got, err)
	}
}

func TestAccountSelectionWithFlagOffKeepsLegacyShorthand(t *testing.T) {
	s := New(t.TempDir(), nil, nil)
	if err := s.writeAll(stored{Servers: []Server{
		{ID: "first", Slug: "linear", CatalogID: "linear", Name: "Linear"},
		{ID: "second", Slug: "linear-2", CatalogID: "linear", Name: "Linear", Enabled: true},
	}}); err != nil {
		t.Fatal(err)
	}
	h := &Hub{S: s}
	got, _, err := h.resolveToolAccount(context.Background(), "linear")
	if err != nil || got.ID != "second" || h.accountRef(got) != "linear-2" {
		t.Fatalf("flag off changed legacy shorthand: %+v %v", got, err)
	}
}

func TestToolAccountDoesNotUseIncompleteCatalog(t *testing.T) {
	ctx := context.Background()
	s := New(t.TempDir(), nil, nil)
	if err := s.writeAll(stored{Servers: []Server{
		{ID: "local", Slug: "linear", Name: "Linear", Enabled: true},
	}}); err != nil {
		t.Fatal(err)
	}
	remote := &managedTestHub{}
	h := &Hub{S: s, Remote: &CachedRemote{R: remote}, StrictAccounts: true}
	_ = h.remotes(ctx) // Cache a successful but subsequently stale catalog.
	remote.rows = []hubproto.RemoteConn{{ID: "conn_linear", Name: "Linear"}}
	if got, _, err := h.resolveToolAccount(ctx, "linear"); got.ID != "" || err == nil {
		t.Fatalf("stale catalog hid a second account: %+v %v", got, err)
	}
	remote.catalogErr = errors.New("offline")
	for range 2 {
		if got, _, err := h.resolveToolAccount(ctx, "linear"); got.ID != "" || err == nil {
			t.Fatalf("incomplete catalog resolved a shorthand: %+v %v", got, err)
		}
	}
	if got, _, err := h.resolveToolAccount(ctx, "mcp-local"); got.ID != "local" || err != nil {
		t.Fatalf("explicit local account must work while the hub is offline: %+v %v", got, err)
	}
}

func TestManagedCatalogRecovery(t *testing.T) {
	ctx := context.Background()
	remote := &managedTestHub{rows: []hubproto.RemoteConn{{ID: "mine", Held: true, Local: "copy"}, {ID: "conn_remote", Name: "current", Version: 1}}}
	cache := &CachedRemote{R: remote}
	h := &Hub{Remote: cache}
	for range 2 {
		if got := h.remotes(ctx); len(got) != 1 || got[0].ID != "conn_remote" || remote.rows[0].ID != "mine" {
			t.Fatalf("catalog mutated: %+v", got)
		}
	}
	remote.err = errors.New("old holder")
	if _, err := cache.Call(ctx, remote.rows[1], "search", nil); err == nil {
		t.Fatal("missing error")
	}
	remote.catalogErr = errors.New("reconnecting")
	if got, err := cache.Catalog(ctx); err == nil || len(got) != 0 {
		t.Fatal("stale tools available during outage")
	}
	remote.catalogErr = nil
	remote.rows = []hubproto.RemoteConn{{ID: "conn_remote", Version: 2}}
	if got, err := cache.Catalog(ctx); err != nil || len(got) != 1 || got[0].Version != 2 {
		t.Fatalf("recovered catalog: %+v %v", got, err)
	}
}
