package mcprecipe

import (
	"strings"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// Lakehouse query results are Markdown tables, including when there are no rows.
func markdownTableRows(answer any) ([]any, error) {
	if value, ok := answer.(map[string]any); ok {
		answer = value["result"]
	}
	text, ok := answer.(string)
	if !ok {
		return nil, connectors.Sayf("Expected a query result table")
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) < 2 {
		return nil, connectors.Sayf("Expected a query result table")
	}
	headers, separator := markdownCells(lines[0]), markdownCells(lines[1])
	if len(headers) == 0 || len(separator) != len(headers) {
		return nil, connectors.Sayf("The query result has no table header")
	}
	seen := map[string]bool{}
	for i, header := range headers {
		rule := strings.Trim(separator[i], ":")
		if header == "" || seen[header] || len(rule) < 3 || strings.Trim(rule, "-") != "" {
			return nil, connectors.Sayf("The query result has an invalid table header")
		}
		seen[header] = true
	}
	rows := []any{}
	for _, line := range lines[2:] {
		if strings.TrimSpace(line) == "" {
			break
		}
		cells := markdownCells(line)
		if len(cells) != len(headers) {
			return nil, connectors.Sayf("A query result row has the wrong number of columns")
		}
		row := make(map[string]any, len(headers))
		for i, header := range headers {
			row[header] = cells[i]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func markdownCells(line string) []string {
	line = strings.TrimSpace(line)
	if len(line) < 2 || line[0] != '|' || line[len(line)-1] != '|' {
		return nil
	}
	line = line[1 : len(line)-1]
	var cells []string
	var cell strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && line[i+1] == '|':
			cell.WriteByte('|')
			i++
		case line[i] == '|':
			cells = append(cells, strings.TrimSpace(cell.String()))
			cell.Reset()
		default:
			cell.WriteByte(line[i])
		}
	}
	return append(cells, strings.TrimSpace(cell.String()))
}
