package watchspec

import (
	"context"
	"strings"
	"testing"
	"time"
)

func recipe(t *testing.T, id string) *Compiled {
	t.Helper()
	r, ok := RecipeByID(id)
	if !ok {
		t.Fatalf("no recipe %s", id)
	}
	return compile(t, r.Spec)
}

func TestEveryRecipeCompiles(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Recipes {
		if seen[r.ID] {
			t.Fatalf("recipe %s twice", r.ID)
		}
		seen[r.ID] = true
		if r.Ask == "" || r.Why == "" {
			t.Errorf("%s: ask and why", r.ID)
		}
		if _, err := Compile(r.Spec, t0); err != nil {
			t.Errorf("%s: %v", r.ID, err)
		}
	}
	for _, id := range []string{"basketball-poll", "question-answered", "meeting-moved", "tracker-status", "posthog-error-spike", "deploy-green", "read-and-silent"} {
		if !seen[id] {
			t.Errorf("recipe %s is missing", id)
		}
	}
}

// Sends on the person's behalf are only drafts: the recipes that act for the person draft, and nothing else sends.
func TestRecipesSendOnlyAfterYes(t *testing.T) {
	r, _ := RecipeByID("basketball-poll")
	if r.Spec.Actions[0].Kind != ActionDraft {
		t.Fatal("the booking must be a draft")
	}
}

func TestRecipeBasketball(t *testing.T) {
	c := recipe(t, "basketball-poll")
	ctx := context.Background()
	poll := func(votes string, closed string) Event {
		return Event{"type": "chat.poll", "source": "telegram-account", "thread": "tg:-1001234567890",
			"facts": map[string]any{"msg": "501", "poll_votes": votes, "poll_closed": closed}}
	}
	r := Run(ctx, c, Input{Event: poll("3,2", "false"), Now: t0}, Deps{})
	if r.Outcome != OutcomeSkip || r.State["poll_msg"] != "501" || r.State["going"] != 3.0 {
		t.Fatalf("3 votes: %+v", r)
	}
	r = Run(ctx, c, Input{Event: poll("4,2", "false"), State: r.State, Now: t0}, Deps{})
	if r.Outcome != OutcomeFire || !r.Ends || r.Actions[0].Kind != ActionDraft || !strings.Contains(r.Actions[0].Text, "4") {
		t.Fatalf("4 votes: %+v", r)
	}
	// Another chat's poll does not count.
	other := poll("9", "false")
	other["thread"] = "tg:-1"
	if r := Run(ctx, c, Input{Event: other, Now: t0}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatal("other chat")
	}
	// The poll closed before 4: the watcher ends without a booking.
	if r := Run(ctx, c, Input{Event: poll("2", "true"), Now: t0}, Deps{}); r.Outcome != OutcomeDone || len(r.Actions) != 0 {
		t.Fatalf("closed: %+v", r)
	}
	// The fallback poll: without a known poll it waits; with one it reads the votes by the tool.
	if r := Run(ctx, c, Input{State: map[string]any{"poll_msg": ""}, Now: t0}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatalf("poll without a message: %+v", r)
	}
	f := &fakeCalls{reply: func(call Call) (any, error) {
		if call.Tool != "poll" || call.Args["id"] != "501" {
			t.Errorf("call %+v", call)
		}
		return map[string]any{"options": []any{map[string]any{"text": "иду", "votes": 4.0}}, "closed": false}, nil
	}}
	r = Run(ctx, c, Input{State: map[string]any{"poll_msg": "501"}, Now: t0}, Deps{Call: f.call})
	if r.Outcome != OutcomeFire || len(f.calls) != 1 {
		t.Fatalf("poll fired: %+v", r)
	}
}

