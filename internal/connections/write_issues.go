package connections

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Compile-time checks that every built-in tracker implements IssueWriter.
var (
	_ IssueWriter = (*ghClient)(nil)
	_ IssueWriter = (*glClient)(nil)
	_ IssueWriter = (*giteaClient)(nil)
	_ IssueWriter = (*jiraClient)(nil)
	_ IssueWriter = (*ytClient)(nil)
	_ IssueWriter = (*linearClient)(nil)
	_ IssueWriter = (*redmineClient)(nil)
	_ IssueWriter = (*yandexTrackerClient)(nil)
)

func ghStateOf(status string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "open", "opened", "reopen", "reopened", "todo", "doing", "in progress":
		return "open", true
	case "closed", "close", "done", "resolved", "completed":
		return "closed", true
	default:
		return "", false
	}
}

// onlyTakes refuses the fields of an issue a tracker has no place for: dropped in silence, they would look applied.
func onlyTakes(tracker string, given map[string]bool) error {
	var no []string
	for _, f := range slices.Sorted(maps.Keys(given)) {
		if given[f] {
			no = append(no, f)
		}
	}
	if len(no) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s does not take %s here: leave it out", ErrBadRequest, tracker, strings.Join(no, ", "))
}

// ---- GitHub ----

func (c *ghClient) CreateIssue(ctx context.Context, in IssueCreate) (*Issue, error) {
	repo := strings.TrimSpace(in.Project)
	title := strings.TrimSpace(in.Title)
	if !ValidRepo(repo) {
		return nil, fmt.Errorf("%w: project must be owner/repo", ErrBadRequest)
	}
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	if err := onlyTakes("GitHub", map[string]bool{"type": in.Type != "", "priority": in.Priority != "", "parent": in.Parent != ""}); err != nil {
		return nil, err
	}
	body := map[string]any{"title": title}
	if in.Description != "" {
		body["body"] = in.Description
	}
	if len(in.Labels) > 0 {
		body["labels"] = in.Labels
	}
	if a := strings.TrimPrefix(strings.TrimSpace(in.Assignee), "@"); a != "" {
		body["assignees"] = []string{a}
	}
	var raw ghIssue
	if err := c.send(ctx, http.MethodPost, "repos/"+repo+"/issues", body, &raw); err != nil {
		return nil, err
	}
	out := ghMap(&raw)
	if out.Key == "" && raw.Number > 0 {
		out.Key = repo + "#" + strconv.Itoa(raw.Number)
		out.Project = repo
	}
	return &out, nil
}

func (c *ghClient) UpdateIssue(ctx context.Context, key string, in IssueUpdate) (*Issue, error) {
	repo, num, ok := strings.Cut(strings.TrimSpace(key), "#")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || n <= 0 || !ValidRepo(repo) {
		return nil, ErrNotFound
	}
	if err := onlyTakes("GitHub", map[string]bool{"priority": in.Priority != nil}); err != nil {
		return nil, err
	}
	body := map[string]any{}
	if in.Title != nil {
		body["title"] = *in.Title
	}
	if in.Description != nil {
		body["body"] = *in.Description
	}
	if in.Status != nil {
		st, ok := ghStateOf(*in.Status)
		if !ok {
			return nil, fmt.Errorf("%w: status must be open or closed", ErrBadRequest)
		}
		body["state"] = st
	}
	if in.SetLabels {
		labels := in.Labels
		if labels == nil {
			labels = []string{}
		}
		body["labels"] = labels
	}
	if in.Assignee != nil {
		a := strings.TrimPrefix(strings.TrimSpace(*in.Assignee), "@")
		if a == "" {
			body["assignees"] = []string{}
		} else {
			body["assignees"] = []string{a}
		}
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	var raw ghIssue
	if err := c.send(ctx, http.MethodPatch, "repos/"+repo+"/issues/"+strconv.Itoa(n), body, &raw); err != nil {
		return nil, err
	}
	out := ghMap(&raw)
	if out.Key == "" {
		out.Key = repo + "#" + strconv.Itoa(n)
		out.Project = repo
	}
	return &out, nil
}

func (c *ghClient) CommentIssue(ctx context.Context, key, text string) (*Comment, error) {
	repo, num, ok := strings.Cut(strings.TrimSpace(key), "#")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || n <= 0 || !ValidRepo(repo) {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: comment text is required", ErrBadRequest)
	}
	var cm struct {
		ID        int64   `json:"id"`
		Body      string  `json:"body"`
		CreatedAt string  `json:"created_at"`
		User      *ghUser `json:"user"`
	}
	if err := c.send(ctx, http.MethodPost, "repos/"+repo+"/issues/"+strconv.Itoa(n)+"/comments", map[string]string{"body": text}, &cm); err != nil {
		return nil, err
	}
	return &Comment{ID: strconv.FormatInt(cm.ID, 10), Author: cm.User.person(), Text: cm.Body, Created: ParseTime(cm.CreatedAt)}, nil
}

// ---- GitLab ----

func (c *glClient) lookupUserID(ctx context.Context, login string) (int, bool) {
	login = strings.TrimPrefix(strings.TrimSpace(login), "@")
	if login == "" {
		return 0, false
	}
	if id, err := strconv.Atoi(login); err == nil && id > 0 {
		return id, true
	}
	var users []glUser
	if _, err := c.get(ctx, "users", Q("username", login), &users); err == nil && len(users) > 0 && users[0].ID > 0 {
		return users[0].ID, true
	}
	return 0, false
}

func (c *glClient) CreateIssue(ctx context.Context, in IssueCreate) (*Issue, error) {
	project := strings.Trim(strings.TrimSpace(in.Project), "/")
	title := strings.TrimSpace(in.Title)
	if project == "" {
		return nil, fmt.Errorf("%w: project is required", ErrBadRequest)
	}
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	body := map[string]any{"title": title}
	if in.Description != "" {
		body["description"] = in.Description
	}
	if len(in.Labels) > 0 {
		body["labels"] = strings.Join(in.Labels, ",")
	}
	if in.Type != "" {
		body["issue_type"] = strings.ToLower(strings.TrimSpace(in.Type))
	}
	if err := onlyTakes("GitLab", map[string]bool{"priority": in.Priority != "", "parent": in.Parent != ""}); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Assignee) != "" {
		id, ok := c.lookupUserID(ctx, in.Assignee)
		if !ok {
			return nil, fmt.Errorf("%w: no GitLab user %q", ErrBadRequest, in.Assignee)
		}
		body["assignee_ids"] = []int{id}
	}
	var raw glIssue
	if err := c.send(ctx, http.MethodPost, "projects/"+url.PathEscape(project)+"/issues", "", body, &raw); err != nil {
		return nil, err
	}
	out := c.issue(&raw)
	if out.Project == "" {
		out.Project = project
		out.Key = project + "#" + strconv.Itoa(raw.IID)
	}
	return &out, nil
}

