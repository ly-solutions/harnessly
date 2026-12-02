// Package cliconn discovers and checks CLI tool authentications on the machine (glab, gh, kubectl, tsh, aws, gcloud)
// so Settings → Connections can show them alongside native, connector and MCP accounts and sign in to glab/gh directly.
package cliconn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// State reports whether a CLI tool is currently authenticated.
type State string

const (
	StateOK     State = "ok"
	StateSignIn State = "signin"
	StateError  State = "error"
)

// Account is one detected CLI tool on this machine.
type Account struct {
	ID           string   `json:"id"`
	Tool         string   `json:"tool"`
	Name         string   `json:"name"`
	Host         string   `json:"host,omitempty"`
	Identity     string   `json:"identity,omitempty"`
	State        State    `json:"state"`
	Scopes       []string `json:"scopes,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	CanLogin     bool     `json:"canLogin,omitempty"`
	Detail       string   `json:"detail,omitempty"`
}

var (
	ErrNotFound    = errors.New("not-found")
	ErrBadRequest  = errors.New("bad-request")
	ErrDenied      = errors.New("denied")
	ErrUnsupported = errors.New("unsupported")

	hostRe       = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:[0-9]{1,5})?$`)
	glabLoginRe  = regexp.MustCompile(`(?i)Logged in to ([^\s]+) as ([^\s(]+)`)
	ghLoginRe    = regexp.MustCompile(`(?i)Logged in to ([^\s]+) (?:account |as )([^\s(]+)`)
	ghScopesRe   = regexp.MustCompile(`(?i)Token scopes:\s*(.+)`)
	tshClusterRe = regexp.MustCompile(`(?m)^\s*Cluster:\s*(\S+)`)
	tshUserRe    = regexp.MustCompile(`(?m)^\s*Logged in as:\s*(\S+)`)
	tshExpiredRe = regexp.MustCompile(`(?i)EXPIRED|not logged in|expired`)
)

const (
	checkTimeout = 4 * time.Second
	loginTimeout = 15 * time.Second
)

// Runner executes CLI commands. Swapped in tests.
type Runner interface {
	LookPath(file string) (string, error)
	Run(ctx context.Context, stdin string, name string, args ...string) (stdout, stderr string, err error)
}

type execRunner struct{}

func (execRunner) LookPath(file string) (string, error) { return exec.LookPath(file) }

func (execRunner) Run(ctx context.Context, stdin string, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	err := cmd.Run()
	return out.String(), errBuf.String(), err
}

// Service inspects and logs into CLI tools on the machine.
type Service struct {
	run Runner
}

// New returns a Service using the host's PATH.
func New() *Service { return &Service{run: execRunner{}} }

// NewWithRunner returns a Service backed by r (for tests).
func NewWithRunner(r Runner) *Service { return &Service{run: r} }

type probeDef struct {
	id           string
	tool         string
	name         string
	capabilities []string
	canLogin     bool
	check        func(ctx context.Context, r Runner) Account
}

var probes = []probeDef{
	{id: "glab", tool: "glab", name: "GitLab CLI", capabilities: []string{"code", "issues"}, canLogin: true, check: checkGlab},
	{id: "gh", tool: "gh", name: "GitHub CLI", capabilities: []string{"code", "issues"}, canLogin: true, check: checkGh},
	{id: "kubectl", tool: "kubectl", name: "Kubernetes CLI", capabilities: []string{"cluster"}, check: checkKubectl},
	{id: "tsh", tool: "tsh", name: "Teleport CLI", capabilities: []string{"ssh", "cluster"}, check: checkTsh},
	{id: "aws", tool: "aws", name: "AWS CLI", capabilities: []string{"cloud"}, check: checkAWS},
	{id: "gcloud", tool: "gcloud", name: "Google Cloud CLI", capabilities: []string{"cloud"}, check: checkGcloud},
}

// List probes every installed CLI tool in parallel and returns its current auth state.
func (s *Service) List(ctx context.Context) []Account {
	out := make([]*Account, len(probes))
	var wg sync.WaitGroup
	for i, p := range probes {
		if _, err := s.run.LookPath(p.tool); err != nil {
			continue
		}
		wg.Add(1)
		go func(idx int, def probeDef) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, checkTimeout)
			defer cancel()
			acc := def.check(cctx, s.run)
			acc.ID = def.id
			acc.Tool = def.tool
			acc.Name = def.name
			acc.Capabilities = def.capabilities
			acc.CanLogin = def.canLogin
			out[idx] = &acc
		}(i, p)
	}
	wg.Wait()
	res := make([]Account, 0, len(probes))
	for _, a := range out {
		if a != nil {
			res = append(res, *a)
		}
	}
	return res
}

