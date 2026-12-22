package hlcli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// The person's trackers, wikis and code hosts, connected in Settings → Connections (internal/connections), read and
// written through the runtime: an agent never holds their tokens. Connecting and removing stay the person's.

// connReasons are the refusals in words an agent can act on.
var connReasons = map[string]string{
	"denied":           "the service refused the connection's credentials: ask the person to reconnect it in Settings → Connections",
	"not-found":        "no such connection, issue or page",
	"unreachable":      "the service did not answer; try again later",
	"unsupported":      "this connection cannot do that (a tracker has no pages, a wiki no issues)",
	"unknown-product":  "the link is not a product harnessly knows",
	"bad-request":      "check the request fields and values",
	"rate-limited":     "the service is rate limiting requests; wait before retrying",
	"service-response": "the service answered with an unexpected response; verify the outcome before repeating a write",
}

type connectionRefusal struct {
	Code    string `json:"error"`
	Status  int    `json:"status"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

func (e connectionRefusal) Error() string { return e.Message }

func (c *cli) connRefused(status int, raw []byte) error {
	var r struct {
		Error   string `json:"error"`
		Detail  string `json:"detail"`
		Choices []struct {
			cliConn            // capability selection
			Connection cliConn `json:"connection"` // link resolution
		} `json:"choices"`
	}
	_ = json.Unmarshal(raw, &r)
	refuse := func(format string, args ...any) error {
		return connectionRefusal{Code: r.Error, Status: status, Detail: r.Detail, Message: fmt.Sprintf(format, args...)}
	}
	if r.Error == "account-required" {
		var ids []string
		for _, choice := range r.Choices {
			if choice.ID != "" {
				ids = append(ids, choice.ID)
			} else if choice.Connection.ID != "" {
				ids = append(ids, choice.Connection.ID)
			}
		}
		if len(ids) > 0 {
			return refuse("refused: account-required — choose the intended account with --conn ID (%s)", strings.Join(ids, ", "))
		}
		return refuse("refused: account-required — run harnessly connections and choose the intended account with --conn ID")
	}
	if why := connReasons[r.Error]; why != "" {
		if r.Detail != "" {
			return refuse("refused: %s — %s: %s", r.Error, why, r.Detail)
		}
		return refuse("refused: %s — %s", r.Error, why)
	}
	return apiError(status, raw)
}

// connGet is one read of the connection routes.
func (c *cli) connGet(path string, q url.Values) ([]byte, error) {
	return c.connSend(http.MethodGet, path, q, nil)
}

// connSend is one read or write call to the connection routes.
func (c *cli) connSend(method, path string, q url.Values, body any) ([]byte, error) {
	status, raw, err := c.call(method, "/api/cli/connections"+path, q, body)
	if err != nil {
		return nil, err
	}
	if status < 200 || status > 299 {
		return nil, c.connRefused(status, raw)
	}
	return raw, nil
}

type cliPerson struct {
	Name  string `json:"name"`
	Login string `json:"login"`
}

type cliConn struct {
	ID           string     `json:"id"`
	Kind         string     `json:"kind"`
	Name         string     `json:"name"`
	BaseURL      string     `json:"baseUrl"`
	State        string     `json:"state"`
	Primary      bool       `json:"primary"`
	Env          bool       `json:"env"`
	Capabilities []string   `json:"capabilities"`
	Me           *cliPerson `json:"me"`
}

type cliIssue struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Status struct {
		Name     string `json:"name"`
		Category string `json:"category"`
	} `json:"status"`
	Type     string     `json:"type"`
	Priority string     `json:"priority"`
	Project  string     `json:"project"`
	Assignee *cliPerson `json:"assignee"`
	Reporter *cliPerson `json:"reporter"`
	Parent   *struct {
		Key   string `json:"key"`
		Title string `json:"title"`
	} `json:"parent"`
	Labels      []string  `json:"labels"`
	Updated     time.Time `json:"updated"`
	Description string    `json:"description"`
	Comments    []struct {
		Author  *cliPerson `json:"author"`
		Text    string     `json:"text"`
		Created time.Time  `json:"created"`
	} `json:"comments"`
}

type cliPage struct {
	ID      string     `json:"id"`
	Title   string     `json:"title"`
	URL     string     `json:"url"`
	Space   string     `json:"space"`
	Excerpt string     `json:"excerpt"`
	Author  *cliPerson `json:"author"`
	Updated time.Time  `json:"updated"`
	Body    string     `json:"body"`
}

func (p *cliPerson) String() string {
	if p == nil {
		return ""
	}
	if p.Name != "" {
		return p.Name
	}
	return p.Login
}

type cliConnInventory struct {
	// Sync: how the list follows the person; absent on a machine without a hub's safe.
	Sync             *cliSync  `json:"sync"`
	Connections      []cliConn `json:"connections"`
	AccountSelection bool      `json:"accountSelection"`
}

func (c *cli) connList() (cliConnInventory, []byte, error) {
	var out cliConnInventory
	raw, err := c.connGet("", nil)
	if err != nil {
		return out, nil, err
	}
	err = json.Unmarshal(raw, &out)
	return out, raw, err
}

// connections: harnessly connections — what is connected.
func (c *cli) connections(args []string) error {
	if len(args) > 0 && args[0] != "list" && args[0] != "ls" {
		return usageErr("connections takes no arguments (harnessly connections --help)")
	}
	inventory, raw, err := c.connList()
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	list := inventory.Connections
	if len(list) == 0 && !inventory.Sync.explains() {
		c.out("nothing is connected: ask the person to connect their tracker or wiki in Settings → Connections\n")
	}
	for _, x := range list {
		marks := []string{x.State}
		if x.Primary {
			marks = append(marks, "primary")
		}
		if x.Env {
			marks = append(marks, "deployment")
		}
		who := ""
		if x.Me != nil {
			who = "\tas " + x.Me.String()
		}
		c.out("%s\t%s\t%s\t%s\t%s\t%s%s\n", x.ID, x.Kind, x.Name, x.BaseURL, strings.Join(x.Capabilities, ","), strings.Join(marks, ","), who)
	}
	c.printSync("connections", inventory.Sync)
	return nil
}

// primaryOf lets the runtime select an unnamed account. Older runtimes and ones without the feature flag keep
// the existing primary/first behavior. A refusal from a runtime that advertises selection is never a fallback.
func (c *cli) primaryOf(capability string) (string, error) {
	inventory, _, err := c.connList()
	if err != nil {
		return "", err
	}
	if inventory.AccountSelection {
		raw, err := c.connGet("/select", url.Values{"capability": {capability}})
		if err != nil {
			return "", err
		}
		var out struct {
			Connection cliConn `json:"connection"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return "", err
		}
		if out.Connection.ID == "" {
			return "", fail("the runtime did not select a connection")
		}
		return out.Connection.ID, nil
	}
	first := ""
	for _, x := range inventory.Connections {
		has := false
		for _, cp := range x.Capabilities {
			has = has || cp == capability
		}
		if !has {
			continue
		}
		if x.Primary {
			return x.ID, nil
		}
		if first == "" {
			first = x.ID
		}
	}
	if first == "" {
		what := "tracker"
		switch capability {
		case "pages":
			what = "wiki"
		case "code":
			what = "code host (GitLab)"
		}
		return "", fail("no %s is connected: ask the person to connect one in Settings → Connections", what)
	}
	return first, nil
}

