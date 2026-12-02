package settings

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func patchConfigRoute(t *testing.T) (*Store, func(body string) (int, string)) {
	t.Helper()
	dir := t.TempDir()
	store := &Store{DataDir: dir, ConfigFile: filepath.Join(dir, "config.json")}
	routes := Routes(Config{Store: store, LayoutKey: "layout", DefaultsKey: "launchDefaults"})
	return store, func(body string) (int, string) {
		r := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		status, v, _ := routes[0].Compute(r)
		raw, _ := v.(json.RawMessage)
		return status, string(raw)
	}
}

func TestPatchConfigUIVersion(t *testing.T) {
	store, patch := patchConfigRoute(t)
	for _, version := range []string{"next", "legacy"} {
		if status, _ := patch(`{"uiVersion":"` + version + `"}`); status != 200 {
			t.Fatalf("%s: %d", version, status)
		}
		if got, _ := store.ConfigObject().Get("uiVersion"); got != version {
			t.Fatalf("stored %v, want %s", got, version)
		}
	}
	for _, bad := range []string{`"beta"`, `""`, `null`, `1`, `true`} {
		if status, body := patch(`{"uiVersion":` + bad + `}`); status != 400 || body != `{"error":"uiVersion must be one of: legacy, next."}` {
			t.Fatalf("%s: %d %s", bad, status, body)
		}
	}
	// A refused value leaves the saved one as it was.
	if got, _ := store.ConfigObject().Get("uiVersion"); got != "legacy" {
		t.Fatalf("after refusals %v", got)
	}
}

func TestPatchConfigDeveloperMode(t *testing.T) {
	store, patch := patchConfigRoute(t)
	if status, _ := patch(`{"developerMode":true}`); status != 200 {
		t.Fatalf("on: %d", status)
	}
	if got, _ := store.ConfigObject().Get("developerMode"); got != true {
		t.Fatalf("stored %v", got)
	}
	if status, body := patch(`{"developerMode":"yes"}`); status != 400 || !strings.Contains(body, "developerMode") {
		t.Fatalf("bad: %d %s", status, body)
	}
	if got, _ := store.ConfigObject().Get("developerMode"); got != true {
		t.Fatalf("after refusal %v", got)
	}
}

// The voice assistant switch is kept beside the other voice settings and must be a boolean.
func TestPatchConfigVoiceAssistant(t *testing.T) {
	store, patch := patchConfigRoute(t)
	if status, _ := patch(`{"voiceSettings":{"engine":"auto"}}`); status != 200 {
		t.Fatalf("seed: %d", status)
	}
	if status, _ := patch(`{"voiceSettings":{"voiceAssistant":false}}`); status != 200 {
		t.Fatalf("off: %d", status)
	}
	voice, _ := store.ConfigObject().Get("voiceSettings")
	o, ok := voice.(interface{ Get(string) (any, bool) })
	if !ok {
		t.Fatalf("voiceSettings %T", voice)
	}
	if got, _ := o.Get("voiceAssistant"); got != false {
		t.Fatalf("stored %v", got)
	}
	if got, _ := o.Get("engine"); got != "auto" {
		t.Fatalf("merge lost engine: %v", got)
	}
	if status, _ := patch(`{"voiceSettings":{"voiceAssistant":"yes"}}`); status != 400 {
		t.Fatalf("bad: %d", status)
	}
}
