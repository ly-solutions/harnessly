package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

const caseEntityInterval = 2 * time.Minute
const CaseEntityEvent = "entity.changed"

var caseIssueKey = regexp.MustCompile(`^[A-Z]{2,8}-[0-9]{1,12}$`)
var caseGitLabProject = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+$`)

type caseEntityRef struct {
	kind, host, project, key string
}

func parseCaseEntityRef(raw string) (caseEntityRef, bool) {
	raw = strings.TrimSpace(raw)
	if caseIssueKey.MatchString(raw) {
		return caseEntityRef{kind: "issue", key: raw}, true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return caseEntityRef{}, false
	}
	if strings.HasPrefix(u.Path, "/issue/") {
		key, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/issue/"), "/")
		return caseEntityRef{kind: "issue", host: u.Hostname(), key: key}, caseIssueKey.MatchString(key)
	}
	project, key, ok := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/-/merge_requests/")
	n, err := strconv.ParseUint(key, 10, 32)
	if !ok || !caseGitLabProject.MatchString(project) || strings.Contains(project, "..") || err != nil || n == 0 {
		return caseEntityRef{}, false
	}
	return caseEntityRef{kind: "mr", host: u.Hostname(), project: project, key: strconv.FormatUint(n, 10)}, true
}

type caseEntityTarget struct {
	id, owner, raw, connection string
}

type caseEntityGroup struct {
	conn                sources.Connection
	tool, kind, project string
	targets             map[string][]caseEntityTarget
}

func (s *Service) checkCaseEntities(ctx context.Context) {
	if s.d.DB == nil || s.d.Bus == nil || s.d.Sources == nil {
		return
	}
	now := store.Ms(s.d.Now())
	last := s.entitySweep.Load()
	if (last != 0 && now-last < caseEntityInterval.Milliseconds()) || !s.entitySweep.CompareAndSwap(last, now) {
		return
	}
	safego.Go("dot case entities", func() {
		ctx, cancel := context.WithTimeout(ctx, caseEntityInterval-time.Second)
		defer cancel()
		if err := s.pollCaseEntities(ctx); err != nil && ctx.Err() == nil {
			s.d.Log.Warn("dot case entity polling", "error", err)
		}
	})
}

func (s *Service) pollCaseEntities(ctx context.Context) error {
	rows, err := s.d.DB.Query(ctx, `SELECT w.id,w.user_id,w.external_ref,COALESCE(p.connection_id,'')
		FROM dot_watch_items w LEFT JOIN dot_case_entities p ON p.item_id=w.id AND p.ref=w.external_ref
		WHERE w.kind=? AND w.status=? AND w.external_ref<>'' AND COALESCE(p.closed,0)=0
		AND COALESCE(p.checked_at,0)<? ORDER BY COALESCE(p.checked_at,0),w.id LIMIT 30`,
		KindCase, StatusActive, store.Ms(s.d.Now().Add(-caseEntityInterval)))
	if err != nil {
		return err
	}
	var targets []caseEntityTarget
	for rows.Next() {
		var t caseEntityTarget
		if err := rows.Scan(&t.id, &t.owner, &t.raw, &t.connection); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}

	groups := map[string]*caseEntityGroup{}
	owners := map[string][]sources.Connection{}
	tools := map[string][]hubproto.ConnTool{}
	for _, t := range targets {
		if !s.isEnabledForUser(ctx, t.owner) {
			continue
		}
		ref, ok := parseCaseEntityRef(t.raw)
		if !ok {
			continue
		}
		conns, found := owners[t.owner]
		if !found {
			conns, err = s.d.Sources.OwnConnections(ctx, t.owner)
			if err != nil {
				return err
			}
			owners[t.owner] = conns
		}
		conn, tool := s.caseEntityConnection(ctx, conns, tools, t.connection, ref)
		if tool == "" {
			if err := s.saveCaseEntity(ctx, t, "", nil); err != nil {
				return err
			}
			continue
		}
		groupID := conn.ID + "\x00" + tool + "\x00" + ref.project
		group := groups[groupID]
		if group == nil {
			group = &caseEntityGroup{conn: conn, tool: tool, kind: ref.kind, project: ref.project, targets: map[string][]caseEntityTarget{}}
			groups[groupID] = group
		}
		group.targets[ref.key] = append(group.targets[ref.key], t)
	}
	for _, group := range groups {
		if err := s.pollCaseEntityGroup(ctx, *group); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) caseEntityConnection(ctx context.Context, conns []sources.Connection, cache map[string][]hubproto.ConnTool, previous string, ref caseEntityRef) (sources.Connection, string) {
	var fallback sources.Connection
	var fallbackTool string
	for _, c := range conns {
		if !c.Managed || c.Version <= 0 {
			continue
		}
		if u, err := url.Parse(c.Config["url"]); err == nil && u.Hostname() != "" && ref.host != "" && !strings.EqualFold(u.Hostname(), ref.host) {
			continue
		}
		catalog, ok := cache[c.ID]
		if !ok {
			catalog, _ = s.d.Sources.Tools(ctx, c.ID)
			cache[c.ID] = catalog
		}
		tool := caseEntityTool(c.Name, catalog, ref.kind)
		if tool == "" {
			continue
		}
		if c.ID == previous {
			return c, tool
		}
		if fallbackTool == "" {
			fallback, fallbackTool = c, tool
		}
	}
	return fallback, fallbackTool
}

func caseEntityTool(name string, tools []hubproto.ConnTool, kind string) string {
	for _, tool := range tools {
		switch {
		case kind == "issue" && tool.Name == "search_issues" && (strings.Contains(strings.ToLower(name), "youtrack") ||
			slices.ContainsFunc(tools, func(t hubproto.ConnTool) bool { return t.Name == "get_issue_fields_schema" })):
			if entityToolHasArg(tool, "native") {
				return "search_issues/native"
			}
			return tool.Name
		case kind == "mr" && tool.Name == "list_merge_requests" && strings.Contains(strings.ToLower(name), "gitlab") &&
			entityToolHasArg(tool, "iids") && entityToolHasArg(tool, "project_id"):
			return tool.Name
		}
	}
	for _, tool := range tools {
		if kind == "mr" && tool.Name == "get_merge_request" && strings.Contains(strings.ToLower(name), "gitlab") {
			return tool.Name
		}
	}
	return ""
}

func entityToolHasArg(tool hubproto.ConnTool, name string) bool {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(tool.InputSchema, &schema) != nil {
		return false
	}
	return schema.Properties[name] != nil
}

func caseEntityRows(raw any, field string) []any {
	if body, ok := raw.(map[string]any); ok {
		raw = body[field]
	}
	items, _ := raw.([]any)
	return items
}

func (s *Service) pollCaseEntityGroup(ctx context.Context, g caseEntityGroup) error {
	keys := make([]string, 0, len(g.targets))
	for key := range g.targets {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if g.kind == "issue" || g.tool == "list_merge_requests" {
		args := map[string]any{"limit": len(keys)}
		listField := "issuesPage"
		switch {
		case g.tool == "list_merge_requests":
			ids := make([]int, 0, len(keys))
			for _, key := range keys {
				n, _ := strconv.Atoi(key)
				ids = append(ids, n)
			}
			args = map[string]any{"project_id": g.project, "iids": ids}
			listField = "merge_requests"
		case g.tool == "search_issues/native":
			args["native"] = "issue ID: " + strings.Join(keys, ", ")
		default:
			args["query"] = "issue ID: " + strings.Join(keys, ", ")
			args["customFieldsToReturn"] = []string{"State", "Assignee"}
		}
		raw, _ := s.readCaseEntity(ctx, g, args)
		snapshots := map[string]map[string]any{}
		for _, item := range caseEntityRows(raw, listField) {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			key, _ := m["id"].(string)
			if alt, ok := m["key"].(string); ok {
				key = alt
			}
			if iid, ok := m["iid"].(float64); ok {
				key = strconv.Itoa(int(iid))
			}
			snapshots[key] = m
		}
		for _, key := range keys {
			for _, t := range g.targets[key] {
				if err := s.saveCaseEntity(ctx, t, g.conn.ID, caseEntitySnapshot(snapshots[key])); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, key := range keys {
		iid, _ := strconv.Atoi(key)
		raw, _ := s.readCaseEntity(ctx, g, map[string]any{"project_id": g.project, "merge_request_iid": iid})
		m, _ := raw.(map[string]any)
		if nested, ok := m["merge_request"].(map[string]any); ok {
			m = nested
		}
		for _, t := range g.targets[key] {
			if err := s.saveCaseEntity(ctx, t, g.conn.ID, caseEntitySnapshot(m)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) readCaseEntity(ctx context.Context, g caseEntityGroup, args map[string]any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	out, err := s.d.Sources.WatchBroker(g.conn.Owner, "dot-case", []string{g.conn.ID})(ctx, scriptbox.FilterRequest{
		Operation: "call", Connection: g.conn.ID, Target: strings.TrimSuffix(g.tool, "/native"), Args: raw,
	})
	if err != nil {
		return nil, err
	}
	return mcpconn.ToolAnswer(out)
}

type entitySnapshot struct {
	State    string `json:"state,omitempty"`
	Assignee any    `json:"assignee,omitempty"`
	Comments any    `json:"comments,omitempty"`
	Revision any    `json:"revision,omitempty"`
	Closed   bool   `json:"closed,omitempty"`
}

func caseEntitySnapshot(row map[string]any) *entitySnapshot {
	if len(row) == 0 {
		return nil
	}
	field := func(keys ...string) any {
		for _, key := range keys {
			if v, ok := row[key]; ok && v != nil {
				return v
			}
		}
		return nil
	}
	state, _ := field("state", "status").(string)
	assignee := field("assignees", "assignee")
	if fields, ok := row["customFields"].(map[string]any); ok {
		if v, ok := fields["State"].(string); ok {
			state = v
		}
		if v := fields["Assignee"]; v != nil {
			assignee = v
		}
	}
	return &entitySnapshot{State: state, Assignee: assignee, Comments: field("user_notes_count", "commentsCount", "comments"), Revision: field("updatedAt", "updated_at", "updated"),
		Closed: closedStatuses[strings.ToLower(strings.TrimSpace(state))] || field("resolvedAt", "closed_at", "merged_at") != nil}
}

func (s *Service) saveCaseEntity(ctx context.Context, t caseEntityTarget, connection string, next *entitySnapshot) error {
	now := s.d.Now()
	return s.d.DB.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		query := "SELECT status,external_ref FROM dot_watch_items WHERE id=? AND user_id=?"
		if s.d.DB.Driver() == store.Postgres {
			query += " FOR UPDATE"
		}
		var status, ref string
		switch err := q.QueryRow(ctx, query, t.id, t.owner).Scan(&status, &ref); {
		case errors.Is(err, sql.ErrNoRows):
			return nil
		case err != nil:
			return err
		case status != StatusActive || ref != t.raw:
			return nil
		}
		var prev, priorConnection string
		var priorAt int64
		err := q.QueryRow(ctx, "SELECT snapshot,connection_id,checked_at FROM dot_case_entities WHERE item_id=? AND ref=?", t.id, t.raw).Scan(&prev, &priorConnection, &priorAt)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if next == nil {
			_, err = q.Exec(ctx, `INSERT INTO dot_case_entities(item_id,ref,connection_id,checked_at) VALUES (?,?,?,?)
				ON CONFLICT(item_id) DO UPDATE SET checked_at=excluded.checked_at`, t.id, t.raw, connection, store.Ms(now))
			return err
		}
		snapshot, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if prev != "" && prev != string(snapshot) && priorConnection == connection {
			ref, _ := parseCaseEntityRef(t.raw)
			ext := ref.key
			if ref.kind == "mr" {
				ext = ref.project + "!" + ref.key
			}
			out, err := s.d.Bus.AppendTx(ctx, q, []eventbus.Event{{
				Owner: t.owner, Visibility: eventbus.VisPerson, Type: CaseEntityEvent, Source: "mcp:" + connection,
				Connection: connection, Ext: ext, Thread: "case:" + t.id, At: now, Via: []string{eventbus.ViaPoll},
				Fingerprint: eventbus.Fingerprint(CaseEntityEvent, connection, fmt.Sprintf("%s:%d", t.id, priorAt)),
				Facts:       map[string]string{"case": t.id, "state": next.State, "trigger": "entity.changed"},
			}})
			if err != nil {
				return err
			}
			if len(out) == 1 && out[0].State == eventbus.StateInvalid {
				return out[0].Err
			}
		}
		closed := 0
		if next.Closed {
			closed = 1
		}
		_, err = q.Exec(ctx, `INSERT INTO dot_case_entities(item_id,ref,connection_id,snapshot,closed,checked_at)
			VALUES (?,?,?,?,?,?) ON CONFLICT(item_id) DO UPDATE SET ref=excluded.ref,connection_id=excluded.connection_id,
			snapshot=excluded.snapshot,closed=excluded.closed,checked_at=excluded.checked_at`, t.id, t.raw, connection, string(snapshot), closed, store.Ms(now))
		return err
	})
}
