package dotsignal

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestFirstAnswerFallsBackToTheNextModel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		private bool
		down    []string
		want    string
		asked   []string
	}{
		{"Haiku answers", false, nil, ModelHaiku, []string{ModelHaiku}},
		{"Haiku is down", false, []string{ModelHaiku}, ModelLuna, []string{ModelHaiku, ModelLuna}},
		{"Haiku and Luna are down", false, []string{ModelHaiku, ModelLuna}, ModelDeepSeek, []string{ModelHaiku, ModelLuna, ModelDeepSeek}},
		{"a private text never goes to DeepSeek", true, []string{ModelHaiku, ModelLuna}, "", []string{ModelHaiku, ModelLuna}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked []string
			ask := func(_ context.Context, model string, _ bool, _, _ string) (string, Spend, string, error) {
				asked = append(asked, model)
				if slices.Contains(tc.down, model) {
					return "", Spend{CostUSD: 0.001}, "", errors.New("down")
				}
				return `{"p":0.8}`, Spend{CostUSD: 0.001}, "openrouter", nil
			}
			a, err := FirstAnswer(context.Background(), Chain(ModelHaiku, true, tc.private), func(ctx context.Context, c Choice) (Answer, error) {
				return Judge(ctx, ask, c.Model, c.Think, "", "диск полон")
			})
			if !slices.Equal(asked, tc.asked) {
				t.Fatalf("asked %v", asked)
			}
			if tc.want == "" {
				if err == nil {
					t.Fatal("no model answered, but there is no error")
				}
				return
			}
			if err != nil || a.Model != tc.want || a.P != 0.8 || a.CostUSD < 0.001*float64(len(asked))-1e-9 {
				t.Fatalf("%+v %v", a, err)
			}
		})
	}
}

func TestFirstAnswerKeepsTheWholeDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	a, err := FirstAnswer(ctx, Chain(ModelHaiku, true, false), func(ctx context.Context, c Choice) (Answer, error) {
		if c.Model == ModelHaiku {
			<-ctx.Done() // hangs
			return Answer{Model: c.Model}, ctx.Err()
		}
		return Answer{Model: c.Model, P: 0.5}, ctx.Err()
	})
	if err != nil || a.Model != ModelLuna {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestJevNeverStandsIn(t *testing.T) {
	for _, m := range Models() {
		for _, c := range Chain(m, false, false)[1:] {
			if c.Model == ModelJev {
				t.Fatalf("%s falls back to Jev", m)
			}
		}
	}
}
