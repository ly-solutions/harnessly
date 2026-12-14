package main

import (
	"bytes"
	"encoding/json"
	"testing"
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
}
