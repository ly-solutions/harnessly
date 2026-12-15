package automations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type testBot struct {
	conn      sources.Connection
	calls     int
	uncertain bool
}

func (b *testBot) Connection(_ context.Context, id string) (sources.Connection, error) {
	if b.conn.ID != id {
		return sources.Connection{}, errors.New("unknown connection")
	}
	return b.conn, nil
}
func (b *testBot) ReplyAutomation(_ context.Context, owner, connection string, version int64, key, thread, ext, text string) (string, error) {
	b.calls++
	if owner != "u1" || connection != "bot" || version != 3 || len(key) != 64 || thread != "tg:-7" || ext != "-7:2" || text != "approved draft" {
		return "", errors.New("invalid call")
	}
	if b.uncertain {
		return "", errors.New("lost acknowledgement")
	}
	return "907", nil
}

type testBotWorker struct{ dotRoutineLink }

func (l *testBotWorker) Do(_ context.Context, _ string, op string, params any, _ time.Duration) (json.RawMessage, error) {
	if op == hubproto.OpAgentsStatus {
		return json.RawMessage(`{"agents":[{"provider":"antigravity","installed":true,"login":"logged_in"}],"agyTools":true,"promptOnlyV1":true}`), nil
	}
	if op != hubproto.OpConversationsStartReadOnly {
		return nil, errors.New("unrestricted launch")
	}
	l.calls = append(l.calls, params.(map[string]any))
	return json.RawMessage(`{"conversationId":""}`), nil
}

func TestWorkflowTelegramConsentDispatch(t *testing.T) {
	for _, mode := range []string{"accepted", "revoked", "draft", "unconfirmed", "changed", "stale"} {
		t.Run(mode, func(t *testing.T) {
			s, c, _ := routineSvc(t)
			ctx := context.Background()
			s.bus = eventbus.New(s.db, nil, s.now)
			s.bus.SetContentKey([]byte("workflow-bus-key-for-isolated-tests"))
			bot := &testBot{uncertain: mode == "unconfirmed", conn: sources.Connection{ID: "bot", Scope: sources.ScopeUser, Owner: "u1", Version: 3, Managed: true, Kind: "connector", Config: map[string]string{"connector": "telegram-bot"}}}
			s.replies = bot
			deps := dot.Deps{DB: s.db, Now: s.now, Bus: s.bus, Gate: offGate{}, ExplicitAutomations: s.ExplicitEnabled, RoutineResult: s.FinishDotRoutine}
			s.UseDot(dot.New(deps))
			if err := s.db.S().CreateMachine(ctx, &store.Machine{ID: "m1", Name: "worker", KeyPub: "key", CreatedBy: "u1"}); err != nil {
				t.Fatal(err)
			}
			event := func(ext string) eventbus.Event {
				e, _, err := s.bus.Append(ctx, eventbus.Event{Owner: "u1", At: s.now(), Type: "chat.message", Source: "telegram-bot", Connection: "bot", Thread: "tg:-7", Ext: ext, Content: "question for the bot", Via: []string{eventbus.ViaConnector}})
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			_ = event("-7:1")
			w := testWorkflow()
			w.Session = "partitioned"
			w.Listen = &automationdef.Listen{Types: []string{"chat.message"}, Connection: "bot", Threads: []string{"tg:-7"}}
			body, _ := json.Marshal(map[string]any{"name": "Group bot", "promptTemplate": "draft", "trigger": Trigger{Source: "signal"}, "routine": Routine{Autonomy: "act", Workflow: w}})
			created, err := s.MachineCall(ctx, "u1", "u1@example.com", "m1", hubproto.RoutinesCall{Op: "create", Body: body})
			if err != nil {
				t.Fatal(err)
			}
			rule := created.(map[string]any)["routine"].(Rule)
			change := func(approve bool, valid bool) error {
				v := s.permitFor(ctx, rule)
				input, _ := json.Marshal(map[string]any{"approved": approve, "revision": v.Revision})
				req := httptest.NewRequest(http.MethodPost, "/reply-consent", strings.NewReader(string(input)))
				req.Header.Set("Content-Type", "application/json")
				req.SetPathValue("id", rule.ID)
				p := &auth.Principal{User: store.User{ID: "u1"}}
				if valid {
					p.Session = store.Session{UserID: "u1", Kind: auth.KindHub}
				}
				return s.replyConsent(httptest.NewRecorder(), req, p)
			}
			if err := change(true, false); err == nil {
				t.Fatal("machine/agent was able to approve")
			}
			if mode != "draft" {
				if err := change(true, true); err != nil {
					t.Fatal(err)
				}
			}
			c.at = c.at.Add(time.Second)
			incoming := event("-7:2")
			for range 2 {
				if err := s.QueueEvent(ctx, incoming); err != nil {
					t.Fatal(err)
				}
			}
			if !s.Dispatch(ctx) {
				t.Fatal("dispatch failed")
			}
			link := &testBotWorker{}
			deps.Links = link
			worker := dot.New(deps)
			if err := worker.DispatchQueued(ctx); err != nil || len(link.calls) != 1 {
				t.Fatalf("expected one worker; starts=%d err=%v", len(link.calls), err)
			}
			request := link.calls[0]
			if request["promptOnly"] != true || !strings.Contains(request["prompt"].(string), "question for the bot") {
				t.Fatal("missing isolation or input")
			}
			id := request["runId"].(string)
			if request["dotFeedPolicy"] == nil {
				t.Fatal("missing report policy")
			}
			rep := dot.ReportOf(id, request["resultToken"].(string), "Ответ подготовлен", "ok", `{"reply":"approved draft"}`, "")
			rep.RoutineArtifacts = []map[string]any{{"kind": "area", "value": "work"}}
			if _, err := worker.HandleReport(ctx, rep); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "revoked":
				if err := change(false, true); err != nil {
					t.Fatal(err)
				}
			case "changed":
				bot.conn.Version++
			case "stale":
				c.at = c.at.Add(16 * time.Minute)
			}
			for range 2 {
				if err := s.dispatchReply(ctx); err != nil {
					t.Fatal(err)
				}
			}
			runs, err := s.routineHistory(ctx, "u1", rule.ID, 5)
			if err != nil || len(runs) != 1 {
				t.Fatalf("runs=%d err=%v", len(runs), err)
			}
			views, err := s.routineViews(ctx, "u1")
			if err != nil || len(views) != 1 || len(views[0].Last) != 1 {
				t.Fatalf("overview: %v %v", views, err)
			}
			mark := views[0].Last[0]
			if mark.Outcome != runs[0].Outcome || mark.Status != runs[0].Status || mark.ErrorCode != runs[0].ErrorCode {
				t.Fatalf("overview does not match detail: %+v %+v", mark, runs[0])
			}
			if mode == "accepted" || mode == "unconfirmed" {
				if bot.calls != 1 || runs[0].DeliveryStatus != mode {
					t.Fatalf("calls=%d, status=%s, result=%s", bot.calls, runs[0].DeliveryStatus, runs[0].Summary)
				}
			} else if bot.calls != 0 {
				t.Fatal("delivery without current consent")
			}
		})
	}
}
