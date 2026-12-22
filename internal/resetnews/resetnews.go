// Package resetnews reads the news of Codex resets: OpenAI sometimes gives everybody their limits back outside the
// schedule and says so in a post, with no feed or API of its own. Independent sites collect those posts and answer
// without a key; this package asks one of them, and the next one when it does not answer.
//
// It asks only when somebody looks, one request for everybody, and keeps the answer for half an hour. The request says
// nothing about the person, the machine or its accounts. The answer is news and only news: nothing here touches the
// limits the machine reads from the provider.
package resetnews

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultURLs are the sources in the order they are asked. Both answer without a key and ask for a link back:
// codex-resets.com (https://codex-resets.com/api) and GPT Resets (CC BY 4.0, https://gpt-resets.com/api).
const DefaultURLs = "https://codex-resets.com/api/v1/status,https://gpt-resets.com/api/v1/status"

const (
	// Fresh is how long an answer is given without asking again.
	Fresh = 30 * time.Minute
	// Timeout bounds one request.
	Timeout = 8 * time.Second

	failedMin = 10 * time.Minute
	failedMax = 2 * time.Hour
	// lookWait is how long a page waits for a newer answer than the one in hand.
	lookWait = 3 * time.Second
	bodyMax  = 64 << 10
	urlsMax  = 4
)

// The kinds of a reset.
const (
	KindFull    = "full"
	KindPartial = "partial"
	// KindBanked is a reset put on the account: the person uses it when they want.
	KindBanked = "banked"
)

// Notice is one reset or its announcement. Times are epoch ms.
type Notice struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// At is when it was announced, or happened when nobody announced it.
	At int64 `json:"at"`
	// For is when an announced reset should come, as the source read the post; 0 when no time was named.
	For int64 `json:"for,omitempty"`
	// Text is the post's words: somebody else's, plain text only.
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
	// Observed: seen in the accounts, and OpenAI announced nothing.
	Observed bool `json:"observed,omitempty"`
}

// Forecast is the source's guess that a reset is near. It is not an announcement.
type Forecast struct {
	At      int64  `json:"at"`
	Until   int64  `json:"until,omitempty"`
	Percent int    `json:"percent,omitempty"`
	Text    string `json:"text,omitempty"`
	URL     string `json:"url,omitempty"`
}

// Source is who told the news.
type Source struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// News is what a page is told.
type News struct {
	// On is false when the installation asks nobody.
	On        bool      `json:"on"`
	Announced *Notice   `json:"announced,omitempty"`
	Last      *Notice   `json:"last,omitempty"`
	Forecast  *Forecast `json:"forecast,omitempty"`
	Source    *Source   `json:"source,omitempty"`
	// CheckedAt is when a source last answered, epoch ms; 0 when none has yet.
	CheckedAt int64 `json:"checkedAt,omitempty"`
	// Failed: no source answered the last time, so the news may be old.
	Failed bool `json:"failed,omitempty"`
}

// ParseURLs reads the setting: addresses separated by commas in the order they are asked; "" is the default, and
// `off` (0, false, no) is none.
func ParseURLs(value string) ([]string, error) {
	value = strings.TrimSpace(value)
	switch strings.ToLower(value) {
	case "":
		value = DefaultURLs
	case "off", "0", "false", "no":
		return nil, nil
	}
	var out []string
	for _, raw := range strings.Split(value, ",") {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, errors.New("must be off or http(s) addresses separated by commas")
		}
		out = append(out, raw)
	}
	if len(out) > urlsMax {
		return nil, fmt.Errorf("at most %d addresses", urlsMax)
	}
	return out, nil
}