func (c *glClient) UpdateIssue(ctx context.Context, key string, in IssueUpdate) (*Issue, error) {
	project, iid, ok := strings.Cut(strings.TrimSpace(key), "#")
	if n, err := strconv.Atoi(iid); !ok || project == "" || err != nil || n <= 0 {
		return nil, ErrNotFound
	}
	project = strings.Trim(project, "/")
	if err := onlyTakes("GitLab", map[string]bool{"priority": in.Priority != nil}); err != nil {
		return nil, err
	}
	body := map[string]any{}
	if in.Title != nil {
		body["title"] = *in.Title
	}
	if in.Description != nil {
		body["description"] = *in.Description
	}
	if in.Status != nil {
		st, ok := ghStateOf(*in.Status)
		if !ok {
			return nil, fmt.Errorf("%w: status must be open or closed", ErrBadRequest)
		}
		if st == "closed" {
			body["state_event"] = "close"
		} else {
			body["state_event"] = "reopen"
		}
	}
	if in.SetLabels {
		body["labels"] = strings.Join(in.Labels, ",")
	}
	if in.Assignee != nil {
		if strings.TrimSpace(*in.Assignee) == "" {
			body["assignee_ids"] = []int{}
		} else if id, ok := c.lookupUserID(ctx, *in.Assignee); ok {
			body["assignee_ids"] = []int{id}
		} else {
			return nil, fmt.Errorf("%w: no GitLab user %q", ErrBadRequest, *in.Assignee)
		}
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	var raw glIssue
	if err := c.send(ctx, http.MethodPut, "projects/"+url.PathEscape(project)+"/issues/"+iid, "", body, &raw); err != nil {
		return nil, err
	}
	out := c.issue(&raw)
	if out.Project == "" {
		out.Project = project
		out.Key = project + "#" + iid
	}
	return &out, nil
}

func (c *glClient) CommentIssue(ctx context.Context, key, text string) (*Comment, error) {
	project, iid, ok := strings.Cut(strings.TrimSpace(key), "#")
	if n, err := strconv.Atoi(iid); !ok || project == "" || err != nil || n <= 0 {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: comment text is required", ErrBadRequest)
	}
	var note struct {
		ID        int     `json:"id"`
		Body      string  `json:"body"`
		CreatedAt string  `json:"created_at"`
		Author    *glUser `json:"author"`
	}
	if err := c.send(ctx, http.MethodPost, "projects/"+url.PathEscape(strings.Trim(project, "/"))+"/issues/"+iid+"/notes", "", map[string]string{"body": text}, &note); err != nil {
		return nil, err
	}
	return &Comment{ID: strconv.Itoa(note.ID), Author: c.person(note.Author), Text: note.Body, Created: ParseTime(note.CreatedAt)}, nil
}

// ---- Gitea / Forgejo ----

func (c *giteaClient) send(ctx context.Context, method, path string, body, out any) error {
	if c.token == "" {
		return ErrDenied
	}
	_, err := c.h.JSON(ctx, Request{Method: method, URL: c.api(path), Header: Header("Authorization", "token "+c.token), Body: body}, out)
	return err
}

func (c *giteaClient) CreateIssue(ctx context.Context, in IssueCreate) (*Issue, error) {
	repo := strings.TrimSpace(in.Project)
	title := strings.TrimSpace(in.Title)
	if !ValidRepo(repo) {
		return nil, fmt.Errorf("%w: project must be owner/repo", ErrBadRequest)
	}
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	if err := onlyTakes("Gitea", map[string]bool{"type": in.Type != "", "priority": in.Priority != "", "parent": in.Parent != "", "labels": len(in.Labels) > 0}); err != nil {
		return nil, err
	}
	body := map[string]any{"title": title}
	if in.Description != "" {
		body["body"] = in.Description
	}
	if a := strings.TrimPrefix(strings.TrimSpace(in.Assignee), "@"); a != "" {
		body["assignees"] = []string{a}
	}
	var raw giteaIssue
	if err := c.send(ctx, http.MethodPost, "repos/"+repo+"/issues", body, &raw); err != nil {
		return nil, err
	}
	out := c.issue(raw)
	if raw.Repo == nil && raw.Number > 0 {
		out.Key = fmt.Sprintf("%s#%d", repo, raw.Number)
		out.Project = repo
	}
	return &out, nil
}

func (c *giteaClient) UpdateIssue(ctx context.Context, key string, in IssueUpdate) (*Issue, error) {
	repo, num, ok := strings.Cut(strings.TrimSpace(key), "#")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || n <= 0 || !ValidRepo(repo) {
		return nil, ErrNotFound
	}
	body := map[string]any{}
	if in.Title != nil {
		body["title"] = *in.Title
	}
	if in.Description != nil {
		body["body"] = *in.Description
	}
	if in.Status != nil {
		st, ok := ghStateOf(*in.Status)
		if !ok {
			return nil, fmt.Errorf("%w: status must be open or closed", ErrBadRequest)
		}
		body["state"] = st
	}
	if err := onlyTakes("Gitea", map[string]bool{"priority": in.Priority != nil, "labels": in.SetLabels}); err != nil {
		return nil, err
	}
	if in.Assignee != nil {
		a := strings.TrimPrefix(strings.TrimSpace(*in.Assignee), "@")
		if a == "" {
			body["assignees"] = []string{}
		} else {
			body["assignees"] = []string{a}
		}
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	var raw giteaIssue
	if err := c.send(ctx, http.MethodPatch, "repos/"+repo+"/issues/"+strconv.Itoa(n), body, &raw); err != nil {
		return nil, err
	}
	out := c.issue(raw)
	if raw.Repo == nil {
		out.Key = fmt.Sprintf("%s#%d", repo, n)
		out.Project = repo
	}
	return &out, nil
}

func (c *giteaClient) CommentIssue(ctx context.Context, key, text string) (*Comment, error) {
	repo, num, ok := strings.Cut(strings.TrimSpace(key), "#")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || n <= 0 || !ValidRepo(repo) {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: comment text is required", ErrBadRequest)
	}
	var cm struct {
		ID      int64      `json:"id"`
		Body    string     `json:"body"`
		User    *giteaUser `json:"user"`
		Created string     `json:"created_at"`
	}
	if err := c.send(ctx, http.MethodPost, "repos/"+repo+"/issues/"+strconv.Itoa(n)+"/comments", map[string]string{"body": text}, &cm); err != nil {
		return nil, err
	}
	return &Comment{ID: strconv.FormatInt(cm.ID, 10), Author: cm.User.person(), Text: cm.Body, Created: ParseTime(cm.Created)}, nil
}

// ---- Jira ----

func (c *jiraClient) textDoc(s string) any {
	if !c.cloud {
		return s
	}
	paras := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	content := make([]any, 0, len(paras))
	for _, line := range paras {
		if line == "" {
			content = append(content, map[string]any{"type": "paragraph", "content": []any{}})
		} else {
			content = append(content, map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": line}}})
		}
	}
	return map[string]any{"type": "doc", "version": 1, "content": content}
}

func (c *jiraClient) CreateIssue(ctx context.Context, in IssueCreate) (*Issue, error) {
	project := strings.TrimSpace(in.Project)
	title := strings.TrimSpace(in.Title)
	if project == "" {
		return nil, fmt.Errorf("%w: project is required", ErrBadRequest)
	}
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	issueType := strings.TrimSpace(in.Type)
	if issueType == "" {
		issueType = "Task"
	}
	fields := map[string]any{
		"project":   map[string]string{"key": project},
		"summary":   title,
		"issuetype": map[string]string{"name": issueType},
	}
	if in.Description != "" {
		fields["description"] = c.textDoc(in.Description)
	}
	if len(in.Labels) > 0 {
		fields["labels"] = in.Labels
	}
	if in.Priority != "" {
		fields["priority"] = map[string]string{"name": strings.TrimSpace(in.Priority)}
	}
	if in.Parent != "" {
		fields["parent"] = map[string]string{"key": strings.TrimSpace(in.Parent)}
	}
	if a := strings.TrimSpace(in.Assignee); a != "" {
		if c.cloud {
			fields["assignee"] = map[string]string{"accountId": a}
		} else {
			fields["assignee"] = map[string]string{"name": a}
		}
	}
	var created struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if _, err := c.call(ctx, http.MethodPost, c.api("issue"), map[string]any{"fields": fields}, &created); err != nil {
		return nil, err
	}
	if iss, err := c.Issue(ctx, created.Key); err == nil {
		return iss, nil
	}
	return &Issue{
		Key:         created.Key,
		ID:          created.ID,
		Title:       title,
		Project:     project,
		URL:         Join(c.conn.BaseURL, "/browse/"+created.Key),
		Description: in.Description,
		Status:      Status{Category: Todo},
	}, nil
}

func (c *jiraClient) UpdateIssue(ctx context.Context, key string, in IssueUpdate) (*Issue, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, ErrNotFound
	}
	fields := map[string]any{}
	if in.Title != nil {
		fields["summary"] = *in.Title
	}
	if in.Description != nil {
		fields["description"] = c.textDoc(*in.Description)
	}
	if in.SetLabels {
		labels := in.Labels
		if labels == nil {
			labels = []string{}
		}
		fields["labels"] = labels
	}
	if in.Priority != nil {
		fields["priority"] = map[string]string{"name": strings.TrimSpace(*in.Priority)}
	}
	if in.Assignee != nil {
		a := strings.TrimSpace(*in.Assignee)
		if a == "" {
			fields["assignee"] = nil
		} else if c.cloud {
			fields["assignee"] = map[string]string{"accountId": a}
		} else {
			fields["assignee"] = map[string]string{"name": a}
		}
	}
	if len(fields) == 0 && in.Status == nil {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	if len(fields) > 0 {
		if _, err := c.call(ctx, http.MethodPut, c.api("issue/"+url.PathEscape(key)), map[string]any{"fields": fields}, nil); err != nil {
			return nil, err
		}
	}
	if in.Status != nil {
		want := strings.TrimSpace(*in.Status)
		var tr struct {
			Transitions []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				To   struct {
					Name string `json:"name"`
				} `json:"to"`
			} `json:"transitions"`
		}
		if _, err := c.call(ctx, http.MethodGet, c.api("issue/"+url.PathEscape(key)+"/transitions"), nil, &tr); err != nil {
			return nil, err
		}
		tid := ""
		for _, t := range tr.Transitions {
			if strings.EqualFold(t.Name, want) || strings.EqualFold(t.To.Name, want) {
				tid = t.ID
				break
			}
		}
		if tid == "" {
			return nil, fmt.Errorf("%w: no transition to %q", ErrBadRequest, want)
		}
		if _, err := c.call(ctx, http.MethodPost, c.api("issue/"+url.PathEscape(key)+"/transitions"), map[string]any{"transition": map[string]string{"id": tid}}, nil); err != nil {
			return nil, err
		}
	}
	return c.Issue(ctx, key)
}

func (c *jiraClient) CommentIssue(ctx context.Context, key, text string) (*Comment, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: comment text is required", ErrBadRequest)
	}
	var cm struct {
		ID      string    `json:"id"`
		Author  *jiraUser `json:"author"`
		Created string    `json:"created"`
	}
	if _, err := c.call(ctx, http.MethodPost, c.api("issue/"+url.PathEscape(key)+"/comment"), map[string]any{"body": c.textDoc(text)}, &cm); err != nil {
		return nil, err
	}
	return &Comment{ID: cm.ID, Author: cm.Author.person(), Text: text, Created: ParseTime(cm.Created)}, nil
}

// ---- YouTrack ----

func (c *ytClient) post(ctx context.Context, path, query string, body, out any) error {
	if c.token == "" {
		return ErrDenied
	}
	u := Join(c.base, "api/"+path)
	if query != "" {
		u += "?" + query
	}
	_, err := c.h.JSON(ctx, Request{Method: http.MethodPost, URL: u, Header: Header("Authorization", Bearer(c.token)), Body: body}, out)
	return err
}

func (c *ytClient) projectID(ctx context.Context, project string) (string, error) {
	var list []struct {
		ID        string `json:"id"`
		ShortName string `json:"shortName"`
		Name      string `json:"name"`
	}
	if err := c.get(ctx, "admin/projects", Q("fields", "id,shortName,name", "$top", "200"), &list); err != nil {
		return "", err
	}
	for _, p := range list {
		if strings.EqualFold(p.ShortName, project) || p.ID == project || strings.EqualFold(p.Name, project) {
			return p.ID, nil
		}
	}
	return "", fmt.Errorf("%w: project %q not found", ErrNotFound, project)
}

// requiredFields are the project's fields that cannot be empty and have no default (HRN wants a State): an issue
// created without them is refused with 400. Type takes the asked type; any other field its default or, for a state,
// the first unresolved value. A field whose value cannot be chosen is left out, and YouTrack's refusal says which.
func (c *ytClient) requiredFields(ctx context.Context, pid string, in IssueCreate) []map[string]any {
	var fields []struct {
		Type          string `json:"$type"`
		CanBeEmpty    bool   `json:"canBeEmpty"`
		DefaultValues []struct {
			Name string `json:"name"`
		} `json:"defaultValues"`
		Field struct {
			Name      string `json:"name"`
			FieldType struct {
				IsMultiValue bool `json:"isMultiValue"`
			} `json:"fieldType"`
		} `json:"field"`
		Bundle struct {
			Values []struct {
				Name       string `json:"name"`
				IsResolved bool   `json:"isResolved"`
				Archived   bool   `json:"archived"`
			} `json:"values"`
		} `json:"bundle"`
	}
	if c.get(ctx, "admin/projects/"+pid+"/customFields",
		Q("fields", "$type,canBeEmpty,defaultValues(name),field(name,fieldType(isMultiValue)),bundle(values(name,isResolved,archived))", "$top", "100"), &fields) != nil {
		return nil
	}
	issueType := map[string]string{
		"EnumProjectCustomField":    "SingleEnumIssueCustomField",
		"StateProjectCustomField":   "StateIssueCustomField",
		"OwnedProjectCustomField":   "SingleOwnedIssueCustomField",
		"VersionProjectCustomField": "SingleVersionIssueCustomField",
		"BuildProjectCustomField":   "SingleBuildIssueCustomField",
	}
	var out []map[string]any
	for _, f := range fields {
		kind, ok := issueType[f.Type]
		if f.CanBeEmpty || len(f.DefaultValues) > 0 || f.Field.FieldType.IsMultiValue || !ok {
			continue
		}
		value := ""
		if strings.EqualFold(f.Field.Name, "Type") {
			value = strings.TrimSpace(in.Type)
		}
		for _, v := range f.Bundle.Values {
			if value != "" {
				break
			}
			if !v.Archived && !v.IsResolved {
				value = v.Name
			}
		}
		if value == "" {
			continue
		}
		out = append(out, map[string]any{"$type": kind, "name": f.Field.Name, "value": map[string]string{"name": value}})
	}
	return out
}

func (c *ytClient) runCommand(ctx context.Context, key, query string) error {
	if strings.TrimSpace(query) == "" {
		return nil
	}
	return c.post(ctx, "commands", "", map[string]any{
		"query":  query,
		"issues": []map[string]string{{"idReadable": key}},
	}, nil)
}

func ytCommandValue(v string) string {
	v = strings.TrimSpace(v)
	if strings.ContainsAny(v, " \t") {
		return "{" + v + "}"
	}
	return v
}

func (c *ytClient) CreateIssue(ctx context.Context, in IssueCreate) (*Issue, error) {
	project := strings.TrimSpace(in.Project)
	title := strings.TrimSpace(in.Title)
	if project == "" {
		return nil, fmt.Errorf("%w: project is required", ErrBadRequest)
	}
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	pid, err := c.projectID(ctx, project)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"project": map[string]string{"id": pid},
		"summary": title,
	}
	if in.Description != "" {
		body["description"] = in.Description
	}
	if required := c.requiredFields(ctx, pid, in); len(required) > 0 {
		body["customFields"] = required
	}
	var raw ytIssue
	if err := c.post(ctx, "issues", Q("fields", ytIssueFields), body, &raw); err != nil {
		return nil, err
	}
	var cmds []string
	if in.Type != "" {
		cmds = append(cmds, "Type "+ytCommandValue(in.Type))
	}
	if in.Priority != "" {
		cmds = append(cmds, "Priority "+ytCommandValue(in.Priority))
	}
	if in.Assignee != "" {
		cmds = append(cmds, "Assignee "+ytCommandValue(in.Assignee))
	}
	for _, l := range in.Labels {
		if strings.TrimSpace(l) != "" {
			cmds = append(cmds, "tag "+ytCommandValue(l))
		}
	}
	if in.Parent != "" {
		cmds = append(cmds, "subtask of "+strings.TrimSpace(in.Parent))
	}
	if len(cmds) > 0 && raw.IDReadable != "" {
		if err := c.runCommand(ctx, raw.IDReadable, strings.Join(cmds, " ")); err != nil {
			// The issue is there: without its key a second try would make another one.
			return nil, fmt.Errorf("%w: the issue %s was created, but its other fields were not set: update it, do not create it again", err, raw.IDReadable)
		}
		if refreshed, err := c.Issue(ctx, raw.IDReadable); err == nil {
			return refreshed, nil
		}
	}
	out := c.issue(&raw)
	return &out, nil
}

