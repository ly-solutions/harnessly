package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalJSONEscapesMarkup(t *testing.T) {
	const content = "<title> & text"
	w := httptest.NewRecorder()
	reply(w, http.StatusOK, map[string]string{"value": content})
	var out map[string]string
	if strings.Contains(w.Body.String(), "<") || w.Header().Get("X-Content-Type-Options") != "nosniff" || json.Unmarshal(w.Body.Bytes(), &out) != nil || out["value"] != content {
		t.Fatal("expected escaped, round-trippable JSON")
	}
}
