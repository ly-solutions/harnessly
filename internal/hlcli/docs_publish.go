package hlcli

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/docsreader"
)

// `harnessly docs publish`: a document for the person goes through the machine agent's loopback /docs/publish to the
// hub's doc.publish (owner, space, binding to the machine), so it shows in the Documents app. `artifacts publish`
// writes to the catalog directly and leaves no such record: it stays the fallback for a machine without a hub.

var docTitleRe = regexp.MustCompile(`(?m)^#\s+(.+?)\s*$`)

// docsElsewhere is the way past the hub, named only on a machine that has it: the documents service's own command.
func (c *cli) docsElsewhere() string {
	if strings.TrimSpace(c.env.Getenv("ARTIFACTS_URL")) == "" {
		return "Keep the file and give its text in the answer: there is no address to share"
	}
	return "Fallback (the document will not be listed there, and everyone who can sign in to the catalog can read it): artifacts publish --file FILE --title \"…\""
}

func (c *cli) docsPublish(a docsArgs) error {
	if len(a.pos) != 1 {
		return usageErr("docs publish takes one file: harnessly docs publish report.md --title \"…\" [--slug S]")
	}
	file := c.absPath(a.pos[0])
	format := ""
	switch strings.ToLower(filepath.Ext(file)) {
	case ".md", ".markdown":
		format = "md"
	case ".html", ".htm":
		format = "html"
	default:
		return usageErr("a document is a .md or .html file")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return fail("the document: %v", err)
	}
	content := string(raw)
	title := strings.TrimSpace(a.title)
	if title == "" {
		if m := docTitleRe.FindStringSubmatch(content); m != nil && format == "md" {
			title = m[1]
		} else {
			title = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
		}
	}
	vis := "private"
	if a.public {
		vis = "public"
	}
	body := map[string]any{
		"title": title, "format": format, "content": content, "visibility": vis,
		"source": map[string]string{"path": file, "cwd": filepath.Dir(file)}, "session": c.session(),
	}
	if a.slug != "" {
		body["slug"] = a.slug
	}
	if a.note != "" {
		body["note"] = a.note
	}
	out, raw, err := c.sendDoc(body)
	if err != nil {
		return err
	}
	address := c.docAddress(out)
	if c.json {
		c.printRaw(withURL(raw, address))
		return nil
	}
	if address != "" {
		c.out("%s\n", address)
	}
	if out.PublicURL != "" {
		c.out("%s\n", out.PublicURL)
	}
	verb := "updated"
	if out.Created {
		verb = "published"
	}
	c.out("%s %s, version %d (in the Documents app)\n", verb, out.Slug, out.Version)
	if address == "" {
		c.out("this machine does not know its hub's address, so there is no link: the document is in the hub's Documents app\n")
		return nil
	}
	c.out("show it in the pane: harnessly open %s\n", address)
	return nil
}

// docAddress is where a published document is read, as the pane and the chat's card know it. The hub's own word comes
// first; an older hub says none, and then it is the documents host this machine was given, or the reader on the address
// of the hub that keeps its documents. "" when the machine knows neither.
func (c *cli) docAddress(d sentDoc) string {
	if d.URL != "" {
		return d.URL
	}
	return c.slugAddress(d.Slug)
}

func (c *cli) slugAddress(slug string) string {
	if at := docsreader.SlugAddress(c.env.Getenv, slug); at != "" || c.env.Getenv(docsreader.EnvReader) != "" {
		return at
	}
	// A tab older than its hub link, or a terminal of the person's: the runtime reads the same files (cmd/runtime/hub_links.go).
	// A hub that only observes the machine is not named: it never got the document.
	hub, _ := agent.DocsHub([]string{c.dataDir(), filepath.Join(c.dataDir(), "hub")})
	return docsreader.Of(docsreader.Address(hub)).URL(slug)
}

// withURL puts the address into the hub's record when the hub, an older one, did not.
func withURL(raw json.RawMessage, address string) json.RawMessage {
	var rec map[string]any
	if address == "" || json.Unmarshal(raw, &rec) != nil || rec["url"] == address {
		return raw
	}
	rec["url"] = address
	if out, err := json.Marshal(rec); err == nil {
		return out
	}
	return raw
}

// sentDoc is the hub's record of a published document.
type sentDoc struct {
	Slug    string `json:"slug"`
	Version int    `json:"version"`
	Created bool   `json:"created"`
	// URL is where the hub shows it; "" from an older hub.
	URL       string `json:"url"`
	PublicURL string `json:"publicUrl"`
}

// sendDoc passes a document to the hub through the machine agent and returns its record, parsed and as it came.
func (c *cli) sendDoc(body map[string]any) (out sentDoc, raw json.RawMessage, err error) {
	status, resp, err := agent.CallLocal(c.env.Client, c.dataDir(), c.env.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), "/docs/publish", body, 70*time.Second)
	if errors.Is(err, agent.ErrNoAgent) {
		// No agent.json here: behind the apps' wall, or on another host, it is out of sight. The runtime knows.
		status, resp, err = c.call(http.MethodPost, "/api/cli/docs/publish", nil, body)
		if err != nil {
			return out, nil, fail("the document cannot go into the Documents app: there is no hub agent in %s, and the runtime did not take it: %v. %s", c.dataDir(), err, c.docsElsewhere())
		}
		if errCode(resp) == "no-hub" {
			return out, nil, fail("there is no hub on this machine, so the document cannot go into the Documents app. %s", c.docsElsewhere())
		}
	}
	if err != nil {
		return out, nil, fail("the document did not go to the hub: %v", err)
	}
	if status == http.StatusUnprocessableEntity {
		var s struct {
			Kind string `json:"kind"`
			Line int    `json:"line"`
		}
		_ = json.Unmarshal(resp, &s)
		return out, nil, fail("the document holds a secret (%s) on line %d; remove it and publish again", s.Kind, s.Line)
	}
	if status == http.StatusServiceUnavailable {
		return out, nil, fail("the hub does not take documents now (503): %s. Try again in a minute. If it stays so: %s", errText(resp), c.docsElsewhere())
	}
	if status != http.StatusOK {
		return out, nil, apiError(status, resp)
	}
	// The agent answers {status, body}: the hub's own status and body.
	var ans struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	if json.Unmarshal(resp, &ans) != nil || ans.Status == 0 {
		return out, nil, fail("the hub answered unexpectedly")
	}
	if ans.Status == http.StatusServiceUnavailable {
		return out, nil, fail("the hub did not take the document (503): %s. %s", errText(ans.Body), c.docsElsewhere())
	}
	if ans.Status != http.StatusOK {
		return out, nil, apiError(ans.Status, ans.Body)
	}
	if json.Unmarshal(ans.Body, &out) != nil || out.Slug == "" {
		return out, nil, fail("the hub answered without a document")
	}
	return out, ans.Body, nil
}

func errCode(raw []byte) string {
	var e struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &e)
	return e.Code
}

func errText(raw []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	if e.Error == "" {
		return strings.TrimSpace(string(raw))
	}
	return e.Error
}