func (c *ytClient) UpdateIssue(ctx context.Context, key string, in IssueUpdate) (*Issue, error) {
	key = strings.TrimSpace(key)
	if !ytIssueRe.MatchString(key) {
		return nil, ErrNotFound
	}
	body := map[string]any{}
	if in.Title != nil {
		body["summary"] = *in.Title
	}
	if in.Description != nil {
		body["description"] = *in.Description
	}
	var cmds []string
	if in.Status != nil {
		cmds = append(cmds, "State "+ytCommandValue(*in.Status))
	}
	if in.Priority != nil {
		cmds = append(cmds, "Priority "+ytCommandValue(*in.Priority))
	}
	if in.Assignee != nil {
		a := strings.TrimSpace(*in.Assignee)
		if a == "" {
			cmds = append(cmds, "Assignee Unassigned")
		} else {
			cmds = append(cmds, "Assignee "+ytCommandValue(a))
		}
	}
	if in.SetLabels {
		// The labels given replace the issue's, as in the other trackers.
		now, err := c.Issue(ctx, key)
		if err != nil {
			return nil, err
		}
		has := func(list []string, l string) bool {
			return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(l)) })
		}
		for _, l := range now.Labels {
			if !has(in.Labels, l) {
				cmds = append(cmds, "untag "+ytCommandValue(l))
			}
		}
		for _, l := range in.Labels {
			if strings.TrimSpace(l) != "" && !has(now.Labels, l) {
				cmds = append(cmds, "tag "+ytCommandValue(l))
			}
		}
		if len(body) == 0 && len(cmds) == 0 {
			return now, nil
		}
	}
	if len(body) == 0 && len(cmds) == 0 {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	var raw ytIssue
	if len(body) > 0 {
		if err := c.post(ctx, "issues/"+url.PathEscape(key), Q("fields", ytIssueFields), body, &raw); err != nil {
			return nil, err
		}
	}
	if len(cmds) > 0 {
		if err := c.runCommand(ctx, key, strings.Join(cmds, " ")); err != nil {
			return nil, err
		}
		return c.Issue(ctx, key)
	}
	out := c.issue(&raw)
	return &out, nil
}

