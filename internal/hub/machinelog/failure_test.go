package machinelog

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestLogin(t *testing.T) {
	for _, tc := range []struct {
		msg, reason string
		status      int
	}{
		{"Вход не удался: Error logging in: device code request failed with status 403 Forbidden", "forbidden", 403},
		{"device code request failed with status 429 Too Many Requests", "rate_limited", 429},
		{"account/read: workspace routing discovery failed", "workspace_routing", 0},
		{"unknown 429", "failed", 0},
	} {
		var out bytes.Buffer
		log := slog.New(slog.NewJSONHandler(&out, nil))
		msg := tc.msg + " https://example.org?code=SECRET"
		l := hubproto.Login{State: hubproto.LoginFailed, Provider: "codex", Error: &msg, UserCode: &msg, URL: &msg, ID: msg, Status: &hubproto.AgentStatus{Version: &msg}}
		Login(log, store.Machine{ID: "m", AgentVersion: "v0.16.606"}, l)
		var got map[string]any
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got["reason"] != tc.reason || got["machine"] != "m" || got["agent_version"] != "v0.16.606" || strings.Contains(out.String(), "SECRET") {
			t.Fatal(out.String())
		}
		if tc.status != 0 && (got["stage"] != "device_code" || got["http_status"] != float64(tc.status)) {
			t.Fatal(out.String())
		}
		if tc.status == 0 && got["http_status"] != nil {
			t.Fatal(out.String())
		}
	}
}

func TestFailureOnly(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&out, nil))
	m := store.Machine{ID: "m", AgentVersion: "SECRET"}
	Login(log, m, hubproto.Login{State: hubproto.LoginWaiting})
	Login(log, m, hubproto.Login{State: hubproto.LoginCancelled})
	Check(log, m, "codex", hubproto.ProviderCheck{Verdict: hubproto.VerdictOK})
	Job(log, m, hubproto.Job{})
	if out.Len() != 0 {
		t.Fatal(out.String())
	}
	Relay(log, m, "SECRET", hubproto.OpLoginStart, httpx.New(409, "login_running", "SECRET"))
	Job(log, m, hubproto.Job{State: hubproto.JobFailed, Error: &hubproto.JobError{Message: "SECRET"}})
	Check(log, m, "codex", hubproto.ProviderCheck{Verdict: hubproto.VerdictNetwork, Via: "SECRET", Host: "SECRET"})
	if strings.Count(out.String(), "\n") != 3 || !strings.Contains(out.String(), `"hub_status":409`) || strings.Contains(out.String(), "SECRET") {
		t.Fatal(out.String())
	}
}
