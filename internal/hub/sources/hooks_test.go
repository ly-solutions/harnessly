package sources_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	_ "github.com/ly-solutions/harnessly/internal/connectors/webhook" // the webhook connector a managed webhook runs
	"github.com/ly-solutions/harnessly/internal/hookauth"
	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// Scenarios of stage 4 (docs/hub/sources.md «Вебхуки»): the hub takes a managed webhook, checks it, keeps the body in
// its spool and answers 202; the holder consumes it in its commit.

const hookSecret = "s3cret-of-the-service"

// hookRig is a rig whose owner keeps the webhook's signing secret in the hub's safe; its machines read their fields of
// it from the hub as the runtime does.
func hookRig(t *testing.T, opts ...hubtest.Option) *rig {
	t.Helper()
	kv := secretstest.New()
	opts = append([]hubtest.Option{hubtest.Env("HUB_FEATURES_FORCE", "secrets.vault"), hubtest.WithOptions(func(o *api.Options) { o.SafeKV = kv })}, opts...)
	r := newRig(t, opts...)
	r.prep = func(mc *machine) {
		mc.m.ConnField = func(context.Context, string, string) (string, error) { return hookSecret, nil }
	}
	return r
}

// hookConn makes a managed webhook connection of a preset with its secret kept in the owner's safe.
func (r *rig) hookConn(preset string, extra map[string]string) (sources.Connection, sources.Source) {
	r.t.Helper()
	cfg := map[string]string{"connector": "webhook", "preset": preset, sources.SafePrefix + "secret": "hook-secret"}
	for k, v := range extra {
		cfg[k] = v
	}
	return r.connectionWith(cfg, `{}`)
}

// putSecret writes the signing secret into the owner's safe through a machine of theirs.
func (r *rig) putSecret(mc *machine) {
	r.t.Helper()
	if code, e := r.safeCall(mc.ag, hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "hook-secret", Data: map[string]string{"value": hookSecret}}); code != http.StatusOK {
		r.t.Fatalf("writing the secret: %d %s", code, e)
	}
}

