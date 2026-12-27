package connections

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Compile-time checks that every built-in wiki implements PageWriter.
var (
	_ PageWriter = (*confClient)(nil)
	_ PageWriter = (*notionClient)(nil)
	_ PageWriter = (*outlineClient)(nil)
	_ PageWriter = (*bookStackClient)(nil)
	_ PageWriter = (*mediaWikiClient)(nil)
	_ PageWriter = (*wikiJSClient)(nil)
)

// ---- Confluence ----

func confStorageHTML(body string) string {
	if strings.TrimSpace(body) == "" {
		return "<p></p>"
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var b strings.Builder
	for _, line := range lines {
		b.WriteString("<p>")
		b.WriteString(html.EscapeString(line))
		b.WriteString("</p>")
	}
	return b.String()
}

func (c *confClient) send(ctx context.Context, method, rawURL string, body, out any) (*Response, error) {
	if c.auth == "" {
		return nil, fmt.Errorf("%w: no credentials", ErrDenied)
	}
	return c.h.JSON(ctx, Request{
		Method: method,
		URL:    rawURL,
		Header: Header("Authorization", c.auth, "X-Atlassian-Token", "no-check"),
		Body:   body,
	}, out)
}

func (c *confClient) CreatePage(ctx context.Context, in PageCreate) (*Page, error) {
	space := strings.TrimSpace(in.Space)
	title := strings.TrimSpace(in.Title)
	if space == "" {
		return nil, fmt.Errorf("%w: space is required", ErrBadRequest)
	}
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	payload := map[string]any{
		"type":  "page",
		"title": title,
		"space": map[string]string{"key": space},
		"body": map[string]any{
			"storage": map[string]string{
				"value":          confStorageHTML(in.Body),
				"representation": "storage",
			},
		},
	}
	if p := strings.TrimSpace(in.Parent); p != "" {
		payload["ancestors"] = []map[string]string{{"id": p}}
	}
	var ct confContent
	if _, err := c.send(ctx, http.MethodPost, c.v1("content"), payload, &ct); err != nil {
		return nil, err
	}
	return c.page(ct, true), nil
}

func (c *confClient) UpdatePage(ctx context.Context, id string, in PageUpdate) (*Page, error) {
	id = strings.TrimSpace(id)
	if !confIDRE.MatchString(id) {
		return nil, fmt.Errorf("%w: %q is not a page id", ErrNotFound, id)
	}
	if in.Title == nil && in.Body == nil {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	var cur struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Title   string `json:"title"`
		Version struct {
			Number int `json:"number"`
		} `json:"version"`
		Body struct {
			Storage struct {
				Value string `json:"value"`
			} `json:"storage"`
		} `json:"body"`
	}
	if _, err := c.call(ctx, c.v1("content/"+id+"?"+Q("expand", "version,body.storage")), &cur); err != nil {
		return nil, err
	}
	title := cur.Title
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	bodyVal := cur.Body.Storage.Value
	if in.Body != nil {
		bodyVal = confStorageHTML(*in.Body)
	}
	ctType := cur.Type
	if ctType == "" {
		ctType = "page"
	}
	payload := map[string]any{
		"id":      id,
		"type":    ctType,
		"title":   title,
		"version": map[string]int{"number": cur.Version.Number + 1},
		"body": map[string]any{
			"storage": map[string]string{
				"value":          bodyVal,
				"representation": "storage",
			},
		},
	}
	var updated confContent
	if _, err := c.send(ctx, http.MethodPut, c.v1("content/"+id), payload, &updated); err != nil {
		return nil, err
	}
	return c.page(updated, true), nil
}

// ---- Notion ----

func notionBlocks(body string) []map[string]any {
	if strings.TrimSpace(body) == "" {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	out := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		out = append(out, map[string]any{
			"object": "block",
			"type":   "paragraph",
			"paragraph": map[string]any{
				"rich_text": []map[string]any{{"type": "text", "text": map[string]string{"content": line}}},
			},
		})
	}
	return out
}

func (c *notionClient) CreatePage(ctx context.Context, in PageCreate) (*Page, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	parentRef := strings.TrimSpace(in.Parent)
	if parentRef == "" {
		parentRef = strings.TrimSpace(in.Space)
	}
	if parentRef == "" {
		return nil, fmt.Errorf("%w: parent page or database id is required", ErrBadRequest)
	}
	parent := map[string]string{"page_id": parentRef}
	if dbID, ok := strings.CutPrefix(parentRef, "database:"); ok {
		parent = map[string]string{"database_id": strings.TrimSpace(dbID)}
	}
	payload := map[string]any{
		"parent": parent,
		"properties": map[string]any{
			"title": map[string]any{
				"title": []map[string]any{{"text": map[string]string{"content": title}}},
			},
		},
	}
	if children := notionBlocks(in.Body); len(children) > 0 {
		payload["children"] = children
	}
	var pg notionPageObj
	if _, err := c.h.JSON(ctx, c.req(http.MethodPost, "pages", payload), &pg); err != nil {
		return nil, err
	}
	return &Page{ID: pg.ID, Title: pg.title(), URL: pg.URL, Space: pg.Parent.Type, Updated: ParseTime(pg.LastEditedTime), Body: in.Body}, nil
}

func (c *notionClient) UpdatePage(ctx context.Context, id string, in PageUpdate) (*Page, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrNotFound
	}
	if in.Title == nil && in.Body == nil {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	if in.Title != nil {
		payload := map[string]any{
			"properties": map[string]any{
				"title": map[string]any{
					"title": []map[string]any{{"text": map[string]string{"content": strings.TrimSpace(*in.Title)}}},
				},
			},
		}
		if _, err := c.h.JSON(ctx, c.req(http.MethodPatch, "pages/"+url.PathEscape(id), payload), nil); err != nil {
			return nil, err
		}
	}
	if in.Body != nil {
		if children := notionBlocks(*in.Body); len(children) > 0 {
			if _, err := c.h.JSON(ctx, c.req(http.MethodPatch, "blocks/"+url.PathEscape(id)+"/children", map[string]any{"children": children}), nil); err != nil {
				return nil, err
			}
		}
	}
	return c.Page(ctx, id)
}

// ---- Outline ----

func (c *outlineClient) CreatePage(ctx context.Context, in PageCreate) (*Page, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	body := map[string]any{"title": title, "text": in.Body, "publish": true}
	if col := strings.TrimSpace(in.Space); col != "" {
		body["collectionId"] = col
	}
	if p := strings.TrimSpace(in.Parent); p != "" {
		body["parentDocumentId"] = p
	}
	if body["collectionId"] == nil && body["parentDocumentId"] == nil {
		var cols struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := c.post(ctx, "collections.list", map[string]any{"limit": 1}, &cols); err == nil && len(cols.Data) > 0 {
			body["collectionId"] = cols.Data[0].ID
		}
	}
	var out struct {
		Data outlineDoc `json:"data"`
	}
	if err := c.post(ctx, "documents.create", body, &out); err != nil {
		return nil, err
	}
	d := out.Data
	pg := &Page{ID: d.ID, Title: d.Title, URL: c.docURL(d.URL), Updated: ParseTime(d.UpdatedAt), Body: d.Text}
	if d.CreatedBy != nil {
		pg.Author = &Person{ID: d.CreatedBy.ID, Name: d.CreatedBy.Name, Email: d.CreatedBy.Email}
	}
	return pg, nil
}

func (c *outlineClient) UpdatePage(ctx context.Context, id string, in PageUpdate) (*Page, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrNotFound
	}
	body := map[string]any{"id": id, "publish": true}
	if in.Title != nil {
		body["title"] = *in.Title
	}
	if in.Body != nil {
		body["text"] = *in.Body
	}
	if in.Title == nil && in.Body == nil {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	var out struct {
		Data outlineDoc `json:"data"`
	}
	if err := c.post(ctx, "documents.update", body, &out); err != nil {
		return nil, err
	}
	d := out.Data
	pg := &Page{ID: d.ID, Title: d.Title, URL: c.docURL(d.URL), Updated: ParseTime(d.UpdatedAt), Body: d.Text}
	if d.CreatedBy != nil {
		pg.Author = &Person{ID: d.CreatedBy.ID, Name: d.CreatedBy.Name, Email: d.CreatedBy.Email}
	}
	return pg, nil
}

// ---- BookStack ----

func (c *bookStackClient) send(ctx context.Context, method, path string, body, out any) error {
	_, err := c.h.JSON(ctx, Request{
		Method: method,
		URL:    Join(c.conn.BaseURL, "/api/"+strings.TrimLeft(path, "/")),
		Header: Header("Authorization", "Token "+c.id+":"+c.secret),
		Body:   body,
	}, out)
	return err
}

func (c *bookStackClient) resolveBookID(ctx context.Context, space string) (int, error) {
	if n, err := strconv.Atoi(space); err == nil && n > 0 {
		return n, nil
	}
	var books struct {
		Data []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
			Slug string `json:"slug"`
		} `json:"data"`
	}
	if err := c.get(ctx, "books?"+Q("count", "100"), &books); err != nil {
		return 0, err
	}
	for _, b := range books.Data {
		if strings.EqualFold(b.Slug, space) || strings.EqualFold(b.Name, space) {
			return b.ID, nil
		}
	}
	return 0, fmt.Errorf("%w: book %q not found", ErrNotFound, space)
}

