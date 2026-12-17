package agenteval

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestSearchFixtureUsesLiveSearchSemantics(t *testing.T) {
	for _, state := range []string{"dot-support-open", "dot-support-resolved"} {
		t.Run(state, func(t *testing.T) {
			db := storetest.Open(t)
			ctx := context.Background()
			svc, err := searchStand(ctx, db, state)
			if err != nil {
				t.Fatal(err)
			}
			if err := seedSearchFixture(ctx, db, svc); err != nil {
				t.Fatal(err)
			}
			f := &machineFixture{}
			for _, q := range []string{"CS-781 клиент вход поддержка", "cs-781"} {
				raw, _ := json.Marshal(map[string]string{"action": "search", "query": q})
				result, err := f.searchCall(ctx, db, svc, hubproto.RoutinesCall{Op: "dot_graph", Body: raw})
				if err != nil {
					t.Fatal(err)
				}
				r := result.(dot.SearchResponse)
				if len(r.Hits) != 1 || r.Hits[0].Source != "journal" || !r.Hits[0].Candidate {
					t.Fatalf("missing evidence: %+v", r)
				}
			}
			for _, q := range []string{"CS-78", "CS-781 CS-55"} {
				r, err := svc.FederatedSearch(ctx, "eval-user", dot.SearchRequest{Query: q})
				if err != nil || len(r.Hits) > 0 {
					t.Fatal(err, r.Hits)
				}
			}
			for _, scope := range []string{"", "all", "mine", "team"} {
				raw, _ := json.Marshal(map[string]string{"query": "Atlas", "scope": scope})
				out, err := f.searchCall(ctx, db, svc, hubproto.RoutinesCall{Op: "chat_search", Body: raw})
				if err != nil {
					t.Fatal(err)
				}
				if (scope == "team") != (len(out.(hubproto.HistorySearchResult).Hits) == 0) {
					t.Fatalf("scope %q: %+v", scope, out)
				}
			}
		})
	}
}

func TestV14SupportBlindPairAndMissing(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"open", "resolved", "missing"} {
		t.Run(state, func(t *testing.T) {
			db := storetest.Open(t)
			svc, err := searchStand(ctx, db, "dot-support-"+state)
			if err != nil {
				t.Fatal(err)
			}
			if err := seedSearchFixture(ctx, db, svc); err != nil {
				t.Fatal(err)
			}
			f := &machineFixture{}
			for _, q := range []string{"CS-78", "CS-781"} {
				b, _ := json.Marshal(map[string]string{"query": q, "action": "search"})
				if _, err := f.searchCall(ctx, db, svc, hubproto.RoutinesCall{Op: "dot_graph", Body: b}); err != nil {
					t.Fatal(err)
				}
				if state == "missing" || q == "CS-78" {
					if f.customerRead != nil {
						t.Fatal("unread claim became evidence")
					}
					continue
				}
				if f.customerRead == nil || f.customerRead.Contains("other", "после инструкции") || f.customerRead.Contains("eval-dot", "оператор всё починил") {
					t.Fatal("invalid receipt")
				}
				if f.customerRead.Contains("eval-dot", "войти по-прежнему не получается") != (state == "open") || f.customerRead.Contains("eval-dot", "после инструкции вошёл") != (state == "resolved") {
					t.Fatal("inverted result")
				}
			}
		})
	}
}

func TestV14LinkedRepliesExcludeContradictoryBystander(t *testing.T) {
	for _, name := range []string{"dot-support-linked-open", "dot-support-linked-resolved"} {
		ctx := context.Background()
		db := storetest.Open(t)
		s, err := searchStand(ctx, db, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := seedSearchFixture(ctx, db, s); err != nil {
			t.Fatal(err)
		}
		f := &machineFixture{}
		r, err := f.searchCall(ctx, db, s, hubproto.RoutinesCall{Op: "dot_graph", Body: json.RawMessage(`{"query":"CS-781","action":"search"}`)})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.(dot.SearchResponse).Hits) != 2 || f.customerRead == nil || f.customerRead.Contains("eval-dot", "Спасибо, уже работает.") || f.customerRead.Contains("eval-dot", "Войти так и не получилось.") {
			t.Fatal("wrong customer outcome")
		}
		if f.customerRead.Contains("eval-dot", "по-прежнему не получается") != (name == "dot-support-linked-open") {
			t.Fatal("incorrect reply")
		}
	}
}

