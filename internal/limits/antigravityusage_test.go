package limits

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

const sampleAgyUsageJSON = `{
  "status": "SUCCESS",
  "command": {
    "name": "usage",
    "data": {
      "groups": [
        {
          "name": "Gemini Models",
          "buckets": [
            {"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.84868139, "reset_time": "2026-12-09T00:47:45Z"},
            {"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.89034378, "reset_time": "2026-12-02T22:12:47Z"}
          ]
        },
        {
          "name": "Claude and GPT models",
          "buckets": [
            {"id": "3p-weekly", "window": "weekly", "remaining_fraction": 1, "reset_time": "1970-01-01T00:00:00Z"},
            {"id": "3p-5h", "window": "5h", "remaining_fraction": 1, "reset_time": "1970-01-01T00:00:00Z"}
          ]
        }
      ]
    }
  }
}`

func TestParseAntigravityUsage(t *testing.T) {
	now := float64(1796244000)
	data, err := ParseAntigravityUsage([]byte(sampleAgyUsageJSON), now)
	if err != nil {
		t.Fatalf("ParseAntigravityUsage: %v", err)
	}
	if data["source"] != SourceAntigravityUsage {
		t.Fatalf("source = %v", data["source"])
	}
	five, _ := object(data["five_hour"])
	week, _ := object(data["seven_day"])
	if five == nil || five["used_percentage"] != float64(11) {
		t.Fatalf("five_hour = %#v", five)
	}
	if week == nil || week["used_percentage"] != float64(15) {
		t.Fatalf("seven_day = %#v", week)
	}
	if extra, _ := data["extra"].([]any); len(extra) != 2 {
		t.Fatalf("both untouched Claude windows should be shown: %#v", extra)
	} else {
		for i, kind := range []string{"seven_day", "five_hour"} {
			item, _ := object(extra[i])
			w, _ := object(item["window"])
			if item["kind"] != kind || w["reset_unknown"] != true || w["used_percentage"] != 0.0 {
				t.Fatalf("invalid untouched window: %#v", item)
			}
		}
	}

	// Untouched primary buckets (1970 reset_time, 100% remaining) still produce valid future windows,
	// and an active 3p weekly bucket appears as an extra window for Claude models.
	mixed := `{
	  "status": "SUCCESS",
	  "command": {
	    "name": "usage",
	    "data": {
	      "groups": [
	        {"name": "Gemini Models", "buckets": [
	          {"id": "gemini-5h", "window": "5h", "remaining_fraction": 1, "reset_time": "1970-01-01T00:00:00Z"},
	          {"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 1, "reset_time": "1970-01-01T00:00:00Z"}
	        ]},
	        {"name": "Claude and GPT models", "buckets": [
	          {"id": "3p-weekly", "window": "weekly", "remaining_fraction": 0.72, "reset_time": "2026-12-09T00:00:00Z"}
	        ]}
	      ]
	    }
	  }
	}`
	d2, err := ParseAntigravityUsage([]byte(mixed), now)
	if err != nil {
		t.Fatalf("mixed: %v", err)
	}
	if w, _ := object(d2["five_hour"]); w == nil || w["used_percentage"] != float64(0) || num(w["resets_at"]) <= now {
		t.Fatalf("untouched five_hour = %#v", w)
	}
	extra, _ := d2["extra"].([]any)
	if len(extra) != 1 {
		t.Fatalf("expected 1 extra window, got %#v", extra)
	}
	e0, _ := object(extra[0])
	if e0["title"] != "Claude" || e0["id"] != "3p-weekly" {
		t.Fatalf("extra[0] = %#v", e0)
	}
	if _, err := ParseAntigravityUsage([]byte(`{"status":"ERROR","error":"not signed in"}`), now); err == nil {
		t.Fatal("expected error for ERROR status")
	}
}

func TestPollAntigravityUsageAndHistoryRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cache := &Cache{File: filepath.Join(dir, "rate-limits.json")}
	histFile := filepath.Join(dir, "limits-history.jsonl")
	now := float64(1796244000)

	run := func(_ context.Context, _ string, _ []string) ([]byte, error) {
		return []byte(sampleAgyUsageJSON), nil
	}
	written, err := PollAntigravityUsageOnce(context.Background(), "/fake/agy", run, cache, func() float64 { return now })
	if err != nil {
		t.Fatalf("PollAntigravityUsageOnce: %v", err)
	}
	got := cache.Read()["antigravity"]
	if got == nil {
		t.Fatal("antigravity entry missing from cache.Read()")
	}
	h := &History{File: histFile}
	if err := h.Record(written, now); err != nil {
		t.Fatalf("History.Record: %v", err)
	}
	if err := RotateHistory(histFile, now); err != nil {
		t.Fatalf("RotateHistory: %v", err)
	}
	reader := &HistoryReader{File: histFile}
	recs := reader.Read(now)
	samples := SamplesOf(recs, "antigravity", "five_hour")
	if len(samples) != 1 || samples[0].U != 11 {
		t.Fatalf("history samples = %+v", samples)
	}
}

func TestAntigravityBin(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agy := filepath.Join(binDir, "agy")
	if err := os.WriteFile(agy, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := AntigravityBin("", home); got != agy {
		t.Fatalf("AntigravityBin local = %q, want %q", got, agy)
	}
	if got := AntigravityBin(agy, ""); got != agy {
		t.Fatalf("AntigravityBin explicit = %q, want %q", got, agy)
	}
}
