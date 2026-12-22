package resetnews

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// What a source says is somebody else's text about somebody else's service. Only a few fields are taken: times within
// reason, short text without control characters or links, and addresses of the post it came from.

const (
	textMax = 280
	// A source whose own clock stands still this long is not one that says «nothing is announced».
	sourceStaleAfter = 24 * time.Hour
	// An announcement whose time passed is shown as unconfirmed for a while, then it is nothing.
	scheduledPassedFor = 7 * 24 * time.Hour
	scheduledAhead     = 60 * 24 * time.Hour
	announcedFor       = 30 * 24 * time.Hour
	pastMax            = 2 * 365 * 24 * time.Hour
	clockSkew          = time.Hour
	// A reset that lands a little before the promised time is the promised one.
	landsEarly = 12 * time.Hour
)

var errFormat = errors.New("the answer is not of the known format")

// post is a reset, an announcement or a forecast of either source; the names differ a little between them.
type post struct {
	ResetType    string  `json:"reset_type"`
	AnnouncedAt  string  `json:"announced_at"`
	ObservedAt   string  `json:"observed_at"`
	ConfirmedAt  string  `json:"confirmed_at"`
	ScheduledFor string  `json:"scheduled_for"`
	ExpiresAt    string  `json:"expires_at"`
	Level        string  `json:"level"`
	Chance       float64 `json:"reset_chance_percent"`
	Text         string  `json:"text"`
	TweetURL     string  `json:"tweet_url"`
	Source       struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	} `json:"source"`
}

func (p *post) link() string {
	if p.Source.URL != "" {
		return p.Source.URL
	}
	return p.TweetURL
}

// parse reads the answer of either source. An answer that is not of their format is an error and never «nothing is
// announced».
func parse(body []byte, from *url.URL, now time.Time) (News, error) {
	var top struct {
		Data map[string]json.RawMessage `json:"data"`
		Meta struct {
			GeneratedAt string `json:"generated_at"`
		} `json:"meta"`
	}
	if json.Unmarshal(body, &top) != nil || top.Data == nil {
		return News{}, errFormat
	}
	part := func(name string, required bool) (*post, error) {
		raw, has := top.Data[name]
		if !has && required {
			return nil, errFormat
		}
		if !has || string(raw) == "null" {
			return nil, nil
		}
		var p post
		if json.Unmarshal(raw, &p) != nil {
			if required {
				return nil, errFormat
			}
			return nil, nil
		}
		return &p, nil
	}
	var checked string
	_ = json.Unmarshal(top.Data["checked_at"], &checked)
	for _, at := range []string{top.Meta.GeneratedAt, checked} {
		if t, ok := when(at); ok && now.Sub(t) > sourceStaleAfter {
			return News{}, errors.New("the source has not been brought up to date for a day")
		}
	}
	last, err := part("latest_reset", true)
	if err != nil {
		return News{}, err
	}
	scheduled, err := part("scheduled_reset", true)
	if err != nil {
		return News{}, err
	}
	seen, _ := part("unannounced_reset", false)
	watch, _ := part("active_watch", false)

	n := News{Source: &Source{Name: sourceName(from), URL: homeOf(from)}}
	if n.Last = reset(last, from, now); last != nil && n.Last == nil {
		return News{}, errFormat
	}
	if s := reset(seen, from, now); s != nil && (n.Last == nil || s.At > n.Last.At) {
		s.Observed = true
		n.Last = s
	}
	n.Announced = announcement(scheduled, from, now)
	if n.Announced != nil && landed(n.Announced, n.Last) {
		n.Announced = nil
	}
	n.Forecast = forecast(watch, from, now)
	return n, nil
}

func reset(p *post, from *url.URL, now time.Time) *Notice {
	if p == nil {
		return nil
	}
	at, ok := firstTime(p.AnnouncedAt, p.ConfirmedAt, p.ObservedAt)
	if !ok || at.After(now.Add(clockSkew)) || now.Sub(at) > pastMax {
		return nil
	}
	n := notice(p, from, at)
	n.Observed = p.Source.Type == "observed"
	return n
}

