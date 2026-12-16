package files

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestJSONEscapesMarkup(t *testing.T) {
	w := httptest.NewRecorder()
	const value = "<name>&"
	WriteJSON(w, httptest.NewRequest(http.MethodGet, "/", nil), http.StatusOK, Object{{"value", value}})
	var got map[string]string
	if strings.Contains(w.Body.String(), "<") || json.Unmarshal(w.Body.Bytes(), &got) != nil || got["value"] != value || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("response was not escaped JSON")
	}
}
