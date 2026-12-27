package dot

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestReadRoutesPreserveConfiguredAccountsAndTextOnlySorting(t *testing.T) {
	run := WorkerRun{TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft}
	for _, tt := range []struct {
		name     string
		e        BusDeltaContext
		in, want []string
	}{
		{"text only", BusDeltaContext{EventID: "x", Summary: "lookup some other service"}, []string{"codex-exec", "gpt"}, []string{"codex-exec", "gpt"}},
		{"reference", BusDeltaContext{EventID: "x", Ref: "message"}, []string{"antigravity", "codex-exec", "claude", "gpt", "qwen"}, []string{"antigravity", "gpt", "codex-exec", "claude", "qwen"}},
		{"custom order", BusDeltaContext{EventID: "x", Ref: "message"}, []string{"qwen", "codex-exec", "gpt"}, []string{"qwen", "gpt", "codex-exec"}},
		{"already capable", BusDeltaContext{EventID: "x", Ref: "message"}, []string{"gpt", "codex-exec"}, []string{"gpt", "codex-exec"}},
		{"other providers only", BusDeltaContext{EventID: "x", Ref: "message"}, []string{"antigravity", "qwen"}, []string{"antigravity", "qwen"}},
		{"verified read", BusDeltaContext{EventID: "x", Stage: probeStage, Probe: &probeContext{Parent: "prev"}}, []string{"codex-exec", "gpt"}, []string{"gpt"}},
		{"verified read reversed", BusDeltaContext{EventID: "x", Stage: probeStage, Probe: &probeContext{Parent: "prev"}}, []string{"gpt", "codex-exec"}, []string{"gpt"}},
		{"work", BusDeltaContext{EventID: "x", Stage: "work"}, []string{"codex-exec", "gpt"}, []string{"gpt", "codex-exec"}},
	} {
		b, _ := json.Marshal(tt.e)
		run.PromptContext = string(b)
		original := slices.Clone(tt.in)
		if got := routesForReads(run, tt.in); !slices.Equal(got, tt.want) || !slices.Equal(tt.in, original) {
			t.Fatalf("%s: %v vs %v", tt.name, got, tt.want)
		}
		routine := run
		routine.TriggerKind = triggerRoutine
		if !slices.Equal(routesForReads(routine, tt.in), original) {
			t.Fatal("changed the user's routine")
		}
	}
}

func TestReadRoutesUseActualMachineCapabilities(t *testing.T) {
	for _, test := range []struct {
		name                 string
		chat, ref, exhausted bool
		want                 string
	}{
		{"read chat available", true, true, false, "gpt"},
		{"chat unavailable", false, true, false, "codex"},
		{"already self-contained", true, false, false, "codex"},
		{"exhausted account", true, true, true, "none"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, l, now, _ := setupDot(t)
			ctx := t.Context()
			l.online["m1"] = true
			l.codexExec = map[string]bool{"m1": true}
			l.loggedOut = map[string]bool{"m1": true}
			l.readOnlyTierFallback = map[string]bool{"m1": test.chat}
			if test.exhausted {
				if err := s.d.DB.S().PutProviderWindow(ctx, store.ProviderWindow{MachineID: "m1", Provider: hubproto.ProviderCodex, Window: "seven_day", UsedPct: 100, SampledAt: now.UnixMilli(), ResetsAt: now.Add(time.Hour).Unix()}); err != nil {
					t.Fatal(err)
				}
			}
			e := BusDeltaContext{Type: "chat.message", EventID: "x", Source: "telegram-account", Thread: "tg:8", At: now.Format(time.RFC3339), Summary: "Проверь, как работает форма"}
			if test.ref {
				e.Ref = "harnessly connector read local message chat=8 id=1"
			}
			run := routedEvent(t, s, e)
			if !s.saveFilterVerdict(ctx, run.ID, FilterVerdict{Passed: true, Rule: "addressed", P: 1}) {
				t.Fatal("admission")
			}
			if err := s.DispatchQueued(ctx); err != nil {
				t.Fatal(err)
			}
			if test.want == "none" {
				if len(l.calls) != 0 {
					t.Fatal("spent a depleted account")
				}
				return
			}
			if len(l.calls) != 1 {
				t.Fatalf("expected one launch, got %d", len(l.calls))
			}
			call := l.calls[0]
			if call["safetyMode"] != SafetyReadOnlyDraft || call["runId"] != run.ID {
				t.Fatal("wrong run or permissions")
			}
			if test.want == "gpt" {
				if call["backgroundRoute"] != "gpt" || strings.HasPrefix(call["prompt"].(string), codexRunPrompt) {
					t.Fatal("required read assigned to isolated execution")
				}
			} else if call["provider"] != hubproto.ProviderCodex || !strings.HasPrefix(call["prompt"].(string), codexRunPrompt) {
				t.Fatal("unexpected fallback")
			}
		})
	}
}
