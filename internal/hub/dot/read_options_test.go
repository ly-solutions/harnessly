package dot

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestV14ReadRankDoesNotMatchAccidentalPrefixes(t *testing.T) {
	options := func() []ReadOption {
		return []ReadOption{
			{Connection: "docs", Tool: "find_endpoint", Description: "Показывает статус операции. Возвращает список путей сервиса."},
			{Connection: "ci", Tool: "list_pipelines", Description: "Последние статусы сборки."},
			{Connection: "charges", Tool: "get_refund_status", Description: "Статус заявок на возврат по заказу."},
			{Connection: "payments", Tool: "recent_payouts", Description: "Последние заявки на выплату."},
			{Connection: "support", Tool: "list_conversations", Description: "Список обращений. В карточке клиент, статус, ответственный."},
			{Connection: "unknown", Tool: "read_details", Basis: "verified_card", contextTerms: "сообщения покупателей"},
		}
	}
	for _, tc := range []struct{ q, need, want string }{
		{"поддержка", "ответил ли клиент после переписки", "list_conversations"},
		{"возврат", "статус возврата", "get_refund_status"},
		{"ZZZZ-112", "дата операции", ""},
		{"как", "есть ли ответ", ""},
		{"покупателей", "сообщения", "read_details"},
	} {
		got := rankReads(SearchRequest{Query: tc.q, Need: []string{tc.need}}, options())
		if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || got[0].Tool != tc.want) {
			t.Errorf("%s: %+v", tc.q, got)
		}
	}
}

