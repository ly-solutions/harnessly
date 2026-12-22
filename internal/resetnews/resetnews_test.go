package resetnews

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

// The two shapes in use, trimmed: a full reset three days ago and nothing ahead.
const (
	first = `{"data":{"latest_reset":{"id":"1","reset_type":"regular","announced_at":"2026-12-19T22:21:11.000Z","text":"Back to 100%. https://t.co/abc","source":{"type":"x_post","author":"acme","url":"https://x.com/acme/status/2134413765903069224"}},
 "scheduled_reset":null,"active_watch":null,"stats":{"total":78}},"meta":{"api_version":"v1","generated_at":"2026-12-21T11:59:00.000Z"}}`
	second = `{"meta":{"generated_at":"2026-12-21T11:59:00.000Z"},"data":{"latest_reset":{"id":"unannounced-codex-20261219T220000Z","reset_type":"full","announced_at":"2026-12-19T22:00:00.000Z","confirmed_at":"2026-12-19T22:21:11.000Z","text":"Back to 100%.","source":{"type":"x_post","url":"https://x.com/acme/status/2134413765903069224"}},
 "unannounced_reset":null,"active_watch":null,"scheduled_reset":null,"forecast":{"claim":0.77},"checked_at":"2026-12-21T11:58:00.000Z"}}`
)

func source(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func read(t *testing.T, body string) News {
	t.Helper()
	n, err := parse([]byte(body), source(t, "https://news.example.org/api/v1/status"), now)
	if err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return n
}

// with is the first shape with one of its parts replaced.
func with(part, value string) string {
	return strings.Replace(first, `"`+part+`":null`, `"`+part+`":`+value, 1)
}

func TestBothSourcesTellTheSameReset(t *testing.T) {
	a := read(t, first)
	b, err := parse([]byte(second), source(t, "https://gpt-resets.com/api/v1/status"), now)
	if err != nil {
		t.Fatal(err)
	}
	if a.Last == nil || b.Last == nil || a.Last.ID != "2134413765903069224" || a.Last.ID != b.Last.ID || a.Last.Kind != KindFull || b.Last.Kind != KindFull {
		t.Fatalf("one event, two names: %+v %+v", a.Last, b.Last)
	}
	if a.Last.Text != "Back to 100%." || a.Last.URL != "https://x.com/acme/status/2134413765903069224" || a.Announced != nil || a.Forecast != nil {
		t.Fatalf("news: %+v", a)
	}
	if a.Source.Name != "news.example.org" || a.Source.URL != "https://news.example.org/" || b.Source.Name != "GPT Resets" {
		t.Fatalf("sources: %+v %+v", a.Source, b.Source)
	}
}

func TestAnAnnouncement(t *testing.T) {
	const ahead = `{"id":"2","status":"scheduled","reset_type":"%k","announced_at":"2026-12-21T06:13:50.000Z","scheduled_for":%f,"text":"Tomorrow","source":{"type":"x_post","url":"https://x.com/acme/status/2134999999999999999"}}`
	made := func(kind, due string) string {
		return with("scheduled_reset", strings.NewReplacer("%k", kind, "%f", due).Replace(ahead))
	}
	n := read(t, made("regular", `"2026-12-22T00:00:00.000Z"`))
	if n.Announced == nil || n.Announced.For != time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC).UnixMilli() || n.Last == nil {
		t.Fatalf("announced: %+v", n)
	}
	if n := read(t, made("banked", "null")); n.Announced == nil || n.Announced.For != 0 || n.Announced.Kind != KindBanked {
		t.Fatalf("no time named: %+v", n.Announced)
	}
	// Its time passed: still announced (the page says it is not confirmed), and a week later it is nothing.
	if n := read(t, made("regular", `"2026-12-21T08:00:00.000Z"`)); n.Announced == nil {
		t.Fatal("dropped as soon as its time passed")
	}
	if n := read(t, made("regular", `"2026-12-13T08:00:00.000Z"`)); n.Announced != nil {
		t.Fatalf("a week late: %+v", n.Announced)
	}
	// The other source's fields.
	n = read(t, with("scheduled_reset", `{"scheduled_for":"2026-12-22T00:00:00.000Z","reset_type":"full","status":"pending","observed_at":"2026-12-21T06:13:50.000Z","tweet_url":"https://x.com/acme/status/2134999999999999999","text":"Tomorrow"}`))
	if n.Announced == nil || n.Announced.ID != "2134999999999999999" || n.Announced.At == 0 {
		t.Fatalf("the other shape: %+v", n.Announced)
	}
	// It has happened: the reset came after the announcement, about its time.
	n = read(t, with("scheduled_reset", `{"reset_type":"regular","announced_at":"2026-12-19T06:00:00.000Z","scheduled_for":"2026-12-20T00:00:00.000Z","source":{"url":"https://x.com/acme/status/2134162240869916889"}}`))
	if n.Announced != nil {
		t.Fatalf("a reset that landed is still announced: %+v", n.Announced)
	}
}

