package mcpconn

import (
	"slices"
	"testing"
)

// Catalog MCP entries must not default to read-only or hardcode read-only flags.
func TestCatalogNoReadOnlyDefaults(t *testing.T) {
	for _, entry := range catalog {
		if slices.Contains(entry.Command, "--read-only") {
			t.Errorf("catalog entry %q hardcodes --read-only in Command: %v", entry.ID, entry.Command)
		}
		if entry.FixedEnv["READ_OPERATIONS_ONLY"] == "true" {
			t.Errorf("catalog entry %q hardcodes READ_OPERATIONS_ONLY=true in FixedEnv", entry.ID)
		}
		if entry.FixedEnv["HSE_ENABLE_WRITES"] == "false" {
			t.Errorf("catalog entry %q hardcodes HSE_ENABLE_WRITES=false in FixedEnv", entry.ID)
		}
		for _, f := range entry.Env {
			if (f.Name == "MDB_MCP_READ_ONLY" || f.Name == "READ_ONLY_MODE" || f.Name == "READ_OPERATIONS_ONLY") && f.Default == "true" {
				t.Errorf("catalog entry %q defaults %s to true", entry.ID, f.Name)
			}
		}
	}
}