func announcement(p *post, from *url.URL, now time.Time) *Notice {
	if p == nil {
		return nil
	}
	at, ok := firstTime(p.AnnouncedAt, p.ObservedAt)
	if !ok || at.After(now.Add(clockSkew)) || now.Sub(at) > announcedFor {
		return nil
	}
	n := notice(p, from, at)
	if due, ok := when(p.ScheduledFor); ok {
		if now.Sub(due) > scheduledPassedFor || due.Sub(now) > scheduledAhead {
			return nil
		}
		n.For = due.UnixMilli()
	}
	return n
}

// landed says whether the last reset is the announced one: it came after the announcement and about its time.
func landed(announced, last *Notice) bool {
	if last == nil || last.ID == announced.ID || last.At <= announced.At || (last.Kind == KindBanked) != (announced.Kind == KindBanked) {
		return false
	}
	return announced.For == 0 || last.At >= announced.For-landsEarly.Milliseconds()
}

func forecast(p *post, from *url.URL, now time.Time) *Forecast {
	if p == nil {
		return nil
	}
	at, ok := firstTime(p.ObservedAt, p.AnnouncedAt)
	if !ok || at.After(now.Add(clockSkew)) || now.Sub(at) > announcedFor {
		return nil
	}
	f := &Forecast{At: at.UnixMilli(), Text: plain(p.Text), URL: link(p.link(), from)}
	if until, ok := when(p.ExpiresAt); ok {
		if until.Before(now) {
			return nil
		}
		f.Until = until.UnixMilli()
	}
	if p.Chance > 0 && p.Chance <= 100 {
		f.Percent = int(p.Chance + 0.5)
	}
	return f
}

func notice(p *post, from *url.URL, at time.Time) *Notice {
	n := &Notice{ID: idOf(p, at), At: at.UnixMilli(), Text: plain(p.Text), URL: link(p.link(), from), Kind: KindFull}
	switch p.ResetType {
	case "banked":
		n.Kind = KindBanked
	case "partial":
		n.Kind = KindPartial
	}
	return n
}

var postNumber = regexp.MustCompile(`/status/(\d{5,25})(?:$|[/?#])`)

// idOf names the event the same way whichever source tells it: by the number of the post, else by its hour.
func idOf(p *post, at time.Time) string {
	if m := postNumber.FindStringSubmatch(p.link()); m != nil {
		return m[1]
	}
	return at.UTC().Format("2006-01-02T15")
}

func when(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

func firstTime(all ...string) (time.Time, bool) {
	for _, s := range all {
		if t, ok := when(s); ok {
			return t, true
		}
	}
	return time.Time{}, false
}

var links = regexp.MustCompile(`(?i)\bhttps?://\S+`)

// plain is the text as one short line: no links, no control or invisible characters (a bidirectional mark could turn
// the page's own words around).
func plain(s string) string {
	s = links.ReplaceAllString(strings.ToValidUTF8(s, ""), "")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), unicode.IsControl(r):
			return ' '
		case unicode.In(r, unicode.Cf, unicode.Co, unicode.Zl, unicode.Zp):
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > textMax {
		s = strings.TrimSpace(string(runes[:textMax-1])) + "…"
	}
	return s
}

// link keeps an address of the post itself (X, OpenAI) or of the source's own site, and nothing else.
func link(raw string, from *url.URL) string {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 500 || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	for _, ok := range []string{"x.com", "twitter.com", "openai.com", strings.ToLower(from.Hostname())} {
		if host == ok || strings.HasSuffix(host, "."+ok) {
			return u.String()
		}
	}
	return ""
}

func homeOf(u *url.URL) string { return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/"}).String() }

// sourceName is how a source asks to be credited; another one is named by its address.
func sourceName(u *url.URL) string {
	if host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."); host != "gpt-resets.com" {
		return host
	}
	return "GPT Resets"
}