// Checker asks the sources and keeps the answer. The zero Checker asks nobody.
type Checker struct {
	URLs []string
	// Client makes the request; nil means one that honours the proxy environment.
	Client *http.Client
	Now    func() time.Time
	// Log gets one line per source that did not answer; may be nil.
	Log func(msg string, err error)

	mu   sync.Mutex
	news News
	// next is when somebody's look asks again; pause is the last wait after a failure.
	next  time.Time
	pause time.Duration
	// rest is until when a source that asked to be left alone, or did not answer, is passed over.
	rest map[string]time.Time
	// asking is closed when the request under way ends; nil when there is none.
	asking chan struct{}
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// News is the news now. A look that finds the answer old asks for a new one and waits a little for it; one that finds
// none waits until a source answers or all fail.
func (c *Checker) News(ctx context.Context) News {
	if c == nil || len(c.URLs) == 0 {
		return News{}
	}
	c.mu.Lock()
	if c.asking == nil && !c.now().Before(c.next) {
		c.asking = make(chan struct{})
		// The answer is everybody's: it does not end with the request of the one who looked first.
		go c.refresh(c.asking)
	}
	asking, have := c.asking, c.news.CheckedAt != 0
	c.mu.Unlock()
	if asking != nil {
		wait := time.Duration(len(c.URLs)) * Timeout
		if have {
			wait = lookWait
		}
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-asking:
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.news
	n.On = true
	return n
}

func (c *Checker) refresh(done chan struct{}) {
	news, err := c.ask()
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if err == nil {
		news.CheckedAt = now.UnixMilli()
		c.news, c.pause, c.next = news, 0, now.Add(Fresh)
	} else {
		c.pause = min(max(failedMin, c.pause*2), failedMax)
		c.news.Failed, c.next = true, now.Add(c.pause)
	}
	c.asking = nil
	close(done)
}

// ask asks the sources in order until one answers. A source is passed over while it wants to be left alone, unless
// none is left.
func (c *Checker) ask() (News, error) {
	err := errors.New("every source wants to be left alone")
	for _, address := range c.URLs {
		c.mu.Lock()
		resting := c.now().Before(c.rest[address])
		c.mu.Unlock()
		if resting {
			continue
		}
		news, wait, failed := c.fetch(address)
		if failed == nil {
			return news, nil
		}
		err = failed
		c.mu.Lock()
		if c.rest == nil {
			c.rest = map[string]time.Time{}
		}
		c.rest[address] = c.now().Add(wait)
		c.mu.Unlock()
		if c.Log != nil {
			c.Log("codex reset news: a source did not answer", failed)
		}
	}
	return News{}, err
}

// fetch asks one source; on a failure, how long to leave it alone.
func (c *Checker) fetch(address string) (News, time.Duration, error) {
	from, err := url.Parse(address)
	if err != nil {
		return News{}, failedMax, errors.New("bad address")
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return News{}, failedMax, errors.New("bad address")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "harnessly")
	client := http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true}}
	if c.Client != nil {
		client = *c.Client
	}
	// Another address is another source: the setting names them, an answer does not.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return News{}, failedMin, fmt.Errorf("%s: no connection", from.Hostname())
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return News{}, leaveAlone(res, c.now()), fmt.Errorf("%s: status %d", from.Hostname(), res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, bodyMax+1))
	if err != nil || len(body) > bodyMax {
		return News{}, failedMin, fmt.Errorf("%s: the answer could not be read", from.Hostname())
	}
	news, err := parse(body, from, c.now())
	if err != nil {
		return News{}, failedMin, fmt.Errorf("%s: %w", from.Hostname(), err)
	}
	return news, 0, nil
}

// leaveAlone is how long a source that refused is not asked: what its Retry-After says, within a day.
func leaveAlone(res *http.Response, now time.Time) time.Duration {
	wait := failedMin
	if after := strings.TrimSpace(res.Header.Get("Retry-After")); after != "" {
		if sec, err := strconv.Atoi(after); err == nil && sec > 0 {
			wait = time.Duration(min(sec, 86400)) * time.Second
		} else if at, err := http.ParseTime(after); err == nil {
			wait = at.Sub(now)
		}
	}
	return min(max(wait, failedMin), 24*time.Hour)
}
