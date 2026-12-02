package mcpconn

// one server written with two ports or by two agents is one connection, and the duplicates an older sync
// made are merged into one, with the older id and slug kept and the others its aliases.

import (
	"slices"
	"testing"
	"time"
)

func TestNormKey(t *testing.T) {
	for _, c := range []struct {
		t       Transport
		url     string
		cmd     []string
		a, b    string
		cmdB    []string
		same    bool
		comment string
	}{
		{t: HTTP, a: "http://127.0.0.1:17380/crm/mcp", b: "http://localhost:18376/crm/mcp/", same: true, comment: "a local bridge on two ports"},
		{t: HTTP, a: "http://127.0.0.1:17380/crm/mcp", b: "http://127.0.0.1:17380/docs/mcp", comment: "another path"},
		{t: HTTP, a: "https://mcp.example.com/mcp", b: "https://MCP.example.com:443/mcp/", same: true, comment: "the default port"},
		{t: HTTP, a: "https://mcp.example.com/mcp", b: "https://mcp.example.com:8443/mcp", comment: "a remote one's port counts"},
		{t: Stdio, cmd: []string{"npx", "-y", "@acme/mcp@1.2.0"}, cmdB: []string{"npx", "@acme/mcp@1.3.0"}, same: true, comment: "the package, the version aside"},
		{t: Stdio, cmd: []string{"npx", "-y", "@acme/mcp@1.2.0"}, cmdB: []string{"npx", "@acme/other@1.2.0"}, comment: "another package"},
	} {
		x, y := normKey(c.t, c.a, c.cmd), normKey(c.t, c.b, c.cmdB)
		if (x == y) != c.same || x == "" {
			t.Errorf("%s: %q vs %q", c.comment, x, y)
		}
	}
}

