package extproviders

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// Two machines had an account of one name before the lists, so both name one secret. The one that never read the list
// (switched off, or refused by the hub) does not know that the other's account is shared: what it does to its own
// leaves the key where it is.
func TestSharedKeyOutlivesAMachineThatKnowsNoList(t *testing.T) {
	const ref = "provider-deepseek-key"
	for how, does := range map[string]func(b *box){
		"removed while off":       func(b *box) { b.on = false; must(b.t, b.svc.Remove("deepseek")) },
		"a new key while off":     func(b *box) { b.on = false; b.patch("deepseek", Patch{Key: ptr("value-two-1")}) },
		"the key taken while off": func(b *box) { b.on = false; b.patch("deepseek", Patch{Key: ptr("")}) },
		"removed while refused": func(b *box) {
			b.hub.who = &secrets.Refusal{Reason: secrets.ReasonDenied}
			if err := b.shared.Sync(context.Background()); secrets.ReasonOf(err) != secrets.ReasonDenied {
				b.t.Fatal(err)
			}
			must(b.t, b.svc.Remove("deepseek"))
		},
	} {
		kv := secretstest.New()
		a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
		kv.Data["p1/"+ref] = map[string]string{"value": "value-one-1"}
		for _, m := range []*box{a, b} {
			m.before(old("deepseek", "DeepSeek", site, ref, 100))
		}
		a.sync()
		does(b)
		a.sync()
		if a.value(ref) != "value-one-1" || a.key("DeepSeek") != "value-one-1" {
			t.Errorf("%s: the other machine's key is %q", how, a.value(ref))
		}
	}
	// A key only this account can have goes with it, whatever is known of the list.
	kv := secretstest.New()
	b := machine(t, kv, "p1")
	b.on = false
	p := b.add("Mine", site, "value-mine-1")
	must(t, b.svc.Remove(p.ID))
	if b.value(p.KeyRef) != "" {
		t.Error("the key of an account nobody else has was left")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Switched off, a key typed here is this machine's: the others read theirs. Switched on again, the later change goes
// to all of them, as every change does.
func TestSharedKeyTypedWhileOffStaysHere(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	p := a.add("Demo", site, "value-one-1")
	a.sync()
	b.sync()
	b.on = false
	b.patch(b.called("Demo").ID, Patch{Key: ptr("value-two-1")})
	if a.key("Demo") != "value-one-1" || b.key("Demo") != "value-two-1" || a.value(p.KeyRef) != "value-one-1" {
		t.Fatalf("the others read %q, this machine %q", a.key("Demo"), b.key("Demo"))
	}
	a.sync()
	b.on = true
	*b.at += 10_000
	b.sync()
	a.sync()
	if a.key("Demo") != "value-two-1" {
		t.Fatalf("switched on again: %q", a.key("Demo"))
	}
}

// One secret that cannot be used holds its own account and says why; the rest goes and comes.
func TestSharedOneBadSecretHoldsItsOwnAccount(t *testing.T) {
	const ref = "provider-old-key"
	for how, c := range map[string]struct {
		does   func(b *box)
		reason string
	}{
		"the file's key is lost": {func(b *box) {
			b.secretHere(ref, "value-old-1")
			must(b.t, os.Remove(filepath.Join(filepath.Dir(b.svc.Store.Dir), "key")))
		}, StayKeyLost},
		"limited to a project in the hub": {func(b *box) {
			hub := b.safe.Primary.(*secrets.Remote)
			if _, _, err := hub.Put(ref, "value-old-1"); err != nil {
				b.t.Fatal(err)
			}
			if _, err := hub.Metadata(ref, nil, []string{"/src/app"}); err != nil {
				b.t.Fatal(err)
			}
		}, StayProjects},
		"limited to a project in the file": {func(b *box) {
			b.secretHere(ref, "value-old-1")
			if _, err := b.safe.Local.Metadata(ref, nil, []string{"/src/app"}); err != nil {
				b.t.Fatal(err)
			}
		}, StayProjects},
		"the hub fails on it": {func(b *box) {
			b.hub.Data["p1/"+ref] = map[string]string{"value": "value-old-1"}
			b.hub.fail = func(op, path string) error {
				if op == "read" && path == "p1/"+ref {
					return &secrets.Refusal{Reason: secrets.ReasonFailed}
				}
				return nil
			}
		}, StayKeyLost},
	} {
		kv := secretstest.New()
		a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
		a.add("Other", "https://other.example.com", "value-other-1")
		a.sync()
		b.before(old("old", "Old", site, ref, 100), Provider{ID: "bare", Name: "Bare", BaseURL: "https://bare.example.com", API: APIOpenAI, CreatedAt: 100, UpdatedAt: 100})
		c.does(b)
		b.sync()
		b.sync()
		a.sync()
		if names(b.list()) != "Bare,Old,Other" || names(a.list()) != "Bare,Other" {
			t.Errorf("%s: here %s, there %s", how, names(b.list()), names(a.list()))
		}
		if got := reasons(b.shared.State().Here); got != "Old:"+c.reason {
			t.Errorf("%s: %s", how, got)
		}
		if b.called("Old").KeyRef != ref || b.called("Old").SharedID != "" {
			t.Errorf("%s: the account changed: %+v", how, b.called("Old"))
		}
	}
}

// An account of two secrets, the second of which cannot travel: the first one's copy in this machine's file stays, for
// the account goes on reading it.
func TestSharedAHeldAccountKeepsItsKeyHere(t *testing.T) {
	kv := secretstest.New()
	a, b := machine(t, kv, "p1"), machine(t, kv, "p1")
	a.before(old("demo", "Demo", site, "provider-demo-key", 50))
	a.secretHere("provider-demo-key", "value-one-1")
	a.sync()
	p := old("demo", "Demo", "https://two.example.com", "provider-demo-key", 100)
	p.Env = []EnvVar{{Name: "EXTRA_TOKEN", Secret: true, Ref: "nowhere"}}
	b.before(p)
	b.secretHere("provider-demo-key", "value-two-1")
	b.sync()
	if got := reasons(b.shared.State().Here); got != "Demo:"+ReasonNoSecret || !b.safe.Local.Has("provider-demo-key") {
		t.Fatalf("%s, in the file: %v", got, b.safe.Local.Has("provider-demo-key"))
	}
}

// A machine that goes to somebody else and back: the accounts are the same ones, with what the list says of them now,
// and what the other person did to them, or added, is not taken along.
func TestSharedMachineGivenBack(t *testing.T) {
	kv := secretstest.New()
	m, other := machine(t, kv, "alice"), machine(t, kv, "alice")
	remote := m.safe.Primary.(*secrets.Remote)
	to := func(person string) {
		remote.Prefix = person
		m.hub.owner = secrets.Owner{Person: person, Handed: true, Since: *m.at}
	}
	first := m.add("One", site, "value-one-1")
	m.add("Two", "https://two.example.com", "value-two-1")
	m.sync()
	other.sync()

	to("bob")
	m.sync()
	m.patch(first.ID, Patch{Name: ptr("Bob's word"), Key: ptr("value-bob-1")})
	m.add("Bob's", "https://bob.example.com", "value-bob-2")
	m.sync()
	*other.at += 20_000
	other.patch(other.called("Two").ID, Patch{Name: ptr("Two, renamed")})
	other.sync()

	*m.at = *other.at
	to("alice")
	m.sync()
	other.sync()
	if names(m.list()) != "Bob's,One,Two, renamed" || names(other.list()) != "One,Two, renamed" {
		t.Fatalf("on the machine %s, on the other %s", names(m.list()), names(other.list()))
	}
	if p := m.called("One"); p.ID != first.ID || p.Private || m.key("One") != "value-one-1" || other.key("One") != "value-one-1" {
		t.Fatalf("%+v", p)
	}
	if !m.called("Bob's").Private {
		t.Fatal("the other person's account is not marked")
	}
}

// The first round on a machine that was handed over long ago: what its owner added since then is theirs.
func TestSharedAddedSinceTheMachineIsTheirs(t *testing.T) {
	kv := secretstest.New()
	b := machine(t, kv, "bob")
	b.hub.owner = secrets.Owner{Person: "bob", Handed: true, Since: 500}
	b.secretHere("provider-alices-key", "value-alice-1")
	b.secretHere("provider-bobs-key", "value-bob-1")
	b.before(old("alices", "Alice's", site, "provider-alices-key", 100), old("bobs", "Bob's", "https://bob.example.com", "provider-bobs-key", 900))
	b.sync()
	if l := b.record(); len(l.Accounts) != 1 || l.Accounts[0].Name != "Bob's" || b.value("provider-alices-key") != "" {
		t.Fatalf("%+v", l)
	}
	if got := reasons(b.shared.State().Here); got != "Alice's:"+StayPrivate {
		t.Fatal(got)
	}
}