func TestV14LocalSearchUsesOnlyTheOriginMachine(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	bus := eventbus.New(s.d.DB, nil, s.d.Now)
	bus.SetContentKey([]byte("disposable-v14-local-123456789012345"))
	s.d.Bus = bus
	src, err := s.UpsertSource(ctx, "u1", SourceInput{Kind: "telegram", Locator: "tg:8", Title: "Product"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = bus.Append(ctx, eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "cx-test", Thread: "tg:8", Actor: "sender", Machine: "m1", Type: "chat.message", Ext: "8:20", Via: []string{eventbus.ViaConnector}, At: *now, Content: "QA-84. Проверяем."})
	if err != nil {
		t.Fatal(err)
	}
	for _, machine := range []string{"m1", "m2", ""} {
		req := SearchRequest{Scope: ScopeKnown, About: "source:" + src.ID, MachineID: machine, Query: "QA-84", Need: []string{"ответ"}}
		r, err := s.FederatedSearch(ctx, "u1", req)
		if err != nil || len(r.Missing) != 1 {
			t.Fatal(err, r.Missing)
		}
		if machine == "m1" {
			if len(r.NextReads) != 1 || r.NextReads[0].Via != "connector" || r.NextReads[0].Chat != "8" || r.NextReads[0].Connection != "cx-test" || r.Stop || r.StopReason != "more_sources" || r.ExpectedNew != 1 || r.Exhausted {
				t.Fatalf("bad local suggestion %+v", r)
			}
			req.SearchedHashes = []string{r.SearchedID}
			cached, err := s.FederatedSearch(ctx, "u1", req)
			if err != nil || !cached.Stop || !cached.Exhausted || len(cached.NextReads) > 0 {
				t.Fatal("repeated query would loop")
			}
		} else if len(r.NextReads) != 0 {
			t.Fatal("different machine saw the local reader")
		}
	}
}

func TestV14CatalogUsesCurrentGrantsAndToolGuards(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	s.d.Sources = sources.New(sources.Deps{DB: s.d.DB})
	c, err := s.d.Sources.CreateConnection(ctx, sources.Connection{Owner: "u1", Kind: "mcp", Name: "extra", Managed: true})
	if err != nil {
		t.Fatal(err)
	}
	catalog, _ := json.Marshal([]hubproto.ConnTool{
		{Name: "search_logs", Description: "Сервисные ошибки"},
		{Name: "get_service", Description: "Сервисные ошибки", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
		{Name: "get_records", Description: "Архив ошибок", Annotations: json.RawMessage(`{"readOnlyHint":false}`)},
		{Name: "delete_record", Description: "Архив ошибок"},
	})
	if _, err := s.d.DB.Exec(ctx, "INSERT INTO connection_tools(connection_id,epoch,hash,tools,updated_at) VALUES (?,1,'catalog',?,0)", c.ID, string(catalog)); err != nil {
		t.Fatal(err)
	}
	req := SearchRequest{Query: "ошибки"}
	opts := s.possibleReads(ctx, "u1", req, nil, nil, nil)
	if len(opts) != 2 || opts[0].Tool != "search_logs" || !opts[0].CheckArguments || opts[1].Tool != "get_service" || opts[1].CheckArguments {
		t.Fatalf("suggestions: %+v", opts)
	}
	r, err := s.FederatedSearch(ctx, "u1", req)
	if err != nil || r.Stop || r.StopReason != "more_sources" || len(r.NextReads) != 2 || r.ExpectedNew != 1 {
		t.Fatal("stop with available tool", err, r)
	}
	if len(s.possibleReads(ctx, "u2", req, nil, nil, nil)) != 0 {
		t.Fatal("cross-account metadata")
	}
	if len(s.possibleReads(ctx, "u1", req, nil, nil, []Source{{Locator: c.ID, Sensitive: true}})) != 0 {
		t.Fatal("sensitive source suggested")
	}
	req.Scope = ScopeKnown
	if len(s.possibleReads(ctx, "u1", req, nil, nil, nil)) != 0 {
		t.Fatal("known scope broadened")
	}
	if len(s.possibleReads(ctx, "u1", req, nil, []Source{{Locator: c.ID}}, nil)) != 2 {
		t.Fatal("linked source omitted")
	}
}

func TestV14ReadRefMatchesTheRequestingMachine(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	s.d.Sources = sources.New(sources.Deps{DB: s.d.DB})
	create := func(alias string) string {
		c, err := s.d.Sources.CreateConnection(ctx, sources.Connection{
			Owner: "u1", Kind: "mcp", Name: "desk", Managed: true, Origin: "m1",
			Config: map[string]string{hubproto.ConfigLocal: hubproto.LocalMCP, hubproto.ConfigOriginID: alias},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.d.DB.Exec(ctx, `INSERT INTO connection_bindings(connection_id,machine_id,epoch) VALUES(?,'m1',1)`, c.ID); err != nil {
			t.Fatal(err)
		}
		catalog, _ := json.Marshal([]hubproto.ConnTool{{Name: "get_conversation", Annotations: json.RawMessage(`{"readOnlyHint":true}`), InputSchema: json.RawMessage(`{"properties":{"conversation_id":{"type":"integer"}}}`)}})
		if _, err = s.d.DB.Exec(ctx, "INSERT INTO connection_tools(connection_id,epoch,hash,tools,updated_at) VALUES (?,1,'catalog',?,0)", c.ID, string(catalog)); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	id := create("alpha")
	req := SearchRequest{MachineID: "m1", Query: "https://desk.example.org/teams/4/conversations/12"}
	r, err := s.FederatedSearch(ctx, "u1", req)
	if err != nil || len(r.NextReads) != 1 || r.NextReads[0].Connection != "mcp-alpha" || r.NextReads[0].ObjectArgument != "conversation_id" {
		t.Fatalf("unusable local read %+v %v", r.NextReads, err)
	}
	for _, name := range []string{"mcp-alpha", id} {
		if got := s.possibleReads(ctx, "u1", req, nil, nil, []Source{{Locator: name, Sensitive: true}}); len(got) != 0 {
			t.Fatal("sensitive source eligible under other name")
		}
	}
	if got := s.possibleReads(ctx, "u2", req, nil, nil, nil); len(got) != 0 {
		t.Fatal("foreign source")
	}
	req.MachineID = "m2"
	if got := s.possibleReads(ctx, "u1", req, nil, nil, nil); len(got) != 1 || got[0].Connection != id {
		t.Fatal("a remote account borrowed a local identity")
	}
	req.MachineID = "m1"
	other := create("beta")
	if got := s.possibleReads(ctx, "u1", req, nil, nil, nil); len(got) != 2 || got[0].Connection == got[1].Connection {
		t.Fatal("lost distinct same-name accounts")
	}
	if err = s.d.Sources.SetManaged(ctx, other, false); err != nil {
		t.Fatal(err)
	}
	create("alpha")
	if got := s.possibleReads(ctx, "u1", req, nil, nil, nil); len(got) != 0 {
		t.Fatal("ambiguous alias must not select either account")
	}
}
