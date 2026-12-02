package proxy_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/proxy"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestInboxNoticeRingsOnlyTheOwnerAndPushesThroughTheirMachine(t *testing.T) {
	key := "triage-" + strings.Repeat("k", 40)
	s := hubtest.New(t, withWorkspace, fleetOn, hubtest.Env("HUB_LAUNCH_TOKEN", launchKey), hubtest.Env("HUB_INBOX_TRIAGE_TOKEN", key))
	var mu sync.Mutex
	var rang []string
	s.Hub.Proxy.UseBell(func(_ context.Context, _, email, k, title, _, link string) bool {
		mu.Lock()
		defer mu.Unlock()
		rang = append(rang, email+"|"+k+"|"+title+"|"+link)
		return true
	})
	owner := s.SignIn("owner@example.com")
	space, _ := owner.NewSpace("Owner")
	var pushed atomic.Int32
	app := http.NewServeMux()
	app.Handle("/", pageRuntime("Acme"))
	app.HandleFunc("POST /api/acme"+hubproto.InboxNoticeSuffix, func(w http.ResponseWriter, r *http.Request) {
		pushed.Add(1)
		var got hubproto.InboxNoticeInput
		if json.NewDecoder(r.Body).Decode(&got) != nil || got.Title != "Срочно: прод" || r.Header.Get("Cookie") != "hl_runtime=fixture-grant" {
			t.Error("runtime received the wrong notice or credential")
		}
		_, _ = io.WriteString(w, `{"sent":2}`)
	})
	a := owner.Machine(space, app)
	a.Handle(hubproto.OpInboxTriageGrant, func(hubtest.Call) (any, error) {
		return hubproto.SessionGrant{CookieName: "hl_runtime", Token: "fixture-grant"}, nil
	})
	body := map[string]string{"person": "owner@example.com", "machineId": a.MachineID, "key": "item-1",
		"title": "Срочно: прод", "text": "Дежурный: упала оплата", "link": "https://inbox.example.com/i/1"}
	post := func(key string) hubtest.Resp {
		return owner.Do("POST", "/api/platform/inbox/notice", body, "Authorization", "Bearer "+key)
	}
	if got := post(launchKey); got.Code != 403 {
		t.Fatalf("launch credential: %s", got)
	}
	body["link"] = "javascript:alert(1)"
	if got := post(key); got.Code != 400 {
		t.Fatalf("bad link: %s", got)
	}
	body["link"] = "https://inbox.example.com/i/1"
	// Switch off: the bell still rings, nothing reaches the machine.
	if got := post(key); got.Code != 200 || !strings.Contains(string(got.Body), `"push":0`) || pushed.Load() != 0 {
		t.Fatalf("switch off: %s", got)
	}
	if got := owner.Do("PUT", "/api/admin/switches", map[string]any{"feature": "inbox-triage", "enabled": true, "person": "owner@example.com", "machineId": a.MachineID}); got.Code != 204 {
		t.Fatalf("switch: %s", got)
	}
	if got := post(key); got.Code != 200 || !strings.Contains(string(got.Body), `"push":2`) || pushed.Load() != 1 {
		t.Fatalf("notice: %s", got)
	}
	mu.Lock()
	if len(rang) != 2 || rang[1] != "owner@example.com|inbox:item-1|Срочно: прод|https://inbox.example.com/i/1" {
		t.Fatalf("bell: %v", rang)
	}
	mu.Unlock()
	body["person"] = "nobody@example.com"
	if got := post(key); got.Code != 404 {
		t.Fatalf("unknown person: %s", got)
	}
	body["person"] = "owner@example.com"
	for i := 2; i < proxy.InboxNoticesPerHour; i++ {
		post(key)
	}
	if got := post(key); got.Code != 429 {
		t.Fatalf("over the hour's budget: %s", got)
	}
}
