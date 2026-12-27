package connections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The tools of a connection, for the agents of the person's other machines: the machine that keeps
// the connection's keys answers them through the hub, and the keys never leave it.

// ReadTool is one tool of a connection: its name, what it does, its arguments' JSON schema, and whether it only reads.
type ReadTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	ReadOnly    bool
}

var issueTools = []ReadTool{
	{"projects", "List the projects (spaces, teams) of the tracker.", json.RawMessage(`{"type":"object","properties":{}}`), true},
	{"search_issues", "Search issues. text is free text; native is a query in the tracker's own language (JQL, YouTrack query) and wins over the other filters.",
		json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"},"mine":{"type":"boolean"},"open":{"type":"boolean"},"project":{"type":"string"},"native":{"type":"string"},"limit":{"type":"integer"}}}`), true},
	{"issue", "Read one issue by its key, with its description and last comments.",
		json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"}},"required":["key"]}`), true},
}

var issueWriteTools = []ReadTool{
	{"create_issue", "Create a new issue in a project/repository/queue.",
		json.RawMessage(`{"type":"object","properties":{"project":{"type":"string"},"title":{"type":"string"},"description":{"type":"string"},"type":{"type":"string"},"priority":{"type":"string"},"assignee":{"type":"string"},"parent":{"type":"string"},"labels":{"type":"array","items":{"type":"string"}}},"required":["project","title"]}`), false},
	{"update_issue", "Update fields or status of an existing issue by its key.",
		json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"},"title":{"type":"string"},"description":{"type":"string"},"status":{"type":"string"},"priority":{"type":"string"},"assignee":{"type":"string"},"labels":{"type":"array","items":{"type":"string"}}},"required":["key"]}`), false},
	{"comment_issue", "Add a comment to an existing issue by its key.",
		json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"},"text":{"type":"string"}},"required":["key","text"]}`), false},
}

var pageTools = []ReadTool{
	{"search_pages", "Search wiki pages. native is a query in the wiki's own language (CQL) and wins over text.",
		json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"},"project":{"type":"string"},"native":{"type":"string"},"limit":{"type":"integer"}}}`), true},
	{"page", "Read one wiki page by its id.", json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`), true},
}

var pageWriteTools = []ReadTool{
	{"create_page", "Create a new wiki page.",
		json.RawMessage(`{"type":"object","properties":{"space":{"type":"string"},"parent":{"type":"string"},"title":{"type":"string"},"body":{"type":"string"}},"required":["title"]}`), false},
	{"update_page", "Update an existing wiki page by its id. The body replaces the page's text; in Notion it is added at the end.",
		json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"title":{"type":"string"},"body":{"type":"string"}},"required":["id"]}`), false},
}

// ReadTools are the read-only tools a connection offers: issues for a tracker, pages for a wiki.
func (s *Service) ReadTools(c Conn) []ReadTool {
	var out []ReadTool
	if c.Has(Issues) {
		out = append(out, issueTools...)
	}
	if c.Has(Pages) {
		out = append(out, pageTools...)
	}
	return out
}

// Tools are all read and write tools a connection offers: issues for a tracker, pages for a wiki.
func (s *Service) Tools(c Conn) []ReadTool {
	var out []ReadTool
	if c.Has(Issues) {
		out = append(out, issueTools...)
		out = append(out, issueWriteTools...)
	}
	if c.Has(Pages) {
		out = append(out, pageTools...)
		out = append(out, pageWriteTools...)
	}
	return out
}

// CallRead makes one read of ReadTools and answers it as JSON text.
func (s *Service) CallRead(ctx context.Context, c Conn, tool string, args json.RawMessage) (string, error) {
	switch tool {
	case "projects", "search_issues", "issue", "search_pages", "page":
		return s.CallTool(ctx, c, tool, args)
	default:
		return "", fmt.Errorf("%w: no tool %q", ErrUnsupported, tool)
	}
}

// CallTool runs any read or write tool from Tools and answers it as JSON text.
func (s *Service) CallTool(ctx context.Context, c Conn, tool string, args json.RawMessage) (string, error) {
	var a struct {
		Text        string   `json:"text"`
		Mine        bool     `json:"mine"`
		Open        bool     `json:"open"`
		Project     string   `json:"project"`
		Native      string   `json:"native"`
		Limit       int      `json:"limit"`
		Key         string   `json:"key"`
		ID          string   `json:"id"`
		Title       *string  `json:"title"`
		Description *string  `json:"description"`
		Status      *string  `json:"status"`
		Type        string   `json:"type"`
		Priority    *string  `json:"priority"`
		Assignee    *string  `json:"assignee"`
		Parent      string   `json:"parent"`
		Labels      []string `json:"labels"`
		Space       string   `json:"space"`
		Body        *string  `json:"body"`
	}
	rawMap := map[string]json.RawMessage{}
	if len(args) != 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &a); err != nil {
			return "", errors.New("the arguments are not an object")
		}
		_ = json.Unmarshal(args, &rawMap)
	}
	q := Query{Text: strings.TrimSpace(a.Text), Mine: a.Mine, Open: a.Open, Project: strings.TrimSpace(a.Project), Native: strings.TrimSpace(a.Native), Limit: a.Limit}
	var out any
	var err error
	switch tool {
	case "projects", "search_issues", "issue":
		var src IssueSource
		if !c.Has(Issues) {
			return "", fmt.Errorf("%w: %s has no issues", ErrUnsupported, c.Kind)
		}
		if src, err = s.Issues(c); err != nil {
			return "", err
		}
		switch tool {
		case "projects":
			out, err = src.Projects(ctx)
		case "search_issues":
			out, err = src.Search(ctx, q)
		default:
			if a.Key = strings.TrimSpace(a.Key); a.Key == "" {
				return "", errors.New("key is required")
			}
			out, err = src.Issue(ctx, a.Key)
		}
	case "create_issue", "update_issue", "comment_issue":
		var w IssueWriter
		if !c.Has(Issues) {
			return "", fmt.Errorf("%w: %s has no issues", ErrUnsupported, c.Kind)
		}
		if w, err = s.IssueWrites(c); err != nil {
			return "", err
		}
		switch tool {
		case "create_issue":
			in := IssueCreate{Project: a.Project, Type: a.Type, Parent: a.Parent, Labels: a.Labels}
			if a.Title != nil {
				in.Title = *a.Title
			}
			if a.Description != nil {
				in.Description = *a.Description
			}
			if a.Priority != nil {
				in.Priority = *a.Priority
			}
			if a.Assignee != nil {
				in.Assignee = *a.Assignee
			}
			out, err = w.CreateIssue(ctx, in)
		case "update_issue":
			if a.Key = strings.TrimSpace(a.Key); a.Key == "" {
				return "", errors.New("key is required")
			}
			_, setLabels := rawMap["labels"]
			out, err = w.UpdateIssue(ctx, a.Key, IssueUpdate{
				Title:       a.Title,
				Description: a.Description,
				Status:      a.Status,
				Priority:    a.Priority,
				Assignee:    a.Assignee,
				Labels:      a.Labels,
				SetLabels:   setLabels,
			})
		default:
			if a.Key = strings.TrimSpace(a.Key); a.Key == "" {
				return "", errors.New("key is required")
			}
			text := a.Text
			if text == "" && a.Body != nil {
				text = *a.Body
			}
			out, err = w.CommentIssue(ctx, a.Key, text)
		}
	case "search_pages", "page":
		var src PageSource
		if !c.Has(Pages) {
			return "", fmt.Errorf("%w: %s has no pages", ErrUnsupported, c.Kind)
		}
		if src, err = s.Pages(c); err != nil {
			return "", err
		}
		if tool == "search_pages" {
			out, err = src.SearchPages(ctx, q)
		} else {
			if a.ID = strings.TrimSpace(a.ID); a.ID == "" {
				return "", errors.New("id is required")
			}
			out, err = src.Page(ctx, a.ID)
		}
	case "create_page", "update_page":
		var w PageWriter
		if !c.Has(Pages) {
			return "", fmt.Errorf("%w: %s has no pages", ErrUnsupported, c.Kind)
		}
		if w, err = s.PageWrites(c); err != nil {
			return "", err
		}
		if tool == "create_page" {
			in := PageCreate{Space: a.Space, Parent: a.Parent}
			if a.Title != nil {
				in.Title = *a.Title
			}
			if a.Body != nil {
				in.Body = *a.Body
			}
			out, err = w.CreatePage(ctx, in)
		} else {
			if a.ID = strings.TrimSpace(a.ID); a.ID == "" {
				return "", errors.New("id is required")
			}
			out, err = w.UpdatePage(ctx, a.ID, PageUpdate{Title: a.Title, Body: a.Body})
		}
	default:
		return "", fmt.Errorf("%w: no tool %q", ErrUnsupported, tool)
	}
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	if string(b) == "null" {
		b = []byte("[]")
	}
	return string(b), nil
}
