package envsetup

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/agentlogin"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// The machine checks of the installation document (docs/hub/installation.md). Their scripts run by the rules of the setup
// scripts: only while the agent's word (hubproto.EnvAllowFile) allows it, as the person, with a bare environment, for a
// bounded time, with a bounded and masked output. A check only looks; its fix runs when a person presses the button.

const (
	// checksAtOnce is how many checks run at the same time.
	checksAtOnce = 4
	// checkFresh is how long a result is shown without looking again.
	checkFresh = time.Minute
	// checkWait is how long one answer waits for the checks that run: the page's own limit is 20 s.
	checkWait      = 12 * time.Second
	checkDetailMax = 300
)

// What a check said. "" is a check that has not finished yet.
const (
	CheckOK     = "ok"
	CheckFailed = "failed"
	CheckAbsent = "absent" // it is not for this machine
)

// Why a fix did not run.
var (
	ErrChecksDenied = errors.New("the policy of this machine does not allow setup")
	ErrNoCheck      = errors.New("no such check")
	ErrNoFix        = errors.New("the check has no fix")
	ErrFixBusy      = errors.New("a fix or a setup run is in progress")
)

// CheckResult is what a check said the last time it ran to its end.
type CheckResult struct {
	Check   hubproto.InstallationCheck
	State   string
	Detail  string // the last line it printed, masked
	At      time.Time
	Running bool
}

// Checks runs the installation's checks of one machine and remembers what they said, in memory only.
type Checks struct {
	Home    string
	Secrets Secrets
	// Off: the runtime sets nothing up (RUNTIME_ENV_SETUP=off), so it runs none of them either.
	Off bool
	Log func(level, msg string, kv ...string)

	// For tests; the zero value is the real thing.
	Exec   ExecFunc
	Now    func() time.Time
	Getenv func(string) string
	Wait   time.Duration

	slots chan struct{}

	mu      sync.Mutex
	linkDir string
	hash    string // the document's
	list    []*checkEntry
}

type checkEntry struct {
	check  hubproto.InstallationCheck
	result CheckResult
	// running is closed when the run that goes ends; nil: none goes.
	running chan struct{}
	// before is the run of what this id was before the document changed: two versions of a check do not run at once.
	before <-chan struct{}
}

// NewChecks is a runner without checks.
func NewChecks(home string, secrets Secrets, log func(level, msg string, kv ...string)) *Checks {
	return &Checks{Home: home, Secrets: secrets, Log: log, slots: make(chan struct{}, checksAtOnce)}
}

// Set takes the checks in force: those of the block kept in linkDir. New and changed ones run at once, the others keep
// what they said.
func (c *Checks) Set(linkDir, hash string, checks []hubproto.InstallationCheck, goos string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.list
	if c.linkDir != linkDir {
		old = nil // another hub's word
	}
	c.linkDir, c.hash, c.list = linkDir, hash, nil
	for _, check := range checks {
		if !check.Custom() || check.Hidden || !check.For(goos) {
			continue
		}
		e := &checkEntry{check: check}
		if i := slices.IndexFunc(old, func(o *checkEntry) bool { return o.check.ID == check.ID }); i >= 0 {
			if sameScripts(old[i].check, check) {
				e = old[i]
				e.check = check
			} else {
				e.before = old[i].running
			}
		}
		c.list = append(c.list, e)
		if e.result.State == "" && c.allowed() {
			c.start(e)
		}
	}
}

// sameScripts says that a change of the document left what the check runs as it was.
func sameScripts(a, b hubproto.InstallationCheck) bool {
	return a.Check == b.Check && a.TimeoutSeconds == b.TimeoutSeconds && slices.Equal(a.Secrets, b.Secrets)
}

func (c *Checks) runner(linkDir string) *Runner {
	return &Runner{LinkDir: linkDir, Home: c.Home, Secrets: c.Secrets, Exec: c.Exec, Now: c.Now, Getenv: c.Getenv, Log: c.Log}
}

// allowed is asked before every run; c.mu is held.
func (c *Checks) allowed() bool { return !c.Off && c.runner(c.linkDir).allowed() }

// Allowed says whether the checks may run now.
func (c *Checks) Allowed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allowed()
}

