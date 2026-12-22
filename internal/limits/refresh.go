package limits

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Asking again by hand, and after a sign-in. A person may press «refresh» as often as they like: the provider is asked
// no oftener than half of its timer's interval, and not at all while it wants to be left alone (a 429, a refused
// sign-in). A new sign-in is asked at once, and nothing of the last account stays.

// What became of one request for an account's limits.
const (
	AskedRead    = "read"    // the provider answered just now
	AskedWait    = "wait"    // it was asked lately or wants to be left alone; NextAt says until when
	AskedFailed  = "failed"  // it was asked and gave no limits
	AskedExpired = "expired" // the token of the sign-in ran out: its CLI renews it when it next runs
	AskedNone    = "none"    // there is nothing to ask: no sign-in, or a provider that tells no limits
)

// Asked is the answer to a refresh of one account.
type Asked struct {
	// Key is the account: a provider of rate-limits.json, or a key of provider-limits.json.
	Key   string `json:"key"`
	State string `json:"state"`
	// NextAt is when a refresh asks the provider again, epoch ms; 0 when it is not known.
	NextAt int64 `json:"nextAt,omitempty"`
}

func asked(key, state string, next float64) Asked {
	return Asked{Key: key, State: state, NextAt: int64(next * 1000)}
}

// leaveAlone is how long a provider that answered 429 is not asked: as long as it says, and no less than the pause after
// any failure. 0 for another status.
func leaveAlone(res *http.Response) time.Duration {
	if res.StatusCode != http.StatusTooManyRequests {
		return 0
	}
	return max(retryAfter(res.Header.Get("Retry-After")), ProfileFailedInterval)
}

// lane is the pace of one provider: one request at a time, and none before `until`.
type lane struct {
	mu sync.Mutex
	// at is when the provider was last asked, until is when it may be asked after a refusal (epoch seconds; 0: never,
	// at once).
	at, until float64
	// wait is the last pause after a refusal; it doubles while refusals repeat.
	wait time.Duration
	// refused is the token the provider did not take: another one need not wait for its pause.
	refused string
}

// refuse leaves the provider alone for the pause it asks; while refusals repeat the pause doubles up to an hour.
func (l *lane) refuse(now float64, pause time.Duration) {
	l.wait = max(pause, min(l.wait*2, claudeMaxBackoff))
	l.until = now + l.wait.Seconds()
}

func (l *lane) clear() { l.until, l.wait, l.refused = 0, 0, "" }

// next is when the provider may be asked again.
func (l *lane) next(interval time.Duration) float64 {
	if l.at == 0 {
		return l.until
	}
	return max(l.at+(interval/2).Seconds(), l.until)
}

// polledAt is when another writer of the file last asked the same request, 0 when none did.
func (p *Pollers) polledAt(provider, source string) float64 {
	if cached := p.Cache.Read()[provider]; cached != nil && cached["source"] == source {
		return orZero(cached["ts"])
	}
	return 0
}

func (p *Pollers) askClaude(ctx context.Context) (Asked, error) {
	l := &p.claude
	l.mu.Lock()
	defer l.mu.Unlock()
	now := p.clock()
	login := ReadClaudeLogin(p.ClaudeDirs...)
	if login == nil {
		return asked("claude", AskedNone, 0), nil
	}
	if l.refused != "" && l.refused != login.AccessToken {
		l.clear()
	}
	if login.ExpiresAt > 0 && login.ExpiresAt/1000 <= now {
		return asked("claude", AskedExpired, 0), nil
	}
	if next := l.next(ClaudeUsageInterval); next > now {
		return asked("claude", AskedWait, next), nil
	}
	url := p.ClaudeURL
	if url == "" {
		url = ClaudeUsageURL
	}
	l.at = now
	data, err := FetchClaudeUsage(ctx, *login, p.Client, url, now)
	if err != nil {
		var refused *errClaudeUsage
		if errors.As(err, &refused) && refused.wait > 0 {
			l.refuse(now, refused.wait)
			if refused.status != http.StatusTooManyRequests {
				l.refused = login.AccessToken
			}
		}
		return asked("claude", AskedFailed, l.next(ClaudeUsageInterval)), err
	}
	l.clear()
	_, err = p.Cache.Write("claude", data)
	return asked("claude", AskedRead, l.next(ClaudeUsageInterval)), err
}