// searchFlags reads [--conn ID] [--mine] [--open] [--project KEY] [--limit N] [text…].
func searchFlags(args []string, issues bool) (conn string, q url.Values, err error) {
	q = url.Values{}
	var text []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		value := func(flag string) (string, error) {
			if v, ok := strings.CutPrefix(a, flag+"="); ok {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", usageErr("%s needs a value", flag)
			}
			i++
			return args[i], nil
		}
		switch {
		case a == "--conn" || strings.HasPrefix(a, "--conn="):
			if conn, err = value("--conn"); err != nil {
				return
			}
			if strings.TrimSpace(conn) == "" {
				return "", nil, usageErr("--conn needs an account ID")
			}
		case a == "--limit" || strings.HasPrefix(a, "--limit="):
			var v string
			if v, err = value("--limit"); err != nil {
				return
			}
			if n, e := strconv.Atoi(v); e != nil || n < 1 {
				return "", nil, usageErr("--limit takes a number")
			}
			q.Set("limit", v)
		case issues && a == "--mine":
			q.Set("mine", "1")
		case issues && a == "--open":
			q.Set("open", "1")
		case issues && (a == "--project" || strings.HasPrefix(a, "--project=")):
			var v string
			if v, err = value("--project"); err != nil {
				return
			}
			q.Set("project", v)
		case issues && (a == "--native" || strings.HasPrefix(a, "--native=")):
			var v string
			if v, err = value("--native"); err != nil {
				return
			}
			q.Set("native", v)
		case strings.HasPrefix(a, "--"):
			return "", nil, usageErr("unknown flag %s", a)
		default:
			text = append(text, a)
		}
	}
	if t := strings.TrimSpace(strings.Join(text, " ")); t != "" {
		q.Set("q", t)
	}
	return conn, q, nil
}

