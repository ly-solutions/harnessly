package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

const sampleCollection = "https://service.example.org/spaces/4/requests/"

func TestV14CollectionHintsRequireSameGrantAndCollection(t *testing.T) {
	target := exactObjectLink(sampleCollection + "211")
	req := SearchRequest{MachineID: "m1"}
	ev := eventbus.Event{Source: "telegram-account", Connection: "cx-one", Thread: "tg:8", Type: "chat.message", Machine: "m1"}
	for _, bad := range []string{"211", "0211", "77", "077", "22details", "32/more", "33_4", "7.jpg", "", "44:54"} {
		var rooms collectionRooms
		rooms.observe(req, target, ev, sampleCollection+"77 "+sampleCollection+bad)
		if rooms.hint.Connection != "" {
			t.Errorf("other reference %q", bad)
		}
	}
	for _, other := range []string{"https://service.example.org/spaces/5/requests/9", "https://service.example.org/spaces/4/orders/9", "https://other.example.org/spaces/4/requests/9", "https://redirect.example.org/?go=" + sampleCollection + "9", "https://redirect.example.org/" + sampleCollection + "9"} {
		var rooms collectionRooms
		rooms.observe(req, target, ev, other+" "+sampleCollection+"8")
		if rooms.hint.Connection != "" {
			t.Error("wrong namespace", other)
		}
	}
	var rooms collectionRooms
	rooms.observe(req, target, ev, sampleCollection+"120")
	for i := 0; i < 5; i++ {
		other := ev
		switch i {
		case 0:
			other.Thread = "tg:9"
		case 1:
			other.Connection = "cx-two"
		case 2:
			other.Machine = "m2"
		case 3:
			other.Source = "system"
		case 4:
			other.Type = "chat.read"
		}
		rooms.observe(req, target, other, sampleCollection+"121")
	}
	if rooms.hint.Connection != "" {
		t.Fatal("merged unrelated rooms")
	}
	rooms.observe(req, target, ev, "("+sampleCollection+"121/?from=digest)")
	if v := rooms.hint; v.Basis != "related_collection" || v.Chat != "8" || v.Connection != "cx-one" || v.Tool != "search" || v.Via != "connector" {
		t.Fatalf("missing hint: %+v", v)
	}
}

func TestV14OlderChatPageProvidesHintWithoutProof(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	bus := eventbus.New(s.d.DB, nil, s.d.Now)
	bus.SetContentKey([]byte("disposable-fixture-only-0123456789abcdef"))
	s.d.Bus = bus
	add := func(id int, body string) {
		e := eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "cx-test", Thread: "tg:8", Machine: "m1", Type: "chat.message", Ext: fmt.Sprintf("8:%d", id), Via: []string{eventbus.ViaConnector}, At: now.Add(-time.Hour), Content: body}
		if _, _, err := bus.Append(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	add(1, sampleCollection+"120 "+sampleCollection+"121 У соседа всё получилось")
	add(2, sampleCollection+"130 Войти не могу")
	for i := 3; i <= 505; i++ {
		add(i, "")
	}
	req := SearchRequest{MachineID: "m1", Query: sampleCollection + "123", RunID: "dr-private", Need: []string{"ответ клиента"}}
	lookup := func(user string, q SearchRequest, blocked []Source) SearchResponse {
		var resp SearchResponse
		s.discoverEvents(ctx, user, q, blocked, nil, &resp)
		resp.NextReads = rankReads(q, resp.NextReads)
		return resp
	}
	r := lookup("u1", req, nil)
	if len(r.Hits) != 0 || len(r.NextReads) != 1 || r.NextReads[0].Basis != "related_collection" || r.NextReads[0].Chat != "8" || len(r.Searched) != 1 || r.Searched[0].Scanned != 505 {
		t.Fatalf("hint %+v", r)
	}
	payload, _ := json.Marshal(r)
	if strings.Contains(string(payload), "соседа") || strings.Contains(string(payload), sampleCollection+"120") {
		t.Fatal("sibling material leaked into result")
	}
	if evidence, err := s.ListRunEvidence(ctx, "u1", "dr-private"); err != nil || len(evidence) != 0 {
		t.Fatal("related URL gave proof")
	}
	absent := func(r SearchResponse) {
		t.Helper()
		if len(r.NextReads) != 0 || len(r.Hits) != 0 {
			t.Fatal("scope widened", r)
		}
	}
	absent(lookup("u2", req, nil))
	absent(lookup("u1", req, []Source{{Sensitive: true, Locator: "tg:8"}}))
	absent(lookup("u1", req, []Source{{Sensitive: true, Locator: "cx-test"}}))
	for i := 0; i < 4; i++ {
		denied := req
		switch i {
		case 0:
			denied.MachineID = "other"
		case 1:
			denied.Scope = ScopeKnown
		case 2:
			denied.Since = now.Add(-time.Minute).UnixMilli()
		case 3:
			denied.Until = now.Add(-time.Minute).UnixMilli()
		}
		absent(lookup("u1", denied, nil))
	}
	exact := req
	exact.Query = sampleCollection + "130"
	exact.RunID = ""
	real := lookup("u1", exact, nil)
	if len(real.Hits) != 1 || !strings.Contains(real.Hits[0].Snippet, "Войти не могу") || len(real.NextReads) != 1 || real.NextReads[0].Basis != "related_event" {
		t.Fatalf("direct reference not preferred: %+v", real)
	}
	if _, err := bus.DeleteConnectionContent(ctx, "u1", "cx-test"); err != nil {
		t.Fatal(err)
	}
	absent(lookup("u1", req, nil))
}
