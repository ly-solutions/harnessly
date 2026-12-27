package dot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// HRN-2041 eval sets of the deterministic steps: what the rules before the model do with an event, and whether an
// event joins a live sorting. Each variant has its expected outcome; the test reports the share that passed.

// ruleOutcome is what the rules do with a bus event: drop:<reason>, sort (straight to sorting), own (the person's own
// change: noise), filter:chat or filter:ab (the cheap model decides).
func ruleOutcome(ctx context.Context, s *Service, e eventbus.Event) string {
	allow, sourceKind, _, reason := ShouldIngestBusEvent(e)
	if !allow {
		return "drop:" + reason
	}
	raw, _ := json.Marshal(busDeltaOf(e))
	run := WorkerRun{UserID: e.Owner, TriggerKind: TriggerDelta, SourceKind: sourceKind, PromptContext: string(raw)}
	need, addressed, arm, d := filterRoute(run)
	switch {
	case !need:
		return "sort"
	case addressed:
		return "sort"
	case arm == dotsignal.ArmChat && d.Facts["muted"] == "true":
		return "muted"
	case d.Type != "chat.message" && s.ownActor(ctx, e.Owner, d.Actor):
		return "own"
	case arm == dotsignal.ArmChat:
		return "filter:chat"
	default:
		return "filter:ab"
	}
}

