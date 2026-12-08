package antigravity

import (
	"context"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents/agentstest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func fakeAgy(statusLine string, exit int) string {
	code := "0"
	if exit != 0 {
		code = "1"
	}
	return `
case "$1" in
  --version) echo "1.5.25" ;;
  usage) echo "` + statusLine + `"; exit ` + code + ` ;;
esac
`
}

func TestStatus(t *testing.T) {
	tests := []struct {
		name      string
		script    string
		installed bool
		login     string
		mode      string
	}{
		{"missing", "", false, hubproto.LoggedOut, ""},
		{"signed out", fakeAgy("not logged in", 1), true, hubproto.LoggedOut, ""},
		{"logged in", fakeAgy("Gemini Models	Weekly Limit Remaining	98%", 0), true, hubproto.LoggedIn, hubproto.AuthSubscription},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := agentstest.New(t)
			if tc.script != "" {
				r.Script("agy", tc.script)
			}
			st := Status(context.Background(), r.Checker, r.EnvDir)
			if st.Provider != hubproto.ProviderAntigravity || st.Installed != tc.installed || st.Login != tc.login {
				t.Fatalf("%+v", st)
			}
			if tc.mode != "" && (st.AuthMode == nil || *st.AuthMode != tc.mode) {
				t.Fatalf("auth mode: %+v", st)
			}
			if tc.installed && (st.Version == nil || *st.Version != "1.5.25") {
				t.Fatalf("version: %+v", st)
			}
		})
	}
}
