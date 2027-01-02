package livesession

import (
	"strings"
	"testing"
)

func TestWithheldSnapshotSurvivesRenewal(t *testing.T) {
	task := Task{Goal: "Open the app", Entries: []Entry{
		{Kind: EntryAnswer, Text: "The blue project"},
		{Kind: EntryError, Text: "computer_snapshot: protected: Private-field check incomplete. Window data withheld. PRIVATE"},
		{Kind: EntryRefresh},
	}}
	resumed := continuePrompt(task, "")
	for _, prompt := range []string{SystemPrompt, resumed} {
		for _, rule := range []string{"Leave transient checks to Desktop", "Do not retry the snapshot", "computer_list_apps once",
			"never window titles or fields", "cannot verify an in-app action", "task_finish with outcome failed"} {
			if !strings.Contains(prompt, rule) {
				t.Errorf("missing rule %q", rule)
			}
		}
	}
	if strings.Contains(resumed, "PRIVATE") || strings.Contains(resumed, "begin with computer_snapshot") ||
		!strings.Contains(resumed, "answer: The blue project") {
		t.Fatalf("unsafe renewal: %s", resumed)
	}

	// A later successful observation supersedes the earlier missing frame.
	task.Entries = append(task.Entries, Entry{Kind: EntryLook})
	if strings.Contains(continuePrompt(task, ""), "last snapshot was withheld") {
		t.Fatal("a stale refusal survived a successful observation")
	}
}

func TestRefusalNeverMeansAnotherSendOrApproval(t *testing.T) {
	for _, rule := range []string{"never resend a message", "Never replace device approval with task_ask",
		"Never ask again for a detail already supplied", "Never work around background_only", "Never ask for a password"} {
		if !strings.Contains(SystemPrompt, rule) {
			t.Errorf("missing rule %q", rule)
		}
	}
	asked := WakeText(Task{State: StateNeedsInput, Question: "Which project?"})
	if !strings.Contains(asked, "computer_task_reply") || !strings.Contains(asked, "Never infer consent") {
		t.Errorf("invalid question handoff: %s", asked)
	}
	stopped := WakeText(Task{State: StateStopped, Reason: ReasonFailed, Summary: "Window unavailable"})
	if !strings.Contains(stopped, "Window unavailable") || !strings.Contains(stopped, "Do not retry the task") {
		t.Errorf("invalid refusal handoff: %s", stopped)
	}
}
