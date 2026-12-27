package main

import (
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/tmux"
)

func TestProbeOOMCoincidesWithTerminalLoss(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after uint64
		want          bool
	}{
		{"fresh", 0, 1, true},
		{"historical", 5, 5, false},
		{"reset", 4, 0, false},
		{"unknown-before", 0, 1, false},
		{"unknown-after", 0, 1, false},
		{"stale", 0, 1, false},
		{"after-loss", 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &probeFake{ok: true, panes: map[string]tmux.PaneInfo{"chat": {Command: "node"}}}
			reads := 0
			count := tc.before
			m := &v2Tmux{probe: f, readOOM: func() (uint64, bool) {
				reads++
				return count, !(tc.name == "unknown-before" && reads == 1 || tc.name == "unknown-after" && reads == 2)
			}}
			if seen := m.ProbeAtStart("chat"); !seen.Foreground || seen.OOMDuringLoss {
				t.Fatalf("healthy %+v", seen)
			}
			m.Probe("chat")
			if reads != 1 {
				t.Fatalf("%d counter reads for one snapshot", reads)
			}
			if tc.name == "stale" {
				d := m.doubt["chat"]
				d.live.at = d.live.at.Add(-time.Minute)
				m.doubt["chat"] = d
			}
			count = tc.after
			f.panes = nil
			m.expire()
			if seen := m.Probe("chat"); !seen.Session || seen.OOMDuringLoss {
				t.Fatalf("reported a loss on the first miss: %+v", seen)
			}
			if tc.name == "after-loss" {
				count++
			}
			m.expire()
			if seen := m.Probe("chat"); seen.Session || seen.OOMDuringLoss != tc.want {
				t.Fatalf("confirmed loss %+v, want memory pressure=%t", seen, tc.want)
			}
			m.expire()
			f.panes = map[string]tmux.PaneInfo{"chat": {Command: "node"}}
			if seen := m.Probe("chat"); !seen.Foreground || seen.OOMDuringLoss {
				t.Fatalf("recovered %+v", seen)
			}
			m.expire()
			f.panes = nil
			m.Probe("chat")
			if m.Probe("chat").OOMDuringLoss {
				t.Fatal("previous loss attributed to another turn")
			}
		})
	}
}

func TestProbeOOMNeverDiagnosesALiveShellOrAnUnknownSession(t *testing.T) {
	f := &probeFake{ok: true, panes: map[string]tmux.PaneInfo{"a": {Command: "node"}}}
	count := uint64(32)
	m := &v2Tmux{probe: f, readOOM: func() (uint64, bool) { return count, true }}
	m.Probe("a")
	count++
	m.expire()
	f.panes = map[string]tmux.PaneInfo{"a": {Command: "bash"}}
	m.Probe("a")
	m.expire()
	if s := m.Probe("a"); !s.Shell || s.OOMDuringLoss {
		t.Fatalf("shell %+v", s)
	}
	m.Probe("unknown")
	if m.Probe("unknown").OOMDuringLoss {
		t.Fatal("no last live sample")
	}
}
