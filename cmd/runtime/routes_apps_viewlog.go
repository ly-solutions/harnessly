package main

import (
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/preview/devtools"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
)

// The errors of the apps' views (internal/apps viewlog.go):
//
//	POST <platform>/apps/view-log   the page: {id, view, lines: [{at, level, text}]} — what a view it runs reported
//	POST <platform>/apps/view-console   the page: {slot, events} — the console of the view shown in that preview slot, for
//	     the preview tools (preview_console): the view's policy lets it send nothing itself
//	GET  /api/cli/apps/logs?id=&limit=&since=   harnessly app logs <id>: the last lines (written at or after since), oldest first
//
// Every line kept goes to the runtime's own log too, a few a minute for each app, so a view that throws in a loop does
// not fill it.

// viewLogRate is how many lines of one app the runtime's log takes in a minute.
const viewLogRate = 20

func appViewLogRoutes(d deps, reg *apps.Registry) []gate.Route {
	is := func(p string) func(*http.Request) bool { return func(r *http.Request) bool { return pathIs(r, p) } }
	var mu sync.Mutex
	logged := map[string][]time.Time{}
	toLog := func(id string, now time.Time) bool {
		mu.Lock()
		defer mu.Unlock()
		recent := logged[id][:0:0]
		for _, at := range logged[id] {
			if now.Sub(at) < time.Minute {
				recent = append(recent, at)
			}
		}
		if len(recent) >= viewLogRate {
			logged[id] = recent
			return false
		}
		logged[id] = append(recent, now)
		return true
	}

	report := func(w http.ResponseWriter, r *http.Request) {
		if sameorigin.Refuse(w, r) {
			return
		}
		if !d.SessionOK(r) {
			secretJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
			return
		}
		var b struct {
			ID    string             `json:"id"`
			View  string             `json:"view"`
			Lines []apps.ViewLogLine `json:"lines"`
		}
		if !readSecretBody(r, &b) || b.ID == "" {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		if _, err := reg.Find(b.ID); err != nil {
			secretJSON(w, http.StatusNotFound, map[string]string{"error": "not-found"})
			return
		}
		for i := range b.Lines {
			if b.Lines[i].View == "" {
				b.Lines[i].View = b.View
			}
		}
		now := time.Now()
		kept, err := reg.AppendViewLog(b.ID, b.Lines, now)
		if err != nil {
			agent.Log("warn", "apps: view log: "+err.Error())
			secretJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed"})
			return
		}
		for _, l := range kept {
			if !toLog(b.ID, now) {
				break
			}
			agent.Log("warn", "apps: view "+l.Level, agent.F{K: "id", V: b.ID}, agent.F{K: "view", V: l.View}, agent.F{K: "text", V: clip(l.Text, 300)})
		}
		secretJSON(w, http.StatusOK, map[string]any{"kept": len(kept)})
	}

	console := func(w http.ResponseWriter, r *http.Request) {
		if sameorigin.Refuse(w, r) {
			return
		}
		if !d.SessionOK(r) {
			secretJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, devtools.MaxReportBytes+1))
		if err != nil || len(raw) > devtools.MaxReportBytes {
			secretJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too-large"})
			return
		}
		body, err := jsvalue.Parse(raw)
		obj, isObject := body.(*jsvalue.Object)
		if err != nil || !isObject {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		named, _ := obj.Get("slot")
		slot, _ := named.(string)
		store := previewOf(d).store
		// Only a slot that shows the views now: the page speaks for a view, never for another site's page.
		target := store.TargetOf(slot)
		if port := appViewPort.Load(); port == 0 || target == nil || target.Kind != "port" || int64(target.Port) != port {
			secretJSON(w, http.StatusNotFound, map[string]string{"error": "not-found"})
			return
		}
		found := devtools.ParseReport(body, slot, target, store.Now().UnixMilli())
		if found == nil {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		store.Record(slot, found, true)
		secretJSON(w, http.StatusOK, map[string]any{"ok": true})
	}

	logs := func(w http.ResponseWriter, r *http.Request) {
		if d.CLI == nil || !d.CLI.OK(r) {
			secretJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
			return
		}
		if r.Method != http.MethodGet {
			secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
			return
		}
		id := r.URL.Query().Get("id")
		if id == "" {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		if _, err := reg.Find(id); err != nil {
			secretJSON(w, http.StatusNotFound, map[string]string{"error": "not-found"})
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > apps.ViewLogMax {
			limit = apps.ViewLogMax
		}
		// since: only the lines written at or after it (milliseconds), for --since and --follow.
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		lines, err := reg.ViewLogSince(id, since, limit)
		if err != nil {
			agent.Log("warn", "apps: view log: "+err.Error())
			secretJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed"})
			return
		}
		secretJSON(w, http.StatusOK, map[string]any{"id": id, "lines": lines})
	}

	// Written out whole: tools/web-routes-check.mjs reads the served paths from these literals.
	return []gate.Route{
		{Match: is(platformAPI + "/apps/view-log"), Handler: http.HandlerFunc(report)},
		{Match: is("/agents" + platformAPI + "/apps/view-log"), Handler: http.HandlerFunc(report)},
		{Match: is(platformAPI + "/apps/view-console"), Handler: http.HandlerFunc(console)},
		{Match: is("/agents" + platformAPI + "/apps/view-console"), Handler: http.HandlerFunc(console)},
		{Match: is("/api/cli/apps/logs"), Handler: http.HandlerFunc(logs)},
	}
}
