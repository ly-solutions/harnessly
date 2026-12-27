package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestV14ObjectLinkIdentity(t *testing.T) {
	const base = "https://portal.example.org/workspaces/1/reservations/12"
	obj := exactObjectLink(base)
	if obj.path != base || obj.index("other "+base+"0") >= 0 || obj.index("https://mirror.example.org/?ref="+base) >= 0 || obj.index(base+"/replies") >= 0 || obj.index("("+base+"/)") < 0 {
		t.Fatal("broken URL boundary")
	}
	for _, s := range []string{"@", "http://host/12", base + " " + base, base + "?x=1", base + "#part", "https://user@portal.example.org/workspaces/1/reservations/12", "file:///tmp/rooms/12", "https://host/path/%2e%2e/12"} {
		if exactObjectLink(s).path != "" {
			t.Fatalf("accepted %q", s)
		}
	}
	for _, key := range []string{"reservationId", "reservation_id", "reservation-id"} {
		schema := json.RawMessage(`{"properties":{"workspace_id":{"type":"number"},"` + key + `":{"type":"integer"}}}`)
		if obj.argument(schema) != key {
			t.Fatal(key)
		}
	}
	if obj.argument([]byte(`{"properties":{"id":{},"workspace_id":{},"user_id":{}}}`)) != "" {
		t.Fatal("generic id suggested")
	}
	if excerpt, multiple := obj.excerpt(strings.Repeat("x ", 400) + "вопрос " + base + "?hidden=secret"); multiple || strings.Contains(excerpt, "secret") || !strings.Contains(excerpt, base) {
		t.Fatal("bad focused excerpt")
	}
}

func TestV14ObjectLinkRanksToolsAndRejectsCrossTicketEvidence(t *testing.T) {
	const link = "https://support.example.org/app/accounts/1/conversations/12"
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	bus := eventbus.New(s.d.DB, nil, s.d.Now)
	bus.SetContentKey([]byte("disposable-fixture-only-0123456789abcdef"))
	s.d.Bus = bus
	s.d.Sources = sources.New(sources.Deps{DB: s.d.DB})
	c, err := s.d.Sources.CreateConnection(ctx, sources.Connection{Owner: "u1", Kind: "mcp", Name: "service", Managed: true})
	if err != nil {
		t.Fatal(err)
	}
	schema := json.RawMessage(`{"properties":{"conversation_id":{"type":"integer"}},"required":["conversation_id"]}`)
	catalog, _ := json.Marshal([]hubproto.ConnTool{
		{Name: "list_conversations", Description: "app accounts"},
		{Name: "search_conversations", Description: "support"},
		{Name: "get_conversation", InputSchema: schema, Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
		{Name: "get_messages", InputSchema: schema, Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
		{Name: "delete_record", InputSchema: schema, Annotations: json.RawMessage(`{"readOnlyHint":false}`)},
	})
	if _, err = s.d.DB.Exec(ctx, "INSERT INTO connection_tools(connection_id,epoch,hash,tools,updated_at) VALUES (?,1,'catalog',?,0)", c.ID, string(catalog)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.upsertForTargets(ctx, "u1", WatchItem{Kind: KindCase, Title: "Other support account", Notes: "resolved " + link + "0"}, nil); err != nil {
		t.Fatal(err)
	}
	message := func(i int, text string) eventbus.Event {
		return eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "cx-test", Thread: "tg:8", Actor: "status", Machine: "m1", Type: "chat.message", Ext: fmt.Sprintf("8:%d", i), Via: []string{eventbus.ViaConnector}, At: now.Add(-time.Hour), Content: text}
	}
	batch := []eventbus.Event{message(1, "digest "+link+"\nresolved "+link+"0"), message(2, link+"0"), message(3, link+"1")}
	for i := 4; i < 195; i++ {
		batch = append(batch, message(i, "other"))
	}
	for _, ev := range batch {
		if _, _, err = bus.Append(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	req := SearchRequest{Query: link, RunID: "dr-test", MachineID: "m1", Need: []string{"ответ клиента"}}
	r, err := s.FederatedSearch(ctx, "u1", req)
	if err != nil || len(r.Hits) != 1 || !r.Hits[0].MultipleLinks || r.Hits[0].Snippet != link || r.Hits[0].Evidence != "" || r.Stop || len(r.Missing) != 1 {
		t.Fatal("wrong resource or evidence", err, r)
	}
	proof, err := s.ListRunEvidence(ctx, "u1", "dr-test")
	if err != nil || len(proof) > 0 {
		t.Fatal("digest produced proof", err, len(proof))
	}
	if len(r.NextReads) != 3 || r.NextReads[0].Tool != "get_conversation" || r.NextReads[1].Tool != "get_messages" || r.NextReads[2].Chat != "8" || r.NextReads[0].ObjectArgument != "conversation_id" {
		t.Fatal("wrong routes", r.NextReads)
	}
	req.Scope = ScopeKnown
	r, err = s.FederatedSearch(ctx, "u1", req)
	if err != nil || len(r.NextReads) != 0 || len(r.Hits) != 0 {
		t.Fatal("broadened restricted lookup", err, r)
	}
}
