package limits

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// answers is a usage endpoint a test steers: the status, its Retry-After and the body; it counts what it was asked.
type answers struct {
	status int
	retry  string
	body   string
	asked  atomic.Int32
	auth   string
}

func (a *answers) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.asked.Add(1)
		a.auth = r.Header.Get("Authorization")
		if a.retry != "" {
			w.Header().Set("Retry-After", a.retry)
		}
		w.WriteHeader(a.status)
		_, _ = w.Write([]byte(a.body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func signIn(t *testing.T, dir, file, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const codexWeek = `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":3,"limit_window_seconds":604800,"reset_after_seconds":100}}}`

func TestCodexWindowsOfAModelApart(t *testing.T) {
	d := ParseCodexUsage(parse(t, `{"plan_type":"pro",
	 "rate_limit":{"primary_window":{"used_percent":7,"limit_window_seconds":18000,"reset_at":2000},"secondary_window":{"used_percent":9,"limit_window_seconds":604800,"reset_at":3000}},
	 "additional_rate_limits":[
	  {"limit_name":"Model-S","metered_feature":"model_s","rate_limit":{"primary_window":{"used_percent":40,"limit_window_seconds":18000,"reset_after_seconds":60},"secondary_window":{"used_percent":50,"limit_window_seconds":604800,"reset_at":4000}}},
	  {"limit_name":"","metered_feature":"nameless","rate_limit":{"primary_window":{"used_percent":1,"limit_window_seconds":18000,"reset_at":5}}},
	  {"limit_name":"No windows","metered_feature":"x","rate_limit":null}]}`), 1000)
	extra, _ := d["extra"].([]any)
	if len(extra) != 2 {
		t.Fatalf("extra: %v", d["extra"])
	}
	first, _ := object(extra[0])
	w, _ := object(first["window"])
	if first["id"] != "codex_model_model_s_model_s_five_hour" || first["title"] != "Model-S" || first["kind"] != "five_hour" ||
		w["used_percentage"] != 40.0 || w["resets_at"] != 1060.0 {
		t.Fatalf("the model's five hours: %v", first)
	}
	if second, _ := object(extra[1]); second["kind"] != "seven_day" {
		t.Fatalf("the model's week: %v", second)
	}
	// A plan that lost them answers with an empty list: the old windows go. An answer without the field says nothing.
	c := &Cache{File: filepath.Join(t.TempDir(), "rate-limits.json")}
	_, _ = c.Write("codex", d)
	_, _ = c.Write("codex", ParseCodexUsage(parse(t, codexWeek), 1100))
	if got, _ := c.Read()["codex"]["extra"].([]any); len(got) != 2 {
		t.Fatalf("lost to an answer that does not name them: %v", got)
	}
	_, _ = c.Write("codex", ParseCodexUsage(parse(t, codexWeek[:len(codexWeek)-1]+`,"additional_rate_limits":[]}`), 1200))
	if got, _ := c.Read()["codex"]["extra"].([]any); len(got) != 0 {
		t.Fatalf("kept past the answer that has none: %v", got)
	}
}

func TestRefreshKeepsThePaceOfTheProvider(t *testing.T) {
	a := &answers{status: http.StatusOK, body: codexWeek}
	srv := a.serve(t)
	home, now := t.TempDir(), 10_000.0
	p := &Pollers{Cache: &Cache{File: filepath.Join(t.TempDir(), "rate-limits.json")}, CodexHome: home, URL: srv.URL,
		Clock: func() float64 { return now }}
	if got := p.Refresh(context.Background(), "codex"); got.State != AskedNone {
		t.Fatalf("no sign-in: %+v", got)
	}
	signIn(t, home, "auth.json", `{"tokens":{"access_token":"tok"}}`)
	if got := p.Refresh(context.Background(), "codex"); got.State != AskedRead || got.NextAt != 10_060_000 {
		t.Fatalf("first: %+v", got)
	}
	now += 59
	if got := p.Refresh(context.Background(), "codex"); got.State != AskedWait || got.NextAt != 10_060_000 || a.asked.Load() != 1 {
		t.Fatalf("asked again at once: %+v, %d", got, a.asked.Load())
	}
	// A 429 is left alone as long as it asks, by the timer and by hand.
	now += 2
	a.status, a.retry = http.StatusTooManyRequests, "1800"
	if got := p.Refresh(context.Background(), "codex"); got.State != AskedFailed || got.NextAt != int64((now+1800)*1000) {
		t.Fatalf("429: %+v", got)
	}
	now += 1700
	p.pollCodexUsage(context.Background())
	if got := p.Refresh(context.Background(), "codex"); got.State != AskedWait || a.asked.Load() != 2 {
		t.Fatalf("asked while left alone: %+v, %d", got, a.asked.Load())
	}
	a.status, a.retry = http.StatusOK, ""
	now += 101
	if got := p.Refresh(context.Background(), "codex"); got.State != AskedRead {
		t.Fatalf("after the pause: %+v", got)
	}
}

func TestRefreshOfClaude(t *testing.T) {
	a := &answers{status: http.StatusOK, body: claudeUsageAnswer}
	srv := a.serve(t)
	dir, now := t.TempDir(), 1_794_775_000.0
	c := &Cache{File: filepath.Join(t.TempDir(), "rate-limits.json")}
	p := &Pollers{Cache: c, ClaudeDirs: []string{dir}, ClaudeURL: srv.URL, Clock: func() float64 { return now }}
	signIn(t, dir, ".credentials.json", `{"claudeAiOauth":{"accessToken":"old","expiresAt":1000}}`)
	if got := p.Refresh(context.Background(), "claude"); got.State != AskedExpired || a.asked.Load() != 0 {
		t.Fatalf("an expired token was sent: %+v", got)
	}
	signIn(t, dir, ".credentials.json", `{"claudeAiOauth":{"accessToken":"one"}}`)
	// By hand it is asked with no chat running.
	if got := p.Refresh(context.Background(), "claude"); got.State != AskedRead || c.Read()["claude"]["seven_day"] == nil {
		t.Fatalf("by hand: %+v", got)
	}
	// A 429 is left alone as long as it asks, past the hour the repeated pauses stop at.
	now += 151
	a.status, a.retry = http.StatusTooManyRequests, "7200"
	if got := p.Refresh(context.Background(), "claude"); got.State != AskedFailed || got.NextAt != int64((now+7200)*1000) {
		t.Fatalf("429: %+v", got)
	}
	a.retry = ""
	now += 7201
	a.status = http.StatusUnauthorized
	if got := p.Refresh(context.Background(), "claude"); got.State != AskedFailed || got.NextAt <= int64(now*1000) {
		t.Fatalf("refused: %+v", got)
	}
	now += 151
	if got := p.Refresh(context.Background(), "claude"); got.State != AskedWait {
		t.Fatalf("a refused sign-in was sent again: %+v", got)
	}
	// Another token need not wait for the pause of the refused one.
	a.status = http.StatusOK
	signIn(t, dir, ".credentials.json", `{"claudeAiOauth":{"accessToken":"two"}}`)
	if got := p.Refresh(context.Background(), "claude"); got.State != AskedRead || a.auth != "Bearer two" {
		t.Fatalf("renewed: %+v %q", got, a.auth)
	}
}

func TestRetryAfterIsBounded(t *testing.T) {
	for header, want := range map[string]time.Duration{"": 0, "soon": 0, "-5": 0, "90": 90 * time.Second, "999999999999": 24 * time.Hour} {
		if got := retryAfter(header); got != want {
			t.Errorf("%q: %v", header, got)
		}
	}
}

func TestAccountChangedForgetsTheLastAccountAndAsksAtOnce(t *testing.T) {
	a := &answers{status: http.StatusOK, body: codexWeek}
	srv := a.serve(t)
	home, now := t.TempDir(), 10_000.0
	c := &Cache{File: filepath.Join(t.TempDir(), "rate-limits.json")}
	p := &Pollers{Cache: c, CodexHome: home, URL: srv.URL, Clock: func() float64 { return now }}
	signIn(t, home, "auth.json", `{"tokens":{"access_token":"one"}}`)
	p.Refresh(context.Background(), "codex")
	_, _ = c.Write("claude", Data{"ts": 1.0, "five_hour": nil, "seven_day": nil})
	now++
	signIn(t, home, "auth.json", `{"tokens":{"access_token":"two"}}`)
	a.body = `{"rate_limit":{"primary_window":{"used_percent":1,"limit_window_seconds":604800,"reset_after_seconds":9}}}`
	p.AccountChanged(context.Background(), "codex")
	got := c.Read()["codex"]
	if w, _ := object(got["seven_day"]); a.auth != "Bearer two" || w["used_percentage"] != 1.0 || got["plan"] != nil {
		t.Fatalf("after another sign-in: %v", got)
	}
	// A sign-out leaves nothing, and nothing of another provider goes with it.
	now++
	if err := os.Remove(filepath.Join(home, "auth.json")); err != nil {
		t.Fatal(err)
	}
	p.AccountChanged(context.Background(), "codex")
	if c.Read()["codex"] != nil || c.Read()["claude"] == nil {
		t.Fatalf("after a sign-out: %v", c.Read())
	}
}

func TestRefreshOfAnAccount(t *testing.T) {
	a := &answers{status: http.StatusOK, body: codexWeek}
	srv := a.serve(t)
	now, changedAt := 10_000.0, 0.0
	token := "one"
	p := profilesFor(t, srv, &now, Account{Profile: "cx-aaaaaaaaaa", LoginUpdated: func() float64 { return changedAt },
		Credential: func(context.Context) (Credential, error) {
			if token == "" {
				return Credential{}, errors.New("no sign-in")
			}
			return Credential{Token: token, Login: true}, nil
		}})
	refresh := func() Asked { return p.RefreshAccount(context.Background(), "cx-aaaaaaaaaa") }
	if got := p.RefreshAccount(context.Background(), "cx-unknown"); got.State != AskedNone {
		t.Fatalf("an account the machine does not have: %+v", got)
	}
	if got := refresh(); got.State != AskedRead || got.NextAt != 10_060_000 {
		t.Fatalf("first: %+v", got)
	}
	now += 30
	if got := refresh(); got.State != AskedWait || a.asked.Load() != 1 {
		t.Fatalf("at once: %+v", got)
	}
	// Signed in again in a terminal: the next pass asks at once.
	changedAt, token = now, "two"
	p.Refresh(context.Background())
	if a.asked.Load() != 2 || a.auth != "Bearer two" {
		t.Fatalf("a new sign-in waited: %d %q", a.asked.Load(), a.auth)
	}
	// By hand a failure is repeated sooner than by a pass, a 429 is not.
	now += 121
	a.status = http.StatusBadGateway
	p.Refresh(context.Background())
	now += 61
	p.Refresh(context.Background())
	if a.asked.Load() != 3 {
		t.Fatalf("a pass repeated a failure: %d", a.asked.Load())
	}
	a.status = http.StatusTooManyRequests
	if got := refresh(); got.State != AskedFailed || a.asked.Load() != 4 {
		t.Fatalf("by hand: %+v %d", got, a.asked.Load())
	}
	now += 61
	if got := refresh(); got.State != AskedWait || got.NextAt <= int64((now+60)*1000) {
		t.Fatalf("a 429 was repeated: %+v", got)
	}
	// A sign-out: the entry goes.
	token = ""
	p.AccountChanged(context.Background(), "cx-aaaaaaaaaa")
	if e := p.Cache.Read()["cx-aaaaaaaaaa"]; e != nil {
		t.Fatalf("after a sign-out: %v", e)
	}
}

func TestAFailureOfANewKeyKeepsNothingOfTheOldOne(t *testing.T) {
	a := &answers{status: http.StatusOK, body: `{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"3.00"}]}`}
	srv := a.serve(t)
	now, changedAt := 10_000.0, 0.0
	p := profilesFor(t, srv, &now, Account{Profile: "api:deepseek", Account: "one", LoginUpdated: func() float64 { return changedAt },
		Credential: keyOf("key", false)})
	const key = "api:deepseek/one"
	if got := p.RefreshAccount(context.Background(), key); got.State != AskedRead || p.Cache.Read()[key]["balance"] == nil {
		t.Fatalf("first: %+v %v", got, p.Cache.Read())
	}
	// The same key: a stumble keeps the last answer.
	a.status = http.StatusBadGateway
	now += 200
	if got := p.RefreshAccount(context.Background(), key); got.State != AskedFailed || p.Cache.Read()[key]["balance"] == nil {
		t.Fatalf("a stumble: %+v %v", got, p.Cache.Read())
	}
	now += 10
	changedAt = now
	now++
	if got := p.RefreshAccount(context.Background(), key); got.State != AskedFailed || p.Cache.Read()[key]["balance"] != nil {
		t.Fatalf("the old key's balance under a new key: %+v %v", got, p.Cache.Read())
	}
}

// A long queue may eat the time of a refresh: an account whose turn came after it was not asked and did not fail.
func TestAnAccountNobodyHadTimeForIsNotAFailure(t *testing.T) {
	a := &answers{status: http.StatusOK, body: codexWeek}
	srv := a.serve(t)
	now := 10_000.0
	p := profilesFor(t, srv, &now, Account{Profile: "cx-aaaaaaaaaa", Credential: keyOf("one", true)})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := p.RefreshAccount(ctx, "cx-aaaaaaaaaa"); got.State != AskedFailed || got.NextAt != 0 || a.asked.Load() != 0 {
		t.Fatalf("%+v, asked %d", got, a.asked.Load())
	}
	if e := p.Cache.Read()["cx-aaaaaaaaaa"]; e != nil {
		t.Fatalf("a failure was noted: %v", e)
	}
}
