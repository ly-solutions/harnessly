package dot

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A URL key, the older external reference and an explicit item link can point
// to one case at once. They are locators, not customer statements.
func TestV14ObjectCaseKeyDoesNotProveTheOutcome(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	const path = "https://desk.example.org/teams/4/conversations/12"
	seed := func(title, external string) WatchItem {
		item, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: title, ExternalRef: external, Notes: "irrelevant archive text"})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	keyed := seed("active case", "")
	_, err := s.AddCaseKeys(ctx, "u1", keyed.ID, []CaseKey{{Kind: KeyURL, Value: path + "/"}})
	if err != nil {
		t.Fatal(err)
	}
	seed("other", path+"0")
	seed("other tenant", strings.Replace(path, "/4/", "/5/", 1))
	req := SearchRequest{Query: path, Need: []string{"ответ клиента"}}
	lookup := func(owner string, q SearchRequest, want int) []SearchHit {
		t.Helper()
		res, err := s.FederatedSearch(ctx, owner, q)
		if err != nil || len(res.Hits) != want || len(res.Satisfied) != 0 || len(res.Missing) != 1 {
			t.Fatalf("lookup (%d) %+v %v", want, res, err)
		}
		for _, h := range res.Hits {
			if !h.Candidate || h.Evidence != "" || h.Source != "hub" || h.Snippet != path || h.CaseID == "" {
				t.Fatalf("link presented as proof: %+v", h)
			}
		}
		return res.Hits
	}
	if lookup("u1", req, 1)[0].CaseID != keyed.ID {
		t.Fatal("wrong case")
	}
	lookup("u2", req, 0)
	known := req
	known.Scope = ScopeKnown
	lookup("u1", known, 0)
	known.About = "case:" + keyed.ID
	lookup("u1", known, 1)
	stale := req
	stale.Until = now.UnixMilli()
	lookup("u1", stale, 0)
	original := caseOf(t, s, keyed.ID)
	if _, err = s.AddItemLink(ctx, "u1", keyed.ID, ItemLink{RefKind: RefURL, RefID: path}); err != nil {
		t.Fatal(err)
	}
	lookup("u1", req, 1)
	external := seed("external", path+"/")
	linked := seed("linked", "")
	if _, err = s.AddItemLink(ctx, "u1", linked.ID, ItemLink{RefKind: RefURL, RefID: path}); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, h := range lookup("u1", req, 3) {
		got[h.CaseID] = true
	}
	if !got[keyed.ID] || !got[external.ID] || !got[linked.ID] {
		t.Fatal("lost distinct cases")
	}
	current := caseOf(t, s, keyed.ID)
	if current.Status != original.Status || current.State.Phase != original.State.Phase || len(current.Facts) != 0 {
		t.Fatal("lookup changed the case")
	}
	if err = s.SetCasePhase(ctx, "u1", keyed.ID, PhaseResolved, "confirmed elsewhere", "done", "person", 0); err != nil {
		t.Fatal(err)
	}
	lookup("u1", req, 2)
}

func TestV14CaseMemoryCannotLeakPastTheSearchCutoff(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Orchid")
	cutoff := now.Add(time.Minute).UnixMilli()
	*now = now.Add(2 * time.Minute)
	if _, err := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Text: "Zebrafish approved", SourceKind: "message", Confidence: .9}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "Zebrafish complete"}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		at   int64
		want int
	}{{cutoff, 0}, {now.Add(time.Second).UnixMilli(), 2}, {0, 2}} {
		r, err := s.FederatedSearch(ctx, "u1", SearchRequest{Query: "Zebrafish", Until: test.at})
		if err != nil || len(r.Hits) != test.want {
			t.Fatalf("until=%d results=%+v err=%v", test.at, r.Hits, err)
		}
	}
}