func (c *bookStackClient) CreatePage(ctx context.Context, in PageCreate) (*Page, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	payload := map[string]any{"name": title, "markdown": in.Body}
	if p := strings.TrimSpace(in.Parent); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("%w: parent chapter id must be numeric", ErrBadRequest)
		}
		payload["chapter_id"] = n
	} else if s := strings.TrimSpace(in.Space); s != "" {
		bid, err := c.resolveBookID(ctx, s)
		if err != nil {
			return nil, err
		}
		payload["book_id"] = bid
	} else {
		return nil, fmt.Errorf("%w: space (book) or parent (chapter) is required", ErrBadRequest)
	}
	var out struct {
		ID        int    `json:"id"`
		Name      string `json:"name"`
		Slug      string `json:"slug"`
		BookSlug  string `json:"book_slug"`
		URL       string `json:"url"`
		Markdown  string `json:"markdown"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := c.send(ctx, http.MethodPost, "pages", payload, &out); err != nil {
		return nil, err
	}
	return &Page{ID: strconv.Itoa(out.ID), Title: out.Name, URL: c.pageURL(out.ID, out.BookSlug, out.Slug, out.URL), Updated: ParseTime(out.UpdatedAt), Body: out.Markdown}, nil
}

func (c *bookStackClient) UpdatePage(ctx context.Context, id string, in PageUpdate) (*Page, error) {
	id = strings.TrimSpace(id)
	if strings.Contains(id, "/") {
		var err error
		if id, err = c.resolve(ctx, id); err != nil {
			return nil, err
		}
	}
	if n, err := strconv.Atoi(id); err != nil || n <= 0 {
		return nil, fmt.Errorf("%w: bad page id %q", ErrNotFound, id)
	}
	payload := map[string]any{}
	if in.Title != nil {
		payload["name"] = *in.Title
	}
	if in.Body != nil {
		payload["markdown"] = *in.Body
	}
	if len(payload) == 0 {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	var out struct {
		ID        int    `json:"id"`
		Name      string `json:"name"`
		Slug      string `json:"slug"`
		BookSlug  string `json:"book_slug"`
		URL       string `json:"url"`
		Markdown  string `json:"markdown"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := c.send(ctx, http.MethodPut, "pages/"+id, payload, &out); err != nil {
		return nil, err
	}
	return &Page{ID: strconv.Itoa(out.ID), Title: out.Name, URL: c.pageURL(out.ID, out.BookSlug, out.Slug, out.URL), Updated: ParseTime(out.UpdatedAt), Body: out.Markdown}, nil
}