// issues: harnessly issues [--conn ID] [--mine] [--open] [--project KEY] [text…].
func (c *cli) issues(args []string) error {
	conn, q, err := searchFlags(args, true)
	if err != nil {
		return err
	}
	if conn == "" {
		if conn, err = c.primaryOf("issues"); err != nil {
			return err
		}
	}
	raw, err := c.connGet("/"+url.PathEscape(conn)+"/issues", q)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Issues []cliIssue `json:"issues"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	for _, i := range out.Issues {
		who := ""
		if i.Assignee != nil {
			who = "\t@" + i.Assignee.String()
		}
		c.out("%s\t[%s]\t%s%s\t%s\n", i.Key, i.Status.Name, i.Title, who, i.URL)
	}
	if len(out.Issues) == 0 {
		c.out("no issues\n")
	}
	return nil
}

type cliMR struct {
	IID                 int    `json:"iid"`
	Title               string `json:"title"`
	URL                 string `json:"url"`
	State               string `json:"state"`
	Draft               bool   `json:"draft"`
	Project             string `json:"project"`
	SourceBranch        string `json:"sourceBranch"`
	DetailedMergeStatus string `json:"detailedMergeStatus"`
	Pipeline            *struct {
		Status string `json:"status"`
	} `json:"pipeline"`
}

// mrs: harnessly mrs [--conn ID] [--state opened|merged|closed|all] [--limit N] TEXT… — merge requests of a code host.
func (c *cli) mrs(args []string) error {
	state, rest := "", make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--state":
			if i+1 >= len(args) {
				return usageErr("--state needs a value")
			}
			i++
			state = args[i]
		case strings.HasPrefix(a, "--state="):
			state = strings.TrimPrefix(a, "--state=")
		default:
			rest = append(rest, a)
		}
	}
	if state != "" && state != "opened" && state != "merged" && state != "closed" && state != "all" {
		return usageErr("--state is opened, merged, closed or all")
	}
	conn, q, err := searchFlags(rest, false)
	if err != nil {
		return err
	}
	if state != "" {
		q.Set("state", state)
	}
	if conn == "" {
		if conn, err = c.primaryOf("code"); err != nil {
			return err
		}
	}
	raw, err := c.connGet("/"+url.PathEscape(conn)+"/mrs", q)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		MRs []cliMR `json:"mrs"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	for _, m := range out.MRs {
		st := m.State
		if m.Draft {
			st += ",draft"
		}
		ci := "-"
		if m.Pipeline != nil && m.Pipeline.Status != "" {
			ci = m.Pipeline.Status
		}
		c.out("%s!%d\t[%s]\tci:%s\t%s\t%s\n", m.Project, m.IID, st, ci, m.Title, m.URL)
	}
	if len(out.MRs) == 0 {
		c.out("no merge requests\n")
	}
	return nil
}

func isLink(v string) bool {
	return strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://")
}