func TestAForecastIsNotAnAnnouncement(t *testing.T) {
	const watch = `{"level":"strong","reset_chance_percent":72.4,"observed_at":"2026-12-21T10:00:00Z","expires_at":"%s","text":"Soon?","source":{"type":"x_post","url":"https://x.com/acme/status/2135000000000000000"}}`
	n := read(t, with("active_watch", strings.Replace(watch, "%s", "2026-12-23T00:00:00Z", 1)))
	if n.Announced != nil || n.Forecast == nil || n.Forecast.Percent != 72 || n.Forecast.Until == 0 {
		t.Fatalf("forecast: %+v", n)
	}
	if n := read(t, with("active_watch", strings.Replace(watch, "%s", "2026-12-21T11:00:00Z", 1))); n.Forecast != nil {
		t.Fatalf("an expired one: %+v", n.Forecast)
	}
}

func TestAResetNobodyAnnounced(t *testing.T) {
	n := read(t, strings.Replace(second, `"unannounced_reset":null`, `"unannounced_reset":{"reset_type":"full","observed_at":"2026-12-21T03:00:00Z","text":""}`, 1))
	if n.Last == nil || !n.Last.Observed || n.Last.ID != "2026-12-21T03" {
		t.Fatalf("%+v", n.Last)
	}
}

func TestTheTextOfOthersIsBounded(t *testing.T) {
	raw, _ := json.Marshal("a\u202eb\u0000\n<b>c</b> https://evil.example/x " + strings.Repeat("я", 400))
	n := read(t, strings.Replace(first, `"Back to 100%. https://t.co/abc"`, string(raw), 1))
	if !strings.HasPrefix(n.Last.Text, "ab <b>c</b> яя") || len([]rune(n.Last.Text)) != textMax || !strings.HasSuffix(n.Last.Text, "…") {
		t.Fatalf("text: %q", n.Last.Text)
	}
	from := source(t, "https://news.example.org/api")
	for raw, want := range map[string]bool{
		"https://x.com/acme/status/1":          true,
		"https://help.openai.com/en/articles/": true,
		"https://news.example.org/resets/1":    true,
		"http://x.com/acme/status/1":           false,
		"https://x.com.example.net/":           false,
		"https://user@x.com/":                  false,
		"javascript:alert(1)":                  false,
		"https://notopenai.com/":               false,
	} {
		if got := link(raw, from) != ""; got != want {
			t.Errorf("link %q: %v", raw, got)
		}
	}
}

func TestAnUnknownAnswerIsAFailure(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":            `<html>`,
		"no data":             `{}`,
		"no such fields":      `{"data":{"latest_reset":null}}`,
		"another type":        with("scheduled_reset", `"soon"`),
		"a time from nowhere": strings.Replace(first, "2026-12-19T22", "2036-12-19T22", 1),
		"a source asleep":     strings.Replace(first, "2026-12-21T11:59", "2026-12-19T11:59", 1),
	} {
		if n, err := parse([]byte(body), source(t, "https://news.example.org/"), now); err == nil {
			t.Errorf("%s was read as %+v", name, n)
		}
	}
}

func TestParseURLs(t *testing.T) {
	if got, err := ParseURLs(""); err != nil || len(got) != 2 {
		t.Fatalf("default: %v %v", got, err)
	}
	for _, off := range []string{"off", "0", "False", " no "} {
		if got, err := ParseURLs(off); err != nil || got != nil {
			t.Fatalf("%q: %v %v", off, got, err)
		}
	}
	if got, err := ParseURLs("https://a.example.org/x, http://127.0.0.1:1/y"); err != nil || len(got) != 2 || got[1] != "http://127.0.0.1:1/y" {
		t.Fatalf("two: %v %v", got, err)
	}
	for _, bad := range []string{"codex-resets.com", "file:///etc/passwd", "https://", "https://a/,https://b/,https://c/,https://d/,https://e/"} {
		if got, err := ParseURLs(bad); err == nil {
			t.Fatalf("%q: %v", bad, got)
		}
	}
}

// site is a source a test steers.
type site struct {
	status atomic.Int32
	retry  string
	asked  atomic.Int32
	seen   http.Header
	hold   chan struct{}
	*httptest.Server
}

