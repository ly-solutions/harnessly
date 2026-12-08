// Command agent is the machine agent: it serves one Unix account's transcripts, runtime state and loopback services
// to the cluster over a single WebSocket link, or, once registered, to a harnessly hub (docs/hub/machine.md).
//
// With no arguments it runs. `register`, `status`, `off`, `on` and `policy` are the short commands around it.
package main

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/hlcli"
	"github.com/ly-solutions/harnessly/internal/memlimit"
)

func main() {
	if code, handled := agent.RunCLI(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	// The usage feed reads transcripts of hundreds of megabytes: its garbage, not what it keeps, is what reaches a small
	// unit cap first.
	memlimit.Apply(memlimit.Policy{CapShare: 0.7})
	cfg, err := agent.LoadConfig()
	if err != nil {
		agent.Log("error", "agent failed to start", agent.F{K: "error", V: err.Error()})
		os.Exit(1)
	}
	cfg.UsageFeed = usageFeed
	cfg.DotReport = dotReport
	a, err := agent.New(cfg)
	if err != nil {
		agent.Log("error", "agent failed to start", agent.F{K: "error", V: err.Error()})
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	// SIGHUP reads the local policy file again.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		for range hup {
			agent.Log("info", "SIGHUP: reading the policy again")
			a.ReloadPolicy()
		}
	}()
	go func() {
		<-ctx.Done()
		agent.Log("info", "shutting down")
	}()
	if err := a.Run(ctx); err != nil {
		agent.Log("error", "agent failed to start", agent.F{K: "error", V: err.Error()})
		os.Exit(1)
	}
}

// dotReport is `harnessly dot report` in this process: the report of a Dot run on Codex (internal/agent codex_exec.go).
func dotReport(args []string, env map[string]string) (int, string) {
	var out bytes.Buffer
	code := hlcli.Run(args, hlcli.Env{
		Getenv: func(k string) string { return env[k] },
		Environ: func() []string {
			list := make([]string, 0, len(env))
			for k, v := range env {
				list = append(list, k+"="+v)
			}
			return list
		},
		Stdout: &out, Stderr: &out,
		Client: &http.Client{Timeout: 30 * time.Second},
	})
	return code, out.String()
}
