package livesession

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Proc is a running process of a session: its stdin, its stdout read a line at a time, and how it ends.
type Proc interface {
	Stdin() io.Writer
	Stdout() io.Reader
	// Wait waits for the end and gives the end of what it said on stderr.
	Wait() (string, error)
	// Kill ends it (TERM, then KILL).
	Kill()
}

// Spawn starts a process; tests give a fake.
type Spawn func(bin string, args, env []string, dir string) (Proc, error)

// ExecSpawn starts a real process in its own process group.
func ExecSpawn(bin string, args, env []string, dir string) (Proc, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p := &execProc{cmd: cmd, in: in, out: out, done: make(chan struct{})}
	cmd.Stderr = &p.tail
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

type execProc struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  io.Reader
	tail tail
	done chan struct{}
	err  error
	once sync.Once
}

func (p *execProc) Stdin() io.Writer  { return p.in }
func (p *execProc) Stdout() io.Reader { return p.out }

func (p *execProc) Wait() (string, error) {
	<-p.done
	return p.tail.String(), p.err
}

func (p *execProc) Kill() {
	p.once.Do(func() {
		_ = p.in.Close()
		pid := p.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		go func() {
			select {
			case <-p.done:
			case <-time.After(3 * time.Second):
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		}()
	})
}

// tail keeps the last 4000 bytes written.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > 4000 {
		t.buf = t.buf[len(t.buf)-4000:]
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// lines hands each non-empty line of r to fn until r ends.
func lines(r io.Reader, fn func([]byte)) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			fn(line)
		}
		if err != nil {
			return
		}
	}
}

var (
	quotaRe  = regexp.MustCompile(`(?i)usage limit|rate limit|hit your (\S+ )?limit|limit reached|quota|too many requests|\b429\b|out of (credits|extra usage)`)
	loginRe  = regexp.MustCompile(`(?i)not logged in|please log ?in|authenticat|credential|\b401\b|unauthori[sz]ed`)
	spacesRe = regexp.MustCompile(`\s+`)
)

// classify names what a CLI's failure was: the subscription's limit (quota), no sign-in (unavailable), else crashed
// with the end of what it said.
func classify(who, said string) error {
	said = strings.TrimSpace(spacesRe.ReplaceAllString(said, " "))
	switch {
	case quotaRe.MatchString(said):
		return &Failure{Reason: ReasonQuota, Message: who + ": the subscription's limit is reached"}
	case loginRe.MatchString(said):
		return &Failure{Reason: ReasonUnavailable, Message: who + " is not signed in on this machine"}
	}
	if len(said) > 300 {
		said = said[len(said)-300:]
	}
	return &Failure{Reason: ReasonCrashed, Message: strings.TrimSpace(who + " failed: " + said)}
}

// privateDir is a folder of the session's own, readable only by the runtime's user.
func privateDir(prefix string) (string, error) {
	return os.MkdirTemp("", prefix)
}
