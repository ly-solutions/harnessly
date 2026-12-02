package storehub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/filestore"
	"github.com/ly-solutions/harnessly/internal/filesync"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// a project kept on its owner's machine reaches the hub neither as a revision nor as contents; a project in
// the hub that copies on demand keep off a machine does not come to it; a runtime that would not keep to the list does
// not sync the library at all.

type holdingDesign struct {
	*fakeDesign
	holds bool
}

func (d *holdingDesign) StoreHolds(context.Context, store.Machine) (bool, error) { return d.holds, nil }

// stripHolds is a runtime from before HRN-1775: it does not say it keeps to the list.
type stripHolds struct{ next http.RoundTripper }

func (s stripHolds) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Del(filestore.HoldsHeader)
	return s.next.RoundTrip(r)
}

func TestAProjectOnTheMachineSendsNothingToTheHub(t *testing.T) {
	ctx := context.Background()
	machines := fakeMachines{
		"owner": {ID: "owner", Name: "vm-owner", SpaceID: "sp1"},
		"mate":  {ID: "mate", Name: "vm-mate", SpaceID: "sp1"},
	}
	design := &holdingDesign{holds: true, fakeDesign: &fakeDesign{view: map[string]map[string]Grant{
		"owner": {"draft": {See: true, Edit: true, Own: true, Local: true}, "shared": {See: true, Edit: true, Own: true}},
		"mate":  {"shared": {See: true, Edit: true, Away: true}},
	}}}
	st, client := collectionStore(t, machines, design.fakeDesign, filestore.KindDesign)
	st.design = design
	owner, mate := client("owner"), client("mate")

	ch, err := owner.Changes(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Holds || len(ch.Sends) != 1 || ch.Sends[0] != "shared" {
		t.Fatalf("what the owner's machine may send: holds %v, %v", ch.Holds, ch.Sends)
	}

	// The hub's own word, whatever a runtime does: no file of the project on the machine, none of one it has not
	// recorded but the owner file, which records it.
	if _, err := owner.Put(ctx, "draft/project/Main.dc.html", []byte("secret"), "t"); !errors.Is(err, filesync.ErrRefused) {
		t.Fatalf("a file of a project kept on the machine: %v", err)
	}
	if _, err := owner.Put(ctx, "brandnew/project/Main.dc.html", []byte("early"), "t"); !errors.Is(err, filesync.ErrRefused) {
		t.Fatalf("a file of a project the hub has not listed yet: %v", err)
	}
	if _, err := owner.Put(ctx, "draft/.owner.json", []byte(`{"v":2,"person":"owner@example.com","private":true}`), "t"); err != nil {
		t.Fatalf("the owner file of a project on the machine: %v", err)
	}

	// A real sync of the owner's library: the project in the hub goes, the one on the machine does not, contents
	// included (they go before a commit the hub could refuse).
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("draft/project/Board.dc.html", "only on my machine")
	write("shared/project/Board.dc.html", "for the team")
	agent, err := filesync.New(filesync.Config{Root: dir, StateDir: t.TempDir(), Store: owner, Machine: "vm-owner",
		Policy: filestore.PolicyFor(filestore.KindDesign),
		Announces: func(rel string) bool {
			_, rest, ok := strings.Cut(rel, "/")
			return ok && rest == filestore.OwnerFile
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(agent.Close)
	if err := agent.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if e, err := owner.Current(ctx, "shared/project/Board.dc.html"); err != nil || e == nil {
		t.Fatalf("the project in the hub was not sent: %+v %v", e, err)
	}
	if e, err := owner.Current(ctx, "draft/project/Board.dc.html"); err != nil || e != nil {
		t.Fatalf("a file of the project on the machine reached the hub: %+v %v", e, err)
	}
	has := func(body string) bool {
		sum := sha256.Sum256([]byte(body))
		ok, err := st.reader.Has(ctx, st.Room("sp1", filestore.KindDesign), hex.EncodeToString(sum[:]))
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !has("for the team") {
		t.Fatal("the contents of the project in the hub are not there: the check below would prove nothing")
	}
	if has("only on my machine") {
		t.Fatal("the contents of the project on the machine reached the hub")
	}
	if agent.Sends("draft") || !agent.Sends("shared") {
		t.Fatal("the agent's word on what it sends")
	}

	// The mate may edit the shared project but has not taken it to work: its files stay in the hub.
	mch, err := mate.Changes(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range mch.Entries {
		if strings.HasPrefix(e.Path, "shared/") {
			t.Fatalf("a project not taken to work came to the machine: %+v", e)
		}
	}
	if _, err := mate.Put(ctx, "shared/project/Board.dc.html", []byte("from afar"), "t"); !errors.Is(err, filesync.ErrRefused) {
		t.Fatalf("a write to a project the machine does not hold: %v", err)
	}

	// A runtime from before: refused whole, with the reason.
	was := http.DefaultTransport
	http.DefaultTransport = stripHolds{next: was}
	_, err = owner.Changes(ctx, 0, 0)
	http.DefaultTransport = was
	if err == nil || !strings.Contains(err.Error(), "обновите рантайм") {
		t.Fatalf("a runtime that does not keep to the list: %v", err)
	}
}
