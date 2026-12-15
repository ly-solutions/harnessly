package hlcli

import (
	"strings"
	"testing"
)

func TestManagementHelp(t *testing.T) {
	for key, want := range map[string]string{"help": "invites/link", "guide": "hubsdk.Submit", "catalog": "GET POST /api/machines/{machine}/debug"} {
		r := runWith(t, t.TempDir(), nil, "", "hub", key)
		if r.code != 0 || !strings.Contains(r.out, want) {
			t.Errorf("%s: %s", key, r.errs)
		}
	}
	r := runWith(t, t.TempDir(), nil, "", "hub", "call", "POST", "/api/auth/device/approve", "{}")
	if r.code == 0 || !strings.Contains(r.errs, "unsupported") {
		t.Fatal(r)
	}
}

func TestManagementInvitationSyntax(t *testing.T) {
	for _, prefix := range [][]string{nil, {"--body"}} {
		args := append([]string{"hub", "call", "POST", "/api/spaces/SPACE/invites/link"}, prefix...)
		r := runWith(t, t.TempDir(), nil, "", append(args, `{"days":2,"maxUses":1,"teamId":"TEAM"}`)...)
		if !strings.Contains(r.errs, "linked machine") {
			t.Fatal(r)
		}
	}
}
