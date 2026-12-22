package dot

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The person's message used to stay without a word when its run failed: no machine, a time limit, an agent that broke.
func TestFailedAnswerIsToldToThePerson(t *testing.T) {
	ctx := context.Background()
	type env struct {
		s   *Service
		now *time.Time
		run WorkerRun
	}
	ask := func(t *testing.T) env {
		s, _, now, _ := setupDot(t)
		m, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleUser, Body: "Что с оплатой?"})
		if err != nil {
			t.Fatal(err)
		}
		run, err := s.QueueRun(ctx, "u1", TriggerUserReply, SourceOwn, "reply:"+m.ID, "", "Что с оплатой?")
		if err != nil {
			t.Fatal(err)
		}
		return env{s, now, run}
	}
	answers := func(t *testing.T, e env) []Message {
		t.Helper()
		all, err := e.s.ListMessages(ctx, "u1", 20)
		if err != nil {
			t.Fatal(err)
		}
		var out []Message
		for _, m := range all {
			if m.Role == RoleDot {
				if "reply:"+m.ReplyTo != e.run.DedupeKey {
					t.Fatalf("not under the question: %+v", m)
				}
				out = append(out, m)
			}
		}
		return out
	}

	t.Run("no machine, then none at all", func(t *testing.T) {
		e := ask(t)
		for range 5 {
			*e.now = e.now.Add(WorkerTimeout + strandedRetryEvery + time.Minute)
			if err := e.s.DispatchQueued(ctx); err != nil {
				t.Fatal(err)
			}
		}
		got := answers(t, e)
		if len(got) != 2 || !strings.HasPrefix(got[0].Body, "Пока не могу ответить: ") || !strings.Contains(got[0].Body, "Отвечу сам") || !strings.HasPrefix(got[1].Body, "Не смог ответить: ") {
			t.Fatalf("%d answers: %+v", len(got), got)
		}
	})
	report := func(t *testing.T, e env, rep WorkerReport) {
		t.Helper()
		if _, err := e.s.d.DB.Exec(ctx, "UPDATE dot_worker_runs SET status=?, result_token_hash=? WHERE id=?", RunRunning, hashToken("tok"), e.run.ID); err != nil {
			t.Fatal(err)
		}
		rep.RunID, rep.ResultToken = e.run.ID, "tok"
		if _, err := e.s.HandleReport(ctx, rep); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("the agent broke", func(t *testing.T) {
		e := ask(t)
		report(t, e, WorkerReport{Error: "panic: /home/someone/secret"})
		got := answers(t, e)
		if len(got) != 1 || !strings.HasPrefix(got[0].Body, "Не смог ответить") || strings.Contains(got[0].Body, "panic") {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("no words", func(t *testing.T) {
		e := ask(t)
		report(t, e, WorkerReport{Quiet: true})
		if got := answers(t, e); len(got) != 1 || !strings.Contains(got[0].Body, "ответа не написал") {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("an answer", func(t *testing.T) {
		e := ask(t)
		report(t, e, WorkerReport{Body: "Оплата прошла."})
		if got := answers(t, e); len(got) != 1 || got[0].Body != "Оплата прошла." {
			t.Fatalf("%+v", got)
		}
	})
}
