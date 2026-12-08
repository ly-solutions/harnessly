package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// The labelled set of the question queue: internal/agenteval/testdata/dotask/queue.json, made by its
// gen_queue.py — sequences of questions, ticks, replies and silence at given moments (midnight MSK, nights, the
// evening slot), each with what must come out. The queue is code, so the set runs with the unit tests.
func TestQuestionQueueEval(t *testing.T) {
	raw, err := os.ReadFile("../../agenteval/testdata/dotask/queue.json")
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Variants []struct {
			Scenario string `json:"scenario"`
			Steps    []struct {
				At   time.Time `json:"at"`
				Op   string    `json:"op"`
				Text string    `json:"text"`
				Q    json.RawMessage
			} `json:"steps"`
			Expect struct {
				Ticks     []int             `json:"ticks"`
				Status    map[string]string `json:"status"`
				Answers   map[string]string `json:"answers"`
				Ack       *bool             `json:"ack"`
				Knowledge []struct {
					Subject, Contains string
					Confidence        float64
				} `json:"knowledge"`
			} `json:"expect"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	pass, total := map[string]int{}, map[string]int{}
	var failures []string
	for i, v := range set.Variants {
		var bad []string
		t.Run(fmt.Sprintf("%s/%d", v.Scenario, i), func(t *testing.T) {
			s, _, now, _ := setupDot(t)
			ctx := context.Background()
			var ids []string
			var ticks []int
			lastMsg := ""
			acked := false
			for _, st := range v.Steps {
				*now = st.At.UTC()
				switch st.Op {
				case "ask":
					var in struct {
						Text, Subject, Case, Default, Why string
						Tried                             []string
						Urgent                            bool
					}
					_ = json.Unmarshal(st.Q, &in)
					q, err := s.EnqueueQuestion(ctx, "u1", Question{Text: in.Text, Subject: in.Subject, CaseID: in.Case, Default: in.Default,
						Why: in.Why, Tried: in.Tried, Urgent: in.Urgent})
					if err != nil {
						t.Fatal(err)
					}
					ids = append(ids, q.ID)
				case "tick":
					s.questionSweep.Store(0)
					s.tickQuestions(ctx)
					n := 0
					qs, _ := s.queryQuestions(ctx, `user_id = ? AND asked_at = ?`, "u1", now.UnixMilli())
					for _, q := range qs {
						n++
						lastMsg = q.MessageID
					}
					ticks = append(ticks, n)
				case "reply":
					_, acked = s.answerFromReply(ctx, "u1", lastMsg, st.Text)
				case "answer":
					var k int
					_ = json.Unmarshal(st.Q, &k)
					if _, err := s.AnswerQuestion(ctx, "u1", ids[k], "нет, он из подрядчиков", "cli"); err != nil {
						bad = append(bad, "answer: "+err.Error())
					}
				}
			}
			if fmt.Sprint(ticks) != fmt.Sprint(v.Expect.Ticks) {
				bad = append(bad, fmt.Sprintf("ticks %v, want %v", ticks, v.Expect.Ticks))
			}
			for k, want := range v.Expect.Status {
				var n int
				_, _ = fmt.Sscan(k, &n)
				q, err := s.getQuestion(ctx, "u1", ids[n])
				if err != nil || q.Status != want {
					bad = append(bad, fmt.Sprintf("q%d %s (%s), want %s", n, q.Status, q.Reason, want))
				}
			}
			for k, want := range v.Expect.Answers {
				var n int
				_, _ = fmt.Sscan(k, &n)
				q, _ := s.getQuestion(ctx, "u1", ids[n])
				if q.Answer != want && shortAnswer(q.Answer) != want {
					bad = append(bad, fmt.Sprintf("q%d answer %q, want %q", n, q.Answer, want))
				}
			}
			if v.Expect.Ack != nil && acked != *v.Expect.Ack {
				bad = append(bad, fmt.Sprintf("ack %v, want %v", acked, *v.Expect.Ack))
			}
			known, _ := s.ListKnowledge(ctx, "u1", 50)
			for _, want := range v.Expect.Knowledge {
				found := false
				for _, k := range known {
					if subjectKey(k.Subject) == subjectKey(want.Subject) && strings.Contains(k.Text, want.Contains) && k.Confidence == want.Confidence {
						found = true
					}
				}
				if !found {
					bad = append(bad, fmt.Sprintf("knowledge %s/%q/%.1f missing in %+v", want.Subject, want.Contains, want.Confidence, known))
				}
			}
		})
		total[v.Scenario]++
		if len(bad) == 0 {
			pass[v.Scenario]++
		} else {
			failures = append(failures, fmt.Sprintf("%s/%d: %s", v.Scenario, i, strings.Join(bad, "; ")))
		}
	}
	var names []string
	for n := range total {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		t.Logf("%-22s %d/%d", n, pass[n], total[n])
	}
	for i, f := range failures {
		if i == 25 {
			break
		}
		t.Error(f)
	}
}
