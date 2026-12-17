package dot

import "testing"

func TestReplayOutcomesShowMessagesAndFailures(t *testing.T) {
	r := Replay{Events: []ReplayEvent{
		{Status: RunSkipped},
		{Status: RunQueued},
		{Status: RunFailed, Note: "Машина не запустила воркер прогона"},
		{Status: RunDone, Importance: 4, Message: &Message{Body: "Оплата лежит"}},
	}}
	got := r.Outcomes()
	if len(got) != 2 || got[0].Note != "Машина не запустила воркер прогона" || got[1].Message != "Оплата лежит" || got[1].Importance != 4 {
		t.Fatalf("outcomes: %+v", got)
	}
}