func TestRecipeQuestionAnswered(t *testing.T) {
	c := recipe(t, "question-answered")
	ctx := context.Background()
	msg := func(text string, mine bool, facts map[string]any) Input {
		return Input{Event: Event{"type": "chat.message", "source": "telegram-account", "thread": "tg:-1009876543210",
			"actor": "Рома", "mine": mine, "facts": facts}, Content: text, Now: t0, State: map[string]any{"question_msg": "4512"}}
	}
	var asked []string
	judge := func(jev, deepseek float64) Deps {
		asked = nil
		return Deps{Check: func(_ context.Context, model, q, text string) (float64, error) {
			asked = append(asked, model)
			if !strings.Contains(q, "релиз") {
				t.Errorf("asked %q", q)
			}
			if model == CheckModels["deepseek"] {
				return deepseek, nil
			}
			return jev, nil
		}}
	}
	if r := Run(ctx, c, msg("я беру релиз", true, nil), judge(0.9, 0.9)); r.Outcome != OutcomeSkip || len(asked) != 0 {
		t.Fatal("my own message counted")
	}
	// A reply to the question itself closes at once, without a model.
	r := Run(ctx, c, msg("+", false, map[string]any{"reply_to": "4512"}), judge(0, 0))
	if r.Outcome != OutcomeFire || len(asked) != 0 {
		t.Fatalf("reply: %+v asked %v", r, asked)
	}
	// A reply to another message is judged like any message.
	if r := Run(ctx, c, msg("ахаха мем", false, map[string]any{"reply_to": "4400"}), judge(0.05, 0.05)); r.Outcome != OutcomeSkip || len(asked) != 1 {
		t.Fatalf("chatter: %+v asked %v", r, asked)
	}
	// Both models say yes: fire.
	r = Run(ctx, c, msg("ок, беру релиз в пятницу", false, nil), judge(0.97, 0.96))
	if r.Outcome != OutcomeFire || !strings.Contains(r.Actions[0].Text, "Рома") || r.Actions[1].Kind != ActionCase || len(asked) != 2 {
		t.Fatalf("answer: %+v asked %v", r, asked)
	}
	// The confirming model says no: not closed, a «возможно» noted on the case once.
	r = Run(ctx, c, msg("ну может я, посмотрим", false, nil), judge(0.97, 0.35))
	if r.Outcome != OutcomeMaybe || r.Ends || len(r.Actions) != 1 || r.Actions[0].Kind != ActionCase || r.State[MaybeNoted] != true {
		t.Fatalf("maybe: %+v", r)
	}
	again := msg("ну может я", false, nil)
	again.State = r.State
	if r2 := Run(ctx, c, again, judge(0.4, 0)); r2.Outcome != OutcomeMaybe || len(r2.Actions) != 0 {
		t.Fatalf("maybe noted twice: %+v", r2)
	}
	// Below the maybe band: a plain skip, the second model is not asked.
	if r := Run(ctx, c, msg("кто-нибудь видел мой зарядник?", false, nil), judge(0.1, 0.9)); r.Outcome != OutcomeSkip || len(asked) != 1 {
		t.Fatalf("no: %+v asked %v", r, asked)
	}
}

func TestRecipeMeetingMoved(t *testing.T) {
	c := recipe(t, "meeting-moved")
	ctx := context.Background()
	asked := 0
	d := Deps{Check: func(context.Context, string, string, string) (float64, error) { asked++; return 0.9, nil }}
	edit := Input{Event: Event{"type": "chat.edited", "source": "telegram-account", "thread": "tg:123456789",
		"facts": map[string]any{"edit": "text"}}, Content: "Давай перенесём на 16:30\n\n[было]\nВстречаемся в 15:00", Now: t0}
	r := Run(ctx, c, edit, d)
	if r.Outcome != OutcomeFire || r.Ends {
		t.Fatalf("edit: %+v", r)
	}
	typo := edit
	typo.Content = "Привет!\n\n[было]\nПривт!"
	if r := Run(ctx, c, typo, d); r.Outcome != OutcomeSkip || asked != 1 {
		t.Fatalf("typo asked=%d %+v", asked, r)
	}
}

