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

const exampleMonitorAlert = "🔴 Service error rate (2%)\ncrit · 00:00 · 0s\nMore than 2% of responses returned 5xx.\nOrders in zone one\nhttps://example.org/incidents/12 https://example.org/chart/25"

func testMirrorEvent(n int, at time.Time, body string) eventbus.Event {
	return eventbus.Event{Owner: "u1", Machine: "m1", Source: "telegram-account", Connection: "local", Actor: "Monitoring", Thread: fmt.Sprintf("tg:%d", n), Ext: fmt.Sprintf("%d:12", n), ID: fmt.Sprintf("alert-%d", n), Via: []string{eventbus.ViaConnector}, At: at, Type: "chat.message", Facts: map[string]string{"chat": "group", "bot": "true", "text": body, "signals": "time"}}
}

func TestV14AlertCopiesShareOnePublicationButCanEscalate(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	send := func(n int, dt time.Duration, body string, urg bool) *Message {
		t.Helper()
		e := testMirrorEvent(n, now.Add(dt), body)
		b, _ := json.Marshal(busDeltaOf(e))
		run := WorkerRun{ID: fmt.Sprintf("copy-%d", n), UserID: "u1", TriggerKind: TriggerDelta, PromptContext: string(b)}
		p := s.monitorPublication(ctx, run, &WorkerReport{Urgent: urg})
		if p == nil {
			t.Fatal("missing publication")
		}
		m, err := s.commitEpisode(ctx, run, Message{episode: p, UserID: run.UserID, Role: RoleDot, Body: fmt.Sprintf("result %d", n), Importance: 2}, false)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	first := send(1, 0, exampleMonitorAlert, false)
	twin := strings.Replace(exampleMonitorAlert, " · 0s", " · 2m", 1)
	if first == nil || send(2, 2*time.Minute, twin, false) != nil {
		t.Fatal("same status shown twice")
	}
	alert := send(3, 174*time.Second, "срочно посмотри\n\n"+twin, false)
	if alert == nil || alert.ID != first.ID || alert.Body != "result 3" {
		t.Fatalf("escalation %+v", alert)
	}
	if send(4, 4*time.Minute, twin, false) != nil || send(5, 5*time.Minute, twin, true) != nil {
		t.Fatal("downgraded or repeated")
	}
	if next := send(6, 7*time.Minute, strings.Replace(twin, "zone one", "zone two", 1), false); next == nil || next.ID == first.ID {
		t.Fatal("another service disappeared")
	}
	if fresh := send(7, 25*time.Minute, twin, false); fresh == nil || fresh.ID == first.ID {
		t.Fatal("a later attempt was suppressed")
	}
}

func TestV14AlertCopyScope(t *testing.T) {
	now := time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC)
	e := busDeltaOf(testMirrorEvent(1, now, exampleMonitorAlert))
	id := monitoringCopy(e, "u1", exampleMonitorAlert, false)
	if id == nil {
		t.Fatal("sample not recognised")
	}
	for _, change := range []string{"actor", "account", "machine", "order", "severity", "other text", "duration", "link", "human", "own", "reply", "work", "forward", "other action"} {
		t.Run(change, func(t *testing.T) {
			x := busDeltaOf(testMirrorEvent(2, now, exampleMonitorAlert))
			body := exampleMonitorAlert
			switch change {
			case "actor":
				x.Actor = "someone else"
			case "account":
				x.Connection = "another"
			case "machine":
				x.MachineID = "other"
			case "order":
				body = strings.ReplaceAll(body, "2%", "4%")
			case "severity":
				body = strings.Replace(body, "crit", "warn", 1)
			case "other text":
				body += "\nnew information"
			case "duration":
				body = strings.Replace(body, "0s", "21m", 1)
			case "link":
				body = strings.Replace(body, "/12", "/77", 1)
			case "human":
				delete(x.Facts, "bot")
			case "own":
				x.Mine = true
			case "reply":
				body = "Ask someone else\n\n" + body
			case "work":
				x.Stage = "work"
			case "forward":
				x.Facts["forwarded"] = "true"
			case "other action":
				body = "🔴 Service error rate (2%)\ncrit · 00:00 · 2m\nOther"
			}
			if next := monitoringCopy(x, "u1", body, false); next != nil && next.id == id.id {
				t.Fatal("different alert merged")
			}
		})
	}
}