func sign(body []byte) string {
	m := hmac.New(sha256.New, []byte(hookSecret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// post sends a request to a webhook address of the hub and gives the status and the answer.
func (r *rig) post(path string, body []byte, header map[string]string) (int, string) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.s.URL+"/api/platform/automations/hook"+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func (r *rig) hookPath(src sources.Source) string {
	return "/t/" + src.ID + "/" + hookauth.RouteToken(hookSecret, src.ID)
}

// github posts a GitHub issue event with this delivery id, signed.
func (r *rig) github(src sources.Source, delivery string, n int) (int, string) {
	body := []byte(`{"action":"opened","issue":{"number":` + itoa(n) + `,"title":"issue","html_url":"https://example.com/i"},"repository":{"full_name":"o/r"},"sender":{"login":"x"}}`)
	return r.post(r.hookPath(src), body, map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": delivery, "X-Hub-Signature-256": sign(body)})
}

func itoa(n int) string { return strconv.Itoa(n) }

func (r *rig) spooled(source string) int {
	var n int
	_ = r.s.DB.QueryRow(context.Background(), `SELECT COUNT(*) FROM hook_spool WHERE source_id = ?`, source).Scan(&n)
	return n
}

// Scenario: the holder's machine is off — the webhook is taken (202), and once the machine is back its event arrives,
// exactly one; the same delivery sent again makes no second event.
func TestWebhookWhileTheHolderIsAwayArrivesOnce(t *testing.T) {
	r := hookRig(t)
	c, src := r.hookConn(hookauth.PresetGitHub, nil)
	a := r.machine("")
	r.putSecret(a)
	r.bound(c, a)
	a.crash()
	a.ag.Close()
	if code, _ := r.github(src, "d-1", 1); code != http.StatusAccepted {
		t.Fatalf("status %d, want 202 with the holder away", code)
	}
	if code, _ := r.github(src, "d-1", 1); code != http.StatusAccepted {
		t.Fatalf("a repeat: status %d, want 202", code)
	}
	if n := r.spooled(src.ID); n != 1 {
		t.Fatalf("%d bodies spooled, want 1 (the repeat is the same delivery)", n)
	}
	if n := len(r.events(c.ID)); n != 0 {
		t.Fatalf("%d events before the holder took the body", n)
	}
	a.ag.Connect()
	a.start(a.dir)
	a.beat()
	r.eventually("the event of the body", func() bool { return len(r.events(c.ID)) == 1 })
	r.eventually("the body consumed", func() bool { return r.spooled(src.ID) == 0 })
	// The same delivery once more, after it was consumed: still no second event.
	if code, _ := r.github(src, "d-1", 1); code != http.StatusAccepted {
		t.Fatalf("a late repeat: status %d", code)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(r.events(c.ID)); n != 1 || r.spooled(src.ID) != 0 {
		t.Fatalf("%d events, %d spooled after a late repeat, want 1 and 0", n, r.spooled(src.ID))
	}
	e := r.events(c.ID)[0]
	if e.Owner != r.owner.ID || e.Type != "webhook.received" || e.Facts["kind"] == "" {
		t.Fatalf("event %+v", e)
	}
}

// Scenario: the hub restarts between the body's write and the commit — nothing is lost and nothing doubles.
func TestHubRestartBetweenSpoolAndCommit(t *testing.T) {
	r := hookRig(t)
	c, src := r.hookConn(hookauth.PresetGitHub, nil)
	a := r.machine("")
	r.putSecret(a)
	r.bound(c, a)
	a.hub.setDown(true) // the holder takes nothing yet
	for i := 1; i <= 3; i++ {
		if code, _ := r.github(src, "r-"+itoa(i), i); code != http.StatusAccepted {
			t.Fatalf("delivery %d: %d", i, code)
		}
	}
	r.s.Restart()
	r.svc = r.s.Hub.Sources
	r.svc.LeadSince(r.s.Clock.Now().Add(-time.Hour))
	a.ag.Connect()
	a.hub.setDown(false)
	a.beat()
	r.eventually("three events", func() bool { return len(r.events(c.ID)) == 3 })
	r.eventually("the spool empty", func() bool { return r.spooled(src.ID) == 0 })
	for ext, n := range exts(r.events(c.ID)) {
		if n != 1 {
			t.Fatalf("event %s %d times", ext, n)
		}
	}
}

// Scenario: a wrong signature, a wrong token and a source that is not there are the same 401 without words.
func TestWrongSignatureIs401WithoutDetails(t *testing.T) {
	r := hookRig(t)
	_, src := r.hookConn(hookauth.PresetGitHub, nil)
	a := r.machine("")
	r.putSecret(a)
	body := []byte(`{"action":"opened"}`)
	for name, tc := range map[string]struct {
		path string
		sig  string
	}{
		"signature": {r.hookPath(src), "sha256=" + hex.EncodeToString(make([]byte, 32))},
		"token":     {"/t/" + src.ID + "/" + hookauth.RouteToken("another", src.ID), sign(body)},
		"source":    {"/t/src_nothere/" + hookauth.RouteToken(hookSecret, "src_nothere"), sign(body)},
	} {
		code, ans := r.post(tc.path, body, map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": "w-" + name, "X-Hub-Signature-256": tc.sig})
		if code != http.StatusUnauthorized || ans != `{"ok":false}` {
			t.Errorf("%s: %d %s, want 401 {\"ok\":false}", name, code, ans)
		}
	}
	if n := r.spooled(src.ID); n != 0 {
		t.Fatalf("%d bodies of refused requests spooled", n)
	}
}

// Scenario: the machine's old address, an alias of the source the hub took over, works — for good, and even with the
// machine gone.
func TestOldAddressIsAnAlias(t *testing.T) {
	r := hookRig(t)
	c, src := r.hookConn(hookauth.PresetGitHub, nil)
	a := r.machine("")
	r.putSecret(a)
	r.bound(c, a)
	const local = "cx0123456789ab"
	if err := r.svc.AddHookAlias(context.Background(), a.ag.MachineID, local, src.ID); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"action":"opened","issue":{"number":7,"title":"t"},"repository":{"full_name":"o/r"}}`)
	h := map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": "alias-1", "X-Hub-Signature-256": sign(body)}
	if code, _ := r.post("/m/"+a.ag.MachineID+"/"+local, body, h); code != http.StatusAccepted {
		t.Fatalf("the alias: %d, want 202", code)
	}
	r.eventually("the event by the alias", func() bool { return len(r.events(c.ID)) == 1 })
	h["X-Hub-Signature-256"] = sign([]byte("other"))
	h["X-GitHub-Delivery"] = "alias-2"
	if code, _ := r.post("/m/"+a.ag.MachineID+"/"+local, body, h); code != http.StatusUnauthorized {
		t.Fatalf("a wrong signature by the alias: %d, want 401", code)
	}
}

// Scenario: an organization keeps no bodies — without the holder online the sender gets 503 and nothing is kept; with
// it, the request goes to the holder at once and its event arrives.
func TestNoSpoolPolicy(t *testing.T) {
	r := hookRig(t, hubtest.Env("HUB_FEATURES_FORCE", "secrets.vault,hooks.nospool"))
	c, src := r.hookConn(hookauth.PresetGitHub, nil)
	a := r.machine("")
	r.putSecret(a)
	r.bound(c, a)
	if code, _ := r.github(src, "n-1", 1); code != http.StatusAccepted {
		t.Fatalf("holder online: %d, want 202", code)
	}
	r.eventually("the event passed through", func() bool { return len(r.events(c.ID)) == 1 })
	a.crash()
	a.ag.Close()
	r.eventually("the holder is offline", func() bool { return r.s.Hub.Registry.Get(a.ag.MachineID) == nil })
	if code, _ := r.github(src, "n-2", 2); code != http.StatusServiceUnavailable {
		t.Fatalf("holder away: %d, want 503", code)
	}
	if n := r.spooled(src.ID); n != 0 {
		t.Fatalf("%d bodies kept under the policy", n)
	}
}

// a service without a delivery id (Alertmanager) — a quick retry of the same body is the same delivery, the
// same alert sent again after the window, or the alert firing anew, is a new event.
func TestAlertRepeatIsNotADuplicate(t *testing.T) {
	r := hookRig(t)
	c, src := r.hookConn(hookauth.PresetAlertmanager, nil)
	a := r.machine("")
	r.putSecret(a)
	r.bound(c, a)
	alert := func(startsAt string) []byte {
		return []byte(`{"status":"firing","alerts":[{"status":"firing","fingerprint":"fp1","startsAt":"` + startsAt + `","labels":{"alertname":"Down","severity":"critical"},"annotations":{"summary":"down"}}]}`)
	}
	h := map[string]string{"Authorization": "Bearer " + hookSecret}
	for i := 0; i < 2; i++ {
		if code, _ := r.post(r.hookPath(src), alert("2026-11-28T10:00:00Z"), h); code != http.StatusAccepted {
			t.Fatalf("send %d: %d", i, code)
		}
	}
	r.eventually("one event of the alert", func() bool { return len(r.events(c.ID)) == 1 })
	// A new firing of the same alert: a new event at once.
	if code, _ := r.post(r.hookPath(src), alert("2026-11-28T11:00:00Z"), h); code != http.StatusAccepted {
		t.Fatalf("new firing: %d", code)
	}
	r.eventually("the new firing", func() bool { return len(r.events(c.ID)) == 2 })
	// The same body again after the retry window: the service sent it again on purpose.
	r.s.Clock.Advance(sources.SeenBody + time.Minute)
	if code, _ := r.post(r.hookPath(src), alert("2026-11-28T10:00:00Z"), h); code != http.StatusAccepted {
		t.Fatalf("repeat after the window: %d", code)
	}
	r.eventually("the repeat after the window", func() bool { return len(r.events(c.ID)) == 3 })
}

// A body that does not parse is consumed all the same and counted as a skip; a commit naming another source's body is
// refused.
func TestUnparsedBodyIsASkipAndForeignIDsAreRefused(t *testing.T) {
	r := hookRig(t)
	c, src := r.hookConn(hookauth.PresetJSON, nil)
	a := r.machine("")
	r.putSecret(a)
	r.bound(c, a)
	_, other := r.hookConn(hookauth.PresetJSON, nil) // bound nowhere: its bodies wait
	h := map[string]string{"Authorization": "Bearer " + hookSecret, "Content-Type": "application/x-www-form-urlencoded"}
	if code, _ := r.post(r.hookPath(src), []byte("a=1&b=2"), h); code != http.StatusAccepted {
		t.Fatalf("form body: %d", code)
	}
	r.eventually("the body consumed", func() bool { return r.spooled(src.ID) == 0 })
	r.eventually("a skip counted", func() bool {
		var skips int64
		_ = r.s.DB.QueryRow(context.Background(), `SELECT skips FROM source_state WHERE source_id = ?`, src.ID).Scan(&skips)
		return skips == 1
	})
	if n := len(r.events(c.ID)); n != 0 {
		t.Fatalf("%d events of an unparsed body", n)
	}
	// Another source's body in a frame of this one.
	if code, _ := r.post(r.hookPath(other), []byte(`{"title":"x"}`), map[string]string{"Authorization": "Bearer " + hookSecret, "X-Delivery-Id": "o-1"}); code != http.StatusAccepted {
		t.Fatalf("other source: %d", code)
	}
	var foreign string
	_ = r.s.DB.QueryRow(context.Background(), `SELECT id FROM hook_spool WHERE source_id = ?`, other.ID).Scan(&foreign)
	st := r.state(src.ID)
	b := r.binding(c.ID)
	cm := hubproto.Commit{Connection: c.ID, Epoch: b.Epoch, Source: src.ID, BaseSeq: st.Seq, State: hubproto.FrameState{Cursor: st.Cursor}, SpoolIDs: []string{foreign}}
	cm.CommitID = hubproto.CommitIDSpool(cm.BaseSeq, nil, cm.State, cm.SpoolIDs, nil)
	res, err := r.svc.Commit(context.Background(), a.ag.MachineID, cm)
	if err != nil {
		t.Fatal(err)
	}
	if res.Result != hubproto.CommitInvalid || r.spooled(other.ID) != 1 {
		t.Fatalf("a foreign body: %+v, %d left, want invalid and the body kept", res, r.spooled(other.ID))
	}
}
