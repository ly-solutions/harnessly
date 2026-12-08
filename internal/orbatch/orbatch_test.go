package orbatch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestABatchIsSentWaitedForAndRead(t *testing.T) {
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/batches":
			raw := map[string]json.RawMessage{}
			_ = json.NewDecoder(r.Body).Decode(&raw)
			if r.Header.Get("Authorization") != "Bearer k" || string(raw["model"]) != `"m"` || raw["requests"] == nil {
				http.Error(w, "bad", 400)
				return
			}
			_, _ = w.Write([]byte(`{"id":"b1","status":"validating"}`))
		case r.URL.Path == "/v1/batches/b1":
			polls++
			st := "in_progress"
			if polls > 1 {
				st = "completed"
			}
			_, _ = w.Write([]byte(`{"id":"b1","status":"` + st + `","usage":{"prompt_tokens":10,"completion_tokens":2,"cost":0.001}}`))
		case r.URL.Path == "/v1/batches/b1/results":
			if r.URL.Query().Get("cursor") == "" {
				_, _ = w.Write([]byte(`{"data":[{"custom_id":"x","response":{"status_code":200,"body":{"choices":[{"message":{"content":"да"}}]}}}],"has_more":true,"next_cursor":"c2"}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"custom_id":"y","error":{"message":"refused"}}],"has_more":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Key: func(context.Context) (string, error) { return "k", nil }, Poll: time.Millisecond}
	res, u, err := c.Run(context.Background(), "m", ChatCompletions, []Request{{CustomID: "x", Body: map[string]any{}}, {CustomID: "y", Body: map[string]any{}}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if txt, err := res["x"].Text(); err != nil || txt != "да" {
		t.Fatalf("x: %q %v", txt, err)
	}
	if _, err := res["y"].Text(); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("y: %v", err)
	}
	if u.Cost != 0.001 || u.PromptTokens != 10 {
		t.Fatalf("usage %+v", u)
	}
	polls = -5
	_, _, err = Client{BaseURL: srv.URL, Key: c.Key, Poll: time.Hour}.Wait(context.Background(), "b1", time.Millisecond)
	if !errors.Is(err, ErrNotDone) {
		t.Fatalf("a late batch: %v", err)
	}
}