// Peek is what the checks said, without running any.
func (c *Checks) Peek() []CheckResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.results()
}

func (c *Checks) results() []CheckResult {
	out := make([]CheckResult, 0, len(c.list))
	for _, e := range c.list {
		r := e.result
		r.Check, r.Running = e.check, e.running != nil
		out = append(out, r)
	}
	return out
}

// Results are the checks as they are now: the ones not looked at for a minute run first, and one that takes longer than
// the wait is told with what it said before, or with no State. Nothing where the policy does not allow it.
func (c *Checks) Results(ctx context.Context) []CheckResult {
	c.mu.Lock()
	if !c.allowed() {
		c.mu.Unlock()
		return nil
	}
	now := c.runner("").now()
	var wait []chan struct{}
	for _, e := range c.list {
		if e.running == nil && (e.result.State == "" || now.Sub(e.result.At) > checkFresh) {
			c.start(e)
		}
		if e.running != nil {
			wait = append(wait, e.running)
		}
	}
	c.mu.Unlock()
	limit := c.Wait
	if limit == 0 {
		limit = checkWait
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for _, done := range wait {
		select {
		case <-done:
			continue
		case <-timer.C:
		case <-ctx.Done():
		}
		break
	}
	return c.Peek()
}

// start runs a check in the background, or joins the run that goes; c.mu is held.
func (c *Checks) start(e *checkEntry) chan struct{} {
	if e.running != nil {
		return e.running
	}
	done := make(chan struct{})
	e.running = done
	before := e.before
	e.before = nil
	dir := c.linkDir
	check := e.check
	safego.Go("machine check", func() {
		var res CheckResult
		defer func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			// A run the policy stopped says nothing: what was known stays.
			if res.State != "" {
				e.result = res
			}
			e.running = nil
			close(done)
		}()
		if before != nil {
			<-before
		}
		c.slots <- struct{}{}
		defer func() { <-c.slots }()
		res = c.look(dir, check)
	})
	return done
}

// look runs a check to its end.
func (c *Checks) look(dir string, check hubproto.InstallationCheck) CheckResult {
	r := c.runner(dir)
	out := CheckResult{State: CheckFailed}
	ran, denied := c.script(r, check, check.Check, check.TimeoutSeconds, nil)
	if denied {
		return CheckResult{}
	}
	out.Detail, out.At = ran.said, r.now()
	switch {
	case ran.trouble != "":
		out.Detail = ran.trouble
	case ran.exit == 0:
		out.State = CheckOK
	case ran.exit == hubproto.CheckAbsent:
		out.State = CheckAbsent
	case out.Detail == "":
		out.Detail = exitText(ran.exit)
	}
	return out
}

func exitText(code int) string {
	return locale.Pick("exit code ", "код выхода ") + strconv.Itoa(code)
}

// scriptRun is how a script ended.
type scriptRun struct {
	exit    int
	said    string // the last line, masked
	trouble string // why it did not run to its end
}

// script runs one of the document's scripts. denied: the policy does not allow it, and nothing ran. missing is told the
// names the safe does not have.
func (c *Checks) script(r *Runner, check hubproto.InstallationCheck, body string, seconds int, missing func(ex *execution, name string)) (out scriptRun, denied bool) {
	if c.Off || !r.allowed() {
		return out, true
	}
	ex := &execution{r: r, ctx: context.Background(), home: r.Home, values: map[string]string{}}
	out.exit = -1
	for _, name := range check.Secrets {
		// A reference to the safe's server is only known to be there when it is read.
		if strings.HasPrefix(name, "vault:") || r.Secrets.Has(name) {
			continue
		}
		if missing != nil {
			missing(ex, name)
		}
		if out.trouble == "" {
			out.trouble = locale.Pick("the safe has no secret ", "в сейфе нет секрета ") + name
		}
	}
	if out.trouble != "" {
		return out, false
	}
	if len(check.Secrets) > 0 {
		if err := ex.reveal(check.Secrets); err != nil {
			out.trouble = locale.Pick("the secrets could not be read: ", "секреты не прочитаны: ") + strings.Join(check.Secrets, ", ")
			return out, false
		}
	}
	// A name of the bare environment wins over a secret that spells the same.
	env := append(ex.envWith(check.Secrets)[len(ex.baseEnv()):], ex.baseEnv()...)
	var log tailBuf
	mk := ex.masker(&log)
	limit := time.Duration(seconds) * time.Second
	exit, err := ex.exec(Cmd{Name: "/bin/bash", Args: []string{"-c", body}, Dir: r.Home, Env: env, Out: mk, Timeout: limit})
	mk.Flush()
	if errors.Is(err, exec.ErrWaitDelay) {
		exit, err = 0, nil // it ended in order and left a program running that holds the output
	}
	out.exit, out.said = exit, lastLine(log.String())
	switch {
	case errors.Is(err, ErrTimeout):
		out.trouble = fmt.Sprintf(locale.Pick("did not finish in %d s and was stopped", "не закончилось за %d с и остановлено"), seconds)
		if out.said != "" {
			out.trouble = cut(out.trouble + ": " + out.said)
		}
	case err != nil:
		out.trouble = locale.Pick("the script did not start", "скрипт не запустился")
		r.logf("warn", "machine check: the script did not start", "check", check.ID, "error", err.Error())
	}
	return out, false
}

