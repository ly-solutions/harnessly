package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/designrec"
	"github.com/ly-solutions/harnessly/internal/files"
	"github.com/ly-solutions/harnessly/internal/filestore"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/storelink"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The records of the library's entities (a project, a design system, a video, a deck) go into the store on
// every change and once when the machine connects: under a hub it is the hub's copy that stays when this machine is off,
// on a runtime of its own it is the embedded store. The hub's row of a project is filled from them (for
// everyone, no switch). GET <platform>/design/records-check answers
// whether the store has as many as the machine (designrec.Report).

// libraryRecords is what the machine's library says of each project, in the shape the store keeps it.
func libraryRecords(d deps) []filestore.Record {
	lib := designAPI(d).L
	st := (&v2Designly{file: filepath.Join(d.DataDir, "v2", "designly.json")}).state()
	// A document of a type an app adds is recorded with that type (kind-docs.json): the hub lists the apps' documents by
	// it under hub-apps-catalog, and without it they were sites to the hub.
	appDocs := apps.Open(d.DataDir).DocKinds()
	arts := lib.ListArtifacts()
	releases := lib.Releases()
	out := make([]filestore.Record, 0, len(arts))
	for _, a := range arts {
		if a == nil || a.ID == "" {
			continue
		}
		kind, ok := appDocs[a.ID]
		if !ok {
			kind = string(kindOf(st, lib, a.ID))
		}
		r := filestore.Record{ID: a.ID, Title: a.Title, Kind: kind, At: a.UpdatedAt}
		if a.Cover != nil {
			r.Preview = *a.Cover
			if len(r.Preview) > 512 {
				r.Preview = ""
			}
		}
		// the library's facts of the project that only this machine works out, for the hub to show with the
		// machine off.
		r.Check = recordCheck(lib.CheckSummaryOf(a.ID))
		if releases != nil {
			r.Release = recordRelease(lib.ProjectReleaseOf(a.ID, releases))
		}
		out = append(out, r)
	}
	return out
}

func recordCheck(c *design.CheckSummary) *filestore.RecordCheck {
	if c == nil {
		return nil
	}
	out := filestore.RecordCheck{FinishedAt: c.FinishedAt, Done: c.Done, Total: c.Total, Broken: c.Broken, Warnings: c.Warnings}
	if c.Failure != nil {
		f := *c.Failure
		if r := []rune(f); len(r) > 500 {
			f = string(r[:500])
		}
		out.Failure = &f
	}
	return &out
}

func recordRelease(p *design.ProjectRelease) *filestore.RecordRelease {
	if p == nil {
		return nil
	}
	return &filestore.RecordRelease{Current: p.Current, Pinned: p.Pinned, Upgrade: p.Upgrade}
}

// wireCheck and wireRelease give the library's card the same facts the records carry to the hub.
func wireCheck(c *filestore.RecordCheck) *wire.DesignCheck {
	if c == nil {
		return nil
	}
	return &wire.DesignCheck{FinishedAt: c.FinishedAt, Done: c.Done, Total: c.Total, Broken: c.Broken, Warnings: c.Warnings,
		Failure: c.Failure}
}

func wireRelease(r *filestore.RecordRelease) *wire.DesignRelease {
	if r == nil {
		return nil
	}
	return &wire.DesignRelease{Current: r.Current, Pinned: r.Pinned, Upgrade: r.Upgrade}
}

// recordsSession is the running writer of the records, for the check's route.
type recordsSession struct {
	s      *designrec.Syncer
	source func() []filestore.Record
}

var recordsLive atomic.Pointer[recordsSession]

