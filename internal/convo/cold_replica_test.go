package convo

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

type restartTerminals struct {
	*fakeTerms
	known bool
}

func (s *restartTerminals) WatchedForUnload(string, string) (bool, bool) {
	return s.watched, s.known
}

// Start with a real saved feed, as if the chat's old terminal had been
// removed and the runtime restarted after a night with no activity.
func savedColdChat(t *testing.T) (*rig, *restartTerminals, convFile) {
	t.Helper()
	r, _ := restRig(t)
	r.stopAgent()
	r.rt.Stop()
	saved, err := r.rt.d.Store.loadConv(r.id)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Rest == nil || saved.Conv.LastTurn == nil || saved.Conv.LastTurn.EndedAt == nil {
		t.Fatal("fixture did not finish its last turn")
	}
	saved.AgentSessionID = r.uuid()
	saved.Conv.State.Resumable = true
	saved.Conv.SeenAt = r.clock.Now().UnixMilli()
	r.clock.Sleep(2 * UnloadAfter)
	r.machine.probes["s1"] = Probe{}
	terms := &restartTerminals{fakeTerms: &fakeTerms{owned: true}, known: true}
	r.deps = func(d *Deps) { d.Terminals = terms }
	return r, terms, saved
}

func startSavedChat(t *testing.T, r *rig, saved convFile) {
	t.Helper()
	r.rt = r.runtime()
	if err := r.rt.d.Store.saveConv(saved); err != nil {
		t.Fatal(err)
	}
	if err := r.rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.rt.Stop)
}

func TestColdRestartDoesNotCreateActivityOrHistoryWork(t *testing.T) {
	for _, gone := range []bool{false, true} {
		t.Run(map[bool]string{true: "gone", false: "present"}[gone], func(t *testing.T) {
			r, _, f := savedColdChat(t)
			if gone {
				if err := os.Remove(r.path); err != nil {
					t.Fatal(err)
				}
				f.Rest = nil
				f.Conv.HistoryGone = true
			}
			startSavedChat(t, r, f)
			if got := r.rt.ConvOfSession(f.Session); got != r.id || !r.rt.OwnsSession(f.Session) {
				t.Fatalf("no owner: %q", got)
			}
			r.clock.Sleep(2 * HistoryQuiet)
			if got := r.rt.LookForHistory(); len(got) != 0 {
				t.Fatalf("unexpected change on sweep: %v", got)
			}
			rec := r.record()
			if r.rt.Parked() != 1 || r.rt.Loaded() != 0 || rec.HistoryGone != gone || rec.Rev != f.Conv.Rev || rec.State != f.Conv.State {
				t.Fatalf("parked %d loaded %d rev %d -> %d state %+v -> %+v", r.rt.Parked(), r.rt.Loaded(), f.Conv.Rev, rec.Rev, f.Conv.State, rec.State)
			}
			// A real visit still revives it and keeps it for the full idle window.
			got := r.snap()
			if !gone && (len(got.Entries) < 2 || len(got.Turns) != 1) {
				t.Fatalf("lost page %+v", got)
			}
			if r.rt.Loaded() != 1 || len(r.rt.Unload()) != 0 {
				t.Fatal("visit did not revive the chat")
			}
		})
	}
}

func TestColdRestartKeepsUncertainOrBusyConversations(t *testing.T) {
	for _, test := range []string{"unknown", "watched", "recent", "queue", "lost", "changed", "unconfirmed", "returned", "running", "background", "disabled"} {
		t.Run(test, func(t *testing.T) {
			r, terms, f := savedColdChat(t)
			switch test {
			case "unknown":
				terms.known = false
			case "watched":
				terms.watched = true
			case "recent":
				f.Conv.SeenAt = r.clock.Now().UnixMilli()
			case "queue":
				f.Outbox.Flight = "pending"
			case "lost":
				f.LostAtWork = true
			case "changed":
				r.say("new words")
			case "unconfirmed":
				if err := os.Remove(r.path); err != nil {
					t.Fatal(err)
				}
			case "returned":
				f.Conv.HistoryGone = true
			case "running":
				f.Conv.State.K = wire.StateReady
			case "background":
				f.Conv.BgAgents = 1
			case "disabled":
				r.deps = func(d *Deps) { d.Terminals = terms; d.LegacyLife = true }
			}
			startSavedChat(t, r, f)
			if r.rt.Loaded() != 1 || r.rt.Parked() != 0 {
				t.Fatal("skipped restart checks")
			}
		})
	}
}

func TestReplicaReadsDoNotRenewAnIdleChat(t *testing.T) {
	for _, visit := range []bool{false, true} {
		t.Run(map[bool]string{true: "then visit", false: "background only"}[visit], func(t *testing.T) {
			r, _, f := savedColdChat(t)
			startSavedChat(t, r, f)
			s := &wire.Server{Service: r.rt, Limits: wire.DefaultLimits}
			read := func(background bool, path string) wire.TurnsPage {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, "/api/v2/conversations/"+r.id+path, nil)
				if background {
					req.Header.Set(wire.ReplicaReadHeader, "1")
				}
				w := httptest.NewRecorder()
				s.ServeHTTP(w, req)
				if w.Code != http.StatusOK {
					t.Fatalf("history read %s: %d %s", path, w.Code, w.Body.String())
				}
				var got wire.TurnsPage
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				return got
			}
			if r.rt.Loaded() != 0 {
				t.Fatal("expected a parked chat")
			}
			for _, path := range []string{"/turns?limit=100", "/turns?steps=all&limit=20"} {
				page := read(true, path)
				if len(page.Turns) != 1 || len(page.Entries) < 2 {
					t.Fatalf("partial backfill %+v", page)
				}
			}
			a := r.rt.loaded(r.id)
			if a == nil || !a.c.replicaOnly {
				t.Fatal("backfill did not keep steps available")
			}
			if visit {
				// Same URL as the machine agent, but no background marker.
				read(false, "/turns?limit=100")
				read(true, "/turns?limit=100")
			}
			r.tick(2 * LookGone)
			if visit {
				if a.c.fd.Released() || len(r.rt.Unload()) != 0 {
					t.Fatal("background copy cut a real reader's window short")
				}
			} else if !a.c.fd.Released() || len(r.rt.Unload()) != 1 || r.rt.Parked() != 1 {
				t.Fatalf("background copy blocked next sweep: used %v feed uses %d tracked %d", time.Unix(0, a.used.Load()), a.c.fd.Uses(), a.c.fdUses)
			}
		})
	}
}

func TestBackgroundReadOfMissingHistoryKeepsRevision(t *testing.T) {
	r, _, f := savedColdChat(t)
	if err := os.Remove(r.path); err != nil {
		t.Fatal(err)
	}
	f.Rest, f.Conv.HistoryGone = nil, true
	startSavedChat(t, r, f)
	s := &wire.Server{Service: r.rt, Limits: wire.DefaultLimits}
	req := httptest.NewRequest(http.MethodGet, "/api/v2/conversations/"+r.id+"/turns?limit=100", nil)
	req.Header.Set(wire.ReplicaReadHeader, "1")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("read: %d %s", w.Code, w.Body.String())
	}
	r.tick(2 * LookGone)
	if got := r.record(); got.Rev != f.Conv.Rev || got.State != f.Conv.State || !got.HistoryGone {
		t.Fatalf("backfill changed the stopped chat: rev %d -> %d, state %+v", f.Conv.Rev, got.Rev, got.State)
	}
	if len(r.rt.Unload()) != 1 {
		t.Fatal("an empty backfill kept the chat in memory")
	}
}