// lastLine is the last line with anything on it, without colours and other control characters.
func lastLine(s string) string {
	lines := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' })
	for _, l := range slices.Backward(lines) {
		l = strings.TrimSpace(strings.Map(func(r rune) rune {
			switch {
			case r == '\t':
				return ' '
			case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
				return -1
			}
			return r
		}, strings.ToValidUTF8(agentlogin.StripANSI(l), "")))
		if l != "" {
			return cut(l)
		}
	}
	return ""
}

func cut(s string) string {
	if r := []rune(s); len(r) > checkDetailMax {
		return string(r[:checkDetailMax-1]) + "…"
	}
	return s
}

// Fix runs the script behind a check's button, then the check again. Only a person's press comes here; the script is the
// one of the block in force. The error is one of the above, or says what the script said last.
func (c *Checks) Fix(id string) error {
	c.mu.Lock()
	if !c.allowed() {
		c.mu.Unlock()
		return ErrChecksDenied // without the word the list is empty as well, and this is the reason
	}
	i := slices.IndexFunc(c.list, func(e *checkEntry) bool { return e.check.ID == id })
	if i < 0 {
		c.mu.Unlock()
		return ErrNoCheck
	}
	e, dir, hash := c.list[i], c.linkDir, c.hash
	check := e.check
	c.mu.Unlock()
	if check.Fix == nil {
		return ErrNoFix
	}
	// One thing at a time changes the machine: a fix, or a run of the setup.
	select {
	case runSlot <- struct{}{}:
	default:
		return ErrFixBusy
	}
	r := c.runner(dir)
	began := time.Now()
	ran, denied := func() (scriptRun, bool) {
		defer func() { <-runSlot }()
		return c.script(r, check, check.Fix.Script, check.Fix.TimeoutSeconds, func(ex *execution, name string) {
			title := locale.Pick(check.Title.In("en"), check.Title.In("ru"))
			ex.needSecret(name, locale.Pick("Machine check «", "Проверка машины «")+title+"»")
		})
	}()
	if denied {
		return ErrChecksDenied
	}
	r.logf("info", "machine check: the fix ended", "check", id, "document", hash, "exit", strconv.Itoa(ran.exit), "ms", strconv.FormatInt(time.Since(began).Milliseconds(), 10))
	var failed error
	switch {
	case ran.trouble != "":
		failed = errors.New(ran.trouble)
	case ran.exit != 0 && ran.said != "":
		failed = errors.New(ran.said)
	case ran.exit != 0:
		failed = errors.New(exitText(ran.exit))
	}
	again := c.lookAgain(e)
	if failed == nil {
		<-again
	}
	return failed
}

// lookAgain starts a run of the check that began after now; one that goes already may have looked before the fix.
func (c *Checks) lookAgain(e *checkEntry) <-chan struct{} {
	done := make(chan struct{})
	safego.Go("machine check after its fix", func() {
		defer close(done)
		c.mu.Lock()
		going := e.running
		c.mu.Unlock()
		if going != nil {
			<-going
		}
		c.mu.Lock()
		going = c.start(e)
		c.mu.Unlock()
		<-going
	})
	return done
}
