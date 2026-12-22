package hubsafe

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

func TestBrokerKeepsEachOwnerInTheirFolder(t *testing.T) {
	kv := secretstest.New()
	b := New(kv, "/harnessly/", []string{"shared/ci"})
	ctx := context.Background()
	if names, _, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsList}); err != nil || len(names) != 0 || names == nil {
		t.Fatalf("empty list: %v %v", names, err)
	}
	if _, _, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "gh-token", Data: map[string]string{"value": "v1"}}); err != nil {
		t.Fatal(err)
	}
	if kv.Data["harnessly/users/u1/gh-token"]["value"] != "v1" {
		t.Fatalf("stored at %v", kv.Data)
	}
	kv.Data["harnessly/users/u1/nested/x"] = map[string]string{"value": "n"}
	names, _, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsList})
	if err != nil || strings.Join(names, ",") != "gh-token" {
		t.Fatalf("list %v %v", names, err)
	}
	_, data, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsRead, Name: "gh-token"})
	if err != nil || data["value"] != "v1" {
		t.Fatalf("read %v %v", data, err)
	}
	if _, _, err := b.Do(ctx, "u2", hubproto.SecretsRequest{Op: hubproto.SecretsRead, Name: "gh-token"}); secrets.ReasonOf(err) != secrets.ReasonNotFound {
		t.Fatalf("another owner read it: %v", err)
	}
	if _, _, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsDelete, Name: "gh-token"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := kv.Data["harnessly/users/u1/gh-token"]; ok {
		t.Fatal("not deleted")
	}
}

func TestBrokerRefusesWhatLeavesTheFolder(t *testing.T) {
	kv := secretstest.New()
	kv.Data["harnessly/users/u2/gh-token"] = map[string]string{"value": "theirs"}
	kv.Data["shared/ci/deploy"] = map[string]string{"key": "ok"}
	kv.Data["other/x"] = map[string]string{"key": "no"}
	b := New(kv, "harnessly", []string{"shared/ci", "harnessly"})
	ctx := context.Background()
	for _, name := range []string{"", "../u2/gh-token", "a/b", "..", ".", "gh token", strings.Repeat("a", 300)} {
		for _, op := range []string{hubproto.SecretsRead, hubproto.SecretsWrite, hubproto.SecretsDelete} {
			req := hubproto.SecretsRequest{Op: op, Name: name, Data: map[string]string{"value": "x"}}
			if _, _, err := b.Do(ctx, "u1", req); secrets.ReasonOf(err) != secrets.ReasonBadName {
				t.Errorf("%s %q: %v", op, name, err)
			}
		}
	}
	for _, owner := range []string{"", "u1/../u2", "a/b", ".."} {
		if _, _, err := b.Do(ctx, owner, hubproto.SecretsRequest{Op: hubproto.SecretsList}); secrets.ReasonOf(err) != secrets.ReasonDenied {
			t.Errorf("owner %q: %v", owner, err)
		}
	}
	for _, p := range []string{"harnessly/users/u2/gh-token", "harnessly/users", "/harnessly/users/u2/gh-token/", "other/x", "shared/ci/../../other/x", "shared/cix/y"} {
		if _, _, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsRef, Path: p}); secrets.ReasonOf(err) != secrets.ReasonDenied {
			t.Errorf("ref %q: %v", p, err)
		}
	}
	if _, data, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsRef, Path: "shared/ci/deploy"}); err != nil || data["key"] != "ok" {
		t.Fatalf("ref: %v %v", data, err)
	}
	if _, _, err := New(kv, "harnessly", nil).Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsRef, Path: "shared/ci/deploy"}); secrets.ReasonOf(err) != secrets.ReasonDenied {
		t.Fatalf("a hub without reference folders let one through: %v", err)
	}
	if !New(kv, "harnessly", []string{"*"}).RefAllowed("other/x") || New(kv, "harnessly", []string{"*"}).RefAllowed("harnessly/users/u2/x") {
		t.Fatal("* must reach any path but the persons' folders")
	}
}

