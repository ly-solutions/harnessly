package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestV14ConditionalNoticeIsScopedToOneObject(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	for text, ref := range map[string]string{
		"По QA-84 подключись, только если проблема осталась": "QA-84",
		"Only when the build is red for DEP-12.":             "DEP-12",
		"Скажи, если что-то меняется в DEP-12":               "",
		"Только если придёт счёт":                            "",
		"QA-84 и DEP-12 только если просрочено":              "",
	} {
		r := v14Delta(t, text)
		p, ok := s.AssessmentPolicy(ctx, r, *now)
		if !ok || p.ConditionRef != ref {
			t.Fatalf("%q -> %+v", text, p)
		}
		if ref != "" && !strings.Contains(assessmentStep(r, 4, p), "harnessly dot search "+ref+" --need") {
			t.Error("did not offer a keyed search")
		}
	}
	for _, flag := range []string{"bot", "forwarded", "mine", "batch", "wake", "replay"} {
		r := v14Delta(t, "QA-84 только если срок прошёл")
		var e BusDeltaContext
		_ = json.Unmarshal([]byte(r.PromptContext), &e)
		switch flag {
		case "mine":
			e.Mine = true
		case "batch":
			e.Batch = []BusDeltaContext{{EventID: "x"}}
		case "replay":
			r.ID = replayWorkerPrefix + "x"
		case "wake":
			r.TriggerKind = TriggerWake
		default:
			e.Facts[flag] = "true"
		}
		b, _ := json.Marshal(e)
		r.PromptContext = string(b)
		if s.conditionRef(ctx, r) != "" {
			t.Errorf("%s was treated as a conditional request", flag)
		}
	}
}

func TestV14ConditionCannotUseAnotherAnswerOrTheRequest(t *testing.T) {
	for _, test := range []string{"none", "mixed", "same", "other", "typed", "linked", "forged", "quiet"} {
		t.Run(test, func(t *testing.T) {
			s, _, now, _ := setupDot(t)
			ctx := context.Background()
			r := v14Delta(t, "QA-84. Проверь сейчас, только если ошибка остаётся.")
			policy, _ := s.AssessmentPolicy(ctx, r, *now)
			quote := "Войти пока не могу"
			if test == "same" {
				quote = "только если ошибка остаётся"
			}
			source := "history"
			w := hubproto.Witness(r.ID, "QA-84. "+quote)
			switch test {
			case "mixed":
				w = hubproto.Witness(r.ID, "QA-84 ждут ответа", "QA-92. "+quote)
			case "other":
				w = hubproto.Witness(r.ID, "QA-92. "+quote)
			case "forged":
				w = hubproto.AnchoredWitness(r.ID, "QA-84", quote)
			case "linked":
				source = "journal"
				w = hubproto.AnchoredWitness(r.ID, "QA-84", quote)
			}
			if test != "none" {
				b, _ := json.Marshal(w)
				if _, err := s.RecordRunEvidence(ctx, RunEvidence{RunID: r.ID, UserID: r.UserID, SourceKind: source, ToolName: "source", Status: "ok", PayloadJSON: string(b)}); err != nil {
					t.Fatal(err)
				}
			}
			p := &dotreport.Review{Version: 14, SubjectRef: "QA-84", Card: "upsert", Notify: "normal", Quote: quote, Status: "verified", StopReason: "answered"}
			if test == "quiet" {
				p.Card = "quiet"
				p.Notify = "none"
			}
			req := WorkerReport{Body: "По QA-84 доступ не восстановлен", Urgent: true, AutoStartTask: true, RoutineArtifacts: []map[string]any{{"kind": dotreport.LayersKind, "layers": map[string]any{"review": p}}}}
			stop, err := s.checkCondition(ctx, r, *policy, &req)
			want := test == "typed" || test == "linked"
			if err != nil || req.Quiet == want || stop != (!want && test != "quiet") || !want && req.Urgent || test == "quiet" && req.AutoStartTask {
				t.Fatalf("stop %v quiet %v %v", stop, req.Quiet, err)
			}
		})
	}
}
