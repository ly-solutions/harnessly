package cliconn

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

type fakeRunner struct {
	bins   map[string]bool
	handle func(stdin, name string, args []string) (string, string, error)
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	if f.bins[file] {
		return "/usr/bin/" + file, nil
	}
	return "", exec.ErrNotFound
}

func (f *fakeRunner) Run(_ context.Context, stdin, name string, args ...string) (string, string, error) {
	return f.handle(stdin, name, args)
}

func TestListDetectsInstalledToolsAndScopes(t *testing.T) {
	r := &fakeRunner{
		bins: map[string]bool{"glab": true, "gh": true, "kubectl": true, "tsh": true},
		handle: func(_ string, name string, args []string) (string, string, error) {
			switch name {
			case "glab":
				return "", "gitlab.example.test\n  ✓ Logged in to gitlab.example.test as alice (/home/alice/.config/glab-cli/config.yml)\n", nil
			case "gh":
				return "", "github.com\n  ✓ Logged in to github.com account alice (keyring)\n  - Token scopes: 'repo', 'read:org', 'workflow'\n", nil
			case "kubectl":
				return "cluster-prod.example.test\n", "", nil
			case "tsh":
				return "Cluster: bastion.example.test\nLogged in as: alice\nValid until: EXPIRED\n", "", errors.New("exit 1")
			}
			return "", "", errors.New("unexpected")
		},
	}
	svc := NewWithRunner(r)
	got := svc.List(context.Background())
	if len(got) != 4 {
		t.Fatalf("got %d accounts, want 4: %+v", len(got), got)
	}
	byID := map[string]Account{}
	for _, a := range got {
		byID[a.ID] = a
	}
	if a := byID["glab"]; a.State != StateOK || a.Host != "gitlab.example.test" || a.Identity != "alice" || !a.CanLogin {
		t.Fatalf("glab = %+v", a)
	}
	if a := byID["gh"]; a.State != StateOK || a.Host != "github.com" || a.Identity != "alice" || !slices.Equal(a.Scopes, []string{"repo", "read:org", "workflow"}) {
		t.Fatalf("gh = %+v", a)
	}
	if a := byID["kubectl"]; a.State != StateOK || a.Identity != "cluster-prod.example.test" {
		t.Fatalf("kubectl = %+v", a)
	}
	if a := byID["tsh"]; a.State != StateSignIn || a.Host != "bastion.example.test" || a.Identity != "alice" {
		t.Fatalf("tsh = %+v", a)
	}
}

func TestLoginPassesTokenViaStdinAndRechecks(t *testing.T) {
	var loggedIn bool
	var gotStdin string
	r := &fakeRunner{
		bins: map[string]bool{"glab": true},
		handle: func(stdin, name string, args []string) (string, string, error) {
			if name == "glab" && len(args) >= 2 && args[0] == "auth" && args[1] == "login" {
				if !slices.Contains(args, "--stdin") || !slices.Contains(args, "gitlab.example.test") {
					t.Fatalf("unexpected login args: %v", args)
				}
				gotStdin = strings.TrimSpace(stdin)
				loggedIn = true
				return "", "", nil
			}
			if name == "glab" && len(args) >= 2 && args[1] == "status" {
				if loggedIn {
					return "", "Logged in to gitlab.example.test as alice\n", nil
				}
				return "", "not logged in", errors.New("exit 1")
			}
			return "", "", nil
		},
	}
	svc := NewWithRunner(r)
	acc, err := svc.Login(context.Background(), "glab", "gitlab.example.test", "glpat-fixture-123")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if gotStdin != "glpat-fixture-123" {
		t.Fatalf("stdin = %q, want token", gotStdin)
	}
	if acc.State != StateOK || acc.Host != "gitlab.example.test" || acc.Identity != "alice" {
		t.Fatalf("acc = %+v", acc)
	}
	if _, err := svc.Login(context.Background(), "kubectl", "example.com", "x"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("kubectl login err = %v, want ErrUnsupported", err)
	}
	if _, err := svc.Login(context.Background(), "glab", "bad host!", "x"); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("bad host err = %v, want ErrBadRequest", err)
	}
}