func TestBrokerWritesOneValueOfBoundedSize(t *testing.T) {
	b := New(secretstest.New(), "harnessly", nil)
	ctx := context.Background()
	for name, data := range map[string]map[string]string{
		"none":      nil,
		"other key": {"token": "x"},
		"two keys":  {"value": "x", "extra": "y"},
	} {
		if _, _, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "n", Data: data}); secrets.ReasonOf(err) != secrets.ReasonEmpty {
			t.Errorf("%s: %v", name, err)
		}
	}
	big := strings.Repeat("x", secrets.MaxValue+1)
	if _, _, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "n", Data: map[string]string{"value": big}}); secrets.ReasonOf(err) != secrets.ReasonTooLarge {
		t.Fatalf("too large: %v", err)
	}
	if _, _, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: "rotate"}); secrets.ReasonOf(err) != secrets.ReasonFailed {
		t.Fatalf("unknown op: %v", err)
	}
}

// A secret's limits lie beside its value; a machine of before, which writes the value alone, does not take them away.
func TestBrokerKeepsLimitsBesideTheValue(t *testing.T) {
	kv := secretstest.New()
	b := New(kv, "harnessly", nil)
	ctx := context.Background()
	write := func(data map[string]string) {
		t.Helper()
		if _, _, err := b.Do(ctx, "u1", hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "n", Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	write(map[string]string{"value": "v1", secrets.LimitsKey: `{"projects":["a"]}`})
	write(map[string]string{"value": "v2"})
	if got := kv.Data["harnessly/users/u1/n"]; got["value"] != "v2" || got[secrets.LimitsKey] != `{"projects":["a"]}` {
		t.Fatalf("stored %v", got)
	}
	write(map[string]string{"value": "v3", secrets.LimitsKey: `{}`})
	if got := kv.Data["harnessly/users/u1/n"]; got[secrets.LimitsKey] != `{}` {
		t.Fatalf("stored %v", got)
	}
}

// A write of a new name is refused when somebody took the name meanwhile, whatever else runs at the moment.
func TestBrokerGivesANewNameOnce(t *testing.T) {
	kv := secretstest.New()
	b := New(kv, "harnessly", nil)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			_, _, errs[i] = b.Do(context.Background(), "u1", hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "n", New: true,
				Data: map[string]string{"value": string(rune('a' + i))}})
		})
	}
	wg.Wait()
	won := -1
	for i, err := range errs {
		switch {
		case err == nil && won < 0:
			won = i
		case secrets.ReasonOf(err) != secrets.ReasonExists || err == nil:
			t.Fatalf("write %d: %v", i, err)
		}
	}
	if won < 0 || kv.Data["harnessly/users/u1/n"]["value"] != string(rune('a'+won)) {
		t.Fatalf("won %d, stored %v", won, kv.Data)
	}
	kv.Down = true
	if _, _, err := b.Do(context.Background(), "u1", hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "m", New: true,
		Data: map[string]string{"value": "x"}}); secrets.ReasonOf(err) != secrets.ReasonUnavailable {
		t.Fatalf("a server away reads as a free name: %v", err)
	}
}

// crossKV lets another replica of the hub write the path between this one's look and its write: they share the server and
// nothing in memory.
type crossKV struct {
	*secretstest.MemKV
	other string
}

func (c *crossKV) Read(ctx context.Context, p string) (map[string]string, error) {
	d, err := c.MemKV.Read(ctx, p)
	if v := c.other; v != "" {
		c.other = ""
		_ = c.MemKV.Write(context.Background(), p, map[string]string{secrets.ValueKey: v})
	}
	return d, err
}

// Two replicas look at a free name at once: the server refuses the later write, and nobody's value is lost.
func TestBrokersOfTwoReplicasGiveANewNameOnce(t *testing.T) {
	kv := &crossKV{MemKV: secretstest.New(), other: "machine-1"}
	_, _, err := New(kv, "harnessly", nil).Do(context.Background(), "u1", hubproto.SecretsRequest{Op: hubproto.SecretsWrite, Name: "deploy", New: true,
		Data: map[string]string{secrets.ValueKey: "machine-2"}})
	if err == nil || secrets.ReasonOf(err) != secrets.ReasonExists || kv.Data["harnessly/users/u1/deploy"][secrets.ValueKey] != "machine-1" {
		t.Fatalf("%v, stored %v", err, kv.Data)
	}
}