func TestV14ReplayPreservesEscalationOnOneMessage(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	r := replayRow{owner: "u1"}
	for i, title := range []string{"", "срочно посмотри\n\n", ""} {
		event := testMirrorEvent(i+1, now.Add(time.Duration(i)*time.Minute), title+strings.Replace(exampleMonitorAlert, "0s", fmt.Sprintf("%dm", i), 1))
		r.Events = append(r.Events, ReplayEvent{Event: event, Status: RunDone, Filter: "passed", Message: &Message{ID: fmt.Sprint(i), Role: RoleDot, Body: "report " + fmt.Sprint(i)}})
		s.mergeReplayCopy(ctx, &r, i, &WorkerReport{Body: "report"})
	}
	if r.Stats()["messages"] != 1 || r.Stats()["alertEscalations"] != 1 || r.Stats()["alertRepeats"] != 1 || r.Events[0].Message.Body != "report 1" || r.Events[0].Message.ID != "0" || r.Stats()["unpriced"] != 3 {
		t.Fatal(r.Stats())
	}
}

func TestV14ReplayNeverInjectsLaterChatTraffic(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	s.d.Bus = eventbus.New(s.d.DB, nil, s.d.Now)
	s.d.Bus.SetContentKey([]byte("disposable-replay-read-key-0123456789"))
	var first eventbus.Event
	for i, body := range []string{"old question", "unseen later answer"} {
		e := testMirrorEvent(1, now.Add(time.Duration(i)*time.Minute), body)
		e.Ext = fmt.Sprintf("1:%d", i+1)
		e.Mine = i == 1
		e.Content = body
		e.ID = ""
		saved, _, err := s.d.Bus.Append(ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = saved
		}
	}
	raw, _ := json.Marshal(busDeltaOf(first))
	run := WorkerRun{UserID: "u1", ID: replayWorkerPrefix + "x", TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft, PromptContext: string(raw)}
	prompt, _ := s.replayPrompt(run, ReplayEvent{Event: first}, nil, false)
	if !strings.Contains(prompt, "old question") || strings.Contains(prompt, "unseen later answer") || strings.Contains(prompt, "человек сам уже написал") {
		t.Fatal("replay saw the wrong time window")
	}
}

func TestV14AlertCopyWholeWorkerReport(t *testing.T) {
	s, links, now, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	firstID := ""
	for i, title := range []string{"", "срочно посмотри\n\n", ""} {
		*now = now.Add(time.Minute)
		e := testMirrorEvent(i+1, *now, title+strings.Replace(exampleMonitorAlert, "0s", fmt.Sprintf("%dm", i), 1))
		// Supply the admission result, leaving the ordinary debouncer,
		// dispatch, single-use report and card transaction in the path.
		run := routedEvent(t, s, busDeltaOf(e))
		if !s.saveFilterVerdict(ctx, run.ID, FilterVerdict{Passed: true, P: 1, Rule: "addressed"}) {
			t.Fatal("admission")
		}
		*now = now.Add(45 * time.Second)
		if err := s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		var token string
		for _, c := range links.calls {
			if c["runId"] == run.ID {
				token, _ = c["resultToken"].(string)
			}
		}
		if token == "" {
			t.Fatalf("missing dispatch %d ops %v", i, links.ops)
		}
		rep := WorkerReport{RunID: run.ID, ResultToken: token, Body: "Сервис заказов сообщает об ошибках", Importance: 3, Area: "work", RoutineArtifacts: []map[string]any{
			{"kind": "area", "value": "work"}, {"kind": "dot_result", "result": map[string]any{"type": "alert", "version": float64(1), "props": map[string]any{"title": "Сбои сервиса"}}}}}
		m, err := s.HandleReport(ctx, rep)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if m == nil {
				t.Fatal("first alert hidden")
			}
			firstID = m.ID
		}
		if i == 1 && (m == nil || m.ID != firstID) {
			t.Fatal("new escalation was not applied to the first card")
		}
		if i == 2 && m != nil {
			t.Fatal("duplicate shown")
		}
	}
	var count int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_messages WHERE user_id='u1'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(err, count)
	}
}
