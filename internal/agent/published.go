package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The documents published from this machine, by slug: `harnessly open <slug>` opens one by its name alone, and a word that
// names none is refused instead of taken for a file. Every publish passes this agent (docrelay.go), whoever asked for it.

const (
	publishedFile = "published-docs.json"
	// publishedMax bounds the list; the oldest go first.
	publishedMax = 500
)

// PublishedDoc is one document. URL is the address the hub answered with, "" from an older hub.
type PublishedDoc struct {
	Slug  string `json:"slug"`
	URL   string `json:"url,omitempty"`
	Title string `json:"title,omitempty"`
	At    int64  `json:"at"`
	// Session is the tmux session of the tab it was first published from, "" when nobody said: a chat behind the apps'
	// wall may update only its own documents (cmd/runtime/routes_docs_publish.go).
	Session string `json:"session,omitempty"`
}

// Published is the document of this slug published from the machine whose data folder this is.
func Published(dataDir, slug string) (PublishedDoc, bool) {
	list := readPublished(dataDir)
	for i := len(list) - 1; i >= 0; i-- {
		if slug != "" && list[i].Slug == slug {
			return list[i], true
		}
	}
	return PublishedDoc{}, false
}

func readPublished(dataDir string) []PublishedDoc {
	raw, err := os.ReadFile(filepath.Join(dataDir, publishedFile))
	if err != nil {
		return nil
	}
	var list []PublishedDoc
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

var publishedMu sync.Mutex

// notePublished keeps a publish the hub took.
func (a *Agent) notePublished(title, session string, res DocResult, now time.Time) {
	if res.Status != 200 && res.Status != 201 {
		return
	}
	d := PublishedDoc{}
	if json.Unmarshal(res.Body, &d) != nil || d.Slug == "" {
		return
	}
	d.Title, d.At, d.Session = title, now.UnixMilli(), session
	publishedMu.Lock()
	defer publishedMu.Unlock()
	list := []PublishedDoc{}
	for _, had := range readPublished(a.cfg.DataDir) {
		if had.Slug != d.Slug {
			list = append(list, had)
		} else if had.Session != "" {
			d.Session = had.Session
		}
	}
	list = append(list, d)
	if len(list) > publishedMax {
		list = list[len(list)-publishedMax:]
	}
	raw, err := json.Marshal(list)
	if err == nil {
		err = writeFileAtomic(filepath.Join(a.cfg.DataDir, publishedFile), raw)
	}
	if err != nil {
		Log("warn", "a published document was not noted", F{"error", err.Error()})
	}
}
