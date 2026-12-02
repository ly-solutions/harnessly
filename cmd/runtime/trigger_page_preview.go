package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

const (
	triggerPreviewLifetime = 10 * time.Minute
	triggerPreviewLimit    = 256
)

// Only the one-use nonce crosses the wire. The account pin and the version observed before the dry run stay on the runtime.
var pageTriggerPreviews = struct {
	sync.Mutex
	pending map[string]triggerPagePreview
}{pending: make(map[string]triggerPagePreview)}

type triggerPageInput struct {
	Recipe   mcprecipe.Recipe `json:"recipe"`
	Unmarked bool             `json:"unmarked"`
	Name     string           `json:"name"`
	Replace  string           `json:"replace"`
	Preview  string           `json:"preview"`
}

func (b triggerPageInput) fingerprint() [sha256.Size]byte {
	// Display names may be edited after preview; everything that affects the recipe and its execution is bound.
	b.Name, b.Preview = "", ""
	raw, _ := json.Marshal(b) // Recipe was decoded from JSON.
	return sha256.Sum256(raw)
}

type triggerPagePreview struct {
	service  *mcpconn.Service
	ref      string
	input    [sha256.Size]byte
	expires  time.Time
	pin      mcpconn.AccountPin
	version  int
	previous map[string]string
}

func keepTriggerPagePreview(p triggerPagePreview) string {
	token, now := rand.Text(), time.Now()
	p.expires = now.Add(triggerPreviewLifetime)
	pageTriggerPreviews.Lock()
	defer pageTriggerPreviews.Unlock()
	var oldest string
	var first time.Time
	for k, v := range pageTriggerPreviews.pending {
		if !now.Before(v.expires) {
			delete(pageTriggerPreviews.pending, k)
		} else if oldest == "" || v.expires.Before(first) {
			oldest, first = k, v.expires
		}
	}
	if len(pageTriggerPreviews.pending) >= triggerPreviewLimit {
		delete(pageTriggerPreviews.pending, oldest)
	}
	pageTriggerPreviews.pending[token] = p
	return token
}

func takeTriggerPagePreview(ms *mcpconn.Service, ref string, b triggerPageInput) (triggerPagePreview, bool) {
	fingerprint := b.fingerprint()
	pageTriggerPreviews.Lock()
	defer pageTriggerPreviews.Unlock()
	p, ok := pageTriggerPreviews.pending[b.Preview]
	if !ok || !time.Now().Before(p.expires) || p.service != ms || p.ref != ref || p.input != fingerprint {
		return triggerPagePreview{}, false
	}
	delete(pageTriggerPreviews.pending, b.Preview)
	return p, true
}
