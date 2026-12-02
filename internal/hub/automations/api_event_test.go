package automations

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// An event a person's own system sent by API (POST /events) reaches that person's rules: a rule takes it by
// its source api:<name> and a filter on the facts, as fields; another person's rule of the same source never does.
func TestAPIEventMatchesFacts(t *testing.T) {
	s := newSvc(t, noon())
	ctx := context.Background()
	prod, ok, err := s.addRule(ctx, Rule{OwnerID: "u1", Name: "prod deploys", Trigger: Trigger{Source: "api:ci",
		Filter: map[string]any{"type": "deploy.finished", "facts": map[string]any{"env": "prod"}}}, PromptTemplate: "check {{event}}", Model: "sonnet", Enabled: true})
	if err != nil || !ok {
		t.Fatal(err)
	}
	if _, ok, err := s.addRule(ctx, Rule{OwnerID: "u2", Name: "theirs", Trigger: Trigger{Source: "api:ci"}, PromptTemplate: "x", Model: "sonnet", Enabled: true}); err != nil || !ok {
		t.Fatal(err)
	}
	ev := func(id, env string) eventbus.Event {
		return eventbus.Event{ID: "j" + id, Owner: "u1", Source: "api:ci", Type: "deploy.finished", Ext: id, At: time.Now(),
			URL: "https://ci.example.com/1", Facts: map[string]string{"env": env, "version": "1.2.3"}}
	}
	if n := s.APIEvent(ctx, ev("1", "stage")); n != 0 {
		t.Fatalf("stage took the prod rule: %d", n)
	}
	if n := s.APIEvent(ctx, ev("2", "prod")); n != 1 {
		t.Fatalf("prod: %d", n)
	}
	if n := s.APIEvent(ctx, ev("2", "prod")); n != 0 {
		t.Fatalf("the same event queued twice: %d", n)
	}
	runs, err := s.runs(ctx, "u1", prod.ID, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %v %v", runs, err)
	}
	if got := string(runs[0].EventPayload); !strings.Contains(got, `"version":"1.2.3"`) || !strings.Contains(got, `"source":"api:ci"`) {
		t.Fatalf("payload: %s", got)
	}
	if n := s.APIEvent(ctx, eventbus.Event{Source: "api:ci", Type: "deploy.finished", Facts: map[string]string{"env": "prod"}}); n != 0 {
		t.Fatal("an event without an owner took a rule")
	}
}
