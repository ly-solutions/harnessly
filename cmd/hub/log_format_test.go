package main

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func TestServerJSONLog(t *testing.T) {
	var out bytes.Buffer
	log := serverLogger(&out, "warn", "json")
	log.Info("ignored")
	log.Warn("machine_operation_failed", "http_status", 403)
	var line map[string]any
	if err := json.Unmarshal(out.Bytes(), &line); err != nil || line["level"] != "WARN" || line["http_status"] != float64(403) {
		t.Fatalf("invalid server log: %s", out.String())
	}
	ts, _ := line["@timestamp"].(string)
	if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
		t.Fatalf("invalid event timestamp: %v", err)
	}
	out.Reset()
	log.WithGroup("context").Warn("nested", "time", time.Unix(1, 0).UTC())
	var nested struct {
		Context struct {
			Time time.Time `json:"time"`
		} `json:"context"`
	}
	if err := json.Unmarshal(out.Bytes(), &nested); err != nil || nested.Context.Time.Unix() != 1 {
		t.Fatalf("nested field changed: %s", out.String())
	}
}
