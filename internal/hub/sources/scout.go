package sources

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

const scoutBudget = 24
const configScoutOnly = "dot_scout_only"

type scoutCallKey struct{}

var ErrScoutBudget = errors.New("достигнут лимит опросов Дота")

type ScoutOption struct {
	ID           string                 `json:"id"`
	Tool         string                 `json:"tool"`
	Label        string                 `json:"label"`
	Description  string                 `json:"description,omitempty"`
	Arguments    []mcpconn.CandidateArg `json:"arguments,omitempty"`
	PresetParams []mcpconn.PresetParam  `json:"params,omitempty"`
	candidate    mcpconn.Candidate
	preset       *mcpconn.TriggerPreset
}

type ScoutChoice struct {
	ID        string         `json:"id"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

type ScoutSource struct {
	ID, Label string
}

// scoutMCP exposes the one authorized connection revision to the recipe engine.
type scoutMCP struct {
	service    *Service
	connection Connection
}

func (m scoutMCP) List() ([]mcpconn.Server, error) {
	return []mcpconn.Server{{ID: m.connection.ID, Name: m.connection.Name, Enabled: true}}, nil
}

func (m scoutMCP) ToolSpecs(ctx context.Context, _ string) ([]mcpconn.ToolSpec, error) {
	tools, err := m.service.Tools(ctx, m.connection.ID)
	specs := make([]mcpconn.ToolSpec, 0, len(tools))
	for _, tool := range tools {
		spec := mcpconn.ToolSpec{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema}
		_ = json.Unmarshal(tool.Annotations, &spec.Annotations)
		specs = append(specs, spec)
	}
	return specs, err
}

func (m scoutMCP) CallTool(ctx context.Context, id, tool string, args json.RawMessage) (json.RawMessage, error) {
	if id != m.connection.ID {
		return nil, ErrNotFound
	}
	out, err := m.service.Call(context.WithValue(ctx, scoutCallKey{}, true), Caller{User: m.connection.Owner}, hubproto.ConnCall{
		CallID: "scout_" + store.RandomBase32(12), Connection: id, Version: m.connection.Version, Tool: tool, Args: args,
	})
	if err != nil {
		return nil, err
	}
	if out.Outcome != hubproto.CallOK {
		return nil, errors.New("the holder could not read the tool")
	}
	return out.Result, nil
}

// ScoutOptions returns only polling presets and tools available on the selected owner account.
func (s *Service) ScoutOptions(ctx context.Context, owner, id string, version int64) ([]ScoutOption, error) {
	c, err := s.scoutConnection(ctx, owner, id, version)
	if err != nil {
		return nil, err
	}
	m := scoutMCP{s, c}
	specs, err := m.ToolSpecs(ctx, id)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(specs))
	server := mcpconn.Server{Name: c.Name}
	for _, spec := range specs {
		names = append(names, spec.Name)
		server.Tools = append(server.Tools, mcpconn.Tool{Name: spec.Name, Description: spec.Description})
	}
	var out []ScoutOption
	for _, p := range mcpconn.PresetsFor(server, names) {
		if p.Webhook == nil && !slices.ContainsFunc(p.Params, func(param mcpconn.PresetParam) bool { return param.Secret }) {
			var recipe mcprecipe.Recipe
			_ = json.Unmarshal(p.Recipe, &recipe)
			out = append(out, ScoutOption{ID: "preset:" + p.ID, Tool: recipe.Tool, Label: p.NameRu, Description: p.AboutRu, PresetParams: p.Params, preset: &p})
		}
	}
	if len(out) >= 5 {
		return out[:5], nil
	}

	candidates, err := mcpconn.DiscoverCandidates(ctx, id, m.ToolSpecs, m.CallTool)
	if err != nil {
		return nil, err
	}
	for _, candidate := range candidates {
		if !candidate.Fits || !candidate.ReadOnly || candidate.Excluded || scoutDirectory(candidate.Tool) {
			continue
		}
		id := "tool:" + candidate.Tool
		if candidate.Gateway != nil && candidate.Gateway.Server != "" {
			id += "@" + candidate.Gateway.Server
		}
		out = append(out, ScoutOption{ID: id, Tool: candidate.Tool, Label: scoutToolLabel(candidate.Tool, candidate.LabelRu), Description: candidate.Description, Arguments: candidate.Args, candidate: candidate})
		if len(out) >= 5 {
			break
		}
	}
	return out, nil
}

func (s *Service) scoutConnection(ctx context.Context, owner, id string, version int64) (Connection, error) {
	c, err := s.Connection(ctx, id)
	if err != nil {
		return c, err
	}
	if c.Owner != owner || c.Scope != ScopeUser || !c.Managed || c.Version != version ||
		c.Kind != "mcp" || c.SourceClass == hubproto.ClassAck || c.Config[hubproto.ConfigLocal] == hubproto.LocalConn {
		return c, ErrNotFound
	}
	return c, nil
}

// FinishScout rebuilds each selected recipe from the provider, verifies it and saves up to three sources.
func (s *Service) FinishScout(ctx context.Context, owner, id string, version int64, choices []ScoutChoice) ([]ScoutSource, error) {
	return s.finishScout(ctx, owner, id, version, choices, "")
}

// DraftScoutSelection verifies a selected poll and stores it inactive. The owner-facing choice activates it when linked.
func (s *Service) DraftScoutSelection(ctx context.Context, owner, id string, version int64, choice ScoutChoice, key string) ([]ScoutSource, error) {
	return s.finishScout(ctx, owner, id, version, []ScoutChoice{choice}, key)
}

func (s *Service) finishScout(ctx context.Context, owner, id string, version int64, choices []ScoutChoice, selection string) ([]ScoutSource, error) {
	c, err := s.scoutConnection(ctx, owner, id, version)
	if err != nil || len(choices) == 0 {
		return nil, err
	}
	options, err := s.ScoutOptions(ctx, owner, id, version)
	if err != nil {
		return nil, err
	}
	ctx = mcprecipe.WithMCP(ctx, scoutMCP{s, c})
	var made []ScoutSource
	seen := map[string]bool{}
	var failure error
	for _, choice := range choices[:min(len(choices), 3)] {
		for _, option := range options {
			if option.ID != choice.ID || seen[option.ID] {
				continue
			}
			seen[option.ID] = true
			format := ""
			if selection != "" && option.Tool == "query" && strings.Contains(strings.ToLower(c.Name), "lakehouse") {
				format = "markdown-table"
			}
			r, key, err := scoutRecipeFormat(ctx, id, option, choice.Arguments, format)
			unmarked := option.preset != nil && option.preset.Unmarked
			if err == nil {
				_, err = mcprecipe.Verify(ctx, id, r, unmarked)
			}
			if err == nil {
				var src string
				if selection == "" {
					src, err = s.saveScoutSource(ctx, c, key, r, unmarked)
				} else {
					src, err = s.saveScoutSourceMode(ctx, c, key+"/choice/"+selection, r, unmarked, false)
				}
				if src != "" && !slices.ContainsFunc(made, func(existing ScoutSource) bool { return existing.ID == src }) {
					made = append(made, ScoutSource{ID: src, Label: option.Label})
				}
			}
			if err != nil {
				failure = err
			}
			break
		}
	}
	if len(made) > 0 && selection == "" {
		s.syncOwner(ctx, owner)
	}
	return made, failure
}

func scoutRecipe(ctx context.Context, id string, option ScoutOption, args map[string]any) (mcprecipe.Recipe, string, error) {
	return scoutRecipeFormat(ctx, id, option, args, "")
}

func scoutRecipeFormat(ctx context.Context, id string, option ScoutOption, args map[string]any, format string) (mcprecipe.Recipe, string, error) {
	var r mcprecipe.Recipe
	if p := option.preset; p != nil {
		params := make(map[string]string, len(args))
		for k, v := range args {
			if text, ok := v.(string); ok {
				params[k] = text
			}
		}
		raw, err := p.FillRecipe(params)
		if err != nil {
			return r, "", err
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return r, "", err
		}
		if r.Ack || r.Script != "" || r.Path != "" || r.Tool == "" {
			return r, "", errors.New("this preset cannot be enabled by scout")
		}
	} else {
		c := option.candidate
		for key := range args {
			if !slices.ContainsFunc(c.Args, func(arg mcpconn.CandidateArg) bool { return arg.Name == key }) {
				return r, "", errors.New("scout selected an argument outside the tool schema")
			}
		}
		in := mcprecipe.DraftInput{Server: id, Tool: c.Tool, Description: c.Description, Via: c.Gateway, Args: args, Scout: true, Format: format}
		for _, a := range c.Args {
			if a.Cursor {
				in.CursorArg, in.CursorNumber = a.Name, a.Type == "number" || a.Type == "integer"
				break
			}
		}
		var err error
		r, _, err = mcprecipe.Draft(ctx, in)
		if err != nil {
			return r, "", err
		}
	}
	r.Scout, r.Every, r.Mode = true, "30m", "digest"
	key := r.Tool
	if r.Via != nil {
		key += "@" + r.Via.Server
	}
	return r, key, nil
}

func (s *Service) saveScoutSource(ctx context.Context, c Connection, key string, r mcprecipe.Recipe, unmarked bool) (string, error) {
	return s.saveScoutSourceMode(ctx, c, key, r, unmarked, true)
}

func (s *Service) saveScoutSourceMode(ctx context.Context, c Connection, key string, r mcprecipe.Recipe, unmarked, activate bool) (string, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	cfg := map[string]string{"adaptive": "true"}
	if unmarked {
		cfg["unmarked"] = "yes"
	}
	spec, err := json.Marshal(connectors.SourceSpec{Connector: mcprecipe.ID, Recipe: raw, Config: cfg})
	if err != nil {
		return "", err
	}
	id, now, hash := "src_"+store.RandomBase32(12), msNow(s), SpecHash(spec)
	triggerKey := key + ":" + r.Trigger
	err = s.db.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		var owner string
		if err := q.QueryRow(ctx, "SELECT id FROM users WHERE id = ?"+forUpdate(s.db), c.Owner).Scan(&owner); err != nil {
			return err
		}
		var version int64
		if err := q.QueryRow(ctx, "SELECT version FROM connections WHERE id = ? AND managed = 1"+forUpdate(s.db), c.ID).Scan(&version); err != nil {
			return err
		}
		if version != c.Version {
			return ErrNotFound
		}
		var existing string
		var enabled int
		err := q.QueryRow(ctx, `SELECT d.source_id, src.enabled FROM dot_scout_sources d JOIN sources src ON src.id = d.source_id
            WHERE d.connection_id = ? AND d.tool_key = ?`, c.ID, triggerKey).Scan(&existing, &enabled)
		if errors.Is(err, sql.ErrNoRows) {
			// Earlier scouts keyed only by tool. Reuse an existing source for the same trigger, including disabled ones.
			var oldSpec string
			err = q.QueryRow(ctx, `SELECT d.source_id, src.enabled, v.spec
                FROM dot_scout_sources d JOIN sources src ON src.id = d.source_id
                JOIN source_versions v ON v.source_id = src.id AND v.hash = src.approved_version
                WHERE d.connection_id = ? AND d.tool_key = ?`, c.ID, key).Scan(&existing, &enabled, &oldSpec)
			if err == nil {
				var old connectors.SourceSpec
				var oldRecipe mcprecipe.Recipe
				if json.Unmarshal([]byte(oldSpec), &old) != nil || json.Unmarshal(old.Recipe, &oldRecipe) != nil || oldRecipe.Trigger != r.Trigger {
					err = sql.ErrNoRows
				}
			}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			id = ""
			if enabled == 1 || !activate {
				id = existing
			}
			return err
		}
		var perConnection int
		if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM dot_scout_sources d JOIN sources src ON src.id = d.source_id
            WHERE d.connection_id = ? AND src.enabled = 1`, c.ID).Scan(&perConnection); err != nil {
			return err
		}
		if activate && perConnection >= 3 {
			return ErrScoutBudget
		}
		var total int
		if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM dot_scout_sources d JOIN sources s ON d.source_id = s.id
			WHERE s.owner_id = ? AND s.enabled = 1`, c.Owner).Scan(&total); err != nil {
			return err
		}
		if total >= scoutBudget {
			return ErrScoutBudget
		}
		if _, err := q.Exec(ctx, `INSERT INTO sources (id, connection_id, owner_id, enabled, approved_version, start_mode, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'digest', ?, ?)`, id, c.ID, c.Owner, boolInt(activate), hash, now, now); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO source_state (source_id, seq, updated_at) VALUES (?, 0, ?)`, id, now); err != nil {
			return err
		}
		tools, _ := json.Marshal([]string{r.Tool})
		if _, err := q.Exec(ctx, `INSERT INTO source_versions (source_id, hash, spec, read_tools, approved_by, approved_at, created_at)
			VALUES (?, ?, ?, ?, 'dot-scout', ?, ?)`, id, hash, string(spec), string(tools), now, now); err != nil {
			return err
		}
		_, err = q.Exec(ctx, "INSERT INTO dot_scout_sources (source_id, connection_id, tool_key) VALUES (?, ?, ?)", id, c.ID, triggerKey)
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s *Service) ScoutAction(ctx context.Context, owner, id, action string) error {
	var specRaw string
	err := s.db.QueryRow(ctx, `SELECT v.spec FROM dot_scout_sources d JOIN sources src ON src.id = d.source_id
		JOIN source_versions v ON v.source_id = src.id AND v.hash = src.approved_version
		WHERE d.source_id = ? AND src.owner_id = ?`, id, owner).Scan(&specRaw)
	if err != nil {
		return err
	}
	if action == "scout_off" || action == "scout_on" {
		if err := s.SetSourceEnabled(ctx, id, action == "scout_on"); err != nil {
			return err
		}
		s.syncOwner(ctx, owner)
		return nil
	}
	var spec connectors.SourceSpec
	var r mcprecipe.Recipe
	if json.Unmarshal([]byte(specRaw), &spec) != nil || json.Unmarshal(spec.Recipe, &r) != nil {
		return errors.New("рецепт опроса не читается")
	}
	if !strings.HasPrefix(action, "scout_") {
		return ErrNotFound
	}
	switch action {
	case "scout_faster":
		r.Every = "15m"
	case "scout_slower":
		r.Every = "1h"
	default:
		return ErrNotFound
	}
	spec.Recipe, _ = json.Marshal(r)
	raw, _ := json.Marshal(spec)
	hash, err := s.ProposeVersion(ctx, id, raw, []string{r.Tool})
	if err != nil {
		return err
	}
	if err := s.ApproveVersion(ctx, id, hash, owner); err != nil {
		return err
	}
	s.syncOwner(ctx, owner)
	return nil
}