func TestRuleScenarios(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 5, 21, 59, 0, 0, time.UTC)
	msg := func(id string, mine bool, facts map[string]string) eventbus.Event {
		return eventbus.Event{ID: id, Owner: "u1", Type: "chat.message", Source: "telegram-account", Connection: "tg-1",
			Thread: "tg:-100", Ext: "-100:" + id, Mine: mine, At: at, Facts: facts}
	}
	ev := func(id, typ, source, actor string, facts map[string]string) eventbus.Event {
		return eventbus.Event{ID: id, Owner: "u1", Type: typ, Source: source, Actor: actor, Ext: id, At: at, Facts: facts}
	}
	cases := []struct {
		name string
		e    eventbus.Event
		want string
	}{
		{"private message of a person", msg("1", false, map[string]string{"chat": "private", "text": "ты где?"}), "sort"},
		{"private «ок» of a person", msg("2", false, map[string]string{"chat": "private", "text": "ок"}), "sort"},
		{"private voice without text", msg("3", false, map[string]string{"chat": "private", "media": "voice"}), "sort"},
		{"private forwarded post", msg("4", false, map[string]string{"chat": "private", "forwarded": "true", "text": "смотри"}), "sort"},
		{"private sticker of a person", msg("5", false, map[string]string{"chat": "private", "media": "sticker"}), "sort"},
		{"private bot reminder", msg("6", false, map[string]string{"chat": "private", "bot": "true", "text": "Дедлайн ДЗ4 завтра 23:59"}), "filter:chat"},
		{"mention in a big group", msg("7", false, map[string]string{"chat": "group", "mentioned": "true", "text": "@sergey глянь"}), "sort"},
		{"reply to him (Telegram marks it mentioned)", msg("8", false, map[string]string{"chat": "group", "mentioned": "true", "reply": "true", "text": "да"}), "sort"},
		{"mention in a muted group", msg("9", false, map[string]string{"chat": "group", "muted": "true", "mentioned": "true", "text": "Серёга?"}), "sort"},
		{"his own message in a group", msg("10", true, map[string]string{"chat": "group", "text": "завтра в 10 созвон"}), "sort"},
		{"his own sticker in a group", msg("11", true, map[string]string{"chat": "group", "media": "sticker"}), "sort"},
		{"his own message in a private chat", msg("12", true, map[string]string{"chat": "private", "text": "ок, сделаю"}), "sort"},
		{"muted group chatter", msg("23", false, map[string]string{"chat": "group", "muted": "true", "text": "кто на обед?"}), "muted"},
		{"muted group deadline without a mention", msg("24", false, map[string]string{"chat": "group", "muted": "true", "text": "сдача ДЗ до пятницы"}), "muted"},
		{"his own message in a muted group", msg("25", true, map[string]string{"chat": "group", "muted": "true", "text": "я буду"}), "sort"},
		{"reply to him in a muted group", msg("26", false, map[string]string{"chat": "group", "muted": "true", "mentioned": "true", "reply": "true", "text": "ок"}), "sort"},
		{"a message Metis sent itself", msg("27", true, map[string]string{"chat": "private", "sent_by": "metis", "text": "Напоминаю про ДЗ4"}), "drop:skipped_sent_by_metis"},
		{"group chatter", msg("13", false, map[string]string{"chat": "group", "text": "ахахах"}), "filter:chat"},
		{"group «+»", msg("14", false, map[string]string{"chat": "group", "text": "+"}), "filter:chat"},
		{"group voice", msg("15", false, map[string]string{"chat": "group", "media": "voice"}), "filter:chat"},
		{"group message with a deadline, no mention", msg("16", false, map[string]string{"chat": "group", "text": "экзамен перенесли на понедельник 9:00"}), "filter:chat"},
		{"group sticker answering nothing", msg("17", false, map[string]string{"chat": "group", "media": "sticker"}), "drop:skipped_sticker"},
		{"group sticker as a reply", msg("18", false, map[string]string{"chat": "group", "media": "sticker", "reply": "true"}), "filter:chat"},
		{"archived chat", msg("19", false, map[string]string{"chat": "group", "archived": "true", "text": "скидки!"}), "drop:skipped_archived"},
		{"Telegram service chat", eventbus.Event{ID: "20", Owner: "u1", Type: "chat.message", Source: "telegram-account", Thread: "tg:777000", Ext: "777000:1", At: at, Facts: map[string]string{"chat": "private", "text": "Код входа 12345"}}, "drop:skipped_system_chat"},
		{"bot of an older connector (no text, no signals)", msg("21", false, map[string]string{"chat": "group", "bot": "true"}), "drop:skipped_bot"},
		{"group bot with text", msg("22", false, map[string]string{"chat": "group", "bot": "true", "text": "Сборка упала"}), "filter:chat"},
		{"his own tracker assignment (login)", ev("BIL-1", "feed.item", "mcp-recipe", "alice", map[string]string{"trigger": "issue.assigned"}), "own"},
		{"his own status change (e-mail)", ev("BIL-2", "item.changed", "mcp-recipe", "Alice@Example.com", map[string]string{"customFields_State": "Done"}), "own"},
		{"his own calendar event", ev("cal-1", "event.new", "mcp:calendar", "alice", map[string]string{"summary": "Фокус"}), "own"},
		{"a colleague assigns him a task", ev("BIL-3", "feed.item", "mcp-recipe", "misha", map[string]string{"trigger": "issue.assigned"}), "filter:ab"},
		{"error group without an author", ev("err-1", "feed.item", "mcp:posthog", "", map[string]string{"trigger": "error.group", "occurrences": "300"}), "filter:ab"},
		{"alert without an author", ev("al-1", "alert.state", "mcp:grafana", "", map[string]string{"state": "normal → firing"}), "filter:ab"},
		{"CI passed webhook", ev("wh-1", "webhook.received", "gitlab", "", map[string]string{"kind": "ci.passed"}), "drop:skipped_webhook_noise"},
		{"CI failed webhook", ev("wh-2", "webhook.received", "gitlab", "", map[string]string{"kind": "ci.failed", "summary": "main упал"}), "filter:ab"},
		{"schedule tick", ev("sch-1", "schedule.fired", "harnessly", "", map[string]string{"summary": "tick"}), "drop:skipped_internal_signal"},
		{"event without an owner", eventbus.Event{ID: "x", Type: "chat.message", Source: "telegram-account", Facts: map[string]string{"text": "hi"}}, "drop:skipped_no_owner"},
	}
	passed := 0
	for _, c := range cases {
		if got := ruleOutcome(ctx, s, c.e); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
			continue
		}
		passed++
	}
	t.Logf("rules: %d/%d variants passed", passed, len(cases))
}