func (c *ytClient) CommentIssue(ctx context.Context, key, text string) (*Comment, error) {
	key = strings.TrimSpace(key)
	if !ytIssueRe.MatchString(key) {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: comment text is required", ErrBadRequest)
	}
	var cm struct {
		ID      string  `json:"id"`
		Text    string  `json:"text"`
		Created int64   `json:"created"`
		Author  *ytUser `json:"author"`
	}
	if err := c.post(ctx, "issues/"+url.PathEscape(key)+"/comments", Q("fields", "id,text,created,author(login,fullName,avatarUrl)"), map[string]string{"text": text}, &cm); err != nil {
		return nil, err
	}
	return &Comment{ID: cm.ID, Author: c.person(cm.Author), Text: cm.Text, Created: Millis(cm.Created)}, nil
}

// ---- Linear ----

func linearPriorityNum(p string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "1", "urgent":
		return 1, true
	case "2", "high":
		return 2, true
	case "3", "medium", "normal":
		return 3, true
	case "4", "low":
		return 4, true
	case "0", "none":
		return 0, true
	default:
		return 0, false
	}
}

func (c *linearClient) teamID(ctx context.Context, project string) (string, error) {
	var out struct {
		Teams struct {
			Nodes []struct {
				ID   string `json:"id"`
				Key  string `json:"key"`
				Name string `json:"name"`
			} `json:"nodes"`
		} `json:"teams"`
	}
	if err := c.gql(ctx, "query { teams(first: 100) { nodes { id key name } } }", nil, &out); err != nil {
		return "", err
	}
	for _, t := range out.Teams.Nodes {
		if strings.EqualFold(t.Key, project) || t.ID == project || strings.EqualFold(t.Name, project) {
			return t.ID, nil
		}
	}
	return "", fmt.Errorf("%w: team %q not found", ErrNotFound, project)
}