// issue: harnessly issue KEY|URL [--conn ID], or harnessly issue create|update|comment ...
func (c *cli) issue(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "create":
			return c.issueCreate(args[1:])
		case "update":
			return c.issueUpdate(args[1:])
		case "comment":
			return c.issueComment(args[1:])
		}
	}
	conn, q, err := searchFlags(args, false)
	if err != nil {
		return err
	}
	ref := q.Get("q")
	if ref == "" || strings.Contains(ref, " ") {
		return usageErr("issue takes one key or link: harnessly issue ABC-12")
	}
	var raw []byte
	if isLink(ref) {
		if raw, err = c.resolveConnLink(ref, conn); err != nil {
			return err
		}
	} else {
		if conn == "" {
			if conn, err = c.primaryOf("issues"); err != nil {
				return err
			}
		}
		if raw, err = c.connGet("/"+url.PathEscape(conn)+"/issue", url.Values{"key": {ref}}); err != nil {
			return err
		}
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Issue *cliIssue `json:"issue"`
		Page  *cliPage  `json:"page"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Page != nil {
		c.printPage(out.Page)
		return nil
	}
	if out.Issue == nil {
		return fail("the link is not an issue")
	}
	c.printIssue(out.Issue)
	return nil
}

func (c *cli) resolveConnLink(link, conn string) ([]byte, error) {
	q := url.Values{"url": {link}}
	if conn != "" {
		// Older runtimes ignored the connection query parameter. Refuse before reading a link
		// unless the runtime promises to honor the exact account.
		inventory, _, err := c.connList()
		if err != nil {
			return nil, err
		}
		if !inventory.AccountSelection {
			return nil, fail("this runtime does not support selecting an account for a URL; use the resource key with --conn ID")
		}
		q.Set("connection", conn)
	}
	raw, err := c.connGet("/resolve", q)
	if err != nil && conn == "" {
		return nil, c.notConnected(err, link)
	}
	return raw, err
}

// notConnected words a link no connection owns.
func (c *cli) notConnected(err error, link string) error {
	if strings.Contains(err.Error(), "refused: not-found") {
		host := link
		if u, e := url.Parse(link); e == nil {
			host = u.Host
		}
		return fail("no connection owns %s: ask the person to connect it in Settings → Connections", host)
	}
	return err
}

func (c *cli) stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(c.zone()).Format("2006-01-02 15:04")
}

func (c *cli) printIssue(i *cliIssue) {
	c.out("%s  %s\n", i.Key, i.Title)
	line := func(k, v string) {
		if v != "" {
			c.out("%-10s%s\n", k+":", v)
		}
	}
	line("status", i.Status.Name)
	line("type", i.Type)
	line("priority", i.Priority)
	line("project", i.Project)
	line("assignee", i.Assignee.String())
	line("reporter", i.Reporter.String())
	if i.Parent != nil {
		line("parent", strings.TrimSpace(i.Parent.Key+" "+i.Parent.Title))
	}
	line("labels", strings.Join(i.Labels, ", "))
	line("updated", c.stamp(i.Updated))
	line("url", i.URL)
	if d := strings.TrimSpace(i.Description); d != "" {
		c.out("\n%s\n", d)
	}
	for _, cm := range i.Comments {
		c.out("\n— %s, %s\n%s\n", cm.Author.String(), c.stamp(cm.Created), strings.TrimSpace(cm.Text))
	}
}

func (c *cli) printPage(p *cliPage) {
	c.out("%s\n", p.Title)
	if p.Space != "" {
		c.out("space:    %s\n", p.Space)
	}
	if p.Author != nil {
		c.out("author:   %s\n", p.Author.String())
	}
	if s := c.stamp(p.Updated); s != "" {
		c.out("updated:  %s\n", s)
	}
	c.out("id:       %s\nurl:      %s\n", p.ID, p.URL)
	if b := strings.TrimSpace(p.Body); b != "" {
		c.out("\n%s\n", b)
	}
}

// pages: harnessly pages [--conn ID] text….
func (c *cli) pages(args []string) error {
	conn, q, err := searchFlags(args, false)
	if err != nil {
		return err
	}
	if q.Get("q") == "" {
		return usageErr("pages needs text to search for: harnessly pages onboarding")
	}
	if conn == "" {
		if conn, err = c.primaryOf("pages"); err != nil {
			return err
		}
	}
	raw, err := c.connGet("/"+url.PathEscape(conn)+"/pages", q)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Pages []cliPage `json:"pages"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	for _, p := range out.Pages {
		space := ""
		if p.Space != "" {
			space = "\t[" + p.Space + "]"
		}
		c.out("%s\t%s%s\t%s\n", p.ID, p.Title, space, p.URL)
	}
	if len(out.Pages) == 0 {
		c.out("no pages\n")
	}
	return nil
}

