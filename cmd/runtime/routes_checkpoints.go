package main

import (
	"net/http"
	"path/filepath"

	"github.com/ly-solutions/harnessly/internal/checkpoints"
	"github.com/ly-solutions/harnessly/internal/nodejson"
)

// The snapshot of a tab's folder taken when its agent's turn ends; /rewind returns to one (v2_rewind.go).

// checkpointStore is where the core keeps the snapshots; the deployment names the refs as the previous runtime did.
func (c *core) checkpointStore() *checkpoints.Store {
	return &checkpoints.Store{Dir: filepath.Join(c.cfg.DataDir, "checkpoints"), Home: c.cfg.Home,
		Namespace: env("RUNTIME_CHECKPOINT_NAMESPACE", "harnessly"), TmpTag: env("RUNTIME_CHECKPOINT_TMP_TAG", "hs"),
		Pool: env("RUNTIME_CHECKPOINT_POOL", "off") == "on"}
}

// turnEnd snapshots a tab's folder once its agent's turn ended, while the timeline slice runs.
func (c *core) turnEnd(tabID, cwd string) {
	if c.timelineOn() {
		c.checkpointStore().SnapshotTurnEnd(tabID, cwd)
	}
}

// answerJSON is res.json of the old dispatcher: the ETag of the bytes, and a 304 that keeps the JSON content type.
func answerJSON(r *http.Request, status int, v any, h http.Header) (int, any, http.Header) {
	status, body, h := nodejson.Answer(r, status, v, h)
	if status == http.StatusNotModified {
		h.Set("Content-Type", "application/json; charset=utf-8")
	}
	return status, body, h
}