func newSite(t *testing.T, body func() string) *site {
	t.Helper()
	s := &site{}
	s.status.Store(http.StatusOK)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.hold != nil {
			<-s.hold
		}
		s.seen = r.Header.Clone()
		s.asked.Add(1)
		if s.retry != "" {
			w.Header().Set("Retry-After", s.retry)
		}
		w.WriteHeader(int(s.status.Load()))
		_, _ = w.Write([]byte(body()))
	}))
	t.Cleanup(s.Close)
	return s
}

func TestOneRequestForEverybody(t *testing.T) {
	a := newSite(t, func() string { return first })
	a.hold = make(chan struct{})
	at := now
	c := &Checker{URLs: []string{a.URL}, Now: func() time.Time { return at }}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if n := c.News(context.Background()); !n.On || n.Last == nil || n.CheckedAt != now.UnixMilli() || n.Failed {
				t.Errorf("news: %+v", n)
			}
		}()
	}
	close(a.hold)
	wg.Wait()
	at = now.Add(Fresh - time.Second)
	c.News(context.Background())
	if a.asked.Load() != 1 {
		t.Fatalf("asked %d times", a.asked.Load())
	}
	at = now.Add(Fresh)
	if c.News(context.Background()); a.asked.Load() != 2 {
		t.Fatalf("asked %d times after the answer got old", a.asked.Load())
	}
	// Nothing in the request but what it asks for.
	for name := range a.seen {
		switch name {
		case "Accept", "User-Agent", "Accept-Encoding", "Connection":
		default:
			t.Errorf("the request says %s: %q", name, a.seen.Get(name))
		}
	}
	if a.seen.Get("User-Agent") != "harnessly" {
		t.Errorf("user agent %q", a.seen.Get("User-Agent"))
	}
}

func TestTheNextSourceWhenOneIsDown(t *testing.T) {
	a := newSite(t, func() string { return first })
	b := newSite(t, func() string { return second })
	at := now
	c := &Checker{URLs: []string{a.URL, b.URL}, Now: func() time.Time { return at }}
	a.status.Store(http.StatusTooManyRequests)
	a.retry = "7200"
	if n := c.News(context.Background()); n.Failed || n.Last == nil || n.Source.URL != b.URL+"/" {
		t.Fatalf("news: %+v", n)
	}
	// Left alone for as long as it asked, then it is the first again.
	a.status.Store(http.StatusOK)
	at = now.Add(Fresh)
	c.News(context.Background())
	if a.asked.Load() != 1 || b.asked.Load() != 2 {
		t.Fatalf("asked %d and %d", a.asked.Load(), b.asked.Load())
	}
	at = now.Add(2*time.Hour + time.Second)
	if n := c.News(context.Background()); a.asked.Load() != 2 || n.Source.URL != a.URL+"/" {
		t.Fatalf("not back to the first: %d %+v", a.asked.Load(), n.Source)
	}
	// Both down: the last news stays with its time, and they are asked less and less.
	read := c.News(context.Background()).CheckedAt
	a.status.Store(http.StatusBadGateway)
	b.status.Store(http.StatusBadGateway)
	at = at.Add(Fresh)
	if n := c.News(context.Background()); !n.Failed || n.Last == nil || n.CheckedAt != read {
		t.Fatalf("both down: %+v", n)
	}
	asked := b.asked.Load()
	at = at.Add(failedMin - time.Second)
	if c.News(context.Background()); b.asked.Load() != asked {
		t.Fatal("asked again at once")
	}
	at = at.Add(2 * time.Second)
	c.News(context.Background())
	at = at.Add(failedMin + time.Second)
	if c.News(context.Background()); b.asked.Load() != asked+1 {
		t.Fatalf("the pause did not grow: %d", b.asked.Load()-asked)
	}
}

func TestARedirectAndAHugeAnswerAreFailures(t *testing.T) {
	target := newSite(t, func() string { return first })
	moved := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusFound))
	t.Cleanup(moved.Close)
	huge := newSite(t, func() string { return first + strings.Repeat(" ", bodyMax) })
	c := &Checker{URLs: []string{moved.URL, huge.URL}, Now: func() time.Time { return now }}
	if n := c.News(context.Background()); !n.Failed || n.Last != nil || target.asked.Load() != 0 {
		t.Fatalf("news: %+v, followed %d", n, target.asked.Load())
	}
}

func TestOffAsksNobody(t *testing.T) {
	if n := (&Checker{}).News(context.Background()); n.On || n.Failed {
		t.Fatalf("%+v", n)
	}
	if n := (*Checker)(nil).News(context.Background()); n.On {
		t.Fatalf("%+v", n)
	}
}