// page: harnessly page ID|URL [--conn ID], or harnessly page create|update ...
func (c *cli) page(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "create":
			return c.pageCreate(args[1:])
		case "update":
			return c.pageUpdate(args[1:])
		}
	}
	conn, q, err := searchFlags(args, false)
	if err != nil {
		return err
	}
	ref := q.Get("q")
	if ref == "" || strings.Contains(ref, " ") {
		return usageErr("page takes one page id or link: harnessly page 123456")
	}
	var raw []byte
	if isLink(ref) {
		if raw, err = c.resolveConnLink(ref, conn); err != nil {
			return err
		}
	} else {
		if conn == "" {
			if conn, err = c.primaryOf("pages"); err != nil {
				return err
			}
		}
		if raw, err = c.connGet("/"+url.PathEscape(conn)+"/page", url.Values{"id": {ref}}); err != nil {
			return err
		}
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Issue *cliIssue `json:"issue"`
		Page  *cliPage  `json:"page"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Issue != nil {
		c.printIssue(out.Issue)
		return nil
	}
	if out.Page == nil {
		return fail("the link is not a page")
	}
	c.printPage(out.Page)
	return nil
}

func readFlagValue(args []string, i *int, flag string) (string, error) {
	a := args[*i]
	if v, ok := strings.CutPrefix(a, flag+"="); ok {
		return v, nil
	}
	if *i+1 >= len(args) {
		return "", usageErr("%s needs a value", flag)
	}
	*i++
	return args[*i], nil
}

func appendCSV(dst []string, v string) []string {
	for _, part := range strings.Split(v, ",") {
		if p := strings.TrimSpace(part); p != "" {
			dst = append(dst, p)
		}
	}
	return dst
}

func (c *cli) resolveWriteTarget(ref, conn, wantKind, capability string) (string, string, error) {
	if isLink(ref) {
		raw, err := c.resolveConnLink(ref, conn)
		if err != nil {
			return "", "", err
		}
		var out struct {
			Connection cliConn `json:"connection"`
			Target     struct {
				Kind string `json:"kind"`
				Key  string `json:"key"`
			} `json:"target"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return "", "", err
		}
		if out.Connection.ID == "" || out.Target.Key == "" || out.Target.Kind != wantKind {
			return "", "", fail("the link is not a %s", wantKind)
		}
		return out.Connection.ID, out.Target.Key, nil
	}
	if conn == "" {
		var err error
		if conn, err = c.primaryOf(capability); err != nil {
			return "", "", err
		}
	}
	return conn, ref, nil
}