// startRecords writes all records once the store is there, then again a moment after the library changes (and every five
// minutes, in case a change went unseen); it returns when ctx ends. The first push is followed by the check, whose result
// goes to the journal.
//
// blocked runs the apps' checks of the share trigger on a project: with it, each record carries the verdict
// of the checks at the project's revision in the store (share_verdicts.go); nil writes none.
func startRecords(ctx context.Context, l *storelink.Link, library func() []filestore.Record, watch func(func()) func(), covers func(context.Context, *designrec.Syncer), blocked func(context.Context, string) bool) {
	if err := l.Ready(ctx, 10*time.Minute); err != nil {
		return
	}
	source := library
	var verdicts *shareVerdicts
	verdictKick := make(chan struct{}, 1)
	if blocked != nil {
		verdicts = newShareVerdicts(linkVerdicts{l: l}, blocked)
		source = func() []filestore.Record {
			recs := library()
			verdicts.attach(recs)
			return recs
		}
	}
	sess := &recordsSession{s: &designrec.Syncer{Author: "runtime", Clients: func(kind string) designrec.Store { return l.Client(kind) },
		Sends: func(project string) bool { return l.Sends(filestore.KindDesign, project) }}, source: source}
	recordsLive.Store(sess)
	defer recordsLive.CompareAndSwap(sess, nil)
	push := func() {
		if covers != nil {
			covers(ctx, sess.s)
		}
		recs := source()
		if n, err := sess.s.Push(ctx, recs); err != nil {
			if ctx.Err() == nil {
				agent.Log("warn", "design records: not all reached the store", agent.F{K: "error", V: err.Error()})
			}
		} else if n > 0 {
			agent.Log("info", "design records: written", agent.F{K: "count", V: n})
		}
	}
	push()
	if rep, err := sess.s.Reconcile(ctx, source()); err != nil {
		agent.Log("warn", "design records: the check could not run", agent.F{K: "error", V: err.Error()})
	} else if !rep.OK {
		agent.Log("warn", "design records: the store lacks entities the machine has", agent.F{K: "missing", V: len(rep.Missing)})
	} else {
		agent.Log("info", "design records: the store has what the machine has", agent.F{K: "entities", V: len(source())})
	}
	kick := make(chan struct{}, 1)
	poke := func(c chan struct{}) {
		select {
		case c <- struct{}{}:
		default:
		}
	}
	if verdicts != nil {
		go verdicts.run(ctx, library, verdictKick, func() { poke(kick) })
	}
	if watch != nil {
		if stop := watch(func() {
			poke(kick)
			poke(verdictKick)
		}); stop != nil {
			defer stop()
		}
	}
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			push()
		case <-kick:
			// A moment after the last change: an editor writes many files in a row.
			select {
			case <-time.After(3 * time.Second):
			case <-ctx.Done():
				return
			}
			select {
			case <-kick:
			default:
			}
			push()
		}
	}
}

// watchLibrary calls fn on every change of the library; the returned func stops it.
func watchLibrary(d deps) func(func()) func() {
	return func(fn func()) func() {
		stop, ok := designAPI(d).L.Subscribe(func(string) { fn() })
		if !ok {
			return nil
		}
		return stop
	}
}

// designRecordsRoutes is GET <platform>/design/records-check.
func designRecordsRoutes() []gate.Route {
	path := platformAPI + "/design/records-check"
	return []gate.Route{{Slice: "design", Match: func(r *http.Request) bool {
		return r.Method == http.MethodGet && files.RouteIs(r, path)
	}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess := recordsLive.Load()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if sess == nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"records_not_started"}`))
			return
		}
		rep, err := sess.s.Reconcile(r.Context(), sess.source())
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	})}}
}

// pushCovers puts the cover picture of each project into the store, apart from the design's revisions, and the pictures
// of its boards the gallery drew, so the hub's library shows its cards while this machine is off.
func pushCovers(d deps) func(context.Context, *designrec.Syncer) {
	return func(ctx context.Context, s *designrec.Syncer) {
		lib := designAPI(d).L
		for _, a := range lib.ListArtifacts() {
			if a == nil || ctx.Err() != nil {
				continue
			}
			if err := pushThumbs(ctx, s, lib.DrawnThumbs(a.ID), a.ID); err != nil {
				agent.Log("warn", "design records: a board's picture did not reach the store", agent.F{K: "error", V: err.Error()})
				return
			}
			p := lib.CoverFile(a.ID)
			if p == "" {
				continue
			}
			if fi, err := os.Stat(p); err != nil || fi.Size() > filestore.MaxCoverBytes {
				continue
			}
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			if _, err := s.PushCover(ctx, a.ID, b); err != nil {
				agent.Log("warn", "design records: a cover did not reach the store", agent.F{K: "error", V: err.Error()})
				return
			}
		}
	}
}

func pushThumbs(ctx context.Context, s *designrec.Syncer, thumbs []design.DrawnThumb, id string) error {
	for _, t := range thumbs {
		read := func() ([]byte, error) {
			if fi, err := os.Stat(t.File); err != nil || fi.Size() > filestore.MaxThumbBytes {
				return nil, err
			}
			return os.ReadFile(t.File)
		}
		if _, err := s.PushThumb(ctx, id, t.Board, t.Name, read); err != nil {
			return err
		}
	}
	return nil
}
