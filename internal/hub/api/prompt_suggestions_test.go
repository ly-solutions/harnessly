package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
)

func TestPromptSuggestionsAPIAndRedaction(t *testing.T) {
	s := hubtest.New(t)
	alice := s.SignIn("alice@example.com")
	bob := s.SignIn("bob@example.com")

	// Build a synthetic GitHub-shaped token at runtime so gitleaks does not flag the test source.
	fakeTok := "ghp" + "_" + strings.Repeat("a", 36)
	r := alice.Do("POST", "/api/prompt-suggestions/events", map[string]any{
		"id":             "ps-api-1",
		"conversationId": "conv-1",
		"turnId":         "t-1",
		"surface":        "chat_reply",
		"source":         "small_model",
		"suggestedText":  "прогони тесты",
		"actualText":     "используй токен " + fakeTok + " и прогони тесты",
		"outcome":        "overridden",
		"dwellMs":        1500,
		"shownAt":        1000,
		"resolvedAt":     2500,
	})
	if r.Code != http.StatusOK {
		t.Fatalf("post event: %d %s", r.Code, r.String())
	}

	// Bob sees zero stats for Alice's events.
	rb := bob.Do("GET", "/api/prompt-suggestions/stats", nil)
	if rb.Code != http.StatusOK {
		t.Fatalf("bob stats: %d %s", rb.Code, rb.String())
	}
	var bobBody struct {
		Stats struct {
			Total int `json:"total"`
		} `json:"stats"`
	}
	rb.JSON(&bobBody)
	if bobBody.Stats.Total != 0 {
		t.Fatalf("expected bob stats total 0, got %d", bobBody.Stats.Total)
	}

	// Only the outcome metrics are stored, even for an older page.
	ra := alice.Do("GET", "/api/prompt-suggestions/stats", nil)
	if ra.Code != http.StatusOK {
		t.Fatalf("alice stats: %d %s", ra.Code, ra.String())
	}
	var aliceBody struct {
		Stats struct {
			Total      int `json:"total"`
			Impressed  int `json:"impressed"`
			Overridden int `json:"overridden"`
		} `json:"stats"`
		CalibratedThreshold float64 `json:"calibratedThreshold"`
	}
	ra.JSON(&aliceBody)
	if aliceBody.Stats.Total != 1 || aliceBody.Stats.Impressed != 1 || aliceBody.Stats.Overridden != 1 {
		t.Fatalf("unexpected alice stats: %+v", aliceBody.Stats)
	}
	if aliceBody.CalibratedThreshold <= 0 {
		t.Fatalf("expected positive calibrated threshold, got %v", aliceBody.CalibratedThreshold)
	}

	aliceUser, err := s.DB.S().UserByEmail(t.Context(), "alice@example.com")
	if err != nil {
		t.Fatalf("alice user: %v", err)
	}
	rows, err := s.DB.S().ListPromptSuggestions(t.Context(), aliceUser.ID, "conv-1", "", 0, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list rows: err=%v len=%d", err, len(rows))
	}
	if rows[0].ActualText != "" || rows[0].SuggestedText != "" {
		t.Fatal("prompt text persisted in telemetry")
	}

	// Target endpoint works even without Dot cases and returns an empty list.
	rt := alice.Do("GET", "/api/prompt-suggestions/target?projectId=harnessly", nil)
	if rt.Code != http.StatusOK {
		t.Fatalf("target: %d %s", rt.Code, rt.String())
	}
	var targetBody struct {
		Items []any `json:"items"`
	}
	rt.JSON(&targetBody)
	if targetBody.Items == nil {
		t.Fatalf("expected non-nil items array")
	}
}
