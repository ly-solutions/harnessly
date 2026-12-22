package usagefeed

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func spoolLine(t *testing.T, rec hubproto.UsageRecord) string {
	t.Helper()
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

func TestSpoolRecordsGoToTheOutbox(t *testing.T) {
	r := newRig(t)
	r.spool = filepath.Join(r.dir, "runtime", "v2", SpoolFile)
	r.ident = func(p string) Identity {
		if p == hubproto.ProviderClaude {
			return Identity{AccountRef: "claude:acct", AuthMode: "subscription"}
		}
		return Identity{}
	}
	r.open()
	if err := os.MkdirAll(filepath.Dir(r.spool), 0o700); err != nil {
		t.Fatal(err)
	}
	call := hubproto.UsageRecord{Kind: hubproto.UsageCall, Call: &hubproto.UsageCallFact{Provider: "claude", MsgKey: "s1:r1", SessionKey: "live/lt_1", Model: "sonnet", Input: 3, Output: 7}}
	sess := hubproto.UsageRecord{Kind: hubproto.UsageSession, Session: &hubproto.UsageSessionFact{Provider: "claude", SessionKey: "live/lt_1", ParentKey: "chat-session", Via: hubproto.ViaLive, Origin: hubproto.OriginLive, StartedAt: 1}}
	// A record of a kind the spool does not carry is skipped, and so is the half of a line still being written.
	window := hubproto.UsageRecord{Kind: hubproto.UsageWindow, Window: &hubproto.UsageWindowFact{Provider: "claude"}}
	body := spoolLine(t, call) + spoolLine(t, window) + spoolLine(t, sess) + `{"kind":"call","call":{"provider":"claude","msgKey":"s1:r2"`
	if err := os.WriteFile(r.spool, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := r.pass(); n != 2 {
		t.Fatalf("wrote %d", n)
	}
	calls, sessions := kinds(r.all())
	if len(calls) != 1 || calls[0].MsgKey != "s1:r1" || calls[0].Input != 3 {
		t.Fatalf("%+v", calls)
	}
	if len(sessions) != 1 || sessions[0].Via != hubproto.ViaLive || sessions[0].ParentKey != "chat-session" || sessions[0].AccountRef != "claude:acct" {
		t.Fatalf("%+v", sessions[0])
	}
	if n := r.pass(); n != 0 {
		t.Fatalf("copied again: %d", n)
	}
	// The line ends: it is copied now, once, also after a restart of the agent.
	f, _ := os.OpenFile(r.spool, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`,"sessionKey":"live/lt_1"}}` + "\n")
	f.Close()
	r.open()
	if n := r.pass(); n != 1 {
		t.Fatalf("wrote %d", n)
	}
	// A spool made anew is read from its start.
	if err := os.WriteFile(r.spool, []byte(spoolLine(t, hubproto.UsageRecord{Kind: hubproto.UsageCall, Call: &hubproto.UsageCallFact{Provider: "codex", MsgKey: "th:tu:1"}})), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := r.pass(); n != 1 {
		t.Fatalf("wrote %d", n)
	}
}