func (c *linearClient) CreateIssue(ctx context.Context, in IssueCreate) (*Issue, error) {
	project := strings.TrimSpace(in.Project)
	title := strings.TrimSpace(in.Title)
	if project == "" {
		return nil, fmt.Errorf("%w: project (team key) is required", ErrBadRequest)
	}
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	if err := onlyTakes("Linear", map[string]bool{"type": in.Type != "", "assignee": in.Assignee != "", "parent": in.Parent != "", "labels": len(in.Labels) > 0}); err != nil {
		return nil, err
	}
	tid, err := c.teamID(ctx, project)
	if err != nil {
		return nil, err
	}
	input := map[string]any{"teamId": tid, "title": title}
	if in.Description != "" {
		input["description"] = in.Description
	}
	if in.Priority != "" {
		p, ok := linearPriorityNum(in.Priority)
		if !ok {
			return nil, fmt.Errorf("%w: unknown priority %q", ErrBadRequest, in.Priority)
		}
		input["priority"] = p
	}
	var out struct {
		IssueCreate struct {
			Success bool         `json:"success"`
			Issue   *linearIssue `json:"issue"`
		} `json:"issueCreate"`
	}
	q := "mutation($input: IssueCreateInput!) { issueCreate(input: $input) { success issue { " + linearIssueFields + " } } }"
	if err := c.gql(ctx, q, map[string]any{"input": input}, &out); err != nil {
		return nil, err
	}
	if out.IssueCreate.Issue == nil {
		return nil, fmt.Errorf("%w: linear did not return the created issue", ErrUnreachable)
	}
	iss := linearMap(out.IssueCreate.Issue)
	return &iss, nil
}