// TestJoinScenarios: whether a passed event joins the live sorting (conversations.send) or starts its own.
func TestJoinScenarios(t *testing.T) {
	type live struct {
		e        BusDeltaContext
		status   string
		conv     string
		machine  string
		external bool // the live run is read-only (an external source)
	}
	chat := func(thread, ext string) BusDeltaContext {
		return BusDeltaContext{EventID: "e-" + ext, Type: "chat.message", Source: "telegram-account", Connection: "tg-1", Thread: thread, Ext: ext, MachineID: "m1",
			Facts: map[string]string{"chat": "group"}}
	}
	item := func(ext string) BusDeltaContext {
		return BusDeltaContext{EventID: "e-" + ext, Type: "item.changed", Source: "mcp-recipe", Ext: ext, MachineID: "m1"}
	}
	running := func(e BusDeltaContext) live {
		return live{e: e, status: RunRunning, conv: "hidden-live", machine: "m1", external: true}
	}
	withBatch := chat("tg:-9", "-9:1")
	withBatch.Batch = []BusDeltaContext{chat("tg:-42", "-42:0")}
	workStage := chat("tg:-42", "-42:1")
	workStage.Stage = "work"
	cases := []struct {
		name      string
		live      live
		next      BusDeltaContext
		external  bool
		user      string
		sendFails bool
		trigger   string
		prevError string
		want      bool
	}{
		{"next message of the same chat", running(chat("tg:-42", "-42:1")), chat("tg:-42", "-42:2"), true, "", false, "", "", true},
		{"a «+» in the same chat", running(chat("tg:-42", "-42:1")), chat("tg:-42", "-42:3"), true, "", false, "", "", true},
		{"a voice in the same chat", running(chat("tg:-42", "-42:1")), chat("tg:-42", "-42:4"), true, "", false, "", "", true},
		{"a correction of the first message", running(chat("tg:-42", "-42:1")), chat("tg:-42", "-42:1e"), true, "", false, "", "", true},
		{"the same chat through his second account", running(chat("tg:-42", "-42:1")), func() BusDeltaContext { e := chat("tg:-42", "-42:5"); e.Connection = "tg-2"; return e }(), true, "", false, "", "", true},
		{"a message of the chat the live run folded in", running(withBatch), chat("tg:-42", "-42:6"), true, "", false, "", "", true},
		{"another change of the same task", running(item("BIL-7")), item("BIL-7"), true, "", false, "", "", true},
		{"another chat", running(chat("tg:-42", "-42:1")), chat("tg:-77", "-77:1"), true, "", false, "", "", false},
		{"another topic of the same group", running(chat("tg:-42", "-42:1")), chat("tg:-42:7", "-42:8"), true, "", false, "", "", false},
		{"another task", running(item("BIL-7")), item("BIL-8"), true, "", false, "", "", false},
		{"the same chat of another person", running(chat("tg:-42", "-42:1")), chat("tg:-42", "-42:9"), true, "u2", false, "", "", false},
		{"his own message (full trust) into a read-only run", running(chat("tg:-42", "-42:1")), chat("tg:-42", "-42:10"), false, "", false, "", "", false},
		{"the live run already finished", live{e: chat("tg:-42", "-42:1"), status: RunDone, conv: "hidden-live", machine: "m1", external: true}, chat("tg:-42", "-42:11"), true, "", false, "", "", false},
		{"the live run is still queued", live{e: chat("tg:-42", "-42:1"), status: RunQueued, external: true}, chat("tg:-42", "-42:12"), true, "", false, "", "", false},
		{"the live run has no conversation yet", live{e: chat("tg:-42", "-42:1"), status: RunRunning, machine: "m1", external: true}, chat("tg:-42", "-42:13"), true, "", false, "", "", false},
		{"the live run has no machine", live{e: chat("tg:-42", "-42:1"), status: RunRunning, conv: "hidden-live", external: true}, chat("tg:-42", "-42:14"), true, "", false, "", "", false},
		{"the live run is a work step", running(workStage), chat("tg:-42", "-42:15"), true, "", false, "", "", false},
		{"the new event is a work step", running(chat("tg:-42", "-42:1")), func() BusDeltaContext { e := chat("tg:-42", "-42:16"); e.Stage = "work"; return e }(), true, "", false, "", "", false},
		{"a join that was refused before", running(chat("tg:-42", "-42:1")), chat("tg:-42", "-42:17"), true, "", false, "", joinFailedPrefix + "gone", false},
		{"the machine refuses the join", running(chat("tg:-42", "-42:1")), chat("tg:-42", "-42:18"), true, "", true, "", "", false},
		{"not an event of the bus", running(chat("tg:-42", "-42:1")), chat("tg:-42", "-42:19"), true, "", false, TriggerWake, "", false},
		{"an event without a chat or an item", running(chat("tg:-42", "-42:1")), BusDeltaContext{EventID: "e-x", Type: "feed.item", Source: "mcp:x", MachineID: "m1"}, true, "", false, "", "", false},
	}
	passed := 0
	for _, c := range cases {
		s, links, _, _ := setupDot(t)
		ctx := context.Background()
		if err := s.d.DB.S().CreateUser(ctx, &store.User{ID: "u2", Email: "bob@example.com"}); err != nil {
			t.Fatal(err)
		}
		links.online["m1"] = true
		if c.sendFails {
			links.sendErr = errors.New("conversation gone")
		}
		kind := SourceOwn
		if c.live.external {
			kind = SourceExternal
		}
		raw, _ := json.Marshal(c.live.e)
		lr, err := s.QueueRun(ctx, "u1", TriggerDelta, kind, "live-"+c.name, "", string(raw))
		if err != nil {
			t.Fatal(err)
		}
		now := store.Ms(s.d.Now())
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, machine_id = ?, conversation_id = ?, started_at = ?, timeout_at = ? WHERE id = ?`,
			c.live.status, c.live.machine, c.live.conv, now, now+600000, lr.ID); err != nil {
			t.Fatal(err)
		}
		user := "u1"
		if c.user != "" {
			user = c.user
		}
		trigger := TriggerDelta
		if c.trigger != "" {
			trigger = c.trigger
		}
		kind = SourceOwn
		if c.external {
			kind = SourceExternal
		}
		if c.next.EventID == c.live.e.EventID {
			c.next.EventID += "-next"
		} // another change of the same item, not redelivery
		raw, _ = json.Marshal(c.next)
		nr, err := s.QueueRun(ctx, user, trigger, kind, "next-"+c.name, "", string(raw))
		if err != nil {
			t.Fatal(err)
		}
		nr.Error = c.prevError
		got := false
		if lv, ok := s.liveRunFor(ctx, nr, c.next); ok {
			got = s.joinLive(ctx, nr, c.next, lv)
		}
		if got != c.want {
			t.Errorf("%s: joined %v, want %v", c.name, got, c.want)
			continue
		}
		if !got {
			var status string
			_ = s.d.DB.QueryRow(ctx, `SELECT status FROM dot_worker_runs WHERE id = ?`, nr.ID).Scan(&status)
			if status != RunQueued {
				t.Errorf("%s: a run that did not join must stay queued to start on its own, %s", c.name, status)
				continue
			}
		}
		passed++
	}
	t.Logf("join: %d/%d variants passed", passed, len(cases))
}

// A chat's message older than StaleChatAge is a catch-up load, not news; other events keep 14 days.
func TestOldChatMessagesAreNotSorted(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	now := s.d.Now()
	for _, c := range []struct {
		name string
		e    eventbus.Event
		want int
	}{
		{"a message of 7 hours ago", eventbus.Event{ID: "o1", Owner: "u1", Type: "chat.message", Source: "telegram-account", Thread: "tg:1", Ext: "1:1", At: now.Add(-7 * time.Hour), Facts: map[string]string{"chat": "private", "text": "привет"}}, 0},
		{"a message of 5 hours ago", eventbus.Event{ID: "o2", Owner: "u1", Type: "chat.message", Source: "telegram-account", Thread: "tg:1", Ext: "1:2", At: now.Add(-5 * time.Hour), Facts: map[string]string{"chat": "private", "text": "привет"}}, 1},
		{"an alert of 2 days ago", eventbus.Event{ID: "o3", Owner: "u1", Type: "alert.state", Source: "mcp:grafana", Ext: "al", At: now.Add(-48 * time.Hour), Facts: map[string]string{"state": "firing"}}, 1},
	} {
		var before int
		_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs`).Scan(&before)
		if err := s.HandleBusEvent(ctx, c.e); err != nil {
			t.Fatal(err)
		}
		var after int
		_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs`).Scan(&after)
		if after-before != c.want {
			t.Errorf("%s: %d runs, want %d", c.name, after-before, c.want)
		}
	}
}

// A live sorting takes at most joinMax events and only for joinAge after its start.
func TestALiveRunTakesLimitedJoins(t *testing.T) {
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	live := liveSorting(t, s, "42:1")
	for i := 0; i < joinMax; i++ {
		r := queueMessage(t, s, "tg:42", fmt.Sprintf("42:%d", i+2))
		lv, ok := s.liveRunFor(ctx, r, deltaOf(t, r))
		if !ok || !s.joinLive(ctx, r, deltaOf(t, r), lv) {
			t.Fatalf("join %d refused", i+1)
		}
	}
	extra := queueMessage(t, s, "tg:42", "42:99")
	if _, ok := s.liveRunFor(ctx, extra, deltaOf(t, extra)); ok {
		t.Fatal("a live run took more than joinMax events")
	}
	s2, links2, _, _ := setupDot(t)
	links2.online["m1"] = true
	old := liveSorting(t, s2, "42:1")
	_, _ = s2.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET started_at = ? WHERE id = ?`, store.Ms(s2.d.Now().Add(-joinAge-time.Minute)), old.ID)
	late := queueMessage(t, s2, "tg:42", "42:2")
	if _, ok := s2.liveRunFor(ctx, late, deltaOf(t, late)); ok {
		t.Fatal("a live run older than joinAge took an event")
	}
	_ = live
}