// issueCreate: harnessly issue create [--conn ID] --project KEY --title TEXT [--body TEXT | --body-file PATH] [--labels a,b] [--type T] [--priority P] [--assignee U] [--parent KEY].
func (c *cli) issueCreate(args []string) error {
	var conn, project, title, body, typ, priority, assignee, parent string
	var labels []string
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		var v string
		var err error
		switch {
		case a == "--conn" || strings.HasPrefix(a, "--conn="):
			if conn, err = readFlagValue(args, &i, "--conn"); err != nil {
				return err
			}
		case a == "--project" || strings.HasPrefix(a, "--project="):
			if project, err = readFlagValue(args, &i, "--project"); err != nil {
				return err
			}
		case a == "--title" || strings.HasPrefix(a, "--title="):
			if title, err = readFlagValue(args, &i, "--title"); err != nil {
				return err
			}
		case a == "--body" || strings.HasPrefix(a, "--body="):
			if body, err = readFlagValue(args, &i, "--body"); err != nil {
				return err
			}
		case a == "--description" || strings.HasPrefix(a, "--description="):
			if body, err = readFlagValue(args, &i, "--description"); err != nil {
				return err
			}
		case a == "--body-file" || strings.HasPrefix(a, "--body-file="):
			if v, err = readFlagValue(args, &i, "--body-file"); err != nil {
				return err
			}
			raw, rerr := os.ReadFile(v)
			if rerr != nil {
				return fail("read %s: %v", v, rerr)
			}
			body = string(raw)
		case a == "--type" || strings.HasPrefix(a, "--type="):
			if typ, err = readFlagValue(args, &i, "--type"); err != nil {
				return err
			}
		case a == "--priority" || strings.HasPrefix(a, "--priority="):
			if priority, err = readFlagValue(args, &i, "--priority"); err != nil {
				return err
			}
		case a == "--assignee" || strings.HasPrefix(a, "--assignee="):
			if assignee, err = readFlagValue(args, &i, "--assignee"); err != nil {
				return err
			}
		case a == "--parent" || strings.HasPrefix(a, "--parent="):
			if parent, err = readFlagValue(args, &i, "--parent"); err != nil {
				return err
			}
		case a == "--labels" || strings.HasPrefix(a, "--labels="):
			if v, err = readFlagValue(args, &i, "--labels"); err != nil {
				return err
			}
			labels = appendCSV(labels, v)
		case a == "--label" || strings.HasPrefix(a, "--label="):
			if v, err = readFlagValue(args, &i, "--label"); err != nil {
				return err
			}
			labels = appendCSV(labels, v)
		case strings.HasPrefix(a, "--"):
			return usageErr("unknown flag %s", a)
		default:
			pos = append(pos, a)
		}
	}
	if title == "" && len(pos) > 0 {
		title = strings.Join(pos, " ")
	}
	if strings.TrimSpace(project) == "" || strings.TrimSpace(title) == "" {
		return usageErr("issue create needs --project KEY and --title TEXT")
	}
	if conn == "" {
		var err error
		if conn, err = c.primaryOf("issues"); err != nil {
			return err
		}
	}
	payload := map[string]any{"project": project, "title": title}
	if body != "" {
		payload["description"] = c.viaMetis(body)
	}
	if typ != "" {
		payload["type"] = typ
	}
	if priority != "" {
		payload["priority"] = priority
	}
	if assignee != "" {
		payload["assignee"] = assignee
	}
	if parent != "" {
		payload["parent"] = parent
	}
	if len(labels) > 0 {
		payload["labels"] = labels
	}
	raw, err := c.connSend(http.MethodPost, "/"+url.PathEscape(conn)+"/issues", nil, payload)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Issue *cliIssue `json:"issue"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Issue != nil {
		c.printIssue(out.Issue)
	}
	return nil
}

// issueUpdate: harnessly issue update KEY|URL [--conn ID] [--title TEXT] [--body TEXT | --body-file PATH] [--status S] [--labels a,b] [--priority P] [--assignee U].
func (c *cli) issueUpdate(args []string) error {
	var conn, ref string
	payload := map[string]any{}
	var labels []string
	setLabels := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		var v string
		var err error
		switch {
		case a == "--conn" || strings.HasPrefix(a, "--conn="):
			if conn, err = readFlagValue(args, &i, "--conn"); err != nil {
				return err
			}
		case a == "--title" || strings.HasPrefix(a, "--title="):
			if v, err = readFlagValue(args, &i, "--title"); err != nil {
				return err
			}
			payload["title"] = v
		case a == "--body" || strings.HasPrefix(a, "--body="):
			if v, err = readFlagValue(args, &i, "--body"); err != nil {
				return err
			}
			payload["description"] = v
		case a == "--description" || strings.HasPrefix(a, "--description="):
			if v, err = readFlagValue(args, &i, "--description"); err != nil {
				return err
			}
			payload["description"] = v
		case a == "--body-file" || strings.HasPrefix(a, "--body-file="):
			if v, err = readFlagValue(args, &i, "--body-file"); err != nil {
				return err
			}
			raw, rerr := os.ReadFile(v)
			if rerr != nil {
				return fail("read %s: %v", v, rerr)
			}
			payload["description"] = string(raw)
		case a == "--status" || strings.HasPrefix(a, "--status="):
			if v, err = readFlagValue(args, &i, "--status"); err != nil {
				return err
			}
			payload["status"] = v
		case a == "--priority" || strings.HasPrefix(a, "--priority="):
			if v, err = readFlagValue(args, &i, "--priority"); err != nil {
				return err
			}
			payload["priority"] = v
		case a == "--assignee" || strings.HasPrefix(a, "--assignee="):
			if v, err = readFlagValue(args, &i, "--assignee"); err != nil {
				return err
			}
			payload["assignee"] = v
		case a == "--labels" || strings.HasPrefix(a, "--labels="):
			if v, err = readFlagValue(args, &i, "--labels"); err != nil {
				return err
			}
			setLabels = true
			labels = appendCSV(labels, v)
		case a == "--label" || strings.HasPrefix(a, "--label="):
			if v, err = readFlagValue(args, &i, "--label"); err != nil {
				return err
			}
			setLabels = true
			labels = appendCSV(labels, v)
		case strings.HasPrefix(a, "--"):
			return usageErr("unknown flag %s", a)
		default:
			if ref != "" {
				return usageErr("issue update takes one key or URL")
			}
			ref = a
		}
	}
	if setLabels {
		if labels == nil {
			labels = []string{}
		}
		payload["labels"] = labels
	}
	if d, ok := payload["description"].(string); ok {
		payload["description"] = c.viaMetis(d)
	}
	if ref == "" || len(payload) == 0 {
		return usageErr("issue update needs KEY|URL and at least one field (--title, --body, --status, --labels, --priority, --assignee)")
	}
	connID, key, err := c.resolveWriteTarget(ref, conn, "issue", "issues")
	if err != nil {
		return err
	}
	raw, err := c.connSend(http.MethodPatch, "/"+url.PathEscape(connID)+"/issue", url.Values{"key": {key}}, payload)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Issue *cliIssue `json:"issue"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Issue != nil {
		c.printIssue(out.Issue)
	}
	return nil
}

