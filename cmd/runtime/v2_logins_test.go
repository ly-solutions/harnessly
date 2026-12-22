package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents/cliupdate"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A CLI that signs in is found on the person's PATH and starts with a short environment: none of the runtime's tokens.
func TestLoginEnvironment(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nenv > " + filepath.Join(dir, "env") + "\nprintf 'https://claude.com/cai/oauth/authorize?x=1\\n'\nsleep 5\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RT_CLI_TOKEN", "runtime-secret-0000")
	t.Setenv("ANTHROPIC_API_KEY", "sk-test-0000")
	t.Setenv("HTTPS_PROXY", "http://proxy.example:3128")
	svc := v2Logins(dir, func() string { return dir + ":/usr/bin:/bin" }, nil, func(wire.Provider) {})
	st, err := svc.StartLogin(context.Background(), wire.ProviderClaude, wire.LoginSubscription)
	if err != nil || st.Flow == nil || st.Flow.State != wire.LoginAwaiting {
		t.Fatalf("%v %+v", err, st.Flow)
	}
	defer func() { _, _ = svc.CancelLogin(context.Background(), wire.ProviderClaude) }()
	var env string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && env == ""; time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(dir, "env"))
		env = string(b)
	}
	for _, want := range []string{"HOME=" + dir, "HTTPS_PROXY=http://proxy.example:3128", "BROWSER=/bin/false"} {
		if !strings.Contains(env, want) {
			t.Errorf("no %s", want)
		}
	}
	for _, secret := range []string{"RT_CLI_TOKEN", "runtime-secret", "ANTHROPIC_API_KEY", "sk-test-0000"} {
		if strings.Contains(env, secret) {
			t.Errorf("the CLI got %s", secret)
		}
	}
}

// Where Codex is missing the sign-in puts it in ~/.local/bin and takes it from there, though the PATH it knows has no
// such folder yet; what Codex needs of the runtime's PATH it finds.
func TestLoginInstallsCodex(t *testing.T) {
	m := newNodeMachine(t)
	m.tools(filepath.Join(m.home, "tools"))
	var installs int
	svc := v2Logins(m.home, func() string { return m.sys }, func(ctx context.Context) error {
		installs++
		err := m.p.install(ctx, "codex")
		// The package of the test prints a version; this is the Codex that signs in.
		js := filepath.Join(cliupdate.Dir(m.home), "codex", "9.9.9", "node_modules", "@openai", "codex", "bin", "codex.js")
		m.file(js, "#!/usr/bin/env node\nprintf 'https://auth.openai.com/codex/device\\n\\n AB12-CD345\\n'\n"+
			"while [ ! -e \"$HOME/approved\" ]; do sleep 0.05; done\n", 0o755)
		return err
	}, func(wire.Provider) {})
	st, err := svc.StartLogin(context.Background(), wire.ProviderCodex, wire.LoginDevice)
	if err != nil || st.Flow == nil {
		t.Fatal(err)
	}
	defer func() { _, _ = svc.CancelLogin(context.Background(), wire.ProviderCodex) }()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && st.Flow.State == wire.LoginStarting; time.Sleep(50 * time.Millisecond) {
		st, _ = svc.Login(context.Background(), wire.ProviderCodex)
	}
	if st.Flow.State != wire.LoginAwaiting || *st.Flow.UserCode != "AB12-CD345" || installs != 1 {
		t.Fatalf("%+v after %d installs", st.Flow, installs)
	}
}