func (c *linearClient) UpdateIssue(ctx context.Context, key string, in IssueUpdate) (*Issue, error) {
	key = strings.ToUpper(strings.TrimSpace(key))
	if !linearKeyRe.MatchString(key) {
		return nil, ErrNotFound
	}
	if err := onlyTakes("Linear", map[string]bool{"assignee": in.Assignee != nil, "labels": in.SetLabels}); err != nil {
		return nil, err
	}
	var lookup struct {
		Issue *struct {
			ID   string `json:"id"`
			Team *struct {
				States struct {
					Nodes []struct {
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"nodes"`
				} `json:"states"`
			} `json:"team"`
		} `json:"issue"`
	}
	if err := c.gql(ctx, "query($id: String!) { issue(id: $id) { id team { states { nodes { id name } } } } }", map[string]any{"id": key}, &lookup); err != nil {
		return nil, err
	}
	if lookup.Issue == nil {
		return nil, ErrNotFound
	}
	input := map[string]any{}
	if in.Title != nil {
		input["title"] = *in.Title
	}
	if in.Description != nil {
		input["description"] = *in.Description
	}
	if in.Priority != nil {
		p, ok := linearPriorityNum(*in.Priority)
		if !ok {
			return nil, fmt.Errorf("%w: unknown priority %q", ErrBadRequest, *in.Priority)
		}
		input["priority"] = p
	}
	if in.Status != nil {
		want := strings.TrimSpace(*in.Status)
		stateID := ""
		if lookup.Issue.Team != nil {
			for _, s := range lookup.Issue.Team.States.Nodes {
				if strings.EqualFold(s.Name, want) {
					stateID = s.ID
					break
				}
			}
		}
		if stateID == "" {
			return nil, fmt.Errorf("%w: state %q not found", ErrBadRequest, want)
		}
		input["stateId"] = stateID
	}
	if len(input) == 0 {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	var out struct {
		IssueUpdate struct {
			Success bool         `json:"success"`
			Issue   *linearIssue `json:"issue"`
		} `json:"issueUpdate"`
	}
	q := "mutation($id: String!, $input: IssueUpdateInput!) { issueUpdate(id: $id, input: $input) { success issue { " + linearIssueFields + " } } }"
	if err := c.gql(ctx, q, map[string]any{"id": lookup.Issue.ID, "input": input}, &out); err != nil {
		return nil, err
	}
	if out.IssueUpdate.Issue == nil {
		return nil, fmt.Errorf("%w: linear did not return the updated issue", ErrUnreachable)
	}
	iss := linearMap(out.IssueUpdate.Issue)
	return &iss, nil
}

func (c *linearClient) CommentIssue(ctx context.Context, key, text string) (*Comment, error) {
	key = strings.ToUpper(strings.TrimSpace(key))
	if !linearKeyRe.MatchString(key) {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: comment text is required", ErrBadRequest)
	}
	var lookup struct {
		Issue *struct {
			ID string `json:"id"`
		} `json:"issue"`
	}
	if err := c.gql(ctx, "query($id: String!) { issue(id: $id) { id } }", map[string]any{"id": key}, &lookup); err != nil {
		return nil, err
	}
	if lookup.Issue == nil {
		return nil, ErrNotFound
	}
	var out struct {
		CommentCreate struct {
			Comment *struct {
				ID        string      `json:"id"`
				Body      string      `json:"body"`
				CreatedAt string      `json:"createdAt"`
				User      *linearUser `json:"user"`
			} `json:"comment"`
		} `json:"commentCreate"`
	}
	q := "mutation($input: CommentCreateInput!) { commentCreate(input: $input) { comment { id body createdAt user { " + linearUserFields + " } } } }"
	if err := c.gql(ctx, q, map[string]any{"input": map[string]string{"issueId": lookup.Issue.ID, "body": text}}, &out); err != nil {
		return nil, err
	}
	if out.CommentCreate.Comment == nil {
		return nil, fmt.Errorf("%w: linear did not return the comment", ErrUnreachable)
	}
	cm := out.CommentCreate.Comment
	return &Comment{ID: cm.ID, Author: cm.User.person(), Text: cm.Body, Created: ParseTime(cm.CreatedAt)}, nil
}

// ---- Redmine ----

func (c *redmineClient) send(ctx context.Context, method, path string, body, out any) error {
	r := c.req(path)
	r.Method = method
	r.Body = body
	_, err := c.h.JSON(ctx, r, out)
	return err
}

func (c *redmineClient) CreateIssue(ctx context.Context, in IssueCreate) (*Issue, error) {
	project := strings.TrimSpace(in.Project)
	title := strings.TrimSpace(in.Title)
	if project == "" {
		return nil, fmt.Errorf("%w: project is required", ErrBadRequest)
	}
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	if err := onlyTakes("Redmine", map[string]bool{"type": in.Type != "", "priority": in.Priority != "", "assignee": in.Assignee != "", "labels": len(in.Labels) > 0}); err != nil {
		return nil, err
	}
	issue := map[string]any{"project_id": project, "subject": title}
	if in.Description != "" {
		issue["description"] = in.Description
	}
	if p := strings.TrimPrefix(strings.TrimSpace(in.Parent), "#"); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			issue["parent_issue_id"] = n
		}
	}
	var out struct {
		Issue redmineIssue `json:"issue"`
	}
	if err := c.send(ctx, http.MethodPost, "/issues.json", map[string]any{"issue": issue}, &out); err != nil {
		return nil, err
	}
	it := c.issue(out.Issue, c.closedStatuses(ctx))
	return &it, nil
}

func (c *redmineClient) UpdateIssue(ctx context.Context, key string, in IssueUpdate) (*Issue, error) {
	id := strings.TrimPrefix(strings.TrimSpace(key), "#")
	if n, err := strconv.Atoi(id); err != nil || n <= 0 {
		return nil, ErrNotFound
	}
	if err := onlyTakes("Redmine", map[string]bool{"priority": in.Priority != nil, "assignee": in.Assignee != nil, "labels": in.SetLabels}); err != nil {
		return nil, err
	}
	issue := map[string]any{}
	if in.Title != nil {
		issue["subject"] = *in.Title
	}
	if in.Description != nil {
		issue["description"] = *in.Description
	}
	if in.Status != nil {
		want := strings.TrimSpace(*in.Status)
		var st struct {
			Statuses []struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
			} `json:"issue_statuses"`
		}
		if _, err := c.h.JSON(ctx, c.req("/issue_statuses.json"), &st); err != nil {
			return nil, err
		}
		sid := 0
		for _, s := range st.Statuses {
			if strings.EqualFold(s.Name, want) {
				sid = s.ID
				break
			}
		}
		if sid == 0 {
			return nil, fmt.Errorf("%w: status %q not found", ErrBadRequest, want)
		}
		issue["status_id"] = sid
	}
	if len(issue) == 0 {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	if err := c.send(ctx, http.MethodPut, "/issues/"+id+".json", map[string]any{"issue": issue}, nil); err != nil {
		return nil, err
	}
	return c.Issue(ctx, id)
}

func (c *redmineClient) CommentIssue(ctx context.Context, key, text string) (*Comment, error) {
	id := strings.TrimPrefix(strings.TrimSpace(key), "#")
	if n, err := strconv.Atoi(id); err != nil || n <= 0 {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: comment text is required", ErrBadRequest)
	}
	if err := c.send(ctx, http.MethodPut, "/issues/"+id+".json", map[string]any{"issue": map[string]string{"notes": text}}, nil); err != nil {
		return nil, err
	}
	return &Comment{Text: text, Created: time.Now().UTC()}, nil
}

// ---- Yandex Tracker ----

func (c *yandexTrackerClient) CreateIssue(ctx context.Context, in IssueCreate) (*Issue, error) {
	queue := strings.TrimSpace(in.Project)
	title := strings.TrimSpace(in.Title)
	if queue == "" {
		return nil, fmt.Errorf("%w: project (queue) is required", ErrBadRequest)
	}
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	body := map[string]any{"queue": queue, "summary": title}
	if in.Description != "" {
		body["description"] = in.Description
	}
	if in.Type != "" {
		body["type"] = strings.TrimSpace(in.Type)
	}
	if in.Priority != "" {
		body["priority"] = strings.TrimSpace(in.Priority)
	}
	if in.Assignee != "" {
		body["assignee"] = strings.TrimSpace(in.Assignee)
	}
	if len(in.Labels) > 0 {
		body["tags"] = in.Labels
	}
	if in.Parent != "" {
		body["parent"] = strings.TrimSpace(in.Parent)
	}
	var raw yandexIssue
	if _, err := c.h.JSON(ctx, c.req(http.MethodPost, "issues", body), &raw); err != nil {
		return nil, err
	}
	out := c.issue(raw)
	return &out, nil
}

func (c *yandexTrackerClient) UpdateIssue(ctx context.Context, key string, in IssueUpdate) (*Issue, error) {
	key = strings.ToUpper(strings.TrimSpace(key))
	if !yandexKeyRe.MatchString(key) {
		return nil, ErrNotFound
	}
	body := map[string]any{}
	if in.Title != nil {
		body["summary"] = *in.Title
	}
	if in.Description != nil {
		body["description"] = *in.Description
	}
	if in.Priority != nil {
		body["priority"] = strings.TrimSpace(*in.Priority)
	}
	if in.Assignee != nil {
		a := strings.TrimSpace(*in.Assignee)
		if a == "" {
			body["assignee"] = nil
		} else {
			body["assignee"] = a
		}
	}
	if in.SetLabels {
		labels := in.Labels
		if labels == nil {
			labels = []string{}
		}
		body["tags"] = labels
	}
	if len(body) == 0 && in.Status == nil {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	var raw yandexIssue
	if len(body) > 0 {
		if _, err := c.h.JSON(ctx, c.req(http.MethodPatch, "issues/"+key, body), &raw); err != nil {
			return nil, err
		}
	}
	if in.Status != nil {
		want := strings.TrimSpace(*in.Status)
		var trs []struct {
			ID      string    `json:"id"`
			Display string    `json:"display"`
			To      yandexRef `json:"to"`
		}
		if _, err := c.h.JSON(ctx, c.req(http.MethodGet, "issues/"+key+"/transitions", nil), &trs); err != nil {
			return nil, err
		}
		tid := ""
		for _, t := range trs {
			if strings.EqualFold(t.ID, want) || strings.EqualFold(t.Display, want) || strings.EqualFold(t.To.Key, want) || strings.EqualFold(t.To.Display, want) {
				tid = t.ID
				break
			}
		}
		if tid == "" {
			return nil, fmt.Errorf("%w: no transition to %q", ErrBadRequest, want)
		}
		if _, err := c.h.JSON(ctx, c.req(http.MethodPost, "issues/"+key+"/transitions/"+url.PathEscape(tid)+"/_execute", map[string]any{}), nil); err != nil {
			return nil, err
		}
		return c.Issue(ctx, key)
	}
	out := c.issue(raw)
	return &out, nil
}

func (c *yandexTrackerClient) CommentIssue(ctx context.Context, key, text string) (*Comment, error) {
	key = strings.ToUpper(strings.TrimSpace(key))
	if !yandexKeyRe.MatchString(key) {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: comment text is required", ErrBadRequest)
	}
	var cm struct {
		ID        any         `json:"id"`
		Text      string      `json:"text"`
		CreatedBy *yandexUser `json:"createdBy"`
		CreatedAt string      `json:"createdAt"`
	}
	if _, err := c.h.JSON(ctx, c.req(http.MethodPost, "issues/"+key+"/comments", map[string]string{"text": text}), &cm); err != nil {
		return nil, err
	}
	return &Comment{ID: fmt.Sprint(cm.ID), Author: cm.CreatedBy.person(), Text: cm.Text, Created: ParseTime(cm.CreatedAt)}, nil
}