// issueComment: harnessly issue comment KEY|URL [--conn ID] [--body TEXT | --body-file PATH] [TEXT...].
func (c *cli) issueComment(args []string) error {
	var conn, ref, body string
	var text []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		var v string
		var err error
		switch {
		case a == "--conn" || strings.HasPrefix(a, "--conn="):
			if conn, err = readFlagValue(args, &i, "--conn"); err != nil {
				return err
			}
		case a == "--body" || strings.HasPrefix(a, "--body="):
			if body, err = readFlagValue(args, &i, "--body"); err != nil {
				return err
			}
		case a == "--body-file" || strings.HasPrefix(a, "--body-file="):
			if v, err = readFlagValue(args, &i, "--body-file"); err != nil {
				return err
			}
			raw, rerr := os.ReadFile(v)
			if rerr != nil {
				return fail("read %s: %v", v, rerr)
			}
			body = string(raw)
		case strings.HasPrefix(a, "--"):
			return usageErr("unknown flag %s", a)
		default:
			if ref == "" {
				ref = a
			} else {
				text = append(text, a)
			}
		}
	}
	if body == "" && len(text) > 0 {
		body = strings.Join(text, " ")
	}
	if ref == "" || strings.TrimSpace(body) == "" {
		return usageErr("issue comment needs KEY|URL and comment text")
	}
	connID, key, err := c.resolveWriteTarget(ref, conn, "issue", "issues")
	if err != nil {
		return err
	}
	raw, err := c.connSend(http.MethodPost, "/"+url.PathEscape(connID)+"/issue/comments", url.Values{"key": {key}}, map[string]string{"text": c.viaMetis(body)})
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Comment *struct {
			ID      string     `json:"id"`
			Author  *cliPerson `json:"author"`
			Text    string     `json:"text"`
			Created time.Time  `json:"created"`
		} `json:"comment"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Comment != nil {
		c.out("comment %s on %s\n%s\n", out.Comment.ID, key, strings.TrimSpace(out.Comment.Text))
	}
	return nil
}

// pageCreate: harnessly page create [--conn ID] [--space KEY] [--parent ID] --title TEXT [--body TEXT | --body-file PATH].
func (c *cli) pageCreate(args []string) error {
	var conn, space, parent, title, body string
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		var v string
		var err error
		switch {
		case a == "--conn" || strings.HasPrefix(a, "--conn="):
			if conn, err = readFlagValue(args, &i, "--conn"); err != nil {
				return err
			}
		case a == "--space" || strings.HasPrefix(a, "--space="):
			if space, err = readFlagValue(args, &i, "--space"); err != nil {
				return err
			}
		case a == "--parent" || strings.HasPrefix(a, "--parent="):
			if parent, err = readFlagValue(args, &i, "--parent"); err != nil {
				return err
			}
		case a == "--title" || strings.HasPrefix(a, "--title="):
			if title, err = readFlagValue(args, &i, "--title"); err != nil {
				return err
			}
		case a == "--body" || strings.HasPrefix(a, "--body="):
			if body, err = readFlagValue(args, &i, "--body"); err != nil {
				return err
			}
		case a == "--body-file" || strings.HasPrefix(a, "--body-file="):
			if v, err = readFlagValue(args, &i, "--body-file"); err != nil {
				return err
			}
			raw, rerr := os.ReadFile(v)
			if rerr != nil {
				return fail("read %s: %v", v, rerr)
			}
			body = string(raw)
		case strings.HasPrefix(a, "--"):
			return usageErr("unknown flag %s", a)
		default:
			pos = append(pos, a)
		}
	}
	if title == "" && len(pos) > 0 {
		title = strings.Join(pos, " ")
	}
	if strings.TrimSpace(title) == "" {
		return usageErr("page create needs --title TEXT")
	}
	if conn == "" {
		var err error
		if conn, err = c.primaryOf("pages"); err != nil {
			return err
		}
	}
	payload := map[string]any{"title": title}
	if space != "" {
		payload["space"] = space
	}
	if parent != "" {
		payload["parent"] = parent
	}
	if body != "" {
		payload["body"] = body
	}
	raw, err := c.connSend(http.MethodPost, "/"+url.PathEscape(conn)+"/pages", nil, payload)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Page *cliPage `json:"page"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Page != nil {
		c.printPage(out.Page)
	}
	return nil
}

