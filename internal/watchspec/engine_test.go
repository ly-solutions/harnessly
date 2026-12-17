package watchspec

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

func ev(typ, thread string, facts map[string]any, extra ...any) Event {
	e := Event{"type": typ, "source": "telegram-account", "thread": thread, "facts": facts, "connection": "c1"}
	for i := 0; i+1 < len(extra); i += 2 {
		e[extra[i].(string)] = extra[i+1]
	}
	return e
}

func compile(t *testing.T, s Spec) *Compiled {
	t.Helper()
	c, err := Compile(s, t0)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return c
}

func boolp(b bool) *bool { return &b }

// ---- selector

func TestSelectMatchesCompositeKeys(t *testing.T) {
	e := ev("chat.message", "tg:-100", map[string]any{"msg": "9", "reply_to": "5", "issue": "HRN-1"}, "actor", "Рома", "ext", "x1", "mine", false)
	cases := []struct {
		name string
		s    Select
		want bool
	}{
		{"type", Select{Types: []string{"chat.message"}}, true},
		{"type wildcard", Select{Types: []string{"chat.*"}}, true},
		{"wrong domain wildcard", Select{Types: []string{"mail.*"}}, false},
		{"type list any", Select{Types: []string{"mail.received", "chat.message"}}, true},
		{"source", Select{Sources: []string{"telegram-account"}}, true},
		{"wrong source", Select{Sources: []string{"gitlab"}}, false},
		{"connection", Select{Connections: []string{"c1"}}, true},
		{"wrong connection", Select{Connections: []string{"c2"}}, false},
		{"thread exact", Select{Threads: []string{"tg:-100"}}, true},
		{"thread prefix", Select{Threads: []string{"tg:-1*"}}, true},
		{"thread other", Select{Threads: []string{"tg:-200"}}, false},
		{"actor folded", Select{Actors: []string{"рома"}}, true},
		{"actor other", Select{Actors: []string{"Тимофей"}}, false},
		{"mine false", Select{Mine: boolp(false)}, true},
		{"mine true", Select{Mine: boolp(true)}, false},
		{"fact equal", Select{Facts: map[string]string{"msg": "9"}}, true},
		{"fact any", Select{Facts: map[string]string{"msg": "*"}}, true},
		{"fact missing any", Select{Facts: map[string]string{"nope": "*"}}, false},
		{"fact alternatives", Select{Facts: map[string]string{"msg": "1|9"}}, true},
		{"key reply_to", Select{Keys: map[string]string{"reply_to": "5"}}, true},
		{"key message", Select{Keys: map[string]string{"message": "9"}}, true},
		{"key chat", Select{Keys: map[string]string{"chat": "tg:-100"}}, true},
		{"key task", Select{Keys: map[string]string{"task": "HRN-1"}}, true},
		{"key person", Select{Keys: map[string]string{"person": "Рома"}}, true},
		{"key mine", Select{Keys: map[string]string{"mine": "false"}}, true},
		{"key unknown reads fact", Select{Keys: map[string]string{"issue": "HRN-1"}}, true},
		{"key poll not a poll", Select{Keys: map[string]string{"poll": "*"}}, false},
		{"combined all hold", Select{Types: []string{"chat.*"}, Threads: []string{"tg:-100"}, Mine: boolp(false),
			Keys: map[string]string{"reply_to": "5"}}, true},
		{"combined one fails", Select{Types: []string{"chat.*"}, Threads: []string{"tg:-100"}, Mine: boolp(true)}, false},
	}
	for _, c := range cases {
		if got := c.s.Match(e, nil, Env(Input{Event: e, Now: t0})); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestKeyOfPollAndTask(t *testing.T) {
	poll := ev("chat.poll", "tg:1", map[string]any{"msg": "42"})
	if KeyOf(poll, "poll") != "42" {
		t.Fatal("poll of a chat.poll is its message")
	}
	if KeyOf(ev("chat.poll", "tg:1", map[string]any{"poll_id": "p9", "msg": "42"}), "poll") != "p9" {
		t.Fatal("poll_id wins")
	}
	if KeyOf(Event{"ext": "HRN-5"}, "task") != "HRN-5" || KeyOf(Event{"facts": map[string]any{"key": "ABC-1"}, "ext": "x"}, "task") != "ABC-1" {
		t.Fatal("task")
	}
	if KeyOf(Event{"facts": map[string]string{"x": "y"}}, "x") != "y" {
		t.Fatal("facts as map[string]string")
	}
}

func TestSelectWhere(t *testing.T) {
	s := Spec{Title: "t", Listen: &Select{Types: []string{"chat.message"}, Where: `content contains "зал"`},
		Actions: []Action{{Kind: ActionNotify, Text: "x"}}}
	c := compile(t, s)
	yes := Run(context.Background(), c, Input{Event: ev("chat.message", "tg:1", nil), Content: "Бронируем зал?", Now: t0}, Deps{})
	no := Run(context.Background(), c, Input{Event: ev("chat.message", "tg:1", nil), Content: "Привет", Now: t0}, Deps{})
	if yes.Outcome != OutcomeFire || no.Outcome != OutcomeSkip {
		t.Fatalf("where: %v %v", yes.Outcome, no.Outcome)
	}
}

// ---- compile

func TestCompileRefusesBadSpecs(t *testing.T) {
	ok := func() Spec {
		return Spec{Title: "t", Listen: &Select{Types: []string{"chat.message"}}, Actions: []Action{{Kind: ActionNotify, Text: "x"}}}
	}
	cases := map[string]func(*Spec){
		"no title":             func(s *Spec) { s.Title = " " },
		"long title":           func(s *Spec) { s.Title = strings.Repeat("я", MaxTitle+1) },
		"no listen no poll":    func(s *Spec) { s.Listen = nil },
		"empty listen":         func(s *Spec) { s.Listen = &Select{} },
		"bad type":             func(s *Spec) { s.Listen.Types = []string{"Chat"} },
		"bad key name":         func(s *Spec) { s.Listen.Keys = map[string]string{"Bad-Key": "x"} },
		"bad where":            func(s *Spec) { s.Listen.Where = "a ==" },
		"bad when":             func(s *Spec) { s.When = "(" },
		"bad dedupe":           func(s *Spec) { s.Dedupe = ")" },
		"bad until when":       func(s *Spec) { s.Until.When = "!" },
		"no actions":           func(s *Spec) { s.Actions = nil },
		"too many actions":     func(s *Spec) { s.Actions = make([]Action, MaxActions+1) },
		"unknown action":       func(s *Spec) { s.Actions = []Action{{Kind: "send", Text: "x"}} },
		"notify without text":  func(s *Spec) { s.Actions = []Action{{Kind: ActionNotify}} },
		"agent without prompt": func(s *Spec) { s.Actions = []Action{{Kind: ActionAgent}} },
		"agent bad to":         func(s *Spec) { s.Actions = []Action{{Kind: ActionAgent, Text: "x", To: "mars"}} },
		"in not remind":        func(s *Spec) { s.Actions = []Action{{Kind: ActionNotify, Text: "x", In: "1h"}} },
		"bad in":               func(s *Spec) { s.Actions = []Action{{Kind: ActionRemind, Text: "x", In: "soon"}} },
		"bad template":         func(s *Spec) { s.Actions = []Action{{Kind: ActionNotify, Text: "{{ ( }}"}} },
		"smart model":          func(s *Spec) { s.Check = &Check{Model: "opus", Question: "q"} },
		"no question":          func(s *Spec) { s.Check = &Check{Model: "jev"} },
		"bad threshold":        func(s *Spec) { s.Check = &Check{Question: "q", Threshold: 1.5} },
		"fires and forever":    func(s *Spec) { s.Until = Until{Fires: 2, Forever: true} },
		"negative fires":       func(s *Spec) { s.Until.Fires = -1 },
		"deadline passed":      func(s *Spec) { s.Until.At = "2020-01-01" },
		"bad deadline":         func(s *Spec) { s.Until.At = "в пятницу" },
		"onExpire no deadline": func(s *Spec) { s.Until.OnExpire = []Action{{Kind: ActionRemind, Text: "x"}} },
		"poll too often":       func(s *Spec) { s.Poll = &Poll{Every: "1m"}; s.When = "true" },
		"poll too rare":        func(s *Spec) { s.Poll = &Poll{Every: "48h"}; s.When = "true" },
		"poll nothing":         func(s *Spec) { s.Poll = &Poll{Every: "15m"} },
		"quiet without listen": func(s *Spec) { s.Listen = nil; s.Poll = &Poll{Every: "15m", OnlyIfQuiet: true}; s.When = "true" },
		"forever fast poll":    func(s *Spec) { s.Poll = &Poll{Every: "5m"}; s.When = "true"; s.Until = Until{Forever: true} },
		"call without id":      func(s *Spec) { s.Steps = []Step{{Call: &Call{Connection: "c", Tool: "t"}}} },
		"call no connection":   func(s *Spec) { s.Steps = []Step{{ID: "a", Call: &Call{Tool: "t"}}} },
		"call tool and path":   func(s *Spec) { s.Steps = []Step{{ID: "a", Call: &Call{Connection: "c", Tool: "t", Path: "/x"}}} },
		"call POST":            func(s *Spec) { s.Steps = []Step{{ID: "a", Call: &Call{Connection: "c", Path: "/x", Method: "POST"}}} },
		"call path relative":   func(s *Spec) { s.Steps = []Step{{ID: "a", Call: &Call{Connection: "c", Path: "x"}}} },
		"call bad arg tmpl": func(s *Spec) {
			s.Steps = []Step{{ID: "a", Call: &Call{Connection: "c", Tool: "t", Args: map[string]any{"x": "{{(}}"}}}}
		},
		"two kinds":       func(s *Spec) { s.Steps = []Step{{Let: map[string]string{"a": "1"}, If: "true"}} },
		"no kind":         func(s *Spec) { s.Steps = []Step{{ID: "a"}} },
		"then without if": func(s *Spec) { s.Steps = []Step{{Let: map[string]string{"a": "1"}, Then: "fire"}} },
		"goto unknown":    func(s *Spec) { s.Steps = []Step{{If: "true", Then: "nowhere"}} },
		"goto back":       func(s *Spec) { s.Steps = []Step{{ID: "a", Let: map[string]string{"x": "1"}}, {If: "true", Then: "a"}} },
		"goto self":       func(s *Spec) { s.Steps = []Step{{ID: "a", If: "true", Then: "a"}} },
		"dup ids": func(s *Spec) {
			s.Steps = []Step{{ID: "a", Let: map[string]string{"x": "1"}}, {ID: "a", Let: map[string]string{"y": "1"}}}
		},
		"id is outcome":  func(s *Spec) { s.Steps = []Step{{ID: "fire", Let: map[string]string{"x": "1"}}} },
		"bad let name":   func(s *Spec) { s.Steps = []Step{{Let: map[string]string{"X-y": "1"}}} },
		"bad set expr":   func(s *Spec) { s.Steps = []Step{{Set: map[string]string{"x": "1 +"}}} },
		"too many steps": func(s *Spec) { s.Steps = make([]Step, MaxSteps+1) },
		"state too big":  func(s *Spec) { s.State = map[string]any{"x": strings.Repeat("a", MaxStateBytes)} },
	}
	for name, mutate := range cases {
		s := ok()
		mutate(&s)
		if _, err := Compile(s, t0); err == nil || !IsSpecError(err) {
			t.Errorf("%s: compiled (%v)", name, err)
		}
	}
	if _, err := Compile(ok(), t0); err != nil {
		t.Fatalf("the good spec: %v", err)
	}
}

func TestCompileDefaults(t *testing.T) {
	s := Spec{Title: "  t ", Listen: &Select{Types: []string{"chat.message"}}, Check: &Check{Model: "JEV", Question: "q"},
		Actions: []Action{{Kind: ActionNotify, Text: "x"}}}
	c := compile(t, s)
	if c.Spec.Until.Fires != 1 || c.Spec.Check.Model != "jev" || c.Spec.Check.Threshold != 0.5 || c.Spec.Title != "t" {
		t.Fatalf("defaults: %+v %+v", c.Spec.Until, c.Spec.Check)
	}
	if s.Check.Model != "JEV" {
		t.Fatal("compile changed the caller's spec")
	}
	s.Until.Forever = true
	if c := compile(t, s); c.Spec.Until.Fires != 0 {
		t.Fatal("forever keeps fires 0")
	}
}

func TestParseDeadlineAndDuration(t *testing.T) {
	d, err := ParseDeadline("2026-12-07")
	if err != nil || d.In(Moscow).Format("2006-01-02 15:04:05") != "2026-12-07 23:59:59" {
		t.Fatalf("date: %v %v", d, err)
	}
	if d, err := ParseDeadline("2026-12-07T10:00:00+03:00"); err != nil || d.UTC().Hour() != 7 {
		t.Fatalf("rfc3339: %v %v", d, err)
	}
	if d, err := ParseDeadline("2026-12-07 10:00"); err != nil || d.UTC().Hour() != 7 {
		t.Fatalf("local: %v %v", d, err)
	}
	if d, err := ParseDeadline("1799999999000"); err != nil || d.UnixMilli() != 1799999999000 {
		t.Fatalf("ms: %v %v", d, err)
	}
	if d, err := ParseDeadline(""); err != nil || !d.IsZero() {
		t.Fatal("empty")
	}
	for s, want := range map[string]time.Duration{"15m": 15 * time.Minute, "2h": 2 * time.Hour, "3d": 72 * time.Hour, "90s": 90 * time.Second} {
		if got, err := ParseDuration(s); err != nil || got != want {
			t.Errorf("%s: %v %v", s, got, err)
		}
	}
}

// ---- engine

func notify(text string) []Action { return []Action{{Kind: ActionNotify, Text: text}} }

func TestRunFiresOnConditionAndRendersActions(t *testing.T) {
	c := compile(t, Spec{Title: "votes", Listen: &Select{Types: []string{"chat.poll"}},
		When: "sum(facts.poll_votes) >= 4", Actions: notify("голосов {{sum(facts.poll_votes)}} от {{actor}}")})
	r := Run(context.Background(), c, Input{Event: ev("chat.poll", "tg:1", map[string]any{"poll_votes": "3,1"}, "actor", "Рома"), Now: t0}, Deps{})
	if r.Outcome != OutcomeFire || !r.Ends || len(r.Actions) != 1 || r.Actions[0].Text != "голосов 4 от Рома" {
		t.Fatalf("%+v", r)
	}
	r = Run(context.Background(), c, Input{Event: ev("chat.poll", "tg:1", map[string]any{"poll_votes": "2,1"}), Now: t0}, Deps{})
	if r.Outcome != OutcomeSkip || r.Ends || len(r.Actions) != 0 {
		t.Fatalf("under: %+v", r)
	}
}

func TestRunSkipsEventsOutsideTheKeys(t *testing.T) {
	c := compile(t, Spec{Title: "x", Listen: &Select{Threads: []string{"tg:1"}}, Actions: notify("x")})
	if r := Run(context.Background(), c, Input{Event: ev("chat.message", "tg:2", nil), Now: t0}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatal(r.Outcome)
	}
	poll := compile(t, Spec{Title: "x", Poll: &Poll{Every: "15m"}, When: "true", Actions: notify("x")})
	if r := Run(context.Background(), poll, Input{Event: ev("chat.message", "tg:2", nil), Now: t0}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatal("a poll-only watcher took an event")
	}
}

func TestLifetimeFiresForeverAndDeadline(t *testing.T) {
	base := Spec{Title: "x", Listen: &Select{Types: []string{"chat.message"}}, Actions: notify("x")}
	e := ev("chat.message", "tg:1", nil)
	s := base
	s.Until = Until{Fires: 3}
	c := compile(t, s)
	for fires, ends := range []bool{false, false, true} {
		if r := Run(context.Background(), c, Input{Event: e, Fires: fires, Now: t0}, Deps{}); r.Outcome != OutcomeFire || r.Ends != ends {
			t.Fatalf("fire %d: %+v", fires+1, r)
		}
	}
	s = base
	s.Until = Until{Forever: true}
	c = compile(t, s)
	if r := Run(context.Background(), c, Input{Event: e, Fires: 500, Now: t0}, Deps{}); r.Ends {
		t.Fatal("forever ended")
	}
	s = base
	s.Until = Until{At: "2026-12-06", OnExpire: []Action{{Kind: ActionRemind, Text: "не дождались до {{fires}}"}}}
	c = compile(t, s)
	r := Run(context.Background(), c, Input{Event: e, Now: t0.Add(48 * time.Hour)}, Deps{})
	if r.Outcome != OutcomeExpired || !r.Ends || len(r.Actions) != 1 || r.Actions[0].Kind != ActionRemind || r.Actions[0].Text != "не дождались до 0" {
		t.Fatalf("expired: %+v", r)
	}
	if r := Run(context.Background(), c, Input{Event: e, Now: t0}, Deps{}); r.Outcome != OutcomeFire {
		t.Fatalf("before the deadline: %+v", r)
	}
	// The deadline itself is already expired.
	if r := Run(context.Background(), c, Input{Event: e, Now: c.Deadline}, Deps{}); r.Outcome != OutcomeExpired {
		t.Fatal("at the deadline")
	}
}

func TestUntilWhenEndsWithoutFiring(t *testing.T) {
	c := compile(t, Spec{Title: "x", Listen: &Select{Types: []string{"chat.poll"}}, When: "sum(facts.poll_votes) >= 4",
		Until: Until{When: "facts.poll_closed == true"}, Actions: notify("x")})
	r := Run(context.Background(), c, Input{Event: ev("chat.poll", "tg:1", map[string]any{"poll_votes": "5", "poll_closed": "true"}), Now: t0}, Deps{})
	if r.Outcome != OutcomeDone || !r.Ends || len(r.Actions) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestDedupeFiresOncePerValue(t *testing.T) {
	c := compile(t, Spec{Title: "x", Listen: &Select{Types: []string{"chat.poll"}}, When: "num(facts.v) >= 4",
		Dedupe: "num(facts.v) >= 4", Until: Until{Forever: true}, Actions: notify("x")})
	e := ev("chat.poll", "tg:1", map[string]any{"v": "4"})
	r := Run(context.Background(), c, Input{Event: e, Now: t0}, Deps{})
	if r.Outcome != OutcomeFire || r.Dedupe != "true" {
		t.Fatalf("first: %+v", r)
	}
	r = Run(context.Background(), c, Input{Event: ev("chat.poll", "tg:1", map[string]any{"v": "5"}), Fires: 1, LastDedupe: "true", Now: t0}, Deps{})
	if r.Outcome != OutcomeSkip {
		t.Fatalf("repeat: %+v", r)
	}
}

func TestModelCheck(t *testing.T) {
	c := compile(t, Spec{Title: "x", Listen: &Select{Types: []string{"chat.message"}},
		Check: &Check{Question: "Это ответ на вопрос «{{state.q}}»?", Threshold: 0.6}, State: map[string]any{"q": "кто берёт релиз"},
		Actions: notify("p={{check.p}}")})
	var asked []string
	checker := func(p float64, err error) Checker {
		return func(_ context.Context, model, q, text string) (float64, error) {
			asked = append(asked, model+"|"+q+"|"+text)
			return p, err
		}
	}
	in := Input{Event: ev("chat.message", "tg:1", nil), Content: "Беру я", Now: t0, State: map[string]any{"q": "кто берёт релиз"}}
	r := Run(context.Background(), c, in, Deps{Check: checker(0.9, nil)})
	if r.Outcome != OutcomeFire || r.P == nil || *r.P != 0.9 || r.Model != "jev" || r.Actions[0].Text != "p=0.9" {
		t.Fatalf("yes: %+v", r)
	}
	if asked[0] != "typesafe/jev-1.14|Это ответ на вопрос «кто берёт релиз»?|Беру я" {
		t.Fatalf("asked %q", asked[0])
	}
	if r := Run(context.Background(), c, in, Deps{Check: checker(0.59, nil)}); r.Outcome != OutcomeSkip || !strings.Contains(r.Reason, "нет") {
		t.Fatalf("no: %+v", r)
	}
	if r := Run(context.Background(), c, in, Deps{Check: checker(0, errors.New("openrouter 503"))}); r.Outcome != OutcomeError || r.Err.Kind != "check" {
		t.Fatalf("error: %+v", r)
	}
	if r := Run(context.Background(), c, in, Deps{}); r.Outcome != OutcomeError {
		t.Fatal("no checker")
	}
	// The model is asked only when the cheap condition holds: nothing is spent on what the keys and when cut off.
	asked = nil
	c2 := compile(t, Spec{Title: "x", Listen: &Select{Types: []string{"chat.message"}}, When: `content contains "релиз"`,
		Check: &Check{Question: "q"}, Actions: notify("x")})
	Run(context.Background(), c2, Input{Event: ev("chat.message", "tg:1", nil), Content: "мем", Now: t0}, Deps{Check: checker(1, nil)})
	Run(context.Background(), c2, Input{Event: ev("mail.received", "tg:1", nil), Content: "релиз", Now: t0}, Deps{Check: checker(1, nil)})
	if len(asked) != 0 {
		t.Fatalf("asked the model %d times", len(asked))
	}
	// Without content the model reads the event.
	Run(context.Background(), c2, Input{Event: ev("chat.message", "tg:1", nil), Content: "", Now: t0}, Deps{Check: checker(1, nil)})
}

// ---- steps

type fakeCalls struct {
	mu    sync.Mutex
	calls []Call
	reply func(Call) (any, error)
}

func (f *fakeCalls) call(_ context.Context, c Call) (any, error) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	return f.reply(c)
}

func TestStepsCallLetSetAndBranch(t *testing.T) {
	c := compile(t, Spec{Title: "x", Poll: &Poll{Every: "15m"},
		Steps: []Step{
			{ID: "issue", Call: &Call{Connection: "yt", Tool: "get_issue", Args: map[string]any{"issueId": "{{state.key}}", "n": "{{state.n}}", "label": "задача {{state.key}}"}}},
			{Let: map[string]string{"st": "lower(steps.issue.state)"}},
			{Set: map[string]string{"seen": "vars.st", "n": "state.n + 1"}},
			{If: `vars.st == "done"`, Then: "fire", Else: "skip"},
		},
		State: map[string]any{"key": "HRN-1", "n": 1}, Actions: notify("{{state.key}} → {{vars.st}}")})
	f := &fakeCalls{reply: func(Call) (any, error) { return []byte(`{"structuredContent": {"state": "Done"}}`), nil }}
	r := Run(context.Background(), c, Input{State: map[string]any{"key": "HRN-1", "n": 1.0}, Now: t0}, Deps{Call: f.call})
	if r.Outcome != OutcomeFire || r.Actions[0].Text != "HRN-1 → done" {
		t.Fatalf("%+v", r)
	}
	got := f.calls[0]
	if got.Args["issueId"] != "HRN-1" || got.Args["n"] != 1.0 || got.Args["label"] != "задача HRN-1" {
		t.Fatalf("args %#v", got.Args)
	}
	if r.State["seen"] != "done" || r.State["n"] != 2.0 {
		t.Fatalf("state %#v", r.State)
	}
	f.reply = func(Call) (any, error) { return map[string]any{"state": "Open"}, nil }
	r = Run(context.Background(), c, Input{State: map[string]any{"key": "HRN-1", "n": 2.0}, Now: t0}, Deps{Call: f.call})
	if r.Outcome != OutcomeSkip || r.State["n"] != 3.0 {
		t.Fatalf("open: %+v", r)
	}
}

func TestStepsDecodeMCPTextAnswers(t *testing.T) {
	c := compile(t, Spec{Title: "x", Poll: &Poll{Every: "15m"},
		Steps: []Step{{ID: "q", Call: &Call{Connection: "ph", Tool: "exec"}}}, When: "steps.q.results[0][0] >= 10", Actions: notify("x")})
	f := &fakeCalls{reply: func(Call) (any, error) {
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"results": [[12]]}`}}}, nil
	}}
	if r := Run(context.Background(), c, Input{Now: t0}, Deps{Call: f.call}); r.Outcome != OutcomeFire {
		t.Fatalf("%+v", r)
	}
	f.reply = func(Call) (any, error) { return "plain text", nil }
	if r := Run(context.Background(), c, Input{Now: t0}, Deps{Call: f.call}); r.Outcome != OutcomeSkip {
		t.Fatalf("text: %+v", r)
	}
}

func TestStepsGotoForwardDoneAndChains(t *testing.T) {
	c := compile(t, Spec{Title: "x", Listen: &Select{Types: []string{"chat.*"}}, Poll: &Poll{Every: "30m"},
		Steps: []Step{
			{If: "poll", Then: "wait"},
			{If: `type == "chat.message" && !mine`, Then: "done"},
			{If: `type == "chat.read"`, Then: "mark", Else: "skip"},
			{ID: "mark", Set: map[string]string{"read_at": "now()"}},
			{If: "true", Then: "skip"},
			{ID: "wait", If: "has(state.read_at) && now() - state.read_at >= hours(4)", Then: "fire", Else: "skip"},
		}, Actions: notify("молчит")})
	ctx := context.Background()
	r := Run(ctx, c, Input{Event: ev("chat.read", "tg:1", nil), Now: t0}, Deps{})
	if r.Outcome != OutcomeSkip || r.State["read_at"] != float64(t0.UnixMilli()) {
		t.Fatalf("read: %+v", r)
	}
	st := r.State
	if r := Run(ctx, c, Input{State: st, Now: t0.Add(3 * time.Hour)}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatalf("3h: %+v", r)
	}
	if r := Run(ctx, c, Input{State: st, Now: t0.Add(4 * time.Hour)}, Deps{}); r.Outcome != OutcomeFire || r.Reason != "скрипт: сработал" {
		t.Fatalf("4h: %+v", r)
	}
	if r := Run(ctx, c, Input{State: st, Event: ev("chat.message", "tg:1", nil, "mine", false), Now: t0}, Deps{}); r.Outcome != OutcomeDone || !r.Ends {
		t.Fatalf("answered: %+v", r)
	}
	if r := Run(ctx, c, Input{State: st, Event: ev("chat.message", "tg:1", nil, "mine", true), Now: t0}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatalf("my own message: %+v", r)
	}
}

func TestScriptFailures(t *testing.T) {
	failing := &fakeCalls{reply: func(Call) (any, error) { return nil, errors.New("tool poll: 404 no such message") }}
	c := compile(t, Spec{Title: "x", Poll: &Poll{Every: "15m"},
		Steps: []Step{{ID: "p", Call: &Call{Connection: "tg", Tool: "poll"}}}, When: "true", Actions: notify("x")})
	r := Run(context.Background(), c, Input{Now: t0}, Deps{Call: failing.call})
	if r.Outcome != OutcomeError || r.Err == nil || r.Err.Step != 1 || r.Err.StepID != "p" || r.Err.Kind != "call" ||
		!strings.Contains(r.Err.Error(), "404") {
		t.Fatalf("%+v", r)
	}
	// An optional call records its error and goes on.
	c = compile(t, Spec{Title: "x", Poll: &Poll{Every: "15m"},
		Steps: []Step{{ID: "p", Optional: true, Call: &Call{Connection: "tg", Tool: "poll"}}}, When: "has(steps.p.error)", Actions: notify("{{steps.p.error}}")})
	if r := Run(context.Background(), c, Input{Now: t0}, Deps{Call: failing.call}); r.Outcome != OutcomeFire || !strings.Contains(r.Actions[0].Text, "404") {
		t.Fatalf("optional: %+v", r)
	}
	// No caller: the hub could not reach the connection.
	c = compile(t, Spec{Title: "x", Poll: &Poll{Every: "15m"}, Steps: []Step{{ID: "p", Call: &Call{Connection: "tg", Tool: "poll"}}}, When: "true", Actions: notify("x")})
	if r := Run(context.Background(), c, Input{Now: t0}, Deps{}); r.Outcome != OutcomeError {
		t.Fatal("no caller")
	}
	// An expression that fails at run time.
	for name, s := range map[string]Spec{
		"let":    {Title: "x", Poll: &Poll{Every: "15m"}, Steps: []Step{{Let: map[string]string{"a": `"x" - 1`}}}, Actions: notify("x")},
		"set":    {Title: "x", Poll: &Poll{Every: "15m"}, Steps: []Step{{Set: map[string]string{"a": `"x" * 2`}}}, Actions: notify("x")},
		"if":     {Title: "x", Poll: &Poll{Every: "15m"}, Steps: []Step{{If: `"x" / 2`, Then: "fire"}}, Actions: notify("x")},
		"when":   {Title: "x", Poll: &Poll{Every: "15m"}, When: `-"x"`, Actions: notify("x")},
		"dedupe": {Title: "x", Poll: &Poll{Every: "15m"}, When: "true", Dedupe: `"a" - 2`, Actions: notify("x")},
		"until":  {Title: "x", Poll: &Poll{Every: "15m"}, When: "true", Until: Until{When: `"a" - 2`}, Actions: notify("x")},
	} {
		c := compile(t, s)
		if r := Run(context.Background(), c, Input{Now: t0}, Deps{}); r.Outcome != OutcomeError || r.Err.Kind != "expr" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// A cancelled context stops the script.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c = compile(t, Spec{Title: "x", Poll: &Poll{Every: "15m"}, Steps: []Step{{ID: "p", Call: &Call{Connection: "tg", Tool: "poll"}}}, When: "true", Actions: notify("x")})
	if r := Run(ctx, c, Input{Now: t0}, Deps{Call: failing.call}); r.Outcome != OutcomeError {
		t.Fatal("cancelled")
	}
}

func TestRunDoesNotChangeItsInput(t *testing.T) {
	c := compile(t, Spec{Title: "x", Poll: &Poll{Every: "15m"}, Steps: []Step{{Set: map[string]string{"n": "state.n + 1"}}}, When: "true", Actions: notify("x")})
	st := map[string]any{"n": 1.0}
	r := Run(context.Background(), c, Input{State: st, Now: t0}, Deps{})
	if st["n"] != 1.0 || r.State["n"] != 2.0 {
		t.Fatalf("input %v result %v", st, r.State)
	}
}

func TestRunIsSafeConcurrently(t *testing.T) {
	c := compile(t, Spec{Title: "x", Listen: &Select{Types: []string{"chat.poll"}}, When: "sum(facts.poll_votes) >= 4",
		Steps: []Step{{Set: map[string]string{"n": "default(state.n, 0) + 1"}}}, Actions: notify("{{state.n}}")})
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := range 64 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := Run(context.Background(), c, Input{Event: ev("chat.poll", "tg:1", map[string]any{"poll_votes": fmt.Sprint(i % 8)}),
				State: map[string]any{"n": float64(i)}, Now: t0}, Deps{})
			want := OutcomeSkip
			if i%8 >= 4 {
				want = OutcomeFire
			}
			if r.Outcome != want || r.State["n"] != float64(i+1) {
				errs <- fmt.Errorf("%d: %+v", i, r)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestSummary(t *testing.T) {
	r, _ := RecipeByID("basketball-poll")
	c := compile(t, r.Spec)
	s := c.Summary()
	for _, want := range []string{"chat.poll", "когда vars.going >= 4"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary %q lacks %q", s, want)
		}
	}
	tracker, _ := RecipeByID("tracker-status")
	if s := compile(t, tracker.Spec).Summary(); !strings.Contains(s, "опрос раз в 30m") {
		t.Errorf("missing poll interval in %q", s)
	}
}

// The roast of 06.12 (section C): a second model, the «возможно» band, an accept without a model, the pulse.
func TestCompileRefusesBadChecksAndPulse(t *testing.T) {
	base := `{"title": "x", "listen": {"types": ["chat.message"]}, "actions": [{"kind": "notify", "text": "x"}], "until": {"fires": 1, "at": "2099-01-01"}, `
	for name, tail := range map[string]string{
		"confirm not cheap": `"check": {"model": "jev", "confirm": "opus", "question": "q"}}`,
		"maybe above":       `"check": {"model": "jev", "maybe": 0.6, "question": "q"}}`,
		"maybe negative":    `"check": {"model": "jev", "maybe": -0.1, "question": "q"}}`,
		"maybe sends":       `"check": {"model": "jev", "maybe": 0.3, "question": "q", "onMaybe": [{"kind": "draft", "to": "tg:1", "text": "x"}]}}`,
		"maybe agent":       `"check": {"model": "jev", "maybe": 0.3, "question": "q", "onMaybe": [{"kind": "agent", "text": "x"}]}}`,
		"pulse short":       `"pulse": "10m"}`,
		"pulse long":        `"pulse": "40d"}`,
		"step named accept": `"steps": [{"id": "accept", "let": {"a": "1"}}]}`,
	} {
		if _, err := Compile(spec(base+tail), t0); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
	c, err := Compile(spec(base+`"pulse": "2h", "check": {"model": "haiku", "confirm": "Luna", "maybe": 0.25, "question": "q"}}`), t0)
	if err != nil || c.Pulse != 2*time.Hour || c.Spec.Check.Confirm != "luna" {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := Compile(spec(`{"title": "x", "pulse": "2h", "poll": {"every": "1h"}, "when": "true", "actions": [{"kind": "notify", "text": "x"}], "until": {"fires": 1, "at": "2099-01-01"}}`), t0); err == nil {
		t.Error("a pulse without listen compiled")
	}
}

func TestAcceptSkipsWhenAndModel(t *testing.T) {
	c, err := Compile(spec(`{"title": "x", "listen": {"types": ["chat.message"]},
		"steps": [{"if": "facts.reply_to == \"5\"", "then": "accept"}],
		"when": "false", "check": {"model": "jev", "question": "q"},
		"actions": [{"kind": "notify", "text": "ok"}], "until": {"fires": 1, "at": "2099-01-01"}}`), t0)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	d := Deps{Check: func(context.Context, string, string, string) (float64, error) { asked++; return 0, nil }}
	r := Run(context.Background(), c, Input{Event: Event{"type": "chat.message", "facts": map[string]any{"reply_to": "5"}}, Now: t0}, d)
	if r.Outcome != OutcomeFire || !r.Ends || asked != 0 {
		t.Fatalf("%+v asked %d", r, asked)
	}
	r = Run(context.Background(), c, Input{Event: Event{"type": "chat.message", "facts": map[string]any{"reply_to": "6"}}, Now: t0}, d)
	if r.Outcome != OutcomeSkip || asked != 0 {
		t.Fatalf("%+v asked %d", r, asked)
	}
}

func TestConfirmErrorsAndOrder(t *testing.T) {
	c, err := Compile(spec(`{"title": "x", "listen": {"types": ["chat.message"]}, "check": {"model": "jev", "confirm": "deepseek", "question": "q"},
		"actions": [{"kind": "notify", "text": "{{check.p2}}"}], "until": {"forever": true, "at": "2099-01-01"}}`), t0)
	if err != nil {
		t.Fatal(err)
	}
	ev := Input{Event: Event{"type": "chat.message"}, Content: "текст", Now: t0}
	var order []string
	ok := Deps{Check: func(_ context.Context, m, _, _ string) (float64, error) { order = append(order, m); return 0.9, nil }}
	r := Run(context.Background(), c, ev, ok)
	if r.Outcome != OutcomeFire || len(order) != 2 || order[0] != CheckModels["jev"] || order[1] != CheckModels["deepseek"] ||
		r.P2 == nil || r.Actions[0].Text != "0.9" {
		t.Fatalf("%+v order %v", r, order)
	}
	// Without the «возможно» band a disagreement is a skip; an error of the second model breaks the run.
	no := Deps{Check: func(_ context.Context, m, _, _ string) (float64, error) {
		if m == CheckModels["deepseek"] {
			return 0.1, nil
		}
		return 0.9, nil
	}}
	if r := Run(context.Background(), c, ev, no); r.Outcome != OutcomeSkip || *r.P != 0.9 {
		t.Fatalf("disagree %+v", r)
	}
	bad := Deps{Check: func(_ context.Context, m, _, _ string) (float64, error) {
		if m == CheckModels["deepseek"] {
			return 0, errors.New("429")
		}
		return 0.9, nil
	}}
	if r := Run(context.Background(), c, ev, bad); r.Outcome != OutcomeError || r.Err.Kind != "check" {
		t.Fatalf("confirm error %+v", r)
	}
}

func TestCheckSeesThreadContext(t *testing.T) {
	c, err := Compile(spec(`{"title": "x", "listen": {"types": ["chat.message"]}, "check": {"model": "jev", "question": "Ответ?", "context": 2},
		"actions": [{"kind": "notify", "text": "{{len(recent)}}"}], "until": {"fires": 1, "at": "2099-01-01"}}`), t0)
	if err != nil {
		t.Fatal(err)
	}
	var seen string
	d := Deps{Check: func(_ context.Context, _, _, text string) (float64, error) { seen = text; return 0.9, nil }}
	r := Run(context.Background(), c, Input{Event: Event{"type": "chat.message"}, Content: "беру я", Now: t0,
		Recent: []string{"Ира: кто за пиццей?", "Рома: я схожу", "Олег: а релиз?"}}, d)
	if r.Outcome != OutcomeFire || r.Actions[0].Text != "3" {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(seen, "пиццей") || !strings.Contains(seen, "Рома: я схожу\n- Олег: а релиз?\n\nНовое сообщение: беру я") {
		t.Fatalf("model saw %q", seen)
	}
	if _, err := Compile(spec(`{"title": "x", "listen": {"types": ["chat.message"]}, "check": {"model": "jev", "question": "q", "context": 9},
		"actions": [{"kind": "notify", "text": "x"}], "until": {"fires": 1, "at": "2099-01-01"}}`), t0); err == nil {
		t.Fatal("context 9 compiled")
	}
}
