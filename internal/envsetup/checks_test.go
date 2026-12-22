package envsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// checksRig runs real scripts in a home of its own.
type checksRig struct {
	t    *testing.T
	c    *Checks
	link string
	home string
	safe *fakeSafe
	mu   sync.Mutex
	log  strings.Builder
	now  time.Time
}

func newChecksRig(t *testing.T) *checksRig {
	t.Helper()
	r := &checksRig{t: t, link: t.TempDir(), home: t.TempDir(), safe: &fakeSafe{vals: map[string]string{}}, now: time.Unix(1_700_000_000, 0)}
	r.c = NewChecks(r.home, r.safe, func(level, msg string, kv ...string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.log.WriteString(level + " " + msg + " " + strings.Join(kv, " ") + "\n")
	})
	r.c.Now = func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now }
	r.allow(`{"setup":true}`)
	return r
}

func (r *checksRig) allow(text string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.link, hubproto.EnvAllowFile), []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *checksRig) later(d time.Duration) { r.mu.Lock(); r.now = r.now.Add(d); r.mu.Unlock() }

func (r *checksRig) logged() string { r.mu.Lock(); defer r.mu.Unlock(); return r.log.String() }

func own(id, script string) hubproto.InstallationCheck {
	return hubproto.InstallationCheck{ID: id, Title: hubproto.Text{En: "Check " + id}, Check: script, TimeoutSeconds: 10}
}

func withFix(c hubproto.InstallationCheck, script string) hubproto.InstallationCheck {
	c.Button = hubproto.Text{En: "Go"}
	c.Fix = &hubproto.InstallationFix{Script: script, TimeoutSeconds: 10}
	return c
}

func (r *checksRig) set(checks ...hubproto.InstallationCheck) {
	r.t.Helper()
	if err := (&hubproto.InstallationBlock{Checks: checks}).Validate(); err != nil {
		r.t.Fatal(err)
	}
	r.c.Set(r.link, "0123abcd", checks, "linux")
}

func (r *checksRig) results() map[string]CheckResult {
	out := map[string]CheckResult{}
	for _, v := range r.c.Results(context.Background()) {
		out[v.Check.ID] = v
	}
	return out
}

// lines is how many lines a file of the home has: how often a script that adds one ran.
func (r *checksRig) lines(name string) int {
	raw, _ := os.ReadFile(filepath.Join(r.home, name))
	return strings.Count(string(raw), "\n")
}

func TestWhatACheckSays(t *testing.T) {
	r := newChecksRig(t)
	mac := own("mac", "true")
	mac.Platforms = []string{"darwin"}
	r.set(own("fine", "echo all is well"), own("away", "exit 3"), own("bad", "echo first; printf '\\033[31mno tunnel\\033[0m\\n\\n' >&2; exit 1"),
		own("silent", "exit 7"), own("big", "head -c 3000000 /dev/zero | tr '\\0' a; echo; echo the end; exit 1"), own("wide", "printf 'x%.0s' {1..5000}; exit 1"),
		own("progress", "printf '10%%\\r50%%\\rstuck'; exit 1"), mac, hubproto.InstallationCheck{ID: "ffmpeg", Hidden: true})
	got := r.results()
	if len(got) != 7 {
		t.Errorf("%d checks: another system's or a built-in one is among them", len(got))
	}
	for id, want := range map[string][2]string{"fine": {CheckOK, "all is well"}, "away": {CheckAbsent, ""}, "bad": {CheckFailed, "no tunnel"},
		"silent": {CheckFailed, "exit code 7"}, "big": {CheckFailed, "the end"}, "progress": {CheckFailed, "stuck"}} {
		if v := got[id]; v.State != want[0] || v.Detail != want[1] || v.Running {
			t.Errorf("%s: %s %q", id, v.State, v.Detail)
		}
	}
	if n := len([]rune(got["wide"].Detail)); n != checkDetailMax {
		t.Errorf("a long line has %d characters", n)
	}
}

func TestACheckSeesNothingOfTheRuntime(t *testing.T) {
	r := newChecksRig(t)
	t.Setenv("RUNTIME_PROBE_OF_THE_TEST", "visible")
	r.safe.put("path", "/nowhere")
	c := own("env", `echo "$PWD|$HOME|${TOKEN_A:-none}|${PATH%%:*}|$(env | grep -c -e RUNTIME_ -e AGENT_ -e HUB_)"`)
	c.Secrets = []string{"path"}
	r.set(c)
	want := r.home + "|" + r.home + "|none|" + strings.Split(os.Getenv("PATH"), ":")[0] + "|0"
	if v := r.results()["env"]; v.State != CheckOK || v.Detail != want {
		t.Errorf("%s %q, want %q", v.State, v.Detail, want)
	}
}