// Check inspects one CLI tool by id.
func (s *Service) Check(ctx context.Context, id string) (Account, error) {
	for _, p := range probes {
		if p.id != id {
			continue
		}
		if _, err := s.run.LookPath(p.tool); err != nil {
			return Account{}, ErrNotFound
		}
		cctx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		acc := p.check(cctx, s.run)
		acc.ID = p.id
		acc.Tool = p.tool
		acc.Name = p.name
		acc.Capabilities = p.capabilities
		acc.CanLogin = p.canLogin
		return acc, nil
	}
	return Account{}, ErrNotFound
}

// Login authenticates glab or gh with a token sent via stdin and configures its git credential helper.
func (s *Service) Login(ctx context.Context, id, host, token string) (Account, error) {
	token = strings.TrimSpace(token)
	host = strings.TrimSpace(host)
	if token == "" {
		return Account{}, fmt.Errorf("%w: token is required", ErrBadRequest)
	}
	// tool is a constant picked by the switch, never the caller's id, so the command name cannot come from the request.
	var tool string
	var args []string
	var gitArgs []string
	switch id {
	case "glab":
		tool = "glab"
		if host == "" {
			host = "gitlab.com"
		}
		args = []string{"auth", "login", "--hostname", host, "--stdin"}
	case "gh":
		tool = "gh"
		if host == "" {
			host = "github.com"
		}
		args = []string{"auth", "login", "--hostname", host, "--with-token"}
		gitArgs = []string{"auth", "setup-git", "--hostname", host}
	default:
		return Account{}, ErrUnsupported
	}
	if !hostRe.MatchString(host) {
		return Account{}, fmt.Errorf("%w: invalid host", ErrBadRequest)
	}
	if _, err := s.run.LookPath(tool); err != nil {
		return Account{}, ErrNotFound
	}
	lctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	if _, _, err := s.run.Run(lctx, token+"\n", tool, args...); err != nil {
		return Account{}, ErrDenied
	}
	if len(gitArgs) > 0 {
		_, _, _ = s.run.Run(lctx, "", tool, gitArgs...)
	}
	return s.Check(ctx, tool)
}

func checkGlab(ctx context.Context, r Runner) Account {
	stdout, stderr, err := r.Run(ctx, "", "glab", "auth", "status")
	combined := stdout + "\n" + stderr
	if m := glabLoginRe.FindStringSubmatch(combined); m != nil {
		return Account{Host: m[1], Identity: m[2], State: StateOK}
	}
	if err != nil {
		return Account{State: StateSignIn}
	}
	return Account{State: StateSignIn}
}

func checkGh(ctx context.Context, r Runner) Account {
	stdout, stderr, err := r.Run(ctx, "", "gh", "auth", "status")
	combined := stdout + "\n" + stderr
	var scopes []string
	if sm := ghScopesRe.FindStringSubmatch(combined); sm != nil {
		for _, part := range strings.Split(sm[1], ",") {
			s := strings.Trim(strings.TrimSpace(part), "'\"")
			if s != "" {
				scopes = append(scopes, s)
			}
		}
	}
	if m := ghLoginRe.FindStringSubmatch(combined); m != nil {
		return Account{Host: m[1], Identity: m[2], State: StateOK, Scopes: scopes}
	}
	if err != nil {
		return Account{State: StateSignIn}
	}
	return Account{State: StateSignIn}
}

func checkKubectl(ctx context.Context, r Runner) Account {
	stdout, _, err := r.Run(ctx, "", "kubectl", "config", "current-context")
	ctxName := strings.TrimSpace(stdout)
	if err != nil || ctxName == "" {
		return Account{State: StateSignIn}
	}
	return Account{Identity: ctxName, State: StateOK}
}

func checkTsh(ctx context.Context, r Runner) Account {
	stdout, stderr, err := r.Run(ctx, "", "tsh", "status")
	combined := stdout + "\n" + stderr
	var cluster, user string
	if m := tshClusterRe.FindStringSubmatch(combined); m != nil {
		cluster = m[1]
	}
	if m := tshUserRe.FindStringSubmatch(combined); m != nil {
		user = m[1]
	}
	if err != nil || tshExpiredRe.MatchString(combined) || user == "" {
		return Account{Host: cluster, Identity: user, State: StateSignIn}
	}
	return Account{Host: cluster, Identity: user, State: StateOK}
}

func checkAWS(ctx context.Context, r Runner) Account {
	stdout, _, err := r.Run(ctx, "", "aws", "configure", "list")
	if err != nil {
		return Account{State: StateSignIn}
	}
	var profile string
	hasKey := false
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == "profile" && fields[1] != "<not" {
			profile = fields[1]
		}
		if fields[0] == "access_key" && fields[1] != "<not" {
			hasKey = true
		}
	}
	if !hasKey {
		return Account{Identity: profile, State: StateSignIn}
	}
	return Account{Identity: profile, State: StateOK}
}

func checkGcloud(ctx context.Context, r Runner) Account {
	stdout, _, err := r.Run(ctx, "", "gcloud", "config", "get-value", "account")
	acct := strings.TrimSpace(stdout)
	if err != nil || acct == "" || acct == "(unset)" {
		return Account{State: StateSignIn}
	}
	return Account{Identity: acct, State: StateOK}
}
