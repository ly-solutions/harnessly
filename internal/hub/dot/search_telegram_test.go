package dot

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type searchReader struct {
	t     *testing.T
	calls int
}

func (*searchReader) Online(string) bool { return true }
func (r *searchReader) Do(_ context.Context, machine, op string, params any, _ time.Duration) (json.RawMessage, error) {
	call := params.(hubproto.ConnCall)
	var a map[string]string
	if op != hubproto.OpConnCallPinned || machine != "m1" || call.Tool != "search" || json.Unmarshal(call.Args, &a) != nil || a["chat"] != "-1001" || a["q"] != "экзамен" || a["limit"] != "5" {
		r.t.Fatalf("wrong call %s %s %v", machine, op, call)
	}
	r.calls++
	return json.Marshal(hubproto.ConnCallResult{Outcome: hubproto.CallOK, Result: json.RawMessage(`{"structuredContent":{"messages":[{"chat":"-1001","id":9,"at":10000,"text":"Дата экзамена ещё неизвестна"}]}}`)})
}

func TestFederatedSearchTelegram(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	r := &searchReader{t: t}
	s.d.Sources = sources.New(sources.Deps{DB: s.d.DB, Link: r})
	account := func() string {
		c, err := s.d.Sources.CreateConnection(ctx, sources.Connection{Owner: "u1", Kind: "connector", Managed: true, Config: map[string]string{"connector": "telegram-account", hubproto.ConfigOriginID: "cx-test"}})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	id := account()
	if _, err := s.d.DB.Exec(ctx, "INSERT INTO connection_bindings(connection_id,machine_id,epoch) VALUES (?, 'm1', 1)", id); err != nil {
		t.Fatal(err)
	}
	catalog, _ := json.Marshal([]hubproto.ConnTool{{Name: "search", Annotations: json.RawMessage(`{"readOnlyHint":true}`), InputSchema: json.RawMessage(`{"type":"object"}`)}})
	if _, err := s.d.DB.Exec(ctx, "INSERT INTO connection_tools(connection_id,epoch,hash,tools,updated_at) VALUES (?,1,'catalog',?,0)", id, string(catalog)); err != nil {
		t.Fatal(err)
	}
	src, err := s.UpsertSource(ctx, "u1", SourceInput{Kind: "telegram", Locator: "tg:-1001", Title: "Курс"})
	if err != nil {
		t.Fatal(err)
	}
	newCase(t, s, "Экзамен 15.01 отменён")
	req := SearchRequest{Query: "экзамен", About: "source:" + src.ID, Scope: ScopeKnown, Need: []string{"дата экзамена"}, RunID: "run1"}
	res, err := s.FederatedSearch(ctx, "u1", req)
	if err != nil || r.calls != 1 || len(res.Hits) == 0 || res.Hits[0].Ref != "tg:-1001/9" || !s.evidenceKnown(ctx, "u1", res.Hits[0].Evidence) || len(res.Missing) != 1 || len(res.Satisfied) != 0 {
		t.Fatalf("%v %+v", err, res)
	}
	if _, err := s.FederatedSearch(ctx, "u2", req); err == nil {
		t.Error("wrong owner")
	}
	account()
	res, err = s.FederatedSearch(ctx, "u1", req)
	if err != nil || r.calls != 1 || len(res.Searched) != 2 || res.Searched[1].Status != "skipped" || res.Searched[1].Read == "" || res.Exhausted {
		t.Fatalf("ambiguous %v %+v", err, res)
	}
	for _, kind := range []string{"telegram", "chat", "channel"} {
		if telegramSourceChat(Source{Kind: kind, Locator: "tg:-1001"}) != "-1001" {
			t.Errorf("unrecognized %s source", kind)
		}
	}
	for _, src := range []Source{{Kind: "chat", Locator: "tg:1", Sensitive: true}, {Kind: "chat", Locator: "tg:me"}, {Kind: "folder", Locator: "tg:1"}, {Kind: "chat", Locator: "tg:1/2"}} {
		if telegramSourceChat(src) != "" {
			t.Error(src)
		}
	}
	for _, raw := range []string{`{}`, `{"structuredContent":{"messages":[{"chat":"1","id":9,"at":1}]}}`} {
		if _, err := telegramSearchHits([]byte(raw), "2", 0, 0); err == nil {
			t.Error(raw)
		}
	}
}

func TestVerifySearchRun(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "search-test", "", "{}")
	if err != nil {
		t.Fatal(err)
	}
	_, hash := newToken()
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?,result_token_hash=?,machine_id='m1',timeout_at=? WHERE id=?`, RunRunning, hash, now.Add(time.Minute).UnixMilli(), run.ID); err != nil {
		t.Fatal(err)
	}
	req := SearchRequest{Query: "project", Scope: ScopeAuto}
	proof := hubproto.GraphSearchProof(hash, run.ID, req.Query, "", req.Scope, nil)
	check := func(user, machine string) bool { return s.VerifySearchRun(ctx, user, machine, run.ID, proof, req) }
	if !check("u1", "m1") || check("u2", "m1") || check("u1", "m2") {
		t.Fatal("owner or machine binding")
	}
	req.Query = "different"
	if check("u1", "m1") {
		t.Fatal("changed query")
	}
	req.Query = "project"
	*now = now.Add(2 * time.Minute)
	if check("u1", "m1") {
		t.Fatal("expired run")
	}
}
