package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agentcfg"
	"github.com/ly-solutions/harnessly/internal/loginflow"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// loginEnvNames are the variables a CLI that signs in starts with: the person's own place, language and network route.
// Nothing else of the runtime's environment (its tokens, the services' keys) goes to it.
var loginEnvNames = []string{"USER", "LOGNAME", "LANG", "LC_ALL", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "HTTPS_PROXY", "https_proxy",
	"HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS", "CODEX_HOME", "CLAUDE_CONFIG_DIR"}

// v2Logins builds the sign-in service over the machine's CLIs. path is the PATH the person's login shell builds.
func v2Logins(home string, path func() string, installCodex func(context.Context) error, changed func(wire.Provider)) *loginflow.Service {
	return v2LoginsIn(home, "", path, installCodex, changed)
}

// v2LoginsIn is v2Logins for a Codex home other than the main one (one more sign-in, internal/codexaccounts): the CLI
// signs in, and out, in that home. "" is the main home. installCodex puts a Codex that is missing on the machine; nil
// leaves the sign-in to fail.
func v2LoginsIn(home, codexHome string, path func() string, installCodex func(context.Context) error, changed func(wire.Provider)) *loginflow.Service {
	return loginflow.New(loginflow.Config{
		Bin: func(p wire.Provider) (string, error) {
			name := string(p)
			if name != "claude" && name != "codex" {
				return "", errors.New("no such CLI")
			}
			// ~/.local/bin is where the installs put a CLI, and a PATH read a minute ago may not have it yet.
			for _, dir := range append(filepath.SplitList(path()), filepath.Join(home, ".local", "bin")) {
				if dir == "" {
					continue
				}
				bin := filepath.Join(dir, name)
				if st, err := os.Stat(bin); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
					return bin, nil
				}
			}
			return exec.LookPath(name)
		},
		Install: func(p wire.Provider) func(context.Context) error {
			if p != wire.ProviderCodex {
				return nil
			}
			return installCodex
		},
		Env: func() []string {
			// The runtime's PATH stands last: a CLI found there may need what lies beside it (node).
			env := []string{"HOME=" + home, "PATH=" + path() + string(filepath.ListSeparator) + os.Getenv("PATH"), "TERM=xterm-256color",
				// No browser opens on the machine: the person opens the link on their own screen.
				"BROWSER=/bin/false",
				// The person's tmux shim wraps a CLI that has a terminal; this one is driven by the runtime.
				"JARVIS_TMUX=off"}
			for _, n := range loginEnvNames {
				if n == "CODEX_HOME" && codexHome != "" {
					continue
				}
				if v, ok := os.LookupEnv(n); ok {
					env = append(env, n+"="+v)
				}
			}
			if codexHome != "" {
				env = append(env, "CODEX_HOME="+codexHome)
			}
			return env
		},
		OnChange: changed,
		Forget: func(p wire.Provider) error {
			if p != wire.ProviderClaude {
				return nil
			}
			if err := agentFiles(home).ForgetClaudeKey(); errors.Is(err, agentcfg.ErrKeyInEnvironment) {
				return wire.ErrLoginKeyInEnv
			} else if err != nil {
				return err
			}
			return nil
		},
	})
}

// cachedPath asks the login shell for PATH at most once a minute: it takes seconds on a loaded machine.
func cachedPath(ask func() string) func() string {
	var mu sync.Mutex
	var at time.Time
	var path string
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		if path == "" || time.Since(at) > time.Minute {
			path, at = strings.TrimSpace(ask()), time.Now()
		}
		return path
	}
}
