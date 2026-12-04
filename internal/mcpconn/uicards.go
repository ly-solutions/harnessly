package mcpconn

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// A tool of a connected server that draws its answer (MCP Apps, SEP-1865) names a ui:// resource — in the tool's own
// _meta.ui.resourceUri (or the older "ui/resourceUri"), or in the result's. The hub reads that resource from the same
// server, keeps its HTML here and hands the agent the result as a card the chat draws: `{"_meta":{"ui":{"resourceUri":
// "ui://hub/<id>"}}, …}`. The chat draws the page in a sandbox of its own, with no network, in the theme.

// UICardHost is the host part of a card's URI: ui://hub/<id>.
const UICardHost = "hub"

// MaxUIResource is the most a card's page may weigh.
const MaxUIResource = 2 << 20

// maxCardText is the most the card result given to the agent may weigh (the chat's transcript keeps a card up to 64 KiB).
const maxCardText = 60 << 10

var uiCardID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// UICards keeps the pages of connected servers' cards by the hash of their content.
type UICards struct{ Dir string }

// UICard is one kept card page.
type UICard struct {
	HTML       string `json:"html"`
	Connection string `json:"connection"`
	Tool       string `json:"tool"`
	URI        string `json:"uri"`
}

// Put keeps the page and gives its id.
func (u *UICards) Put(c UICard) (string, error) {
	sum := sha256.Sum256([]byte(c.Connection + "\x00" + c.URI + "\x00" + c.HTML))
	id := hex.EncodeToString(sum[:16])
	if err := os.MkdirAll(u.Dir, 0o700); err != nil {
		return "", err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	file := filepath.Join(u.Dir, id+".json")
	if _, err := os.Stat(file); err == nil {
		return id, nil
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return "", err
	}
	return id, os.Rename(tmp, file)
}

// Get reads a kept page by its id.
func (u *UICards) Get(id string) (UICard, error) {
	var c UICard
	if !uiCardID.MatchString(id) {
		return c, os.ErrNotExist
	}
	raw, err := os.ReadFile(filepath.Join(u.Dir, id+".json"))
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(raw, &c)
}

// uiResourceOf is the ui:// resource a _meta names, "" for none.
func uiResourceOf(meta json.RawMessage) string {
	if len(meta) == 0 {
		return ""
	}
	var m struct {
		UI struct {
			ResourceURI string `json:"resourceUri"`
		} `json:"ui"`
		Old string `json:"ui/resourceUri"`
	}
	if json.Unmarshal(meta, &m) != nil {
		return ""
	}
	for _, u := range []string{m.UI.ResourceURI, m.Old} {
		if strings.HasPrefix(u, "ui://") && len(u) < 512 {
			return u
		}
	}
	return ""
}

// readUIResource reads a ui:// resource's page from the server: its text, or its blob decoded, when it is HTML.
func readUIResource(ctx context.Context, c caller, uri string) (string, error) {
	raw, err := c.call(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return "", err
	}
	var r struct {
		Contents []struct {
			URI      string `json:"uri"`
			MimeType string `json:"mimeType"`
			Text     string `json:"text"`
			Blob     string `json:"blob"`
		} `json:"contents"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return "", errors.New("bad resources/read result")
	}
	for _, c := range r.Contents {
		if c.MimeType != "" && !strings.HasPrefix(c.MimeType, "text/html") {
			continue
		}
		page := c.Text
		if page == "" && c.Blob != "" {
			b, err := base64.StdEncoding.DecodeString(c.Blob)
			if err != nil {
				continue
			}
			page = string(b)
		}
		if page == "" {
			continue
		}
		if len(page) > MaxUIResource {
			return "", errors.New("the card's page is too big")
		}
		return page, nil
	}
	return "", errors.New("the resource has no HTML page")
}

// cardOf makes the result of a tool that names a ui:// resource into a card of the chat: the page is read from the same
// server and kept, and the result handed to the agent names it. The result as it came when anything is missing.
func (h *Hub) cardOf(ctx context.Context, srv Server, tool string, res json.RawMessage, lookup func(string) (Server, error)) json.RawMessage {
	if h.Cards == nil || len(res) > maxCardText {
		return res
	}
	var r struct {
		Meta              json.RawMessage `json:"_meta"`
		Content           json.RawMessage `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	if json.Unmarshal(res, &r) != nil || r.IsError {
		return res
	}
	uri := uiResourceOf(r.Meta)
	if uri == "" {
		if specs, err := h.S.ToolSpecs(ctx, srv.ID); err == nil {
			for _, s := range specs {
				if s.Name == tool {
					uri = uiResourceOf(s.Meta)
					break
				}
			}
		}
	}
	if uri == "" {
		return res
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var page string
	_, err := h.S.withServer(rctx, srv.ID, lookup, true, func(c caller) (json.RawMessage, error) {
		var err error
		page, err = readUIResource(rctx, c, uri)
		return nil, err
	})
	if err != nil {
		return res
	}
	id, err := h.Cards.Put(UICard{HTML: page, Connection: srv.Slug, Tool: tool, URI: uri})
	if err != nil {
		return res
	}
	card := map[string]any{
		"_meta":      map[string]any{"ui": map[string]any{"resourceUri": "ui://" + UICardHost + "/" + id}},
		"connection": srv.Slug,
		"tool":       tool,
	}
	if len(r.Content) > 0 {
		card["content"] = r.Content
	}
	if len(r.StructuredContent) > 0 {
		card["structuredContent"] = r.StructuredContent
	}
	var text bytes.Buffer
	enc := json.NewEncoder(&text)
	enc.SetEscapeHTML(false)
	if enc.Encode(card) != nil || text.Len() > maxCardText {
		return res
	}
	out, _ := json.Marshal(map[string]any{"content": []map[string]any{{"type": "text", "text": strings.TrimSpace(text.String())}}})
	return out
}
