package mcprecipe

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

type tableResultMCP struct {
	fakeMCP
	result string
}

func (m *tableResultMCP) CallTool(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"structuredContent": map[string]string{"result": m.result}})
}

func TestDraftScoutMarkdownTableQuery(t *testing.T) {
	m := &tableResultMCP{
		fakeMCP: fakeMCP{specs: []mcpconn.ToolSpec{{Name: "query", Annotations: &mcpconn.ToolAnnotations{ReadOnlyHint: yes()}}}},
		result:  "| title | amount |\n|---|---|\n| sales\\|week | 42 |\n\n1 строк",
	}
	ctx := WithMCP(context.Background(), m)
	recipe, samples, err := Draft(ctx, DraftInput{
		Server: "gen", Tool: "query", Scout: true, Format: "markdown-table", Args: map[string]any{"sql": "SELECT 42 AS amount"},
	})
	if err != nil || len(samples) != 1 || samples[0].Title != "sales|week" || recipe.Strategy != "snapshot-diff" {
		t.Fatalf("draft: %+v, %+v, %v", recipe, samples, err)
	}
	if verified, err := Verify(ctx, "gen", recipe, false); err != nil || len(verified) != 1 {
		t.Fatalf("verification: %+v, %v", verified, err)
	}
	m.result = "| title | amount |\n|---|---|\n\n0 строк"
	if rows, err := Try(ctx, "gen", recipe, false); err != nil || len(rows) != 0 {
		t.Fatalf("empty table: %+v, %v", rows, err)
	}
}
