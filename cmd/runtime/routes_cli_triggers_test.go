package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

func TestCLIConnectorPresetsAndTriggerDryRun(t *testing.T) {
	dir := t.TempDir()
	d := deps{DataDir: dir}

	rec := httptest.NewRecorder()
	cliConnectorPresets(rec, d)
	if rec.Code != http.StatusOK {
		t.Fatalf("presets status %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Webhooks []cliPresetItem `json:"webhooks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode presets: %v", err)
	}
	if len(out.Webhooks) < 3 {
		t.Fatalf("expected built-in webhook presets, got %+v", out.Webhooks)
	}

	svc := connectorsFor(d)
	byOf := func(*http.Request) connectors.By { return connectors.By{Conv: "tab-test", Title: "Test"} }

	// Dry-run standalone webhook returns plan without creating a proposal.
	reqBody := bytes.NewBufferString(`{"webhook":"gitlab","params":{"target":"acme/app","service":"https://git.example.com"},"dryRun":true}`)
	req := httptest.NewRequest(http.MethodPost, "/api/cli/connectors/trigger", reqBody)
	rec = httptest.NewRecorder()
	cliConnectorTrigger(rec, req, d, svc, byOf)
	if rec.Code != http.StatusOK {
		t.Fatalf("dryRun status %d: %s", rec.Code, rec.Body.String())
	}
	var dry struct {
		DryRun bool   `json:"dryRun"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dry); err != nil || !dry.DryRun || dry.Name == "" {
		t.Fatalf("unexpected dryRun body: %s", rec.Body.String())
	}

	// Missing --why is refused with 400.
	req = httptest.NewRequest(http.MethodPost, "/api/cli/connectors/trigger",
		bytes.NewBufferString(`{"webhook":"gitlab","params":{"target":"acme/app"}}`))
	rec = httptest.NewRecorder()
	cliConnectorTrigger(rec, req, d, svc, byOf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing why: got %d, want 400", rec.Code)
	}

	// With --why and wait=0, creates a waiting confirmation card proposal in the chat.
	req = httptest.NewRequest(http.MethodPost, "/api/cli/connectors/trigger",
		bytes.NewBufferString(`{"webhook":"gitlab","params":{"target":"acme/app"},"why":"Watch CI","wait":0}`))
	rec = httptest.NewRecorder()
	cliConnectorTrigger(rec, req, d, svc, byOf)
	if rec.Code != http.StatusOK {
		t.Fatalf("propose status %d: %s", rec.Code, rec.Body.String())
	}
	var prop struct {
		Proposal struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"proposal"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prop); err != nil || prop.Proposal.ID == "" || prop.Proposal.State != "waiting" {
		t.Fatalf("unexpected proposal body: %s", rec.Body.String())
	}
}