// pageUpdate: harnessly page update ID|URL [--conn ID] [--title TEXT] [--body TEXT | --body-file PATH].
func (c *cli) pageUpdate(args []string) error {
	var conn, ref string
	payload := map[string]any{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		var v string
		var err error
		switch {
		case a == "--conn" || strings.HasPrefix(a, "--conn="):
			if conn, err = readFlagValue(args, &i, "--conn"); err != nil {
				return err
			}
		case a == "--title" || strings.HasPrefix(a, "--title="):
			if v, err = readFlagValue(args, &i, "--title"); err != nil {
				return err
			}
			payload["title"] = v
		case a == "--body" || strings.HasPrefix(a, "--body="):
			if v, err = readFlagValue(args, &i, "--body"); err != nil {
				return err
			}
			payload["body"] = v
		case a == "--body-file" || strings.HasPrefix(a, "--body-file="):
			if v, err = readFlagValue(args, &i, "--body-file"); err != nil {
				return err
			}
			raw, rerr := os.ReadFile(v)
			if rerr != nil {
				return fail("read %s: %v", v, rerr)
			}
			payload["body"] = string(raw)
		case strings.HasPrefix(a, "--"):
			return usageErr("unknown flag %s", a)
		default:
			if ref != "" {
				return usageErr("page update takes one id or URL")
			}
			ref = a
		}
	}
	if ref == "" || len(payload) == 0 {
		return usageErr("page update needs ID|URL and --title or --body")
	}
	connID, pageID, err := c.resolveWriteTarget(ref, conn, "page", "pages")
	if err != nil {
		return err
	}
	raw, err := c.connSend(http.MethodPatch, "/"+url.PathEscape(connID)+"/page", url.Values{"id": {pageID}}, payload)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Page *cliPage `json:"page"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Page != nil {
		c.printPage(out.Page)
	}
	return nil
}
