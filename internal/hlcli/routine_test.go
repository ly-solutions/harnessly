package hlcli

import "testing"

func TestRoutineSetPreservesOtherSettings(t *testing.T) {
	body, err := routineBody([]string{"--autonomy", "draft", "--to", "doc"}, nil, false, func() (map[string]any, error) {
		return map[string]any{
			"budgetUsd": 15, "long": true, "words": "понедельник",
			"delivery": map[string]any{"when": "always", "channels": []string{"notice"}},
			"gateJs":   "() => ({decision:'skip'})",
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	settings := body["routine"].(map[string]any)
	if settings["autonomy"] != "draft" || settings["budgetUsd"] != 15 || settings["long"] != true ||
		settings["words"] != "понедельник" || settings["gateJs"] == nil {
		t.Fatalf("edited routine lost configuration: %+v", settings)
	}
	delivery := settings["delivery"].(map[string]any)
	if delivery["when"] != "always" || delivery["channels"].([]string)[0] != "doc" {
		t.Fatalf("edited delivery lost configuration: %+v", delivery)
	}
}

func TestRoutineCreateContinueUsesCurrentChat(t *testing.T) {
	f := newFake(t)
	r := f.run(t, "hs-me", "routine", "create", "--name", "Daily check", "--cron", "0 10 * * *",
		"--prompt", "Check the rollout", "--context", "continue")
	if r.code != 0 {
		t.Fatalf("create failed: %s", r.errs)
	}
	call := f.last()
	if call.Path != "/api/cli/routines" || call.Body["routine"].(map[string]any)["chatId"] != "t-1" {
		t.Fatalf("unexpected routine request: %+v", call)
	}
}
