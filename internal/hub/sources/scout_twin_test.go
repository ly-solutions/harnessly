package sources

import (
	"testing"
	"time"
)

// one MCP server on three machines of a person is one scouted connection.
func TestScoutTwin(t *testing.T) {
	at := time.Date(2026, 12, 4, 14, 9, 0, 0, time.UTC)
	scout := map[string]string{configScoutOnly: "yes"}
	conns := []Connection{
		{ID: "c2", Name: "radar-msk", Origin: "m2", Config: scout, CreatedAt: at.Add(4 * time.Minute)},
		{ID: "c1", Name: "radar-msk", Origin: "m1", Config: scout, CreatedAt: at},
		{ID: "c3", Name: "lakehouse", Origin: "m1", Config: scout, CreatedAt: at},
		{ID: "c4", Name: "radar-msk", Origin: "m3", Config: map[string]string{}, CreatedAt: at.Add(-time.Hour)},
	}
	if got := scoutTwin(conns, "m3", "radar-msk", ""); got == nil || got.ID != "c1" {
		t.Fatalf("the third machine gets %+v, want c1", got)
	}
	if got := scoutTwin(conns, "m1", "radar-msk", ""); got == nil || got.ID != "c2" {
		t.Fatalf("from m1: %+v", got)
	}
	if got := scoutTwin(conns, "m2", "grafana", ""); got != nil {
		t.Fatalf("another server: %+v", got)
	}
}
