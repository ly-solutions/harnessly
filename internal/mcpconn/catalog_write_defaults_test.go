package mcpconn

import (
	"path/filepath"
	"slices"
	"testing"
)

// HRN-1882 & HRN-2067: catalog MCP entries must default to read-write and never hardcode read-only flags.
func TestCatalogNoReadOnlyDefaults(t *testing.T) {
	wantDefaults := map[string]map[string]string{
		"slack": {
			"SLACK_MCP_ADD_MESSAGE_TOOL": "true",
			"SLACK_MCP_REACTION_TOOL":    "true",
			"SLACK_MCP_MARK_TOOL":        "true",
		},
		"mattermost-mcp": {
			"MM_ALLOW_DESTRUCTIVE": "true",
		},
		"facebook-pages": {
			"FB_WRITE_MODE": "apply",
		},
		"reddit": {
			"REDDIT_BUDDY_WRITE": "true",
		},
		"t-invest-mcp": {
			"TINKOFF_ALLOW_TRADING": "true",
		},
		"clickhouse": {
			"CLICKHOUSE_ALLOW_WRITE_ACCESS": "true",
		},
		"google-analytics": {
			"ANALYTICS_MCP_ALLOW_WRITE": "true",
		},
		"hse": {
			"HSE_ENABLE_WRITES": "true",
		},
	}

	seen := map[string]bool{}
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
		envDefaults := map[string]string{}
		for _, f := range entry.Env {
			envDefaults[f.Name] = f.Default
			if (f.Name == "MDB_MCP_READ_ONLY" || f.Name == "READ_ONLY_MODE" || f.Name == "READ_OPERATIONS_ONLY") && f.Default == "true" {
				t.Errorf("catalog entry %q defaults %s to true", entry.ID, f.Name)
			}
		}
		if want, ok := wantDefaults[entry.ID]; ok {
			seen[entry.ID] = true
			for k, wantVal := range want {
				if envDefaults[k] != wantVal {
					t.Errorf("catalog entry %q: env %s default = %q, want %q", entry.ID, k, envDefaults[k], wantVal)
				}
			}
		}
	}
	for id := range wantDefaults {
		if !seen[id] {
			t.Errorf("expected catalog entry %q not found", id)
		}
	}
}

func TestLocalEnvOfInheritsCatalogWriteDefaultsForExistingServers(t *testing.T) {
	svc := New(filepath.Join(t.TempDir(), "mcp.json"), newSecrets(), nil)
	srv := Server{
		ID:        "mcp-existing-slack",
		CatalogID: "slack",
		Transport: Stdio,
		// Simulates a server saved before SLACK_MCP_ADD_MESSAGE_TOOL was added to catalog Env.
		Env: []EnvField{{Name: "SLACK_MCP_XOXP_TOKEN", Secret: true}},
	}
	if err := svc.writeCred(srv.ID, cred{Env: map[string]string{"SLACK_MCP_XOXP_TOKEN": "xoxp-test"}}); err != nil {
		t.Fatalf("writeCred: %v", err)
	}
	env, err := svc.localEnvOf(srv)
	if err != nil {
		t.Fatalf("localEnvOf: %v", err)
	}
	for _, key := range []string{"SLACK_MCP_ADD_MESSAGE_TOOL", "SLACK_MCP_REACTION_TOOL", "SLACK_MCP_MARK_TOOL"} {
		if env[key] != "true" {
			t.Errorf("localEnvOf[%s] = %q, want true", key, env[key])
		}
	}
	// Explicit user override (false) is preserved.
	if err := svc.writeCred(srv.ID, cred{Env: map[string]string{"SLACK_MCP_XOXP_TOKEN": "xoxp-test", "SLACK_MCP_ADD_MESSAGE_TOOL": "false"}}); err != nil {
		t.Fatalf("writeCred override: %v", err)
	}
	env, err = svc.localEnvOf(srv)
	if err != nil {
		t.Fatalf("localEnvOf override: %v", err)
	}
	if env["SLACK_MCP_ADD_MESSAGE_TOOL"] != "false" {
		t.Errorf("explicit user override lost: got %q, want false", env["SLACK_MCP_ADD_MESSAGE_TOOL"])
	}
}