func deltaOf(t *testing.T, r WorkerRun) BusDeltaContext {
	t.Helper()
	var e BusDeltaContext
	if err := json.Unmarshal([]byte(r.PromptContext), &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestHistoricalTimeoutDoesNotReviveLostEvents(t *testing.T) {
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	live := liveSorting(t, s, "42:1")
	next := queueMessage(t, s, "tg:42", "42:2")
	lv, ok := s.liveRunFor(ctx, next, deltaOf(t, next))
	if !ok || !s.joinLive(ctx, next, deltaOf(t, next), lv) {
		t.Fatal("no join")
	}
	past := store.Ms(s.d.Now().Add(-time.Minute))
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET timeout_at = ?, retry_count = 2 WHERE id IN (?, ?)`, past, live.ID, next.ID)
	if err := s.ReapTimeouts(ctx); err != nil {
		t.Fatal(err)
	}
	// The old rows have no accepted report fence. Neither a timeout nor a join proves no effects.
	for _, id := range []string{live.ID, next.ID} {
		var st, reason string
		if err := s.d.DB.QueryRow(ctx, `SELECT status,error FROM dot_worker_runs WHERE id=?`, id).Scan(&st, &reason); err != nil || st != RunFailed || reason != "timeout_15m" {
			t.Fatal(id, st, reason, err)
		}
	}
}

// A chat's batch: the messages of a group gather until the chat is quiet; a voice still being read keeps
// the batch waiting; the hub reads the batch's sealed texts at once, the model cuts it into topics, and each passing
// topic becomes one sorting of its messages, routed where the model said; the other chat is a batch of its own.
func TestAChatBatchIsCutIntoTopics(t *testing.T) {
	var prompts []string
	answer := `{"segments": [{"ids": ["-3:1", "-3:3"], "p": 0.9, "route": "case:CASE", "why": "дача"}, {"ids": ["-3:2"], "p": 0.05, "route": "new"}, {"ids": ["-3:4"], "p": 0.7, "route": "new"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Messages []struct{ Content string } }
		_ = json.NewDecoder(r.Body).Decode(&b)
		prompt := b.Messages[len(b.Messages)-1].Content
		prompts = append(prompts, prompt)
		out := `{"segments": [{"ids": ["-9:1"], "p": 0.1, "route": "new"}]}`
		if strings.Contains(prompt, "[-3:1]") {
			out = answer
		}
		raw, _ := json.Marshal(out)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + string(raw) + `}}],"usage":{"cost":0.0002}}`))
	}))
	defer srv.Close()
	old := dotsignal.OpenRouterURL
	dotsignal.OpenRouterURL = srv.URL
	defer func() { dotsignal.OpenRouterURL = old }()
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	s.d.FilterKey = "test-key"
	texts := map[string]string{"v3": "[voice] так что берёшь машину в субботу?"}
	s.d.EventContent = func(_ context.Context, owner, id string) (string, error) { return texts[id], nil }
	ctx := context.Background()
	cs, err := s.upsertForTargets(ctx, "u1", WatchItem{Title: "Поездка на дачу", Kind: KindCase}, nil)
	if err != nil {
		t.Fatal(err)
	}
	answer = strings.ReplaceAll(answer, "CASE", cs.ID)
	base := s.d.Now()
	clock := base
	s.d.Now = func() time.Time { return clock }
	queue := func(id, ext, thread, text, content string) WorkerRun {
		facts := map[string]string{"chat": "group", "text": text}
		if content != "" {
			facts = map[string]string{"chat": "group", "media": "voice", "content": content}
		}
		raw, _ := json.Marshal(BusDeltaContext{EventID: id, Type: "chat.message", Source: "telegram-account", Thread: thread, Ext: ext,
			At: clock.UTC().Format(time.RFC3339), MachineID: "m1", Facts: facts})
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k-"+id, "", string(raw))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r1 := queue("v1", "-3:1", "tg:-3", "в субботу едем на дачу", "")
	r2 := queue("v2", "-3:2", "tg:-3", "ахаха мем", "")
	other := queue("w1", "-9:1", "tg:-9", "кто на футбол", "")
	clock = base.Add(30 * time.Second)
	r3 := queue("v3", "-3:3", "tg:-3", "", "voice:pending")
	r4 := queue("v4", "-3:4", "tg:-3", "Серёжа, сдача отчёта перенесена на завтра 10:00", "")
	all := []WorkerRun{r1, r2, r3, r4, other}
	if left := s.filterQueued(ctx, all); len(left) != 0 || len(prompts) != 0 {
		t.Fatalf("messages of a batch went on alone: left %d, calls %d", len(left), len(prompts))
	}
	clock = base.Add(chatBatch.quiet + time.Second)
	if left := s.filterQueued(ctx, nil); len(prompts) != 1 || len(left) != 0 {
		t.Fatalf("the other chat is quiet and goes alone, the first is not quiet yet: calls %d, left %d", len(prompts), len(left))
	}
	if strings.Contains(prompts[0], "в субботу") {
		t.Fatal("two chats were read in one batch")
	}
	clock = base.Add(30*time.Second + chatBatch.quiet + time.Second)
	left := s.filterQueued(ctx, nil)
	if len(prompts) != 2 || !strings.Contains(prompts[1], "берёшь машину") || !strings.Contains(prompts[1], cs.ID+": Поездка на дачу") {
		t.Fatalf("the batch was not read whole with the person's cases: %q", prompts)
	}
	if len(left) != 3 {
		t.Fatalf("three members of two topics pass, %d sortings", len(left))
	}
	var lead BusDeltaContext
	_ = json.Unmarshal([]byte(left[0].PromptContext), &lead)
	if left[0].ID != r1.ID || len(lead.Batch) != 0 || left[1].ID != r3.ID || lead.Route != "case:"+cs.ID || lead.CaseHint != cs.ID || left[0].WatchItemID != "" || left[1].WatchItemID != "" {
		t.Fatalf("the trip topic: %s %+v watch %s", left[0].ID, lead, left[0].WatchItemID)
	}
	lead = BusDeltaContext{}
	_ = json.Unmarshal([]byte(left[2].PromptContext), &lead)
	if left[2].ID != r4.ID || len(lead.Batch) != 0 || lead.Route != dotsignal.RouteNew || lead.Segment == "" {
		t.Fatalf("the report topic: %s %+v", left[1].ID, lead)
	}
	check := func(r WorkerRun, status, reason string, p float64) {
		t.Helper()
		var st, rs, v string
		_ = s.d.DB.QueryRow(ctx, `SELECT status, COALESCE(skip_reason,''), filter_verdict FROM dot_worker_runs WHERE id = ?`, r.ID).Scan(&st, &rs, &v)
		var fv FilterVerdict
		_ = json.Unmarshal([]byte(v), &fv)
		if st != status || rs != reason || fv.P != p || fv.Rule != "batch" || fv.BatchID == "" {
			t.Fatalf("%s: %s %s %s", r.ID, st, rs, v)
		}
	}
	check(r2, RunSkipped, filterSkipReason, 0.05)
	check(r3, RunQueued, "", 0.9)
	check(other, RunSkipped, filterSkipReason, 0.1)
	// The topics the model cut apart never fold back together, and a "new" topic does not join a live sorting.
	k1 := deltaOf(t, left[0]).Segment
	k4 := deltaOf(t, left[2]).Segment
	if k1 == k4 {
		t.Fatal("two topics of one chat share a group")
	}
}

