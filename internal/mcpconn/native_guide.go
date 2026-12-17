package mcpconn

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// NativeRead describes a read of a connector such as the local Telegram
// account. Only static connector metadata and an opaque ID cross this API.
type NativeRead struct {
	ID, Connector, Title, Tool, Description string
	Args                                    []NativeArgument
}

type NativeArgument struct {
	Name, Description string
	Required          bool
}

var nativeIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)

func (r NativeRead) valid() bool {
	if !strings.HasPrefix(r.ID, "cx") || !nativeIdentifier.MatchString(r.ID) || !nativeIdentifier.MatchString(r.Connector) || !nativeIdentifier.MatchString(r.Tool) {
		return false
	}
	for _, arg := range r.Args {
		if !nativeIdentifier.MatchString(arg.Name) {
			return false
		}
	}
	return true
}

func (r NativeRead) command() string {
	parts := []string{"harnessly connector read", r.ID, r.Tool}
	for _, arg := range r.Args {
		if arg.Required {
			parts = append(parts, arg.Name+"=…")
		}
	}
	return strings.Join(parts, " ")
}

// The native gateway only describes the CLI command. Do not execute a
// second, unsigned route through MCP call or log any supplied arguments.
func (h *Hub) nativeRoute(id, tool string, schema bool) map[string]any {
	if h.NativeReads == nil || !strings.HasPrefix(id, "cx") {
		return nil
	}
	var available []string
	for _, r := range h.NativeReads() {
		if r.ID != id || !r.valid() {
			continue
		}
		if r.Tool != tool {
			available = append(available, r.Tool)
			continue
		}
		if !schema {
			return textResult("No read was performed. Use the local connector command: "+r.command()+". See tool_schema for its arguments.", true)
		}
		props := map[string]any{}
		required := []string{}
		for _, arg := range r.Args {
			props[arg.Name] = map[string]any{"type": "string", "description": arg.Description}
			if arg.Required {
				required = append(required, arg.Name)
			}
		}
		info := map[string]any{"via": "connector", "connection": id, "name": tool, "description": r.Description,
			"cli": r.command(), "how": "Use the CLI command with key=value arguments. Check the returned text and its source.",
			"inputSchema": map[string]any{"type": "object", "properties": props, "required": required}, "annotations": map[string]bool{"readOnlyHint": true}}
		b, _ := json.MarshalIndent(info, "", "  ")
		return textResult(string(b), false)
	}
	if len(available) > 0 {
		sort.Strings(available)
		return textResult("This local connector is connected. No read was performed. Use tool_schema with the exact read name. Available reads for "+id+": "+strings.Join(available, ", "), true)
	}
	return nil
}

func (h *Hub) withNativeReads(out, query string, limit int) string {
	if h.NativeReads == nil {
		return out
	}
	if limit <= 0 || limit > 8 {
		limit = 8
	}
	ws := words(query)
	type hit struct {
		native NativeRead
		score  int
	}
	var hits []hit
	var fallback []hit
	for _, r := range h.NativeReads() {
		if !r.valid() {
			continue
		}
		if r.Tool == "search" {
			fallback = append(fallback, hit{r, 0})
		}
		score := scoreOf(ws, r.Tool, r.Connector, r.Title, r.Description, r.ID)
		if len(ws) == 0 || score > 0 {
			hits = append(hits, hit{r, score})
		}
	}
	noMatch := strings.HasPrefix(out, "Nothing is connected yet.") || strings.HasPrefix(out, "No connection matches.") || strings.HasPrefix(out, "No tool of the connections matches.")
	if len(hits) == 0 && noMatch && len(fallback) > 0 {
		// Mention the previous correspondence as an optional place to
		// look, without guessing which account has the requested data.
		hits = fallback
	}
	if len(hits) == 0 {
		return out
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	var b strings.Builder
	if len(ws) > 0 && hits[0].score == 0 {
		b.WriteString("No direct MCP match. Earlier correspondence may still contain the requested record.\n")
	}
	b.WriteString("Local reads (via=connector). Use the CLI below. For tool_schema pass the connection ID and the tool name following that ID. Run harnessly connectors for the complete list.\n")
	for _, v := range hits[:min(limit, len(hits))] {
		r := v.native
		fmt.Fprintf(&b, "- %s · %s — %s\n", r.Connector, r.command(), r.Description)
	}
	b.WriteString("For a specific object, harnessly dot search with the exact key or URL can suggest a relevant chat. A suggestion is not evidence.\n")
	out = strings.TrimPrefix(out, "Nothing is connected yet.\n")
	out = strings.TrimPrefix(out, "No tool of the connections matches.\n")
	out = strings.Replace(out, "No connection matches. All connections: ", "Other MCP accounts: ", 1)
	return b.String() + out
}