func TestRecipeTrackerStatus(t *testing.T) {
	c := recipe(t, "tracker-status")
	ctx := context.Background()
	e := func(state string) Event {
		return Event{"type": "issue.updated", "source": "mcp:youtrack", "ext": "HRN-2041", "facts": map[string]any{"state": state}}
	}
	if r := Run(ctx, c, Input{Event: e("In Progress"), Now: t0}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatal("in progress")
	}
	if r := Run(ctx, c, Input{Event: e("Done"), Now: t0}, Deps{}); r.Outcome != OutcomeFire {
		t.Fatal("done")
	}
	other := e("Done")
	other["ext"] = "HRN-1"
	if r := Run(ctx, c, Input{Event: other, Now: t0}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatal("other task")
	}
	f := &fakeCalls{reply: func(Call) (any, error) { return map[string]any{"state": "Done"}, nil }}
	if r := Run(ctx, c, Input{Now: t0}, Deps{Call: f.call}); r.Outcome != OutcomeFire || f.calls[0].Args["issueId"] != "HRN-2041" {
		t.Fatalf("poll: %+v", r)
	}
}

func TestRecipePostHogSpike(t *testing.T) {
	c := recipe(t, "posthog-error-spike")
	ctx := context.Background()
	n := 10.0
	f := &fakeCalls{reply: func(Call) (any, error) { return map[string]any{"results": []any{[]any{n}}}, nil }}
	st := map[string]any{}
	now := t0
	fires, last := 0, ""
	step := func() Result {
		r := Run(ctx, c, Input{State: st, Fires: fires, LastDedupe: last, Now: now}, Deps{Call: f.call})
		st = r.State
		if r.Outcome == OutcomeFire {
			fires++
			last = r.Dedupe
		}
		now = now.Add(15 * time.Minute)
		return r
	}
	for range 4 {
		if r := step(); r.Outcome != OutcomeSkip {
			t.Fatalf("calm: %+v", r)
		}
	}
	n = 60
	r := step()
	if r.Outcome != OutcomeFire || r.Actions[0].Kind != ActionAgent || r.Actions[0].To != "chat" || r.Ends {
		t.Fatalf("spike: %+v", r)
	}
	// Within the same hour the spike does not fire again.
	if r := step(); r.Outcome == OutcomeFire && r.Dedupe == last {
		t.Fatalf("fired twice in the hour: %+v", r)
	}
}

func TestRecipeDeployGreen(t *testing.T) {
	c := recipe(t, "deploy-green")
	ctx := context.Background()
	e := func(ref, status string) Event {
		return Event{"type": "ci.pipeline", "source": "gitlab", "url": "https://git/p/1",
			"facts": map[string]any{"ref": ref, "project": "harnessly/harnessly", "status": status}}
	}
	if r := Run(ctx, c, Input{Event: e("main", "running"), Now: t0}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatal("running")
	}
	if r := Run(ctx, c, Input{Event: e("feature", "success"), Now: t0}, Deps{}); r.Outcome != OutcomeSkip {
		t.Fatal("other branch")
	}
	if r := Run(ctx, c, Input{Event: e("main", "success"), Now: t0}, Deps{}); r.Outcome != OutcomeFire || !strings.Contains(r.Actions[0].Text, "https://git/p/1") {
		t.Fatalf("green: %+v", r)
	}
}

func TestRecipeReadAndSilent(t *testing.T) {
	c := recipe(t, "read-and-silent")
	ctx := context.Background()
	read := Event{"type": "chat.read", "source": "telegram-account", "thread": "tg:555000111", "facts": map[string]any{"max_id": "10"}}
	r := Run(ctx, c, Input{Event: read, Now: t0}, Deps{})
	if r.Outcome != OutcomeSkip || r.State["read_at"] == nil {
		t.Fatalf("read: %+v", r)
	}
	if r := Run(ctx, c, Input{State: r.State, Now: t0.Add(4*time.Hour + time.Minute)}, Deps{}); r.Outcome != OutcomeFire || r.Actions[0].Kind != ActionRemind {
		t.Fatalf("silent: %+v", r)
	}
}