// RefreshScoutOwner applies the source bindings after a caller commits a selection toggle.
func (s *Service) RefreshScoutOwner(ctx context.Context, owner string) {
	s.syncOwner(ctx, owner)
}

// SetScoutSelectionEnabled joins a verified source toggle to the caller's choice transaction.
func (s *Service) SetScoutSelectionEnabled(ctx context.Context, q store.Q, owner, connection, source string, on bool) error {
	if on {
		var locked string
		if err := q.QueryRow(ctx, "SELECT id FROM users WHERE id=?"+forUpdate(s.db), owner).Scan(&locked); err != nil {
			return err
		}
		var total int
		if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM dot_scout_sources d JOIN sources s ON d.source_id=s.id
			WHERE s.owner_id=? AND s.enabled=1 AND s.id<>?`, owner, source).Scan(&total); err != nil {
			return err
		}
		if total >= scoutBudget {
			return ErrScoutBudget
		}
	}
	result, err := q.Exec(ctx, `UPDATE sources SET enabled=?, updated_at=? WHERE id=? AND owner_id=? AND connection_id=?
		AND id IN (SELECT source_id FROM dot_scout_sources WHERE connection_id=?)`, boolInt(on), msNow(s), source, owner, connection, connection)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return ErrNotFound
	}
	return nil
}