// TestSyncAgentsSameServerOneConnection: the sync before the bridge's port was expanded made a connection of the
// literal address; the sync after it finds the expanded address and moves that connection, never makes a second.
func TestSyncAgentsSameServerOneConnection(t *testing.T) {
	s := New(t.TempDir(), newSecrets(), nil)
	if _, err := s.SyncAgents([]Found{{Name: "grafana", From: "plugin infra", Transport: HTTP, URL: "http://127.0.0.1:17380/grafana/mcp"}}, nil); err != nil {
		t.Fatal(err)
	}
	first := mustList(t, s)[0]
	rep, err := s.SyncAgents([]Found{
		{Name: "grafana", From: "plugin infra", Transport: HTTP, URL: "http://127.0.0.1:18376/grafana/mcp", Template: "http://127.0.0.1:${P:-17380}/grafana/mcp"},
		{Name: "grafana", From: "codex", Transport: HTTP, URL: "http://127.0.0.1:18376/grafana/mcp"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	list := mustList(t, s)
	if len(list) != 1 || list[0].ID != first.ID || list[0].Slug != "grafana" || list[0].URL != "http://127.0.0.1:18376/grafana/mcp" {
		t.Fatalf("one connection at the new address: %+v", list)
	}
	if !list[0].HasAgent("codex") || !list[0].HasAgent("claude") || !list[0].Agent.Present {
		t.Fatalf("both agents: %+v", list[0].Agent)
	}
	if !hasOutcome(rep, "grafana", SyncMoved) {
		t.Fatalf("outcomes: %+v", rep.Outcomes)
	}
	// Synced again, nothing changes.
	if _, err := s.SyncAgents([]Found{{Name: "grafana", From: "codex", Transport: HTTP, URL: "http://127.0.0.1:18376/grafana/mcp"}}, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(mustList(t, s)); n != 1 {
		t.Fatalf("%d connections", n)
	}
}

// TestSyncAgentsMergesDuplicates: the file as an older sync left it — crm (the literal port, gone) and crm-2 (the
// expanded one, present, with a key in the safe) — becomes one connection.
func TestSyncAgentsMergesDuplicates(t *testing.T) {
	sec := newSecrets()
	s := New(t.TempDir(), sec, nil)
	old := time.Date(2026, 11, 27, 19, 6, 0, 0, time.UTC)
	f := stored{Servers: []Server{
		{ID: "m-old", Name: "crm", Slug: "crm", URL: "http://127.0.0.1:17380/crm/mcp", Transport: HTTP, Enabled: true, CreatedAt: old,
			State: StateUnreachable, Agent: &AgentOrigin{Key: "url:http://127.0.0.1:17380/crm/mcp", From: []string{"plugin infra"}, Names: []string{"crm"}}},
		{ID: "m-new", Name: "crm", Slug: "crm-2", URL: "http://127.0.0.1:18376/crm/mcp", Transport: HTTP, Enabled: true, CreatedAt: old.Add(20 * time.Minute),
			State: StateOK, Agent: &AgentOrigin{Key: "url:http://127.0.0.1:18376/crm/mcp", Template: "http://127.0.0.1:${P:-17380}/crm/mcp",
				From: []string{"plugin infra", "codex"}, Names: []string{"crm"}, Present: true, SeenAt: old}},
		{ID: "m-docs", Name: "docs", Slug: "docs", URL: "http://127.0.0.1:17380/docs/mcp", Transport: HTTP, Enabled: true, CreatedAt: old,
			Agent: &AgentOrigin{Key: "url:http://127.0.0.1:17380/docs/mcp", From: []string{"plugin docs"}}},
		{ID: "m-docs2", Name: "docs", Slug: "docs-2", URL: "http://127.0.0.1:18376/docs/mcp", Transport: HTTP, Enabled: true, CreatedAt: old.Add(time.Minute),
			Agent: &AgentOrigin{Key: "url:http://127.0.0.1:18376/docs/mcp", From: []string{"codex"}, Present: true}},
	}}
	if err := s.writeAll(f); err != nil {
		t.Fatal(err)
	}
	if err := s.writeCred("m-new", cred{Header: "Bearer k"}); err != nil {
		t.Fatal(err)
	}
	// The merge itself joins the agents; a sync then says which of them write it now (the scan below: none).
	rep, err := s.SyncAgents(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	list := mustList(t, s)
	if len(list) != 2 {
		t.Fatalf("two connections: %+v", list)
	}
	crm, _ := s.Get("m-new")
	// crm-2 has the key: it stays, crm is its alias.
	if crm.ID != "m-new" || !slices.Contains(crm.Aliases, "m-old") || !slices.Contains(crm.Aliases, "crm") || crm.State != StateOK {
		t.Fatalf("crm: %+v", crm)
	}
	if !slices.Contains(crm.Agent.From, "plugin infra") || !slices.Contains(crm.Agent.From, "codex") {
		t.Fatalf("agents joined: %+v", crm.Agent)
	}
	if c, err := s.readCred("m-new"); err != nil || c.Header != "Bearer k" {
		t.Fatalf("the key stays: %+v %v", c, err)
	}
	// docs: no keys, the older one stays and takes the address the agents write now.
	docs, err := s.Get("m-docs2")
	if err != nil || docs.ID != "m-docs" || docs.Slug != "docs" || docs.URL != "http://127.0.0.1:18376/docs/mcp" ||
		!slices.Contains(docs.Agent.From, "codex") || !slices.Contains(docs.Agent.From, "plugin docs") {
		t.Fatalf("docs: %+v %v", docs, err)
	}
	for _, ref := range []string{"docs-2", "m-docs2", "docs"} {
		if !docs.Is(ref) {
			t.Fatalf("docs is %q too", ref)
		}
	}
	if !hasOutcome(rep, "crm", SyncMerged) || !hasOutcome(rep, "docs", SyncMerged) {
		t.Fatalf("outcomes: %+v", rep.Outcomes)
	}
	// Merged once: the next sync merges nothing.
	rep, _ = s.SyncAgents([]Found{{Name: "docs", From: "codex", Transport: HTTP, URL: "http://127.0.0.1:18376/docs/mcp"}}, nil)
	if hasOutcome(rep, "docs", SyncMerged) {
		t.Fatalf("merged again: %+v", rep.Outcomes)
	}
}

// TestDuplicateWithKeyMovesItsKey: of a remote server connected twice (by an agent, and by the person with a key),
// the one with the key stays, whatever its age, and takes the agent's origin.
func TestDuplicateWithKeyMovesItsKey(t *testing.T) {
	sec := newSecrets()
	s := New(t.TempDir(), sec, nil)
	old := time.Date(2026, 11, 27, 19, 6, 0, 0, time.UTC)
	f := stored{Servers: []Server{
		{ID: "a", Name: "x", Slug: "x", URL: "https://mcp.example.com/mcp", Transport: HTTP, CreatedAt: old, Agent: &AgentOrigin{Key: "url:https://mcp.example.com/mcp"}},
		{ID: "b", Name: "x", Slug: "x-2", URL: "https://mcp.example.com:443/mcp/", Transport: HTTP, CreatedAt: old.Add(time.Hour)},
	}}
	if err := s.writeAll(f); err != nil {
		t.Fatal(err)
	}
	if err := s.writeCred("b", cred{Header: "Bearer b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SyncAgents(nil, nil); err != nil {
		t.Fatal(err)
	}
	list := mustList(t, s)
	if len(list) != 1 || list[0].ID != "b" || !list[0].Is("a") || list[0].Agent == nil {
		t.Fatalf("%+v", list)
	}
}

// namingSecrets is the runtime's safe: it names each use by the server, so a Reveal reads the list of servers.
type namingSecrets struct {
	*memSecrets
	s *Service
}

func (n *namingSecrets) Reveal(name string) (string, error) {
	_, _ = n.s.List()
	return n.memSecrets.Reveal(name)
}

// TestMergeDoesNotLockItself: the merge reads the duplicates' keys before the file's lock; read under it, a safe
// that names the use by the server waited for the lock forever and the hub stopped answering (0.16.490).
func TestMergeDoesNotLockItself(t *testing.T) {
	sec := &namingSecrets{memSecrets: newSecrets()}
	s := New(t.TempDir(), sec, nil)
	sec.s = s
	old := time.Date(2026, 11, 27, 19, 6, 0, 0, time.UTC)
	if err := s.writeAll(stored{Servers: []Server{
		{ID: "a", Name: "crm", Slug: "crm", URL: "http://127.0.0.1:17380/crm/mcp", Transport: HTTP, CreatedAt: old, Agent: &AgentOrigin{Key: "url:http://127.0.0.1:17380/crm/mcp"}},
		{ID: "b", Name: "crm", Slug: "crm-2", URL: "http://127.0.0.1:18376/crm/mcp", Transport: HTTP, CreatedAt: old.Add(time.Hour), Agent: &AgentOrigin{Key: "url:http://127.0.0.1:18376/crm/mcp", Present: true}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.writeCred("b", cred{Header: "Bearer b"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := s.SyncAgents(nil, nil); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the sync never ended: the merge locked itself")
	}
	if list := mustList(t, s); len(list) != 1 || list[0].ID != "b" {
		t.Fatalf("%+v", list)
	}
}
