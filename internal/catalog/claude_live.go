package catalog

import (
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
)

// ClaudeCatalog holds only the models in Claude Code's initialize response. The
// rest of that response (commands, account details, etc.) is never persisted.
type ClaudeCatalog struct{ models atomic.Pointer[[]Model] }

func (c *ClaudeCatalog) Clear() { c.models.Store(nil) }

// Update accepts only the answer to our control request. On an old CLI, a
// timeout, or an empty answer the last good list remains available.
func (c *ClaudeCatalog) Update(stream string) bool {
	for line := range strings.SplitSeq(stream, "\n") {
		var msg struct {
			Type     string
			Response struct {
				Subtype  string
				ID       string `json:"request_id"`
				Response struct {
					Models []struct {
						Value, DisplayName, Description string
						SupportedEffortLevels           []string
					}
				}
			}
		}
		if json.Unmarshal([]byte(line), &msg) != nil || msg.Type != "control_response" || msg.Response.ID != "catalog" || msg.Response.Subtype != "success" {
			continue
		}
		var models []Model
		for _, m := range msg.Response.Response.Models {
			// The CLI can also list aliases and models of a third-party proxy.
			if !strings.HasPrefix(m.Value, "claude-") || !modelID.MatchString(m.Value) || slices.ContainsFunc(models, func(x Model) bool { return x.ID == m.Value }) {
				continue
			}
			label := strings.TrimSpace(m.DisplayName)
			if label == "" {
				label = m.Value
			}
			model := Model{ID: m.Value, Label: label, Hint: m.Description, Efforts: []string{}}
			for _, level := range claudeEfforts {
				if slices.Contains(m.SupportedEffortLevels, level) {
					model.Efforts = append(model.Efforts, level)
				}
			}
			models = append(models, model)
		}
		if len(models) > 0 {
			c.models.Store(&models)
			return true
		}
	}
	return false
}
