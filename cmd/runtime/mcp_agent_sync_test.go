package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connections"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

func TestAgentSyncIgnoresClaudeJSONMetadataChurn(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	claudePath := filepath.Join(home, ".claude.json")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(claudePath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"numStartups":1,"mcpServers":{"bridge":{"type":"http","url":"http://127.0.0.1:41001/mcp"}}}`)

	probes := map[string]int{}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ms := mcpconn.New(filepath.Join(dataDir, "mcp.json"), nil, nil)
	s := &agentSyncer{
		d:       deps{Home: home, DataDir: dataDir},
		ms:      ms,
		checked: map[string]bool{},
		now:     func() time.Time { return now },
		ask:     func(mcpconn.AskKey) {},
		reach: func(_ context.Context, u string) error {
			probes[u]++
			return nil
		},
	}
	t.Cleanup(s.checks.Wait)

	if _, err := s.Run(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if probes["http://127.0.0.1:41001/mcp"] != 1 {
		t.Fatalf("first sync probes = %d, want 1", probes["http://127.0.0.1:41001/mcp"])
	}

	// Claude Code rewrites unrelated metadata in ~/.claude.json every minute: must not rescan or re-probe.
	now = now.Add(time.Minute)
	write(`{"numStartups":2,"tipsHistory":{"a":1},"projects":{"/tmp/p":{"lastCost":0.12}},"mcpServers":{"bridge":{"type":"http","url":"http://127.0.0.1:41001/mcp"}}}`)
	if _, err := s.Run(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if probes["http://127.0.0.1:41001/mcp"] != 1 {
		t.Fatalf("after metadata churn probes = %d, want 1", probes["http://127.0.0.1:41001/mcp"])
	}
}

func TestAgentSyncRetryBackoffSkipsAlreadySyncedLoopback(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	claudePath := filepath.Join(home, ".claude.json")
	cfg := `{"mcpServers":{
		"healthy":{"type":"http","url":"http://127.0.0.1:41002/mcp"},
		"down":{"type":"http","url":"http://127.0.0.1:41003/mcp"}
	}}`
	if err := os.WriteFile(claudePath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	probes := map[string]int{}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ms := mcpconn.New(filepath.Join(dataDir, "mcp.json"), nil, nil)
	s := &agentSyncer{
		d:       deps{Home: home, DataDir: dataDir},
		ms:      ms,
		checked: map[string]bool{},
		now:     func() time.Time { return now },
		ask:     func(mcpconn.AskKey) {},
		reach: func(_ context.Context, u string) error {
			probes[u]++
			if u == "http://127.0.0.1:41003/mcp" {
				return errors.New("connection refused")
			}
			return nil
		},
	}
	t.Cleanup(s.checks.Wait)

	// First tick: probes both; healthy is synced, down is skipped and schedules retry in 1m.
	if _, err := s.Run(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if probes["http://127.0.0.1:41002/mcp"] != 1 || probes["http://127.0.0.1:41003/mcp"] != 1 {
		t.Fatalf("first tick probes = %v, want 1 each", probes)
	}

	// 1m later: retry runs, probes ONLY down (not already-synced healthy), next retry backs off to 2m.
	now = now.Add(time.Minute)
	if _, err := s.Run(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if probes["http://127.0.0.1:41002/mcp"] != 1 || probes["http://127.0.0.1:41003/mcp"] != 2 {
		t.Fatalf("after 1m probes = %v, want healthy=1 down=2", probes)
	}

	// 1m later (only 1m into 2m backoff): must NOT probe at all.
	now = now.Add(time.Minute)
	if _, err := s.Run(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if probes["http://127.0.0.1:41002/mcp"] != 1 || probes["http://127.0.0.1:41003/mcp"] != 2 {
		t.Fatalf("during backoff probes = %v, want healthy=1 down=2", probes)
	}

	// Force rescan: probes both again.
	if _, err := s.Run(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if probes["http://127.0.0.1:41002/mcp"] != 2 || probes["http://127.0.0.1:41003/mcp"] != 3 {
		t.Fatalf("after force rescan probes = %v, want healthy=2 down=3", probes)
	}
}

func TestAgentSyncRechecksAnUnreachableConnection(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	ms := mcpconn.New(filepath.Join(dir, "mcp.json"), nil, nil)
	s := &agentSyncer{d: deps{DataDir: dir}, ms: ms, now: func() time.Time { return now }}
	t.Cleanup(s.checks.Wait)
	_, err := ms.SyncAgents([]mcpconn.Found{{Name: "down", Transport: mcpconn.HTTP, URL: "http://127.0.0.1:41003/mcp"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ticks []int
	for minute := range 40 {
		if len(s.dueRechecks()) > 0 {
			ticks = append(ticks, minute)
		}
		now = now.Add(time.Minute)
	}
	if want := []int{1, 3, 7, 15, 30}; !slices.Equal(ticks, want) {
		t.Fatalf("rechecked at minutes %v, want %v", ticks, want)
	}
	list, err := ms.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	if _, err := ms.SetEnabled(list[0].ID, false); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if due := s.dueRechecks(); len(due) != 0 {
		t.Fatalf("a connection that is off was rechecked: %v", due)
	}
}

func TestAgentSyncRechecksSignInAndDeniedConnections(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	path := filepath.Join(dir, "mcp-connections.json")
	raw := `{"servers":[` +
		`{"id":"m1","name":"Granola","slug":"granola","url":"https://mcp.example/a","transport":"http","auth":"oauth","enabled":true,"state":"signin"},` +
		`{"id":"m2","name":"PostHog","slug":"posthog","url":"https://mcp.example/b","transport":"http","auth":"header","enabled":true,"state":"denied"},` +
		`{"id":"m3","name":"Healthy","slug":"healthy","url":"https://mcp.example/c","transport":"http","auth":"none","enabled":true,"state":"ok"}` +
		`]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	ms := mcpconn.New(dir, nil, nil)
	s := &agentSyncer{d: deps{DataDir: dir}, ms: ms, now: func() time.Time { return now }}
	t.Cleanup(s.checks.Wait)
	var ticks []int
	for minute := range 40 {
		due := s.dueRechecks()
		if len(due) > 0 {
			if !slices.Equal(due, []string{"m1", "m2"}) {
				t.Fatalf("minute %d: due = %v, want [m1 m2]", minute, due)
			}
			ticks = append(ticks, minute)
		}
		now = now.Add(time.Minute)
	}
	if want := []int{1, 3, 7, 15, 30}; !slices.Equal(ticks, want) {
		t.Fatalf("rechecked at minutes %v, want %v", ticks, want)
	}
	// Once m1 recovers to ok, only m2 remains scheduled.
	recovered := `{"servers":[` +
		`{"id":"m1","name":"Granola","slug":"granola","url":"https://mcp.example/a","transport":"http","auth":"oauth","enabled":true,"state":"ok"},` +
		`{"id":"m2","name":"PostHog","slug":"posthog","url":"https://mcp.example/b","transport":"http","auth":"header","enabled":true,"state":"denied"}` +
		`]}`
	if err := os.WriteFile(path, []byte(recovered), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if due := s.dueRechecks(); !slices.Equal(due, []string{"m2"}) {
		t.Fatalf("after recovery due = %v, want [m2]", due)
	}
}

func TestAgentSyncRechecksFailedTrackerConnections(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	cs := connections.New(dir, nil, nil)
	raw := `{"connections":[` +
		`{"id":"c1","product":"youtrack","name":"YT","url":"https://tracker.example","state":"denied"},` +
		`{"id":"c2","product":"gitlab","name":"GL","url":"https://gitlab.example","state":"ok"}` +
		`]}`
	if err := os.WriteFile(filepath.Join(dir, "connections.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &agentSyncer{d: deps{DataDir: dir}, cs: cs, now: func() time.Time { return now }}
	t.Cleanup(s.checks.Wait)
	var ticks []int
	for minute := range 40 {
		due := s.dueConnRechecks()
		if len(due) > 0 {
			if !slices.Equal(due, []string{"c1"}) {
				t.Fatalf("minute %d: due = %v, want [c1]", minute, due)
			}
			ticks = append(ticks, minute)
		}
		now = now.Add(time.Minute)
	}
	if want := []int{1, 3, 7, 15, 30}; !slices.Equal(ticks, want) {
		t.Fatalf("tracker rechecked at minutes %v, want %v", ticks, want)
	}
}