func (p *Pollers) askCodex(ctx context.Context) (Asked, error) {
	l := &p.codex
	l.mu.Lock()
	defer l.mu.Unlock()
	login := ReadCodexLogin(p.CodexHome)
	if login == nil {
		return asked("codex", AskedNone, 0), nil
	}
	// A value this endpoint gave less than half an interval ago (from another writer of the file) is fresh enough.
	l.at = max(l.at, p.polledAt("codex", SourceCodexUsage))
	now := p.clock()
	if next := l.next(CodexUsageInterval); next > now {
		return asked("codex", AskedWait, next), nil
	}
	url := p.URL
	if url == "" {
		url = CodexUsageURL
	}
	l.at = now
	data, err := PollCodexUsageOnce(ctx, *login, p.Client, url, p.Cache, p.clock)
	if failure, failed := object(data["codexbarError"]); failed {
		l.until = orZero(failure["until"])
		return asked("codex", AskedFailed, l.next(CodexUsageInterval)), err
	}
	l.clear()
	return asked("codex", AskedRead, l.next(CodexUsageInterval)), err
}

func (p *Pollers) askAntigravity(ctx context.Context) (Asked, error) {
	l := &p.antigravity
	l.mu.Lock()
	defer l.mu.Unlock()
	if p.AntigravityBin == "" {
		return asked("antigravity", AskedNone, 0), nil
	}
	l.at = max(l.at, p.polledAt("antigravity", SourceAntigravityUsage))
	now := p.clock()
	if next := l.next(AntigravityUsageInterval); next > now {
		return asked("antigravity", AskedWait, next), nil
	}
	l.at = now
	if _, err := PollAntigravityUsageOnce(ctx, p.AntigravityBin, p.RunAntigravity, p.Cache, p.clock); err != nil {
		return asked("antigravity", AskedFailed, l.next(AntigravityUsageInterval)), err
	}
	return asked("antigravity", AskedRead, l.next(AntigravityUsageInterval)), nil
}

// Refresh asks the provider of an agent's own sign-in for a person who wants it now, when its pace allows.
func (p *Pollers) Refresh(ctx context.Context, provider string) Asked {
	var a Asked
	var err error
	switch provider {
	case "claude":
		a, err = p.askClaude(ctx)
	case "codex":
		a, err = p.askCodex(ctx)
	case "antigravity":
		a, err = p.askAntigravity(ctx)
	default:
		return asked(provider, AskedNone, 0)
	}
	p.warn("failed to read "+provider+" usage", err)
	return a
}

// AccountChanged is a sign-in or a sign-out of an agent's own account: what the last account had left goes, and the new
// one is asked at once.
func (p *Pollers) AccountChanged(ctx context.Context, provider string) {
	l := map[string]*lane{"claude": &p.claude, "codex": &p.codex, "antigravity": &p.antigravity}[provider]
	if l == nil {
		return
	}
	l.mu.Lock()
	p.warn("failed to forget "+provider+" usage", p.Cache.Forget(provider, p.clock()))
	l.at = 0
	l.clear()
	l.mu.Unlock()
	p.Refresh(ctx, provider)
}

// find is the account of a key with its vendor; false when the machine has no such account or cannot ask for it.
func (p *Profiles) find(key string) (Account, Vendor, bool) {
	if p.Accounts == nil {
		return Account{}, Vendor{}, false
	}
	for _, a := range p.Accounts() {
		if a.Key() == key {
			v, ok := VendorOf(a.Profile)
			return a, v, ok
		}
	}
	return Account{}, Vendor{}, false
}

// RefreshAccount asks for one account for a person who wants it now, when its pace allows.
func (p *Profiles) RefreshAccount(ctx context.Context, key string) Asked {
	a, v, ok := p.find(strings.TrimSpace(key))
	if !ok {
		return asked(key, AskedNone, 0)
	}
	return p.refreshAccount(ctx, a, v, byHand)
}

// AccountChanged is a sign-in or a sign-out behind a key: what the last one had left goes, and the new one is asked at
// once.
func (p *Profiles) AccountChanged(ctx context.Context, key string) {
	p.asking.Lock()
	err := p.Cache.Forget(key, p.clock())
	p.asking.Unlock()
	if err != nil && p.Warn != nil {
		p.Warn("failed to forget provider limits", err)
	}
	if a, v, ok := p.find(key); ok {
		p.refreshAccount(ctx, a, v, byHand)
	}
}
