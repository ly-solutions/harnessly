package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/clients/hubsdk"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
)

// A closed cluster uses an observe link. The local user can request a
// reviewed operation without opening an inbound connection to the runtime.
func TestManagementObserve(t *testing.T) {
	s := hubtest.New(t)
	owner := s.SignIn("owner@example.com")
	space, _ := owner.NewSpace("Example")
	m := owner.Machine(space, nil)
	a := &Agent{cfg: Config{LocalTokenHeader: "X-Local", Home: t.TempDir()}, localToken: "test"}
	a.hub = newHub(a, hubMachine(s, m), t.TempDir(), true)
	send := func(body, token string) hubsdk.Response {
		r := httptest.NewRequest(http.MethodPost, ManagementRoute, strings.NewReader(body))
		r.Header.Set("X-Local", token)
		w := httptest.NewRecorder()
		a.handler(w, r)
		if token != "test" {
			if w.Code != 403 {
				t.Fatalf("missing token: %d", w.Code)
			}
			return hubsdk.Response{}
		}
		var out hubsdk.Response
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return out
	}
	const body = `{"calls":[{"method":"GET","path":"/api/me"}]}`
	send(body, "")
	p := send(body, "test")
	if p.State != "pending" || p.ID == "" {
		t.Fatal(p)
	}
	if r := owner.Do("POST", "/api/management/review?id="+p.ID, map[string]bool{"allow": true}); r.Code != 200 {
		t.Fatal(r)
	}
	out := send(`{"id":"`+p.ID+`"}`, "test")
	if out.State != "done" || len(out.Results) != 1 || out.Results[0].Status != 200 || !strings.Contains(string(out.Results[0].Body), owner.ID) {
		t.Fatal(out)
	}
}