// ---- MediaWiki ----

// write posts one action of the MediaWiki API with an edit token.
func (c *mediaWikiClient) write(ctx context.Context, form url.Values, res interface{ failure() (code, info string) }) error {
	if c.conn.Method == "none" || c.token == "" {
		return fmt.Errorf("%w: writing requires a signed-in MediaWiki connection", ErrDenied)
	}
	var tok struct {
		Query struct {
			Tokens struct {
				CSRFToken string `json:"csrftoken"`
			} `json:"tokens"`
		} `json:"query"`
	}
	if err := c.call(ctx, &tok, "action", "query", "meta", "tokens", "type", "csrf"); err != nil {
		return err
	}
	csrf := tok.Query.Tokens.CSRFToken
	if csrf == "" {
		return fmt.Errorf("%w: no edit token", ErrDenied)
	}
	api := c.conn.APIURL
	if api == "" {
		api = Join(c.conn.BaseURL, "/api.php")
	}
	form.Set("token", csrf)
	form.Set("format", "json")
	form.Set("formatversion", "2")
	h := Header("Content-Type", "application/x-www-form-urlencoded", "Authorization", Bearer(c.token))
	if _, err := c.h.JSON(ctx, Request{Method: http.MethodPost, URL: api, Header: h, Body: []byte(form.Encode())}, res); err != nil {
		return err
	}
	code, info := res.failure()
	if code == "" && info == "" {
		return nil
	}
	reason := ErrServiceResponse
	switch code = strings.ToLower(code); {
	case strings.Contains(code, "denied") || strings.Contains(code, "auth") || strings.Contains(code, "permission") || code == "protectedpage":
		reason = ErrDenied
	case code == "articleexists":
		reason = ErrBadRequest
	}
	return &RejectedError{Message: cleanServiceMessage(info, c.token, csrf), reason: reason}
}

// editPage writes a page's text; a create refuses a title that is taken.
func (c *mediaWikiClient) editPage(ctx context.Context, title, text string, create bool) (*Page, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	form := url.Values{"action": {"edit"}, "title": {title}, "text": {text}}
	if create {
		form.Set("createonly", "1")
	}
	var res struct {
		mwEnvelope
		Edit struct {
			Result string `json:"result"`
			Title  string `json:"title"`
		} `json:"edit"`
	}
	if err := c.write(ctx, form, &res); err != nil {
		return nil, err
	}
	if res.Edit.Title != "" {
		title = res.Edit.Title
	}
	return &Page{ID: title, Title: title, URL: c.pageURL(title), Body: text}, nil
}

