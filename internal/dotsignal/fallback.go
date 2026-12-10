package dotsignal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Choice is a model and whether it reasons.
type Choice struct {
	Model string
	Think bool
}

// Chain is the order of the models to ask: the picked one, then those that take over when it does not answer
// (Claude is not always there). Haiku and Luna stand in for each other everywhere; DeepSeek comes last and
// only for texts that are not private (a chat's message or a mail). Jev never stands in.
func Chain(model string, think, private bool) []Choice {
	out := []Choice{{model, think}}
	for _, c := range []Choice{{ModelHaiku, true}, {ModelLuna, false}, {ModelDeepSeek, false}} {
		if c.Model != model && !(private && c.Model == ModelDeepSeek) {
			out = append(out, c)
		}
	}
	return out
}

// FirstAnswer asks the models of a chain in turn until one answers. The whole keeps ctx's deadline: each model gets an
// equal share of the time left, so a hung one leaves time for the next. The answer names the model that gave it; its
// time and spend include the failed tries.
func FirstAnswer(ctx context.Context, chain []Choice, ask func(ctx context.Context, c Choice) (Answer, error)) (Answer, error) {
	start := time.Now()
	var spent Spend
	var last Answer
	var errs []error
	for i, c := range chain {
		actx, cancel := shareOfTime(ctx, len(chain)-i)
		a, err := ask(actx, c)
		cancel()
		a.CostUSD, a.TokensIn, a.TokensOut = a.CostUSD+spent.CostUSD, a.TokensIn+spent.In, a.TokensOut+spent.Out
		a.Ms = time.Since(start).Milliseconds()
		if err == nil {
			return a, nil
		}
		spent = Spend{CostUSD: a.CostUSD, In: a.TokensIn, Out: a.TokensOut}
		last = a
		errs = append(errs, fmt.Errorf("%s: %w", c.Model, err))
		if ctx.Err() != nil {
			break
		}
	}
	return last, errors.Join(errs...)
}

// shareOfTime is ctx with 1/n of the time it has left; without a deadline it is ctx itself.
func shareOfTime(ctx context.Context, n int) (context.Context, context.CancelFunc) {
	if d, ok := ctx.Deadline(); ok && n > 1 {
		return context.WithTimeout(ctx, time.Until(d)/time.Duration(n))
	}
	return context.WithCancel(ctx)
}

// ModelOr is the model asked for, or the filter's default.
func ModelOr(model string) string {
	if model == "" {
		return DefaultModel
	}
	return model
}

// Private says whether an event's text stays with Haiku and Luna: everything but alerts, trackers and webhooks.
func Private(eventType string) bool {
	kind, _, _ := strings.Cut(eventType, ".")
	switch kind {
	case "alert", "issue", "webhook":
		return false
	}
	return true
}
