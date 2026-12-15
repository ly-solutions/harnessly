package dot

import (
	"context"
	"testing"
	"time"
)

// Closing a case suspends its schedule, even when a legacy row only
// changed the header or only changed the phase. The marks remain undoable.
func TestV14ClosedCasesKeepHistoryOutOfCurrentSchedules(t *testing.T) {
	for _, variant := range []string{"resolved", "cancelled", "header", "phase", "merged"} {
		t.Run(variant, func(t *testing.T) {
			s, _, now, _ := setupDot(t)
			ctx := context.Background()
			c := newCase(t, s, "Original appointment")
			peer := newCase(t, s, "Independent task")
			stamp := now.Add(24 * time.Hour).UnixMilli()
			add := func(id string, mark CaseMark) {
				t.Helper()
				if _, _, err := s.UpsertMark(ctx, "u1", id, mark, "test", ""); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []string{c.ID, peer.ID} {
				add(id, CaseMark{Kind: MarkDeadline, Label: "Zeta deadline", At: now.Add(time.Hour).UnixMilli()})
				add(id, CaseMark{Kind: MarkEvent, Label: "Zeta meeting", At: stamp, EndAt: now.Add(26 * time.Hour).UnixMilli()})
				add(id, CaseMark{Kind: MarkAwaiting, Label: "Zeta reply", AwaitDir: "out", AwaitFrom: "colleague", At: now.UnixMilli(), WaitMs: 3600000})
			}
			attn, waiting, why, until := AttnWaitsMe, "me", "review", now.Add(4*time.Hour).UnixMilli()
			if _, err := s.patchCaseState(ctx, s.d.DB, c.ID, 0, casePatch{Attention: &attn, WaitingOn: &waiting, AttentionWhy: &why, AttentionTill: &until}); err != nil {
				t.Fatal(err)
			}
			before, err := s.InspectNodeContext(ctx, "u1", NodeCase, c.ID)
			if err != nil || len(before.Marks) != 3 || len(before.OpenQuestions) == 0 {
				t.Fatalf("expected live conflict, %d/%d %v", len(before.Marks), len(before.OpenQuestions), err)
			}
			switch variant {
			case "resolved", "cancelled":
				err = s.SetCasePhase(ctx, "u1", c.ID, variant, "done", "test", "person", 0)
			case "header":
				_, err = s.d.DB.Exec(ctx, `UPDATE dot_watch_items SET status=? WHERE id=?`, StatusDone, c.ID)
			case "phase":
				_, err = s.d.DB.Exec(ctx, `UPDATE dot_case_state SET phase=? WHERE case_id=?`, PhaseResolved, c.ID)
			case "merged":
				_, err = s.d.DB.Exec(ctx, `UPDATE dot_case_state SET merged_into=? WHERE case_id=?`, peer.ID, c.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			*now = now.Add(2 * time.Hour)
			if err := s.TickCaseMarks(ctx); err != nil {
				t.Fatal(err)
			}
			check := func(id string, want int) {
				t.Helper()
				node, err := s.InspectNodeContext(ctx, "u1", NodeCase, id)
				if err != nil || len(node.Marks) != want || len(node.OpenQuestions) != 0 || len(node.Collisions) != 0 {
					t.Fatalf("marks=%d questions=%d collisions=%d err=%v", len(node.Marks), len(node.OpenQuestions), len(node.Collisions), err)
				}
			}
			check(c.ID, 0)
			check(peer.ID, 3)
			recall, err := s.RecallHub(ctx, "u1", "Zeta", "")
			if err != nil || len(recall.Items) != 3 {
				t.Fatalf("recall %+v %v", recall, err)
			}
			for _, h := range recall.Items {
				if h.CaseID != peer.ID {
					t.Fatal("inactive mark returned")
				}
			}
			lines, err := s.EveningLines(ctx, "u1", *now)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range lines {
				if line.CaseID == c.ID {
					t.Fatal("closed case in evening list")
				}
			}
			if variant == "merged" {
				return
			}
			got := caseOf(t, s, c.ID)
			ts := got.Time
			if got.WakeAt != 0 || got.State.WaitingOn != "" || got.State.Attention != AttnClosed || len(got.Marks) != 3 || len(ts.History) != 3 || ts.Next != nil || len(ts.Timeline)+len(ts.Overdue)+len(ts.Unanswered)+len(ts.DueSoon)+len(ts.Overlaps) > 0 || ts.Alarm != 0 {
				t.Fatalf("inactive case still has plans %+v", ts)
			}
			for _, m := range got.Marks {
				if m.Status != MarkFuture {
					t.Fatal("an inactive mark was changed")
				}
			}
			if variant == "resolved" || variant == "cancelled" {
				var closeID string
				for _, l := range got.Log {
					if l.Kind == "close" {
						closeID = l.ID
						break
					}
				}
				if closeID == "" {
					t.Fatal("no log of close")
				}
				if err := s.UndoCaseLog(ctx, "u1", closeID, "person"); err != nil {
					t.Fatal(err)
				}
				back := caseOf(t, s, c.ID)
				if back.State.Attention != attn || back.State.WaitingOn != waiting || back.State.AttentionWhy != why || len(back.Time.Timeline) != 3 || len(back.Time.Unanswered) != 1 || len(back.Time.Overdue) != 1 {
					t.Fatal("undo did not restore time and attention")
				}
			}
		})
	}
}
