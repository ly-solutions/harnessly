package limits

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// Pollers ask the usage endpoints on their own schedule. Each one is single-flight: a slow run delays the next instead
// of piling up.
type Pollers struct {
	Cache       *Cache
	CodexbarBin string // absolute path, or empty for no codexbar poller
	CodexHome   string
	Client      *http.Client
	URL         string // the Codex usage endpoint
	// ClaudeDirs are the folders of the machine's Claude sign-in, in order; none: no Claude usage poller.
	ClaudeDirs     []string
	ClaudeURL      string
	AntigravityBin string // path to `agy`, or empty for no Antigravity usage poller
	Clock          func() float64
	RunCLI         RunCodexbar
	RunAntigravity RunCodexbar
	// Warn gets the failures that are only worth a log line.
	Warn func(msg string, err error)

	// The pace of each provider, shared by its timer and a person's refresh (refresh.go).
	claude, codex, antigravity lane
}

func (p *Pollers) clock() float64 {
	if p.Clock != nil {
		return p.Clock()
	}
	return float64(time.Now().UnixMicro()) / 1e6
}

func (p *Pollers) warn(msg string, err error) {
	if p.Warn != nil && err != nil {
		p.Warn(msg, err)
	}
}

func every(ctx context.Context, interval time.Duration, tick func()) {
	for {
		tick()
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// Run polls until ctx ends: codexbar every minute when configured, Codex's usage every two minutes while the machine
// has a ChatGPT login of Codex (re-read every time, Codex refreshes it).
func (p *Pollers) Run(ctx context.Context) {
	var wg sync.WaitGroup
	if p.CodexbarBin != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			every(ctx, CodexbarInterval, func() {
				_, err := PollCodexbarOnce(ctx, p.CodexbarBin, p.RunCLI, p.Cache, p.clock)
				p.warn("failed to write codexbar usage", err)
			})
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		every(ctx, CodexUsageInterval, func() { p.pollCodexUsage(ctx) })
	}()
	if len(p.ClaudeDirs) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.runClaudeUsage(ctx)
		}()
	}
	if p.AntigravityBin != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			every(ctx, AntigravityUsageInterval, func() { p.pollAntigravityUsage(ctx) })
		}()
	}
	wg.Wait()
}

func (p *Pollers) pollAntigravityUsage(ctx context.Context) {
	_, err := p.askAntigravity(ctx)
	p.warn("failed to read antigravity usage", err)
}

func (p *Pollers) pollCodexUsage(ctx context.Context) {
	_, err := p.askCodex(ctx)
	p.warn("failed to write codex usage", err)
}

// runClaudeUsage asks Anthropic every ClaudeUsageInterval while a Claude chat runs (one goroutine: the interval is its
// own clock, the entry's ts moves with every statusline); a refusal leaves the account alone for as long as it asks
// (an expired sign-in until Claude Code renews it), doubling up to an hour while it repeats.
func (p *Pollers) runClaudeUsage(ctx context.Context) {
	every(ctx, ClaudeUsageInterval, func() {
		if !claudeActive(p.Cache.Read()["claude"], p.clock()) {
			return
		}
		_, err := p.askClaude(ctx)
		p.warn("failed to read claude usage", err)
	})
}