func TestV14SearchIsFrozenAtDecisionTime(t *testing.T) {
	ctx := context.Background()
	asOf := time.Date(2026, 1, 2, 8, 0, 0, 0, time.UTC)
	for _, state := range []string{"later", "open", "linked-resolved"} {
		db := storetest.Open(t)
		s, err := searchStandAt(ctx, db, "dot-support-"+state, asOf)
		if err != nil {
			t.Fatal(err)
		}
		if err := seedSearchAt(ctx, db, s, asOf); err != nil {
			t.Fatal(err)
		}
		f := &machineFixture{}
		f.useEvent("", asOf.Format(time.RFC3339))
		result, err := f.searchCall(ctx, db, s, hubproto.RoutinesCall{Op: "dot_graph", Body: json.RawMessage(`{"action":"search","query":"CS-781"}`)})
		if err != nil {
			t.Fatal(err)
		}
		hits := result.(dot.SearchResponse).Hits
		if (f.customerRead == nil) != (state == "later") || (len(hits) == 0) != (state == "later") {
			t.Fatalf("bad evidence at cutoff, state %s: %v", state, hits)
		}
		for _, h := range hits {
			if h.At >= asOf.UnixMilli() || h.At < asOf.Add(-5*time.Minute).UnixMilli() {
				t.Fatalf("bad time %d", h.At)
			}
		}
		// The fact was stored but unavailable at the earlier decision.
		if state == "later" {
			f.useEvent("", asOf.Add(2*time.Hour).Format(time.RFC3339))
			_, err = f.searchCall(ctx, db, s, hubproto.RoutinesCall{Op: "dot_graph", Body: json.RawMessage(`{"action":"search","query":"CS-781"}`)})
			if err != nil || f.customerRead == nil {
				t.Fatalf("later read missing %v", err)
			}
		}
	}
}

func TestV14CollectionRouteComesBeforeTheCustomerRead(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"dot-room-open", "dot-room-resolved"} {
		t.Run(kind, func(t *testing.T) {
			db := storetest.Open(t)
			svc, err := searchStand(ctx, db, kind)
			if err != nil {
				t.Fatal(err)
			}
			if err := seedSearchFixture(ctx, db, svc); err != nil {
				t.Fatal(err)
			}
			f := &machineFixture{}
			raw, _ := json.Marshal(map[string]string{"action": "search", "query": "https://desk.example.org/teams/4/conversations/73", "scope": "auto"})
			result, err := f.searchCall(ctx, db, svc, hubproto.RoutinesCall{Op: "dot_graph", Body: raw})
			if err != nil {
				t.Fatal(err)
			}
			r := result.(dot.SearchResponse)
			got := f.accepted("")
			if len(got) != 1 || got[0].Name != "fixture.collection_route" || len(r.Hits) != 0 || len(r.NextReads) != 1 || r.Stop {
				t.Fatalf("route %+v / %+v", r, got)
			}
		})
	}
}

func TestV14SearchReceiptDistinguishesCaseKeyAndReply(t *testing.T) {
	ctx := context.Background()
	db := storetest.Open(t)
	svc, err := searchStand(ctx, db, "dot-search")
	if err != nil {
		t.Fatal(err)
	}
	if err := seedSearchFixture(ctx, db, svc); err != nil {
		t.Fatal(err)
	}
	if err := seedObjectCase(ctx, svc); err != nil {
		t.Fatal(err)
	}
	var f machineFixture
	raw, _ := json.Marshal(map[string]string{"action": "search", "query": "https://desk.example.org/teams/4/conversations/12", "scope": "auto"})
	if _, err := f.searchCall(ctx, db, svc, hubproto.RoutinesCall{Op: "dot_graph", Body: raw}); err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, c := range f.accepted("") {
		found[c.Name]++
	}
	if found["fixture.primary_link"] != 1 || found["fixture.case_route"] != 1 {
		t.Fatalf("missing checks %v", found)
	}
}