func (c *mediaWikiClient) CreatePage(ctx context.Context, in PageCreate) (*Page, error) {
	return c.editPage(ctx, in.Title, in.Body, true)
}

func (c *mediaWikiClient) UpdatePage(ctx context.Context, id string, in PageUpdate) (*Page, error) {
	title := strings.TrimSpace(id)
	renamed := false
	if in.Title != nil && strings.TrimSpace(*in.Title) != "" && strings.TrimSpace(*in.Title) != title {
		to := strings.TrimSpace(*in.Title)
		var res mwEnvelope
		if err := c.write(ctx, url.Values{"action": {"move"}, "from": {title}, "to": {to}}, &res); err != nil {
			return nil, err
		}
		title, renamed = to, true
	}
	if in.Body != nil {
		return c.editPage(ctx, title, *in.Body, false)
	}
	if !renamed {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	return c.Page(ctx, title)
}

// ---- Wiki.js ----

func wikiJSSlug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "page"
	}
	return out
}

func (c *wikiJSClient) CreatePage(ctx context.Context, in PageCreate) (*Page, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadRequest)
	}
	locale := strings.TrimSpace(in.Space)
	if locale == "" {
		locale = "en"
	}
	path := strings.Trim(strings.TrimSpace(in.Parent), "/")
	if path == "" {
		path = wikiJSSlug(title)
	}
	var out struct {
		Data struct {
			Pages struct {
				Create struct {
					ResponseResult struct {
						Succeeded bool   `json:"succeeded"`
						Message   string `json:"message"`
					} `json:"responseResult"`
					Page *wikiJSPage `json:"page"`
				} `json:"create"`
			} `json:"pages"`
		} `json:"data"`
	}
	q := `mutation($content: String!, $description: String!, $editor: String!, $isPrivate: Boolean!, $isPublished: Boolean!, $locale: String!, $path: String!, $tags: [String]!, $title: String!) {
		pages { create(content: $content, description: $description, editor: $editor, isPrivate: $isPrivate, isPublished: $isPublished, locale: $locale, path: $path, tags: $tags, title: $title) {
			responseResult { succeeded message }
			page { id path locale title description updatedAt }
		} }
	}`
	vars := map[string]any{
		"content":     in.Body,
		"description": "",
		"editor":      "markdown",
		"isPrivate":   false,
		"isPublished": true,
		"locale":      locale,
		"path":        path,
		"tags":        []string{},
		"title":       title,
	}
	if err := c.query(ctx, q, vars, &out); err != nil {
		return nil, err
	}
	res := out.Data.Pages.Create
	if !res.ResponseResult.Succeeded || res.Page == nil {
		return nil, &RejectedError{Message: cleanServiceMessage(res.ResponseResult.Message, c.token), reason: ErrServiceResponse}
	}
	pg := c.page(*res.Page)
	pg.Body = in.Body
	return &pg, nil
}

func (c *wikiJSClient) UpdatePage(ctx context.Context, id string, in PageUpdate) (*Page, error) {
	if in.Title == nil && in.Body == nil {
		return nil, fmt.Errorf("%w: nothing to update", ErrBadRequest)
	}
	cur, err := c.Page(ctx, id)
	if err != nil {
		return nil, err
	}
	numID, err := strconv.Atoi(cur.ID)
	if err != nil || numID <= 0 {
		return nil, fmt.Errorf("%w: page %s", ErrNotFound, id)
	}
	title := cur.Title
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	body := cur.Body
	if in.Body != nil {
		body = *in.Body
	}
	var out struct {
		Data struct {
			Pages struct {
				Update struct {
					ResponseResult struct {
						Succeeded bool   `json:"succeeded"`
						Message   string `json:"message"`
					} `json:"responseResult"`
					Page *wikiJSPage `json:"page"`
				} `json:"update"`
			} `json:"pages"`
		} `json:"data"`
	}
	q := `mutation($id: Int!, $content: String, $title: String, $isPublished: Boolean) {
		pages { update(id: $id, content: $content, title: $title, isPublished: $isPublished) {
			responseResult { succeeded message }
			page { id path locale title description updatedAt }
		} }
	}`
	if err := c.query(ctx, q, map[string]any{"id": numID, "content": body, "title": title, "isPublished": true}, &out); err != nil {
		return nil, err
	}
	res := out.Data.Pages.Update
	if !res.ResponseResult.Succeeded || res.Page == nil {
		return nil, &RejectedError{Message: cleanServiceMessage(res.ResponseResult.Message, c.token), reason: ErrServiceResponse}
	}
	pg := c.page(*res.Page)
	pg.Body = body
	return &pg, nil
}