func TestAMutedBatchGoesThroughOpenRoutersBatchAPI(t *testing.T) {
	var calls, submits, cancels int
	status, n := "in_progress", 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := fmt.Sprintf(`{"segments": [{"ids": ["-5:%d"], "p": 0.9, "route": "new"}, {"ids": ["-5:%d"], "p": 0.05, "route": "new"}]}`, n-1, n)
		content, _ := json.Marshal(answer)
		switch {
		case r.URL.Path == "/v1/batches" && r.Method == http.MethodPost:
			submits++
			_, _ = w.Write([]byte(`{"id":"orb` + strconv.Itoa(submits) + `","status":"validating"}`))
		case strings.HasSuffix(r.URL.Path, "/cancel"):
			cancels++
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/results"):
			_, _ = w.Write([]byte(`{"data":[{"custom_id":"any","response":{"status_code":200,"body":{"choices":[{"message":{"content":` + string(content) + `}}]}}}]}`))
		case strings.HasPrefix(r.URL.Path, "/v1/batches/"):
			_, _ = w.Write([]byte(`{"id":"x","status":"` + status + `","usage":{"cost":0.0001}}`))
		default:
			calls++
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + string(content) + `}}],"usage":{"cost":0.0002}}`))
		}
	}))
	defer srv.Close()
	old := dotsignal.OpenRouterURL
	dotsignal.OpenRouterURL = srv.URL
	defer func() { dotsignal.OpenRouterURL = old }()
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	s.d.FilterKey = "test-key"
	ctx := context.Background()
	base := s.d.Now()
	clock := base
	s.d.Now = func() time.Time { return clock }
	queue := func(text string) WorkerRun {
		n++
		raw, _ := json.Marshal(BusDeltaContext{EventID: "m" + strconv.Itoa(n), Type: "chat.message", Source: "telegram-account", Thread: "tg:-5",
			Ext: "-5:" + strconv.Itoa(n), At: clock.UTC().Format(time.RFC3339), MachineID: "m1",
			Facts: map[string]string{"chat": "group", "muted": "true", "text": text}})
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k-m"+strconv.Itoa(n), "", string(raw))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	round := func(late bool) int {
		a, b := queue("собрание жильцов перенесли на завтра"), queue("лол")
		_ = s.filterQueued(ctx, []WorkerRun{a, b})
		clock = clock.Add(mutedBatch.quiet + time.Second)
		if left := s.filterQueued(ctx, nil); len(left) != 0 {
			t.Fatalf("a muted batch was judged at once: %d", len(left))
		}
		if late {
			clock = clock.Add(mutedBatchWait + time.Minute)
		} else {
			status = "completed"
		}
		left := s.filterQueued(ctx, nil)
		var v FilterVerdict
		_ = json.Unmarshal([]byte(verdictOf(t, s, b.ID)), &v)
		if v.Segment == 0 || v.Passed {
			t.Fatalf("the noise of the batch: %+v", v)
		}
		status = "in_progress"
		return len(left)
	}
	if got := round(false); got != 1 || submits != 1 || calls != 0 {
		t.Fatalf("the batch came back: sortings %d, submits %d, calls %d", got, submits, calls)
	}
	if got := round(true); got != 1 || submits != 2 || calls != 1 || cancels != 1 {
		t.Fatalf("a late batch goes as a call: sortings %d, submits %d, calls %d, cancels %d", got, submits, calls, cancels)
	}
}

func verdictOf(t *testing.T, s *Service, id string) string {
	var v string
	if err := s.d.DB.QueryRow(context.Background(), `SELECT COALESCE(filter_verdict,'') FROM dot_worker_runs WHERE id = ?`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}
