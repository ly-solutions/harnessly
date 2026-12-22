package imagegen

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// fakeEnvCodex writes a script that inspects $CODEX_HOME: if CODEX_HOME matches failHome it fails with a usage limit
// message, otherwise it writes a picture into $CODEX_HOME/generated_images/th1/.
func fakeEnvCodex(t *testing.T, failHome string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "codex")
	script := "#!/bin/sh\n" +
		"echo '{\"type\":\"thread.started\",\"thread_id\":\"th1\"}'\n" +
		"if [ \"$CODEX_HOME\" = \"" + failHome + "\" ]; then\n" +
		"  echo '{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"usage limit reached\"}}'\n" +
		"  exit 1\n" +
		"fi\n" +
		"d=\"$CODEX_HOME/generated_images/th1\"\n" +
		"mkdir -p \"$d\"\n" +
		"printf 'png' > \"$d/exec-a.png\"\n" +
		"sleep 0.2\n" +
		"echo '{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"done\"}}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestCodexAccountsUsesEligibleAccountAndSyncs(t *testing.T) {
	homeA := t.TempDir()
	homeB := t.TempDir()
	synced := false
	s := &Service{
		Dir:       t.TempDir(),
		CodexHome: homeA,
		Binary:    fakeEnvCodex(t, homeA),
		CodexAccounts: func() []CodexAccount {
			return []CodexAccount{{
				ID:   "cx-personal",
				Name: "Мой личный",
				Home: homeB,
				Main: true,
				Sync: func() error { synced = true; return nil },
			}}
		},
	}
	snap, err := s.Start(Request{Prompt: "a fox"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fin, _ := s.Wait(ctx, snap.ID)
	if fin.State != Done || len(fin.Images) != 1 || !synced {
		t.Fatalf("job = %+v synced=%v", fin, synced)
	}
	// Requesting a filtered/unknown account is refused immediately.
	if _, err := s.Start(Request{Prompt: "a fox", Account: "default"}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("expected ErrBadRequest for unavailable account, got %v", err)
	}
	// Requesting an eligible account by name succeeds.
	snap2, err := s.Start(Request{Prompt: "a fox", Account: "Мой личный"})
	if err != nil {
		t.Fatalf("start by name: %v", err)
	}
	fin2, _ := s.Wait(ctx, snap2.ID)
	if fin2.State != Done || len(fin2.Images) != 1 {
		t.Fatalf("job2 = %+v", fin2)
	}
}

func TestCodexAccountsFailoverOnRuntimeLimit(t *testing.T) {
	homeA := t.TempDir()
	homeB := t.TempDir()
	s := &Service{
		Dir:    t.TempDir(),
		Binary: fakeEnvCodex(t, homeA),
		CodexAccounts: func() []CodexAccount {
			return []CodexAccount{
				{ID: "default", Name: "Codex", Home: homeA, Main: true},
				{ID: "cx-second", Name: "Second", Home: homeB},
			}
		},
	}
	snap, err := s.Start(Request{Prompt: "a bird"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fin, _ := s.Wait(ctx, snap.ID)
	if fin.State != Done || len(fin.Images) != 1 {
		t.Fatalf("expected failover to second account, got %+v", fin)
	}
}

func TestNoEligibleCodexAccountRefusesStartAndHidesFromToolSchema(t *testing.T) {
	s := &Service{
		Dir:           t.TempDir(),
		CodexAccounts: func() []CodexAccount { return nil },
	}
	if _, err := s.Start(Request{Prompt: "a cat"}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("expected ErrBadRequest when no codex account is available, got %v", err)
	}
	js := string(jsvalue.Stringify(Tools{S: s}.Tools()[0], ""))
	if strings.Contains(js, `"account":`) {
		t.Fatalf("exhausted codex accounts should not be offered in schema: %s", js)
	}
	if !strings.Contains(js, "no available account") {
		t.Fatalf("expected schema to note Codex is unavailable: %s", js)
	}
}

func TestToolSchemaListsOnlyEligibleCodexAccounts(t *testing.T) {
	s := &Service{
		Dir: t.TempDir(),
		CodexAccounts: func() []CodexAccount {
			return []CodexAccount{{ID: "cx-personal", Name: "Мой личный", Home: "/tmp/h", Main: true}}
		},
	}
	js := string(jsvalue.Stringify(Tools{S: s}.Tools()[0], ""))
	if !strings.Contains(js, `"cx-personal"`) || strings.Contains(js, `"default"`) {
		t.Fatalf("expected only eligible account in schema: %s", js)
	}
}

func TestAntigravityProviderDoesNotRouteToHiggsfieldMedia(t *testing.T) {
	media := &fakeMedia{}
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "logo.png")
	if err := os.WriteFile(src, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Service{
		Dir:               t.TempDir(),
		AntigravityBinary: "/nonexistent/agy",
	}
	tools := Tools{
		S:        s,
		Media:    media,
		Readable: func(p string) bool { return p == src },
	}
	// Without source: must go to Antigravity (not Higgsfield media).
	out := tools.Call(context.Background(), ToolGenerate, jsvalue.NewObject("provider", "antigravity", "prompt", "white h"))
	if media.got != nil {
		t.Fatalf("provider=antigravity without source routed to media provider: %+v", media.got)
	}
	if text := toolText(out); !strings.Contains(text, "agy") {
		t.Fatalf("expected Antigravity failure from nonexistent binary, got %q", text)
	}
	// With source: must go to Antigravity (not refused as "changed by Codex only").
	out = tools.Call(context.Background(), ToolGenerate, jsvalue.NewObject("provider", "antigravity", "prompt", "white h", "source", src))
	if media.got != nil {
		t.Fatalf("provider=antigravity with source routed to media provider: %+v", media.got)
	}
	if text := toolText(out); strings.Contains(text, "changed by Codex") || !strings.Contains(text, "agy") {
		t.Fatalf("expected Antigravity run with source, got %q", text)
	}
}
