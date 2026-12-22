package secrets_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// noLimits is a hub of before: it takes a value alone.
type noLimits struct{ *secretstest.MemKV }

func (n noLimits) Write(ctx context.Context, p string, d map[string]string) error {
	if len(d) != 1 {
		return &secrets.Refusal{Reason: secrets.ReasonEmpty, Err: errors.New("write keeps one value")}
	}
	return n.MemKV.Write(ctx, p, d)
}

func TestCopyKeepsTheFileAndTakesNoName(t *testing.T) {
	kv := secretstest.New()
	s, r := followSafe(t, kv)
	if _, _, err := s.Local.PutAsked(secrets.Ask{Name: "limited", Project: "p", Origin: "https://a.example"}, "v"); err != nil {
		t.Fatal(err)
	}
	value, v, err := s.Local.Peek("limited")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Copy("", "limited", value, v); err != nil {
		t.Fatal(err)
	}
	if _, tv, err := r.Peek("limited"); err != nil || !secrets.SameLimits(v, tv) || tv.CreatedAt != v.CreatedAt {
		t.Fatalf("on the server: %+v %v", tv, err)
	}
	if !s.Local.Has("limited") {
		t.Fatal("the file lost its copy")
	}
	if err := r.Copy("", "limited", "other", v); secrets.ReasonOf(err) != secrets.ReasonExists {
		t.Fatalf("a taken name: %v", err)
	}
	// Replace says the limits also when there are none: the ones of before do not stay.
	if err := r.Replace("", "limited", "other", secrets.View{}); err != nil {
		t.Fatal(err)
	}
	if got, tv, err := r.Peek("limited"); err != nil || got != "other" || len(tv.Projects)+len(tv.Origins) != 0 {
		t.Fatalf("replaced: %+v %v", tv, err)
	}

	old := secrets.NewRemote(noLimits{secretstest.New()}, "me", t.TempDir())
	if err := old.Copy("", "limited", value, v); secrets.ReasonOf(err) != secrets.ReasonNoLimits || old.Has("limited") {
		t.Fatalf("a server that drops the limits: %v", err)
	}
	if err := old.Copy("", "open", "v", secrets.View{}); err != nil || !old.Has("open") {
		t.Fatalf("one without limits goes there: %v", err)
	}
}

func TestTheMachinesOwnNamesStayInTheFile(t *testing.T) {
	kv := secretstest.New()
	s, _ := followSafe(t, kv)
	for _, n := range []string{"tok", "mcp-m0123456789ab"} {
		if _, _, err := s.Local.Put(n, "here"); err != nil {
			t.Fatal(err)
		}
	}
	kv.Data["me/tok"] = map[string]string{"value": "there"}
	s.SetPlaces([]string{"tok", "mcp-m0123456789ab", "gone"}, nil)
	reveal := func(want string) {
		t.Helper()
		if got, err := s.Reveal([]string{"tok"}, secrets.Use{}); err != nil || got["tok"] != want {
			t.Fatalf("got %v %v, want %s", got, err, want)
		}
	}
	reveal("here")
	if list, err := s.List(); err != nil || len(list) != 2 || slices.ContainsFunc(list, func(v secrets.View) bool { return v.Where != secrets.WhereLocal }) {
		t.Fatalf("list %+v %v", list, err)
	}
	if _, err := s.Metadata("tok", nil, []string{"p"}); err != nil || kv.Data["me/tok"][secrets.LimitsKey] != "" {
		t.Fatalf("limits went to the server: %v", err)
	}
	if _, err := s.Metadata("tok", nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"tok", "mcp-m0123456789ab"} {
		if v, _, err := s.Put(n, "here-2"); err != nil || v.Where != secrets.WhereLocal {
			t.Fatalf("%s: %+v %v", n, v, err)
		}
	}
	if kv.Data["me/tok"]["value"] != "there" || kv.Data["me/mcp-m0123456789ab"] != nil {
		t.Fatal("a value of the machine went to the server")
	}
	// With the server away nobody knows whether the name is taken there: the value stays here.
	kv.Down = true
	if _, _, err := s.Put("tok", "here-3"); err != nil {
		t.Fatal(err)
	}
	kv.Down = false
	reveal("here-3")
	// Removed, it is the server's name again.
	if err := s.Remove("tok"); err != nil || kv.Data["me/tok"] == nil {
		t.Fatalf("remove: %v", err)
	}
	if s.Mine("tok") {
		t.Fatal("a removed one is still the machine's")
	}
	reveal("there")
}

// A new value of one that only the file has goes to the server, as any new secret does.
func TestANewValueOfAFreeNameGoesToTheServer(t *testing.T) {
	kv := secretstest.New()
	s, _ := followSafe(t, kv)
	if _, _, err := s.Local.Put("tok", "here"); err != nil {
		t.Fatal(err)
	}
	s.SetPlaces([]string{"tok"}, nil)
	if _, _, err := s.Put("tok", "new"); err != nil || kv.Data["me/tok"]["value"] != "new" || s.Local.Has("tok") {
		t.Fatalf("%v %v", err, kv.Data)
	}
}