func TestTheTimeoutStopsTheChildrenToo(t *testing.T) {
	r := newChecksRig(t)
	c := own("slow", "(sleep 3; echo x >> late) & echo started; sleep 30")
	c.TimeoutSeconds = 1
	r.set(c)
	if v := r.results()["slow"]; v.State != CheckFailed || !strings.Contains(v.Detail, "did not finish in 1 s") || !strings.Contains(v.Detail, "started") {
		t.Errorf("%+v", v)
	}
	time.Sleep(2500 * time.Millisecond)
	if r.lines("late") != 0 {
		t.Error("a child outlived the timeout")
	}
}

func TestSecretsOfAScript(t *testing.T) {
	r := newChecksRig(t)
	value := "a-value-of-the-test"
	c := withFix(own("vpn", `echo "got $VPN_TOKEN"; exit 1`), `echo "the fix has $VPN_TOKEN"; exit 1`)
	c.Secrets = []string{"vpn-token"}
	r.set(c)
	if v := r.results()["vpn"]; v.State != CheckFailed || v.Detail != "the safe has no secret vpn-token" {
		t.Errorf("a missing secret: %+v", v)
	}
	if len(r.safe.asked) != 0 {
		t.Error("a check opened a request to the person")
	}
	if err := r.c.Fix("vpn"); err == nil || !strings.Contains(err.Error(), "vpn-token") || len(r.safe.asked) != 1 {
		t.Errorf("the fix: %v, asked %v", err, r.safe.asked)
	}
	r.safe.put("vpn-token", value)
	r.later(2 * time.Minute)
	if v := r.results()["vpn"]; v.Detail != "got ••••••" {
		t.Errorf("%q", v.Detail)
	}
	if err := r.c.Fix("vpn"); err == nil || err.Error() != "the fix has ••••••" {
		t.Errorf("%v", err)
	}
	if log := r.logged(); strings.Contains(log, value) || strings.Contains(log, "the fix has") || strings.Count(log, "the fix ended") != 2 ||
		!strings.Contains(log, "check vpn document 0123abcd exit 1 ms ") {
		t.Errorf("the log:\n%s", log)
	}
	c.Secrets = []string{"vault:shared/vpn#key"}
	r.set(c)
	if v := r.results()["vpn"]; !strings.Contains(v.Detail, "could not be read: vault:shared/vpn#key") {
		t.Errorf("a reference that cannot be read: %q", v.Detail)
	}
}

// Without the agent's yes nothing runs: no check, no fix.
func TestNothingRunsWithoutTheWord(t *testing.T) {
	for name, text := range map[string]string{"no": `{"setup":false}`, "a file that says nothing of it": `{}`, "a broken file": `{"setup":tr`, "no file": ""} {
		r := newChecksRig(t)
		r.allow(text)
		if text == "" {
			_ = os.Remove(filepath.Join(r.link, hubproto.EnvAllowFile))
		}
		r.set(withFix(own("a", "echo x >> looked"), "echo x >> fixed"))
		if got := r.results(); len(got) != 0 || r.c.Allowed() {
			t.Errorf("%s: %+v", name, got)
		}
		if err := r.c.Fix("a"); !errors.Is(err, ErrChecksDenied) {
			t.Errorf("%s: %v", name, err)
		}
		if r.lines("looked")+r.lines("fixed") != 0 {
			t.Errorf("%s: a script ran", name)
		}
	}
	r := newChecksRig(t)
	r.c.Off = true
	r.set(withFix(own("a", "echo x >> looked"), "echo x >> fixed"))
	if err := r.c.Fix("a"); !errors.Is(err, ErrChecksDenied) || len(r.results()) != 0 || r.lines("looked") != 0 {
		t.Errorf("a runtime that sets nothing up: %v", err)
	}
	// The word taken back between two looks stops the next one.
	r = newChecksRig(t)
	r.set(own("a", "echo x >> looked"))
	r.results()
	r.allow(`{"setup":false}`)
	r.later(2 * time.Minute)
	if got := r.results(); len(got) != 0 || r.lines("looked") != 1 {
		t.Errorf("%+v, %d runs", got, r.lines("looked"))
	}
}