func TestMachineBoundNames(t *testing.T) {
	for name, want := range map[string]bool{
		"mcp-m0123456789ab": true, "mcp-client-0123456789abcdef": true, "mcp-agent-tracker-key": true,
		"connector-cx0123456789ab": true, "connector-cx0123456789ab-token": true,
		"mcp-server-key": false, "connector-key": false, "conn-c1": false, "deploy": false,
	} {
		if got := secrets.MachineBound(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
		id, ok := secrets.MCPCredential(name)
		if service := name == "mcp-m0123456789ab"; ok != service || service && id != "m0123456789ab" {
			t.Errorf("%s: the service %q, %v", name, id, ok)
		}
	}
}

// A write under a lease is a write of this machine: the way back looks at when each was.
func TestASwapIsWrittenDownAsAWrite(t *testing.T) {
	kv := secretstest.New()
	_, r := followSafe(t, kv)
	kv.Data["me/shared"] = map[string]string{"value": "one"}
	if _, err := r.Lease("me", "shared", "holder", false); err != nil {
		t.Fatal(err)
	}
	if err := r.Swap("me", "shared", "holder", "two"); err != nil {
		t.Fatal(err)
	}
	if value, v, err := r.Peek("shared"); err != nil || value != "two" || v.UpdatedAt == 0 {
		t.Fatalf("%q, written at %d: %v", value, v.UpdatedAt, err)
	}
}

// What went to the server only stands by in the file: removed there, on this machine or another, it does not come back.
func TestACopyOfTheServersDoesNotComeToLife(t *testing.T) {
	kv := secretstest.New()
	s, _ := followSafe(t, kv)
	for _, n := range []string{"elsewhere", "here"} {
		if _, _, err := s.Local.Put(n, "old"); err != nil {
			t.Fatal(err)
		}
		kv.Data["me/"+n] = map[string]string{"value": "old"}
	}
	s.SetPlaces(nil, []string{"elsewhere", "here"})
	if err := s.Remove("here"); err != nil || s.Local.Has("here") || kv.Data["me/here"] != nil {
		t.Fatalf("removed here: %v", err)
	}
	delete(kv.Data, "me/elsewhere")
	if _, err := s.Reveal([]string{"elsewhere"}, secrets.Use{}); secrets.ReasonOf(err) != secrets.ReasonNotFound {
		t.Fatalf("a secret removed elsewhere is used from the file: %v", err)
	}
	if got, err := s.Reveal([]string{"local:elsewhere"}, secrets.Use{}); err != nil || got["local:elsewhere"] != "old" {
		t.Fatalf("the file lost its copy: %v", err)
	}
	if list, err := s.List(); err != nil || len(list) != 0 {
		t.Fatalf("listed: %+v %v", list, err)
	}
}

// An app's value put while the person's choice was carried out is not taken for the one that went.
func TestAnAppsValueJoinsOnlyAsItWasSeen(t *testing.T) {
	kv := secretstest.New()
	s, _ := followSafe(t, kv)
	const full = "app/tracker/token"
	uses := func(want string) {
		t.Helper()
		if got, err := s.Local.RevealApp("tracker", []string{"token"}); err != nil || got["token"] != want {
			t.Fatalf("the app gets %q %v, want %q", got["token"], err, want)
		}
	}
	put := func(v string) {
		t.Helper()
		if err := s.Local.PutApp("tracker", "token", v); err != nil {
			t.Fatal(err)
		}
	}
	put("v1")
	if err := s.Local.PartApps(full); err != nil {
		t.Fatal(err)
	}
	s.Local.Hold([]string{full})
	s.Local.SetShared(secrets.NewRemote(kv, "me", t.TempDir()))
	kv.Data["me/"+full] = map[string]string{"value": "v1"}
	put("v2")
	if ok, err := s.Local.JoinApp(full, "v1"); ok || err != nil {
		t.Fatalf("joined with another value: %v %v", ok, err)
	}
	uses("v2")
	if kv.Data["me/"+full]["value"] != "v1" {
		t.Fatal("a held value went to the server")
	}
	kv.Data["me/"+full] = map[string]string{"value": "v2"}
	if ok, err := s.Local.JoinApp(full, "v2"); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	put("v3")
	if kv.Data["me/"+full]["value"] != "v3" {
		t.Fatal("a joined one does not go to the server")
	}
	// Removed with the value kept aside: nothing of it comes back.
	if err := s.Local.TakeApp(full, "theirs"); err != nil {
		t.Fatal(err)
	}
	uses("v3") // the server's, as for any joined one
	if err := s.Local.RemoveApp("tracker", "token"); err != nil {
		t.Fatal(err)
	}
	if back, err := s.Local.ReturnApps(); err != nil || len(back) != 0 || s.Local.HasApp("tracker", "token") {
		t.Fatalf("a removed secret came back: %v %v", back, err)
	}
}