func TestAResultIsKeptForAMinute(t *testing.T) {
	r := newChecksRig(t)
	a := own("a", "echo x >> a-ran")
	r.set(a, own("b", "echo x >> b-ran"))
	r.results()
	r.results()
	if r.lines("a-ran") != 1 {
		t.Errorf("%d runs in a minute", r.lines("a-ran"))
	}
	// Other words are no other check; another script is.
	a.Title.En = "Other words"
	r.set(a, own("b", "echo x >> b-ran; echo changed"))
	if got := r.results(); r.lines("a-ran") != 1 || r.lines("b-ran") != 2 || got["a"].Check.Title.En != "Other words" || got["b"].Detail != "changed" {
		t.Errorf("%d and %d runs, %+v", r.lines("a-ran"), r.lines("b-ran"), got)
	}
	r.later(61 * time.Second)
	r.results()
	if r.lines("a-ran") != 2 {
		t.Errorf("%d runs after a minute", r.lines("a-ran"))
	}
	r.set()
	if len(r.results()) != 0 || !errors.Is(r.c.Fix("a"), ErrNoCheck) {
		t.Error("a check that left the document is still there")
	}
}

func TestASlowCheckIsToldLater(t *testing.T) {
	r := newChecksRig(t)
	r.c.Wait = 200 * time.Millisecond
	r.set(own("quick", "true"), own("slow", "while [ ! -e go ]; do sleep 0.05; done; echo done"))
	began := time.Now()
	got := r.results()
	if time.Since(began) > 2*time.Second || got["slow"].State != "" || !got["slow"].Running || got["quick"].State != CheckOK {
		t.Errorf("after %s: %+v", time.Since(began), got)
	}
	if err := os.WriteFile(filepath.Join(r.home, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r.c.Wait = 5 * time.Second
	if got := r.results(); got["slow"].Detail != "done" {
		t.Errorf("%+v", got["slow"])
	}
}

func TestAFixRunsOnceAndTheCheckAgain(t *testing.T) {
	r := newChecksRig(t)
	r.set(withFix(own("vpn", "test -e up || { echo down; exit 1; }"), "echo x >> fixed; sleep 0.5; touch up"), own("plain", "true"))
	for range 3 {
		if v := r.results()["vpn"]; v.State != CheckFailed || v.Detail != "down" {
			t.Fatalf("%+v", v)
		}
		r.later(2 * time.Minute)
	}
	if r.lines("fixed") != 0 {
		t.Fatal("looking ran the fix")
	}
	if err := r.c.Fix("plain"); !errors.Is(err, ErrNoFix) {
		t.Errorf("a check without a fix: %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { errs[i] = r.c.Fix("vpn") })
	}
	wg.Wait()
	busy := 0
	for _, err := range errs {
		if errors.Is(err, ErrFixBusy) {
			busy++
		} else if err != nil {
			t.Errorf("the fix: %v", err)
		}
	}
	if busy != 1 || r.lines("fixed") != 1 {
		t.Errorf("%d told to wait, %d fixes ran", busy, r.lines("fixed"))
	}
	if got := r.c.Peek(); got[0].State != CheckOK {
		t.Errorf("the check after its fix: %+v", got[0])
	}
	// A run of the setup and a fix do not change the machine at once.
	runSlot <- struct{}{}
	err := r.c.Fix("vpn")
	<-runSlot
	if !errors.Is(err, ErrFixBusy) || r.lines("fixed") != 1 {
		t.Errorf("beside a setup run: %v", err)
	}
}

// A fix that leaves a program running in the background ended in order.
func TestAFixMayLeaveAProgram(t *testing.T) {
	r := newChecksRig(t)
	r.c.Exec = func(ctx context.Context, c Cmd) (int, error) { return DefaultExec(ctx, c) }
	r.set(withFix(own("a", "true"), "sleep 12 & echo started"))
	if err := r.c.Fix("a"); err != nil {
		t.Error(err)
	}
}

func TestFourChecksAtOnce(t *testing.T) {
	r := newChecksRig(t)
	var mu sync.Mutex
	now, most := 0, 0
	r.c.Exec = func(context.Context, Cmd) (int, error) {
		mu.Lock()
		now++
		most = max(most, now)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		now--
		mu.Unlock()
		return 0, nil
	}
	var checks []hubproto.InstallationCheck
	for i := range 12 {
		checks = append(checks, own("c"+string(rune('a'+i)), "true"))
	}
	r.set(checks...)
	if got := r.results(); len(got) != 12 || most > checksAtOnce || most < 2 {
		t.Errorf("%d results, %d at once", len(got), most)
	}
}
